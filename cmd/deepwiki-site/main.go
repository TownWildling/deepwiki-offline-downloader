package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/model"
	"deepwiki-site/internal/schema"
	"deepwiki-site/internal/server"
	"deepwiki-site/internal/site"
)

const version = "0.1.1"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printRootUsage(stdout)
		return nil
	}

	switch args[0] {
	case "-h", "--help", "help":
		if len(args) > 1 {
			switch args[1] {
			case "build":
				printBuildUsage(stdout)
				return nil
			case "serve":
				printServeUsage(stdout)
				return nil
			}
		}
		printRootUsage(stdout)
		return nil
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "deepwiki-site %s\n", version)
		return nil
	case "build":
		return runBuild(ctx, args[1:], stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printRootUsage(stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printRootUsage(w io.Writer) {
	fmt.Fprintf(w, `deepwiki-site %s — build and serve static sites from DeepWiki archives

Usage:
  deepwiki-site <command> [flags] [arguments]

Commands:
  build <archive>    Build a static human site and model layer from a directory or .zip archive
  serve <directory>  Serve a built static site over local HTTP
  version            Print the version
  help [command]     Show help for a command

Run "deepwiki-site <command> --help" for command flags.
`, version)
}

func printBuildUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  deepwiki-site build <archive> [flags]

Arguments:
  <archive>          Path to a DeepWiki archive directory or .zip file (supports ~)

Flags:
  -o, --output <dir>       Output directory (default "./dist")
  --code                   Cache cited repository source files via git sparse checkout
  --full-code              Cache the full repository at the archived commit (overrides --code)
  --refresh                Re-fetch the code cache even if a cached checkout already exists
  --base-path <path>       URL base path prefix for subpath hosting (e.g. "/docs/my-repo")
  --cache-dir <dir>        Override the local repository cache directory
  -h, --help               Show this help message
`)
}

func printServeUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  deepwiki-site serve <directory> [flags]

Arguments:
  <directory>        Built site directory to serve (supports ~)

Flags:
  --host <addr>      Bind host address (default "127.0.0.1")
  --port <num>       Bind port; falls back to an available port if busy (default 8000)
  --no-open          Do not open the site in the default browser
  -h, --help         Show this help message
`)
}

func runBuild(ctx context.Context, rawArgs []string, stdout, stderr io.Writer) error {
	for _, a := range rawArgs {
		if a == "-h" || a == "--help" {
			printBuildUsage(stdout)
			return nil
		}
	}

	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		outDir    string
		codeFlag  bool
		fullCode  bool
		refresh   bool
		basePath  string
		cacheRoot string
	)
	fs.StringVar(&outDir, "o", "./dist", "output directory")
	fs.StringVar(&outDir, "output", "./dist", "output directory")
	fs.BoolVar(&codeFlag, "code", false, "cache cited source files")
	fs.BoolVar(&fullCode, "full-code", false, "cache full repository")
	fs.BoolVar(&refresh, "refresh", false, "re-fetch code cache")
	fs.StringVar(&basePath, "base-path", "", "URL base path prefix")
	fs.StringVar(&cacheRoot, "cache-dir", "", "override code cache root")

	reordered := reorderArgs(rawArgs, map[string]bool{
		"-o":          true,
		"--output":    true,
		"-output":     true,
		"--base-path": true,
		"-base-path":  true,
		"--cache-dir": true,
		"-cache-dir":  true,
	})
	if err := fs.Parse(reordered); err != nil {
		printBuildUsage(stderr)
		return err
	}

	positional := fs.Args()
	if len(positional) != 1 {
		printBuildUsage(stderr)
		return errors.New("build requires exactly one <archive> path")
	}

	archivePath, err := schema.ExpandPath(positional[0])
	if err != nil {
		return fmt.Errorf("expand archive path: %w", err)
	}
	expandedOutDir, err := schema.ExpandPath(outDir)
	if err != nil {
		return fmt.Errorf("expand output directory: %w", err)
	}

	archive, err := schema.LoadArchive(archivePath)
	if err != nil {
		return fmt.Errorf("load archive: %w", err)
	}

	cacheMode := codecache.ModeNone
	if fullCode {
		cacheMode = codecache.ModeFull
	} else if codeFlag {
		cacheMode = codecache.ModeCited
	}

	if cacheMode != codecache.ModeNone && strings.TrimSpace(cacheRoot) == "" {
		userCache, err := os.UserCacheDir()
		if err != nil {
			return fmt.Errorf("resolve user cache dir: %w", err)
		}
		cacheRoot = filepath.Join(userCache, "deepwiki-site", "repos")
	}

	citedFiles := citation.CollectCitedFiles(archive.Articles)
	cacheRes, err := codecache.Ensure(ctx, codecache.Options{
		GitHubURL:  archive.Manifest.GitHubURL,
		CommitHash: archive.Manifest.CommitHash,
		CacheRoot:  cacheRoot,
		Mode:       cacheMode,
		Refresh:    refresh,
		CitedFiles: citedFiles,
		Warn:       stderr,
	})
	if err != nil {
		return err
	}

	summary, err := model.Build(model.Options{
		Archive: archive,
		Cache:   cacheRes,
		OutDir:  expandedOutDir,
	})
	if err != nil {
		return fmt.Errorf("build model layer: %w", err)
	}

	if err := site.Build(site.Options{
		Archive:  archive,
		Cache:    cacheRes,
		OutDir:   expandedOutDir,
		BasePath: basePath,
	}); err != nil {
		return fmt.Errorf("build human site: %w", err)
	}

	fmt.Fprintf(stdout, "Built %s (%s) -> %s\n", archive.Manifest.Title, shortCommit(archive.Manifest.CommitHash), expandedOutDir)
	fmt.Fprintf(stdout, "  Articles: %d | Snippets: %d | Code cache: %s (%d files)\n",
		summary.ArticleCount, summary.SnippetCount, cacheRes.Mode, summary.CachedFileCount)
	if len(summary.MissingCitations) > 0 {
		fmt.Fprintf(stderr, "warning: %d cited file(s) missing at commit %s\n",
			len(summary.MissingCitations), shortCommit(archive.Manifest.CommitHash))
	}
	return nil
}

func runServe(ctx context.Context, rawArgs []string, stdout, stderr io.Writer) error {
	for _, a := range rawArgs {
		if a == "-h" || a == "--help" {
			printServeUsage(stdout)
			return nil
		}
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		host   string
		port   int
		noOpen bool
	)
	fs.StringVar(&host, "host", "127.0.0.1", "bind host")
	fs.IntVar(&port, "port", 8000, "bind port")
	fs.BoolVar(&noOpen, "no-open", false, "do not open browser")

	reordered := reorderArgs(rawArgs, map[string]bool{
		"--host": true,
		"-host":  true,
		"--port": true,
		"-port":  true,
	})
	if err := fs.Parse(reordered); err != nil {
		printServeUsage(stderr)
		return err
	}

	positional := fs.Args()
	if len(positional) != 1 {
		printServeUsage(stderr)
		return errors.New("serve requires exactly one <directory> path")
	}

	serveDir, err := schema.ExpandPath(positional[0])
	if err != nil {
		return fmt.Errorf("expand serve directory: %w", err)
	}

	return server.Serve(ctx, server.Options{
		Dir:    serveDir,
		Host:   host,
		Port:   port,
		NoOpen: noOpen,
		Out:    stdout,
	})
}

// reorderArgs moves flag tokens before positional arguments so Go's flag package
// accepts flags placed after <archive> or <directory>.
func reorderArgs(args []string, takesValue map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && takesValue[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func shortCommit(h string) string {
	if len(h) > 10 {
		return h[:10]
	}
	return h
}

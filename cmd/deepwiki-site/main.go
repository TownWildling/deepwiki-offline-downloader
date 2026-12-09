package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"syscall"
	"time"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/model"
	"deepwiki-site/internal/schema"
	"deepwiki-site/internal/server"
	"deepwiki-site/internal/site"
)

const version = "0.3.2"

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
			case "clear-cache":
				printClearCacheUsage(stdout)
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
	case "clear-cache":
		return runClearCache(args[1:], stdout, stderr)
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
  build [archive...]   Build one or more archives into a static library (default "./archives")
  serve [directory]    Serve a built static site or library over local HTTP (default "./dist")
  clear-cache          Remove cached repository clones created by --code / --full-code
  version              Print the version
  help [command]       Show help for a command

Run "deepwiki-site <command> --help" for command flags.
`, version)
}

func printBuildUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  deepwiki-site build [archive...] [flags]

Arguments:
  [archive...]             Paths to .zip archives, unpacked archive dirs, or folders of archives
                           (default "./archives", supports ~)

Flags:
  -o, --output <dir>       Output directory (default "./dist")
  --single                 Build one archive directly at the output root instead of <out>/<owner>/<repo>/
  --code                   Cache cited repository source files via git sparse checkout
  --full-code              Cache the full repository at the archived commit (overrides --code)
  --refresh                Re-fetch the code cache even if a cached checkout already exists
  --base-path <path>       URL base path prefix for subpath hosting (e.g. "/docs")
  --cache-dir <dir>        Override the local repository cache directory
  --serve                  Start the local HTTP preview server after building
  --host <addr>            Bind host when using --serve (default "127.0.0.1")
  --port <num>             Bind port when using --serve (default 8000)
  --no-open                Do not open the browser when using --serve
  -v, --verbose            Show git progress and list individual missing cited files
  --cpuprofile <file>      Write a CPU profile to file
  --memprofile <file>      Write a heap memory profile to file
  -h, --help               Show this help message
`)
}

func printServeUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  deepwiki-site serve [directory] [flags]

Arguments:
  [directory]        Built site or library directory to serve (default "./dist", supports ~)

Flags:
  --host <addr>      Bind host address (default "127.0.0.1")
  --port <num>       Bind port; falls back to an available port if busy (default 8000)
  --no-open          Do not open the site in the default browser
  -h, --help         Show this help message
`)
}

func printClearCacheUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  deepwiki-site clear-cache [flags]

Flags:
  --cache-dir <dir>  Override the local repository cache directory to remove
  -h, --help         Show this help message
`)
}

func defaultCacheRoot() (string, error) {
	userCache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache dir: %w", err)
	}
	return filepath.Join(userCache, "deepwiki-site", "repos"), nil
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
		single    bool
		codeFlag  bool
		fullCode  bool
		refresh   bool
		basePath  string
		cacheRoot string
		serveNow  bool
		host      string
		port      int
		noOpen     bool
		verbose    bool
		cpuProfile string
		memProfile string
	)
	fs.StringVar(&outDir, "o", "./dist", "output directory")
	fs.StringVar(&outDir, "output", "./dist", "output directory")
	fs.BoolVar(&single, "single", false, "build a single archive at the output root")
	fs.BoolVar(&codeFlag, "code", false, "cache cited source files")
	fs.BoolVar(&fullCode, "full-code", false, "cache full repository")
	fs.BoolVar(&refresh, "refresh", false, "re-fetch code cache")
	fs.StringVar(&basePath, "base-path", "", "URL base path prefix")
	fs.StringVar(&cacheRoot, "cache-dir", "", "override code cache root")
	fs.BoolVar(&serveNow, "serve", false, "start local server after building")
	fs.StringVar(&host, "host", "127.0.0.1", "bind host")
	fs.IntVar(&port, "port", 8000, "bind port")
	fs.BoolVar(&noOpen, "no-open", false, "do not open browser")
	fs.BoolVar(&verbose, "v", false, "show detailed progress")
	fs.BoolVar(&verbose, "verbose", false, "show detailed progress")
	fs.StringVar(&cpuProfile, "cpuprofile", "", "write CPU profile to file")
	fs.StringVar(&memProfile, "memprofile", "", "write heap memory profile to file")

	reordered := reorderArgs(rawArgs, map[string]bool{
		"-o":           true,
		"--output":     true,
		"-output":      true,
		"--base-path":  true,
		"-base-path":   true,
		"--cache-dir":  true,
		"-cache-dir":   true,
		"--host":       true,
		"-host":        true,
		"--port":       true,
		"-port":        true,
		"--cpuprofile": true,
		"-cpuprofile":  true,
		"--memprofile": true,
		"-memprofile":  true,
	})
	if err := fs.Parse(reordered); err != nil {
		printBuildUsage(stderr)
		return err
	}

	positional := fs.Args()
	usedDefaultDir := false
	if len(positional) == 0 {
		positional = []string{"./archives"}
		usedDefaultDir = true
	}

	archivePaths, err := discoverArchives(positional, usedDefaultDir)
	if err != nil {
		return err
	}
	if single && len(archivePaths) != 1 {
		return fmt.Errorf("--single requires exactly one archive, found %d", len(archivePaths))
	}

	expandedOutDir, err := schema.ExpandPath(outDir)
	if err != nil {
		return fmt.Errorf("expand output directory: %w", err)
	}

	cacheMode := codecache.ModeNone
	if fullCode {
		cacheMode = codecache.ModeFull
	} else if codeFlag {
		cacheMode = codecache.ModeCited
	}

	if cacheMode != codecache.ModeNone && strings.TrimSpace(cacheRoot) == "" {
		cacheRoot, err = defaultCacheRoot()
		if err != nil {
			return err
		}
	}

	var cpuProfFile *os.File
	if strings.TrimSpace(cpuProfile) != "" {
		expandedProf, err := schema.ExpandPath(cpuProfile)
		if err != nil {
			return fmt.Errorf("expand cpuprofile path: %w", err)
		}
		cpuProfFile, err = os.Create(expandedProf)
		if err != nil {
			return fmt.Errorf("create cpu profile %q: %w", expandedProf, err)
		}
		if err := pprof.StartCPUProfile(cpuProfFile); err != nil {
			_ = cpuProfFile.Close()
			return fmt.Errorf("start cpu profile: %w", err)
		}
		defer func() {
			if cpuProfFile != nil {
				pprof.StopCPUProfile()
				_ = cpuProfFile.Close()
			}
		}()
	}

	cleanBase := cleanBasePath(basePath)
	for idx, archivePath := range archivePaths {
		fmt.Fprintf(stdout, "[%d/%d] Loading %s...\n", idx+1, len(archivePaths), archivePath)
		t0 := time.Now()
		archive, err := schema.LoadArchive(archivePath)
		if err != nil {
			return fmt.Errorf("load archive %s: %w", archivePath, err)
		}
		loadDur := time.Since(t0)

		tCache := time.Now()
		var citedFiles []string
		if cacheMode != codecache.ModeNone {
			citedFiles = citation.CollectCitedFiles(archive.Articles)
		}
		cacheRes, err := codecache.Ensure(ctx, codecache.Options{
			GitHubURL:  archive.Manifest.GitHubURL,
			CommitHash: archive.Manifest.CommitHash,
			CacheRoot:  cacheRoot,
			Mode:       cacheMode,
			Refresh:    refresh,
			CitedFiles: citedFiles,
			Warn:       stderr,
			Progress:   stdout,
			Verbose:    verbose,
		})
		if err != nil {
			return err
		}
		cacheDur := time.Since(tCache)

		targetDir := expandedOutDir
		wikiBasePath := cleanBase
		libraryURL := ""
		relPath := ""
		if !single {
			relPath = archive.Manifest.Owner + "/" + archive.Manifest.Repo
			targetDir = filepath.Join(expandedOutDir, archive.Manifest.Owner, archive.Manifest.Repo)
			wikiBasePath = cleanBase + "/" + relPath
			libraryURL = cleanBase + "/"
		}

		fmt.Fprintf(stdout, "  Generating site and Markdown layer for %s...\n", archive.Manifest.Title)
		tModel := time.Now()
		summary, err := model.Build(model.Options{
			Archive: archive,
			Cache:   cacheRes,
			OutDir:  targetDir,
			Refresh: refresh,
		})
		if err != nil {
			return fmt.Errorf("build model layer for %s: %w", archive.Manifest.Title, err)
		}
		modelDur := time.Since(tModel)

		tSite := time.Now()
		if err := site.Build(site.Options{
			Archive:    archive,
			Cache:      cacheRes,
			OutDir:     targetDir,
			BasePath:   wikiBasePath,
			LibraryURL: libraryURL,
			Refresh:    refresh,
		}); err != nil {
			return fmt.Errorf("build human site for %s: %w", archive.Manifest.Title, err)
		}
		siteDur := time.Since(tSite)

		if !single {
			if err := site.WriteSiteMeta(targetDir, site.SiteMeta{
				Owner:        archive.Manifest.Owner,
				Repo:         archive.Manifest.Repo,
				Title:        archive.Manifest.Title,
				CommitHash:   archive.Manifest.CommitHash,
				ShortCommit:  shortCommit(archive.Manifest.CommitHash),
				GitHubURL:    archive.Manifest.GitHubURL,
				DeepWikiURL:  archive.Manifest.DeepWikiURL,
				ArticleCount: summary.ArticleCount,
				SnippetCount: summary.SnippetCount,
				CodeCache:    string(cacheRes.Mode),
				CachedFiles:  summary.CachedFileCount,
				RelPath:      relPath,
			}); err != nil {
				return fmt.Errorf("write site metadata for %s: %w", archive.Manifest.Title, err)
			}
		}

		fmt.Fprintf(stdout, "Built %s (%s) -> %s\n", archive.Manifest.Title, shortCommit(archive.Manifest.CommitHash), targetDir)
		fmt.Fprintf(stdout, "  Articles: %d | Snippets: %d | Code cache: %s (%d files)\n",
			summary.ArticleCount, summary.SnippetCount, cacheRes.Mode, summary.CachedFileCount)
		if verbose {
			fmt.Fprintf(stdout, "  Timings: load=%s cache=%s model=%s site=%s\n",
				loadDur.Round(time.Millisecond), cacheDur.Round(time.Millisecond), modelDur.Round(time.Millisecond), siteDur.Round(time.Millisecond))
		}
		if len(summary.MissingCitations) > 0 {
			if verbose {
				fmt.Fprintf(stderr, "warning: %d cited file(s) not found at commit %s\n",
					len(summary.MissingCitations), shortCommit(archive.Manifest.CommitHash))
			} else {
				fmt.Fprintf(stderr, "warning: %d cited file(s) not found at commit %s (run with --verbose to list them)\n",
					len(summary.MissingCitations), shortCommit(archive.Manifest.CommitHash))
			}
		}
	}

	if !single {
		metas, err := site.BuildCatalog(site.CatalogOptions{
			OutDir:   expandedOutDir,
			BasePath: cleanBase,
		})
		if err != nil {
			return fmt.Errorf("build library catalog: %w", err)
		}
		fmt.Fprintf(stdout, "Updated library catalog (%d wiki(s)) -> %s\n", len(metas), expandedOutDir)
	}

	if cpuProfFile != nil {
		pprof.StopCPUProfile()
		if err := cpuProfFile.Close(); err != nil {
			return fmt.Errorf("close cpu profile: %w", err)
		}
		cpuProfFile = nil
	}
	if strings.TrimSpace(memProfile) != "" {
		expandedMem, err := schema.ExpandPath(memProfile)
		if err != nil {
			return fmt.Errorf("expand memprofile path: %w", err)
		}
		f, err := os.Create(expandedMem)
		if err != nil {
			return fmt.Errorf("create mem profile %q: %w", expandedMem, err)
		}
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			_ = f.Close()
			return fmt.Errorf("write mem profile: %w", err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("close mem profile: %w", err)
		}
	}

	if serveNow {
		return server.Serve(ctx, server.Options{
			Dir:    expandedOutDir,
			Host:   host,
			Port:   port,
			NoOpen: noOpen,
			Out:    stdout,
		})
	}
	return nil
}

func discoverArchives(inputs []string, usedDefaultDir bool) ([]string, error) {
	var found []string
	for _, raw := range inputs {
		expanded, err := schema.ExpandPath(raw)
		if err != nil {
			return nil, fmt.Errorf("expand archive path %q: %w", raw, err)
		}
		info, err := os.Stat(expanded)
		if err != nil {
			if usedDefaultDir && errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("no archives directory found at ./archives; drop .zip files into ./archives or pass an archive path")
			}
			return nil, fmt.Errorf("stat archive %q: %w", expanded, err)
		}
		if !info.IsDir() {
			found = append(found, expanded)
			continue
		}
		if _, err := os.Stat(filepath.Join(expanded, "manifest.json")); err == nil {
			found = append(found, expanded)
			continue
		}
		entries, err := os.ReadDir(expanded)
		if err != nil {
			return nil, fmt.Errorf("read archives directory %q: %w", expanded, err)
		}
		var dirMatches []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join(expanded, name)
			if e.IsDir() {
				if _, err := os.Stat(filepath.Join(full, "manifest.json")); err == nil {
					dirMatches = append(dirMatches, full)
				}
				continue
			}
			if strings.EqualFold(filepath.Ext(name), ".zip") {
				dirMatches = append(dirMatches, full)
			}
		}
		sort.Strings(dirMatches)
		found = append(found, dirMatches...)
	}
	if len(found) == 0 {
		if usedDefaultDir {
			return nil, errors.New("no .zip archives found in ./archives; drop DeepWiki .zip files into ./archives or pass an archive path")
		}
		return nil, errors.New("no DeepWiki archives found in the provided path(s)")
	}
	return found, nil
}

func runClearCache(rawArgs []string, stdout, stderr io.Writer) error {
	for _, a := range rawArgs {
		if a == "-h" || a == "--help" {
			printClearCacheUsage(stdout)
			return nil
		}
	}

	fs := flag.NewFlagSet("clear-cache", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var cacheRoot string
	fs.StringVar(&cacheRoot, "cache-dir", "", "override code cache root")

	reordered := reorderArgs(rawArgs, map[string]bool{
		"--cache-dir": true,
		"-cache-dir":  true,
	})
	if err := fs.Parse(reordered); err != nil {
		printClearCacheUsage(stderr)
		return err
	}
	if len(fs.Args()) > 0 {
		printClearCacheUsage(stderr)
		return errors.New("clear-cache does not accept positional arguments")
	}

	var err error
	if strings.TrimSpace(cacheRoot) == "" {
		cacheRoot, err = defaultCacheRoot()
		if err != nil {
			return err
		}
	} else {
		cacheRoot, err = schema.ExpandPath(cacheRoot)
		if err != nil {
			return fmt.Errorf("expand cache directory: %w", err)
		}
	}

	if _, err := os.Stat(cacheRoot); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stdout, "Code cache is already empty (%s)\n", cacheRoot)
		return nil
	} else if err != nil {
		return fmt.Errorf("stat cache directory %q: %w", cacheRoot, err)
	}

	if err := os.RemoveAll(cacheRoot); err != nil {
		return fmt.Errorf("remove cache directory %q: %w", cacheRoot, err)
	}
	fmt.Fprintf(stdout, "Cleared code cache: %s\n", cacheRoot)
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
	if len(positional) > 1 {
		printServeUsage(stderr)
		return errors.New("serve accepts at most one <directory> path")
	}
	dirArg := "./dist"
	if len(positional) == 1 {
		dirArg = positional[0]
	}

	serveDir, err := schema.ExpandPath(dirArg)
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

func cleanBasePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "/" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	s = path.Clean(s)
	if s == "/" || s == "." {
		return ""
	}
	return strings.TrimRight(s, "/")
}

func shortCommit(h string) string {
	if len(h) > 10 {
		return h[:10]
	}
	return h
}

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"time"

	"deepwiki-site/internal/build"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
	"deepwiki-site/internal/server"
	"deepwiki-site/internal/site"
)

const version = "0.4.0"

type usageError struct {
	msg     string
	command string
}

func (e *usageError) Error() string {
	return e.msg
}

type partialBuildError struct {
	err        error
	completed  int
	total      int
	outDir     string
	hasCatalog bool
}

func (e *partialBuildError) Error() string {
	return e.err.Error()
}

func (e *partialBuildError) Unwrap() error {
	return e.err
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	var ue *usageError
	if errors.As(err, &ue) {
		return 2
	}
	return 1
}

func printError(w io.Writer, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(w, "interrupted")
		return
	}
	var ue *usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(w, "error: %s\n", ue.msg)
		if ue.command != "" {
			fmt.Fprintf(w, "Run \"deepwiki-site %s --help\".\n", ue.command)
		} else {
			fmt.Fprintln(w, "Run \"deepwiki-site --help\".")
		}
		return
	}
	var pe *partialBuildError
	if errors.As(err, &pe) {
		fmt.Fprintf(w, "error: %v\n", pe.err)
		if pe.hasCatalog {
			fmt.Fprintf(w, "Stopped after %d of %d archives. The library catalog in %s was not updated. Run the command again after you fix this archive.\n",
				pe.completed, pe.total, pe.outDir)
		} else {
			fmt.Fprintf(w, "Stopped after %d of %d archives. %s has no library catalog. Run the command again after you fix this archive.\n",
				pe.completed, pe.total, pe.outDir)
		}
		return
	}
	fmt.Fprintf(w, "error: %v\n", err)
}

func notifySignalContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, shutdownSignals()...)
	done := make(chan struct{})
	go func() {
		defer signal.Stop(sigCh)
		select {
		case <-sigCh:
			cancel()
		case <-done:
			return
		}
		select {
		case <-sigCh:
			os.Exit(130)
		case <-done:
			return
		}
	}()
	stop := func() {
		select {
		case <-done:
		default:
			close(done)
		}
		cancel()
	}
	return ctx, stop
}

func main() {
	ctx, stop := notifySignalContext(context.Background())
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		os.Exit(exitCode(err))
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	err := runCommand(ctx, args, stdout, stderr)
	if err != nil {
		printError(stderr, err)
	}
	return err
}

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printRootUsage(stdout)
		return nil
	}

	switch args[0] {
	case "-h", "--help":
		printRootUsage(stdout)
		return nil
	case "help":
		if len(args) == 1 {
			printRootUsage(stdout)
			return nil
		}
		if len(args) > 2 {
			return &usageError{msg: fmt.Sprintf("help accepts at most one command, got %d arguments", len(args)-1)}
		}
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
		default:
			return &usageError{msg: fmt.Sprintf("unknown command %q", args[1])}
		}
	case "-v", "--version", "version":
		if len(args) > 1 {
			return &usageError{msg: fmt.Sprintf("%s does not accept arguments", args[0])}
		}
		fmt.Fprintf(stdout, "deepwiki-site %s\n", version)
		return nil
	case "build":
		return runBuild(ctx, args[1:], stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], stdout, stderr)
	case "clear-cache":
		return runClearCache(args[1:], stdout, stderr)
	default:
		return &usageError{msg: fmt.Sprintf("unknown command %q", args[0])}
	}
}

func printRootUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  deepwiki-site <command> [arguments]

Commands:
  build [archive...]   Build archives into a library (default "./archives")
  serve [directory]    Serve a library (default "./dist")
  clear-cache          Delete the code cache
  version              Print the version
  help [command]       Show help for a command
`)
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
	cacheLine := "  --cache-dir <dir>  Override the local repository cache directory to remove\n"
	if root, err := defaultCacheRoot(); err == nil && root != "" {
		cacheLine = fmt.Sprintf("  --cache-dir <dir>  Override the local repository cache directory to remove (default %q)\n", root)
	}
	fmt.Fprintf(w, "Usage:\n  deepwiki-site clear-cache [flags]\n\nFlags:\n%s  -h, --help         Show this help message\n", cacheLine)
}

func defaultCacheRoot() (string, error) {
	userCache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache dir: %w", err)
	}
	return filepath.Join(userCache, "deepwiki-site", "repos"), nil
}

func runBuild(ctx context.Context, rawArgs []string, stdout, stderr io.Writer) error {
	var (
		outDir     = "./dist"
		single     bool
		codeFlag   bool
		fullCode   bool
		refresh    bool
		basePath   string
		cacheRoot  string
		serveNow   bool
		host       = "127.0.0.1"
		port       = 8000
		noOpen     bool
		verbose    bool
		cpuProfile string
		memProfile string
	)
	positional, helpRequested, err := parseCommandFlags("build", []flagSpec{
		{long: "output", short: "o", value: stringFlag{&outDir}},
		{long: "single", value: boolFlag{&single}},
		{long: "code", value: boolFlag{&codeFlag}},
		{long: "full-code", value: boolFlag{&fullCode}},
		{long: "refresh", value: boolFlag{&refresh}},
		{long: "base-path", value: stringFlag{&basePath}},
		{long: "cache-dir", value: stringFlag{&cacheRoot}},
		{long: "serve", value: boolFlag{&serveNow}},
		{long: "host", value: stringFlag{&host}},
		{long: "port", value: intFlag{&port}},
		{long: "no-open", value: boolFlag{&noOpen}},
		{long: "verbose", short: "v", value: boolFlag{&verbose}},
		{long: "cpuprofile", value: stringFlag{&cpuProfile}},
		{long: "memprofile", value: stringFlag{&memProfile}},
	}, rawArgs)
	if err != nil {
		return err
	}
	if helpRequested {
		printBuildUsage(stdout)
		return nil
	}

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

	stopProfiles, err := startProfiles(cpuProfile, memProfile)
	if err != nil {
		return err
	}
	defer func() {
		_ = stopProfiles()
	}()

	cleanBase := schema.NormalizeBasePath(basePath)
	archiveErr := func(idx int, err error) error {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return context.Canceled
		}
		if idx > 0 {
			return &partialBuildError{
				err:        err,
				completed:  idx,
				total:      len(archivePaths),
				outDir:     expandedOutDir,
				hasCatalog: hasLibraryCatalog(expandedOutDir),
			}
		}
		return err
	}

	for idx, archivePath := range archivePaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "[%d/%d] Loading %s...\n", idx+1, len(archivePaths), archivePath)
		res, err := build.Wiki(ctx, build.WikiOptions{
			ArchivePath: archivePath,
			OutDir:      expandedOutDir,
			Single:      single,
			BasePath:    cleanBase,
			CacheRoot:   cacheRoot,
			CacheMode:   cacheMode,
			Refresh:     refresh,
			Verbose:     verbose,
			Stdout:      stdout,
			Stderr:      stderr,
		})
		if err != nil {
			return archiveErr(idx, err)
		}

		short := schema.ShortCommit(res.CommitHash)
		fmt.Fprintf(stdout, "Built %s (%s) -> %s\n", res.Title, short, res.TargetDir)
		fmt.Fprintf(stdout, "  Articles: %d | Snippets: %d | Code cache: %s (%d files)\n",
			res.Summary.ArticleCount, res.Summary.SnippetCount, res.CacheMode, res.Summary.CachedFileCount)
		if verbose {
			fmt.Fprintf(stdout, "  Timings: load=%s cache=%s model=%s site=%s\n",
				res.LoadDur.Round(time.Millisecond), res.CacheDur.Round(time.Millisecond), res.ModelDur.Round(time.Millisecond), res.SiteDur.Round(time.Millisecond))
		}
		if len(res.Summary.MissingCitations) > 0 {
			if verbose {
				fmt.Fprintf(stderr, "warning: %d cited file(s) not found at commit %s\n",
					len(res.Summary.MissingCitations), short)
			} else {
				fmt.Fprintf(stderr, "warning: %d cited file(s) not found at commit %s (run with --verbose to list them)\n",
					len(res.Summary.MissingCitations), short)
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if !single {
		metas, err := site.BuildCatalog(ctx, site.CatalogOptions{
			OutDir:   expandedOutDir,
			BasePath: cleanBase,
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return context.Canceled
			}
			return fmt.Errorf("build library catalog: %w", err)
		}
		fmt.Fprintf(stdout, "Updated library catalog (%d wiki(s)) -> %s\n", len(metas), expandedOutDir)
	}

	if err := stopProfiles(); err != nil {
		return err
	}

	if serveNow {
		return server.Serve(ctx, server.Options{
			Dir:    expandedOutDir,
			Host:   host,
			Port:   port,
			NoOpen: noOpen,
			Out:    stdout,
			Err:    stderr,
		})
	}
	return nil
}

func startProfiles(cpuProfile, memProfile string) (func() error, error) {
	var cpuFile *os.File
	if strings.TrimSpace(cpuProfile) != "" {
		expanded, err := schema.ExpandPath(cpuProfile)
		if err != nil {
			return nil, fmt.Errorf("expand cpuprofile path: %w", err)
		}
		cpuFile, err = os.Create(expanded)
		if err != nil {
			return nil, fmt.Errorf("create cpu profile %q: %w", expanded, err)
		}
		if err := pprof.StartCPUProfile(cpuFile); err != nil {
			_ = cpuFile.Close()
			return nil, fmt.Errorf("start cpu profile: %w", err)
		}
	}

	stopped := false
	return func() error {
		if stopped {
			return nil
		}
		stopped = true
		if cpuFile != nil {
			pprof.StopCPUProfile()
			if err := cpuFile.Close(); err != nil {
				return fmt.Errorf("close cpu profile: %w", err)
			}
		}
		if strings.TrimSpace(memProfile) != "" {
			expanded, err := schema.ExpandPath(memProfile)
			if err != nil {
				return fmt.Errorf("expand memprofile path: %w", err)
			}
			f, err := os.Create(expanded)
			if err != nil {
				return fmt.Errorf("create mem profile %q: %w", expanded, err)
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
		return nil
	}, nil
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
	var cacheRoot string
	positional, helpRequested, err := parseCommandFlags("clear-cache", []flagSpec{
		{long: "cache-dir", value: stringFlag{&cacheRoot}},
	}, rawArgs)
	if err != nil {
		return err
	}
	if helpRequested {
		printClearCacheUsage(stdout)
		return nil
	}
	if len(positional) > 0 {
		return &usageError{msg: "clear-cache does not accept positional arguments", command: "clear-cache"}
	}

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
	var (
		host   = "127.0.0.1"
		port   = 8000
		noOpen bool
	)
	positional, helpRequested, err := parseCommandFlags("serve", []flagSpec{
		{long: "host", value: stringFlag{&host}},
		{long: "port", value: intFlag{&port}},
		{long: "no-open", value: boolFlag{&noOpen}},
	}, rawArgs)
	if err != nil {
		return err
	}
	if helpRequested {
		printServeUsage(stdout)
		return nil
	}

	if len(positional) > 1 {
		return &usageError{msg: "serve accepts at most one <directory> path", command: "serve"}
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
		Err:    stderr,
	})
}

func hasLibraryCatalog(outDir string) bool {
	for _, name := range []string{"index.html", "llms.txt"} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err == nil {
			return true
		}
	}
	return false
}

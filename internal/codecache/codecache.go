package codecache

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"deepwiki-site/internal/safefs"
	"deepwiki-site/internal/schema"
)

const (
	metadataFilename     = ".deepwiki-cache.json"
	cacheMetadataVersion = 2
)

// Mode selects how repository source code is cached locally.
type Mode string

const (
	ModeNone  Mode = "none"
	ModeCited Mode = "cited"
	ModeFull  Mode = "full"
)

// Options configures a code cache operation.
type Options struct {
	GitHubURL  string
	CommitHash string
	CacheRoot  string
	Mode       Mode
	Refresh    bool
	CitedFiles []string
	Warn       io.Writer
	Progress   io.Writer
	Verbose    bool
}

// Result describes the materialized repository cache.
type Result struct {
	Mode         Mode
	CommitHash   string
	CacheDir     string
	CitedFiles   map[string]bool
	AllFiles     []string
	MissingCited []string
}

// Enabled reports whether the result represents an active code cache.
func (r *Result) Enabled() bool {
	return r != nil && r.Mode != "" && r.Mode != ModeNone
}

// CacheMetadata is persisted as .deepwiki-cache.json inside each cache directory.
type CacheMetadata struct {
	Version    int      `json:"version"`
	CommitHash string   `json:"commit_hash"`
	Mode       Mode     `json:"mode"`
	Complete   bool     `json:"complete"`
	CitedFiles []string `json:"cited_files"`
	AllFiles   []string `json:"all_files,omitempty"`
}

var lookPath = exec.LookPath

// Ensure guarantees that a local cache directory exists for opts.GitHubURL at opts.CommitHash
// matching opts.Mode, reusing complete caches where allowed and cleaning up on failure.
func Ensure(ctx context.Context, opts Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Mode == "" || opts.Mode == ModeNone {
		return &Result{
			Mode:       ModeNone,
			CommitHash: opts.CommitHash,
			CitedFiles: map[string]bool{},
		}, nil
	}
	if opts.Mode != ModeCited && opts.Mode != ModeFull {
		return nil, fmt.Errorf("unsupported codecache mode %q", opts.Mode)
	}
	if strings.TrimSpace(opts.GitHubURL) == "" {
		return nil, errors.New("codecache: github_url is required")
	}
	if strings.TrimSpace(opts.CommitHash) == "" {
		return nil, errors.New("codecache: commit_hash is required")
	}
	if strings.TrimSpace(opts.CacheRoot) == "" {
		return nil, errors.New("codecache: cache_root is required")
	}

	gitBin, err := lookPath("git")
	if err != nil {
		return nil, missingGitError(err)
	}

	expandedRoot, err := schema.ExpandPath(opts.CacheRoot)
	if err != nil {
		return nil, fmt.Errorf("expand cache root: %w", err)
	}
	cacheDir := filepath.Join(expandedRoot, repoCacheKey(opts.GitHubURL), sanitizeSegment(opts.CommitHash))
	citedFiles := normalizeCitedFiles(opts.CitedFiles)

	if !opts.Refresh {
		if root, err := safefs.OpenDir(cacheDir); err == nil {
			meta, ok := readMetadataFromDir(root)
			reusable := ok && canReuseCacheWithDir(root, meta, opts.Mode, opts.CommitHash, citedFiles)
			_ = root.Close()
			if reusable {
				if opts.Progress != nil {
					fmt.Fprintf(opts.Progress, "  Reusing cached %s code at %s\n", opts.Mode, schema.ShortCommit(opts.CommitHash))
				}
				if len(meta.AllFiles) > 0 {
					return buildResultFromFiles(opts.Mode, opts.CommitHash, cacheDir, citedFiles, meta.AllFiles, opts.Warn, opts.Verbose), nil
				}
				res, err := buildResult(opts.Mode, opts.CommitHash, cacheDir, citedFiles, opts.Warn, opts.Verbose)
				if err != nil {
					return nil, err
				}
				if len(res.AllFiles) > 0 {
					meta.AllFiles = res.AllFiles
					_ = writeMetadata(cacheDir, meta)
				}
				return res, nil
			}
		}
	}

	// Remove any stale, incomplete, or replaced cache directory before cloning.
	if err := os.RemoveAll(cacheDir); err != nil {
		return nil, fmt.Errorf("remove old cache dir %q: %w", cacheDir, err)
	}
	if err := os.MkdirAll(filepath.Dir(cacheDir), 0o755); err != nil {
		return nil, fmt.Errorf("create cache parent dir: %w", err)
	}

	if err := cloneAndCheckout(ctx, gitBin, opts, cacheDir, citedFiles); err != nil {
		_ = os.RemoveAll(cacheDir)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(cacheDir)
		return nil, err
	}

	res, err := buildResult(opts.Mode, opts.CommitHash, cacheDir, citedFiles, opts.Warn, opts.Verbose)
	if err != nil {
		_ = os.RemoveAll(cacheDir)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(cacheDir)
		return nil, err
	}

	presentCited := make([]string, 0, len(res.CitedFiles))
	for f := range res.CitedFiles {
		presentCited = append(presentCited, f)
	}
	sort.Strings(presentCited)

	meta := CacheMetadata{
		Version:    cacheMetadataVersion,
		CommitHash: opts.CommitHash,
		Mode:       opts.Mode,
		Complete:   true,
		CitedFiles: presentCited,
		AllFiles:   res.AllFiles,
	}
	if err := writeMetadata(cacheDir, meta); err != nil {
		_ = os.RemoveAll(cacheDir)
		return nil, err
	}

	return res, nil
}

func missingGitError(cause error) error {
	return fmt.Errorf(
		"git is required for code caching but was not found in PATH (%w).\n"+
			"Install git and retry:\n"+
			"  Linux:   sudo apt install git (Debian/Ubuntu) or sudo dnf install git (Fedora)\n"+
			"  macOS:   xcode-select --install (or brew install git)\n"+
			"  Windows: winget install Git.Git (or download from https://git-scm.com/download/win)",
		cause,
	)
}

func canReuseCache(meta CacheMetadata, requestedMode Mode, commitHash string, citedFiles []string, cacheDir string) bool {
	root, err := safefs.OpenDir(cacheDir)
	if err != nil {
		return false
	}
	defer root.Close()
	return canReuseCacheWithDir(root, meta, requestedMode, commitHash, citedFiles)
}

func canReuseCacheWithDir(root *safefs.Dir, meta CacheMetadata, requestedMode Mode, commitHash string, citedFiles []string) bool {
	if meta.Version != cacheMetadataVersion || !meta.Complete || meta.CommitHash != commitHash {
		return false
	}
	var checkCited bool
	switch requestedMode {
	case ModeFull:
		if meta.Mode != ModeFull {
			return false
		}
	case ModeCited:
		if meta.Mode == ModeCited {
			checkCited = true
		} else if meta.Mode != ModeFull {
			return false
		}
	default:
		return false
	}
	if !checkCited {
		return true
	}
	for _, f := range citedFiles {
		file, err := root.OpenRegular(f)
		if err != nil {
			return false
		}
		_ = file.Close()
	}
	return true
}

func cloneAndCheckout(ctx context.Context, gitBin string, opts Options, cacheDir string, citedFiles []string) error {
	var gitOut io.Writer
	if opts.Verbose {
		gitOut = opts.Progress
	}

	if opts.Mode == ModeFull {
		if opts.Progress != nil {
			fmt.Fprintf(opts.Progress, "  Fetching commit %s from %s (shallow full mode)...\n", schema.ShortCommit(opts.CommitHash), opts.GitHubURL)
		}
		err := shallowFetchFullCommit(ctx, gitBin, opts.GitHubURL, opts.CommitHash, cacheDir, gitOut)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Fallback to standard clone when the remote does not support single-commit shallow fetch.
		_ = os.RemoveAll(cacheDir)
	}

	if opts.Progress != nil {
		fmt.Fprintf(opts.Progress, "  Cloning %s (%s mode)...\n", opts.GitHubURL, opts.Mode)
	}
	cloneArgs := []string{"clone"}
	if opts.Verbose {
		cloneArgs = append(cloneArgs, "--progress")
	}
	if opts.Mode == ModeCited {
		cloneArgs = append(cloneArgs, "--filter=blob:none")
	}
	cloneArgs = append(cloneArgs, "--no-checkout", "--", opts.GitHubURL, cacheDir)
	if err := runGit(ctx, gitBin, "", gitOut, cloneArgs...); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("git clone %s: %w", opts.GitHubURL, err)
	}

	if opts.Mode == ModeCited {
		if len(citedFiles) == 0 {
			// Verify commit exists without checking out any files.
			if err := verifyCommit(ctx, gitBin, cacheDir, opts.CommitHash, true, gitOut); err != nil {
				return err
			}
			return nil
		}
		if opts.Progress != nil {
			fmt.Fprintf(opts.Progress, "  Configuring sparse checkout for %d cited file(s)...\n", len(citedFiles))
		}
		sparseArgs := append([]string{"sparse-checkout", "set", "--no-cone", "--"}, sparsePatterns(citedFiles)...)
		if err := runGit(ctx, gitBin, cacheDir, gitOut, sparseArgs...); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("git sparse-checkout set: %w", err)
		}
	}

	if opts.Progress != nil {
		fmt.Fprintf(opts.Progress, "  Checking out commit %s...\n", schema.ShortCommit(opts.CommitHash))
	}
	if err := checkoutCommit(ctx, gitBin, cacheDir, opts.CommitHash, opts.Mode == ModeCited, gitOut); err != nil {
		return err
	}
	return nil
}

func shallowFetchFullCommit(ctx context.Context, gitBin, repoURL, commitHash, cacheDir string, gitOut io.Writer) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	if err := runGit(ctx, gitBin, cacheDir, nil, "init"); err != nil {
		return err
	}
	if err := runGit(ctx, gitBin, cacheDir, nil, "remote", "add", "origin", repoURL); err != nil {
		return err
	}
	fetchArgs := []string{"fetch", "--depth=1"}
	if gitOut != nil {
		fetchArgs = append(fetchArgs, "--progress")
	}
	fetchArgs = append(fetchArgs, "origin", commitHash)
	if err := runGit(ctx, gitBin, cacheDir, gitOut, fetchArgs...); err != nil {
		return err
	}
	checkoutArgs := []string{"checkout", "--detach"}
	if gitOut != nil {
		checkoutArgs = append(checkoutArgs, "--progress")
	}
	checkoutArgs = append(checkoutArgs, "FETCH_HEAD")
	return runGit(ctx, gitBin, cacheDir, gitOut, checkoutArgs...)
}

func fetchCommit(ctx context.Context, gitBin, cacheDir, commitHash string, blobless bool, gitOut io.Writer) error {
	fetchArgs := []string{"fetch"}
	if gitOut != nil {
		fetchArgs = append(fetchArgs, "--progress")
	}
	if blobless {
		fetchArgs = append(fetchArgs, "--filter=blob:none")
	}
	fetchArgs = append(fetchArgs, "origin", commitHash)
	return runGit(ctx, gitBin, cacheDir, gitOut, fetchArgs...)
}

func verifyCommit(ctx context.Context, gitBin, cacheDir, commitHash string, blobless bool, gitOut io.Writer) error {
	if err := runGit(ctx, gitBin, cacheDir, nil, "rev-parse", "--verify", commitHash+"^{commit}"); err == nil {
		return nil
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := fetchCommit(ctx, gitBin, cacheDir, commitHash, blobless, gitOut); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("commit %s not found: %w", commitHash, err)
	}
	return nil
}

func checkoutCommit(ctx context.Context, gitBin, cacheDir, commitHash string, blobless bool, gitOut io.Writer) error {
	checkoutArgs := []string{"checkout", "--detach"}
	if gitOut != nil {
		checkoutArgs = append(checkoutArgs, "--progress")
	}
	checkoutArgs = append(checkoutArgs, commitHash)
	if err := runGit(ctx, gitBin, cacheDir, gitOut, checkoutArgs...); err == nil {
		return nil
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	// Fallback: fetch the specific commit if it was not included in the initial clone refs.
	if err := fetchCommit(ctx, gitBin, cacheDir, commitHash, blobless, gitOut); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("git checkout %s failed: %w", commitHash, err)
	}
	if err := runGit(ctx, gitBin, cacheDir, gitOut, checkoutArgs...); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("git checkout %s failed: %w", commitHash, err)
	}
	return nil
}

func runGit(ctx context.Context, gitBin, dir string, gitOut io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, gitBin, args...)
	configureGitCmd(cmd)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	if gitOut != nil {
		cmd.Stderr = io.MultiWriter(&stderr, gitOut)
	} else {
		cmd.Stderr = &stderr
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	pid := cmd.Process.Pid
	waitDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			killGitProcessGroup(pid)
		case <-waitDone:
		}
	}()
	err := cmd.Wait()
	close(waitDone)
	<-watcherDone
	if ctx.Err() != nil {
		killGitProcessGroup(pid)
		return ctx.Err()
	}
	if err != nil {
		if errors.Is(err, exec.ErrWaitDelay) {
			killGitProcessGroup(pid)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

func sparsePatterns(citedFiles []string) []string {
	patterns := make([]string, len(citedFiles))
	for i, f := range citedFiles {
		patterns[i] = "/" + f
	}
	return patterns
}

func buildResult(mode Mode, commitHash, cacheDir string, citedFiles []string, warn io.Writer, verbose bool) (*Result, error) {
	allFiles, err := collectWorktreeFiles(cacheDir)
	if err != nil {
		return nil, err
	}
	return buildResultFromFiles(mode, commitHash, cacheDir, citedFiles, allFiles, warn, verbose), nil
}

func buildResultFromFiles(mode Mode, commitHash, cacheDir string, citedFiles, allFiles []string, warn io.Writer, verbose bool) *Result {
	res := &Result{
		Mode:       mode,
		CommitHash: commitHash,
		CacheDir:   cacheDir,
		CitedFiles: make(map[string]bool, len(citedFiles)),
		AllFiles:   allFiles,
	}

	if len(citedFiles) > 0 {
		allSet := make(map[string]struct{}, len(allFiles))
		for _, f := range allFiles {
			allSet[f] = struct{}{}
		}
		for _, f := range citedFiles {
			if _, ok := allSet[f]; !ok {
				res.MissingCited = append(res.MissingCited, f)
				if verbose && warn != nil {
					fmt.Fprintf(warn, "info: cited file %q not found at commit %s\n", f, commitHash)
				}
				continue
			}
			res.CitedFiles[f] = true
		}
	}
	return res
}

func collectWorktreeFiles(cacheDir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(cacheDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk cache dir: %w", err)
		}
		if p == cacheDir {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(cacheDir, p)
		if err != nil {
			return fmt.Errorf("walk cache dir: %w", err)
		}
		slashed := filepath.ToSlash(rel)
		if slashed == metadataFilename {
			return nil
		}
		files = append(files, slashed)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func readMetadata(cacheDir string) (CacheMetadata, bool) {
	root, err := safefs.OpenDir(cacheDir)
	if err != nil {
		return CacheMetadata{}, false
	}
	defer root.Close()
	return readMetadataFromDir(root)
}

func readMetadataFromDir(root *safefs.Dir) (CacheMetadata, bool) {
	data, err := root.ReadRegularFile(metadataFilename)
	if err != nil {
		return CacheMetadata{}, false
	}
	var meta CacheMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return CacheMetadata{}, false
	}
	return meta, true
}

// createTempFile opens a new O_EXCL temp file with perm so the kernel applies
// the process umask atomically (os.CreateTemp hardcodes 0600, and os.Chmod
// does not apply umask).
func createTempFile(dir, prefix string, perm os.FileMode) (*os.File, error) {
	var buf [8]byte
	for range 16 {
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, prefix+hex.EncodeToString(buf[:]))
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("create temp file in %s: %w", dir, os.ErrExist)
}

func writeMetadata(cacheDir string, meta CacheMetadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal cache metadata: %w", err)
	}
	data = append(data, '\n')

	tmp, err := createTempFile(cacheDir, metadataFilename+".tmp-", 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", metadataFilename, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", metadataFilename, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", metadataFilename, err)
	}
	if err := os.Rename(tmpPath, filepath.Join(cacheDir, metadataFilename)); err != nil {
		return fmt.Errorf("write %s: %w", metadataFilename, err)
	}
	cleanup = false
	return nil
}

func normalizeCitedFiles(files []string) []string {
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, raw := range files {
		s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
		s = strings.TrimPrefix(s, "/")
		cleaned := path.Clean(s)
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			continue
		}
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Strings(out)
	return out
}

func repoCacheKey(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	shortHash := hex.EncodeToString(sum[:6])

	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		trimmed := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
		parts := strings.Split(trimmed, "/")
		if len(parts) >= 2 {
			owner := sanitizeSegment(parts[len(parts)-2])
			repo := sanitizeSegment(parts[len(parts)-1])
			if owner != "" && repo != "" {
				return fmt.Sprintf("%s_%s_%s", owner, repo, shortHash)
			}
		}
	}
	base := sanitizeSegment(strings.TrimSuffix(filepath.Base(rawURL), ".git"))
	if base == "" {
		base = "repo"
	}
	return fmt.Sprintf("%s_%s", base, shortHash)
}

func sanitizeSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_.")
}

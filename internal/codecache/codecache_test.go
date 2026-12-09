package codecache

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T, files map[string]string) (repoURL string, commitHash string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "source repo (fixture)")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runTestGit(t, dir, "init")
	runTestGit(t, dir, "config", "user.email", "test@example.com")
	runTestGit(t, dir, "config", "user.name", "Test User")
	runTestGit(t, dir, "config", "uploadpack.allowFilter", "true")

	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "initial commit")
	sha := strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD"))
	return "file://" + filepath.ToSlash(dir), sha
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestEnsureModeNone(t *testing.T) {
	res, err := Ensure(context.Background(), Options{Mode: ModeNone})
	if err != nil {
		t.Fatalf("Ensure(ModeNone) error: %v", err)
	}
	if res.Mode != ModeNone || res.CacheDir != "" {
		t.Fatalf("unexpected ModeNone result: %+v", res)
	}
}

func TestEnsureMissingGitError(t *testing.T) {
	orig := lookPath
	lookPath = func(string) (string, error) {
		return "", errors.New("executable file not found in $PATH")
	}
	defer func() { lookPath = orig }()

	_, err := Ensure(context.Background(), Options{
		GitHubURL:  "https://github.com/example/repo",
		CommitHash: "abc123",
		CacheRoot:  t.TempDir(),
		Mode:       ModeCited,
	})
	if err == nil {
		t.Fatal("expected error when git is missing")
	}
	msg := err.Error()
	for _, want := range []string{"Linux", "macOS", "Windows"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q install instructions in error: %s", want, msg)
		}
	}
}

func TestEnsureCitedSparseCheckoutAndMissingFileWarning(t *testing.T) {
	repoURL, sha := initTestRepo(t, map[string]string{
		"README.md":          "# Repo\n",
		"lib/app.dart":       "void main() {}\n",
		"lib/unused.dart":    "// should not be checked out\n",
		"nested/a/b/c.txt":   "hello\n",
	})
	cacheRoot := filepath.Join(t.TempDir(), "cache root (spaces)")

	var warn, progress bytes.Buffer
	res, err := Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: sha,
		CacheRoot:  cacheRoot,
		Mode:       ModeCited,
		CitedFiles: []string{"lib/app.dart", "lib/missing.dart"},
		Warn:       &warn,
		Progress:   &progress,
		Verbose:    true,
	})
	if err != nil {
		t.Fatalf("Ensure(ModeCited) error: %v", err)
	}
	if !res.CitedFiles["lib/app.dart"] {
		t.Fatalf("expected lib/app.dart in CitedFiles: %+v", res.CitedFiles)
	}
	if !reflect.DeepEqual(res.MissingCited, []string{"lib/missing.dart"}) {
		t.Fatalf("MissingCited = %v, want [lib/missing.dart]", res.MissingCited)
	}
	if !strings.Contains(warn.String(), "info: cited file \"lib/missing.dart\"") {
		t.Fatalf("expected info message mentioning lib/missing.dart, got %q", warn.String())
	}
	if !strings.Contains(progress.String(), "Cloning ") {
		t.Fatalf("expected cloning progress output, got %q", progress.String())
	}
	if !reflect.DeepEqual(res.AllFiles, []string{"lib/app.dart"}) {
		t.Fatalf("sparse checkout AllFiles = %v, want [lib/app.dart]", res.AllFiles)
	}
	if _, err := os.Stat(filepath.Join(res.CacheDir, "lib/unused.dart")); !os.IsNotExist(err) {
		t.Fatalf("expected lib/unused.dart not to exist in sparse checkout")
	}

	meta, ok := readMetadata(res.CacheDir)
	if !ok || !meta.Complete || meta.Mode != ModeCited || meta.CommitHash != sha {
		t.Fatalf("unexpected metadata: %+v (ok=%v)", meta, ok)
	}
}

func TestEnsureReuseAndUpgradeRules(t *testing.T) {
	repoURL, sha := initTestRepo(t, map[string]string{
		"README.md":       "# Repo\n",
		"lib/app.dart":    "void main() {}\n",
		"lib/extra.dart":  "const x = 1;\n",
	})
	cacheRoot := filepath.Join(t.TempDir(), "cache (reuse)")

	// 1. Create cited cache.
	res1, err := Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: sha,
		CacheRoot:  cacheRoot,
		Mode:       ModeCited,
		CitedFiles: []string{"lib/app.dart"},
	})
	if err != nil {
		t.Fatalf("first Ensure(ModeCited) error: %v", err)
	}

	// Write a marker file inside .git to detect whether the cache was reused vs recloned.
	marker := filepath.Join(res1.CacheDir, ".git", "reuse-marker")
	if err := os.WriteFile(marker, []byte("ok"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	// 2. Re-run ModeCited with same cited file: must reuse without recloning.
	res2, err := Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: sha,
		CacheRoot:  cacheRoot,
		Mode:       ModeCited,
		CitedFiles: []string{"lib/app.dart"},
	})
	if err != nil {
		t.Fatalf("second Ensure(ModeCited) error: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected cited cache to be reused, marker missing: %v", err)
	}
	if res2.CacheDir != res1.CacheDir {
		t.Fatalf("cache dir changed: %q vs %q", res2.CacheDir, res1.CacheDir)
	}

	// 3. Upgrade from cited to full: must replace cited cache with full clone.
	res3, err := Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: sha,
		CacheRoot:  cacheRoot,
		Mode:       ModeFull,
		CitedFiles: []string{"lib/app.dart"},
	})
	if err != nil {
		t.Fatalf("Ensure(ModeFull) upgrade error: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected cited cache to be replaced on ModeFull upgrade")
	}
	wantAll := []string{"README.md", "lib/app.dart", "lib/extra.dart"}
	if !reflect.DeepEqual(res3.AllFiles, wantAll) {
		t.Fatalf("full clone AllFiles = %v, want %v", res3.AllFiles, wantAll)
	}

	// Mark the full cache and verify ModeCited reuses it without deleting it.
	if err := os.WriteFile(marker, []byte("full"), 0o644); err != nil {
		t.Fatalf("write full marker: %v", err)
	}
	res4, err := Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: sha,
		CacheRoot:  cacheRoot,
		Mode:       ModeCited,
		CitedFiles: []string{"lib/app.dart"},
	})
	if err != nil {
		t.Fatalf("Ensure(ModeCited) on full cache error: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected full cache to be preserved on ModeCited: %v", err)
	}
	if !reflect.DeepEqual(res4.AllFiles, wantAll) {
		t.Fatalf("expected full cache files to remain intact, got %v", res4.AllFiles)
	}
	meta, ok := readMetadata(res4.CacheDir)
	if !ok || meta.Mode != ModeFull {
		t.Fatalf("expected metadata mode to remain full, got %+v", meta)
	}

	// 4. Refresh=true forces reclone.
	_, err = Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: sha,
		CacheRoot:  cacheRoot,
		Mode:       ModeCited,
		Refresh:    true,
		CitedFiles: []string{"lib/app.dart"},
	})
	if err != nil {
		t.Fatalf("Ensure(ModeCited, Refresh=true) error: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected Refresh=true to replace existing cache")
	}
}

func TestEnsureCleanupOnFailedCheckout(t *testing.T) {
	repoURL, _ := initTestRepo(t, map[string]string{
		"README.md": "# Repo\n",
	})
	cacheRoot := filepath.Join(t.TempDir(), "cache (cleanup)")
	badCommit := "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

	_, err := Ensure(context.Background(), Options{
		GitHubURL:  repoURL,
		CommitHash: badCommit,
		CacheRoot:  cacheRoot,
		Mode:       ModeFull,
	})
	if err == nil {
		t.Fatal("expected error for nonexistent commit")
	}

	cacheDir := filepath.Join(cacheRoot, repoCacheKey(repoURL), sanitizeSegment(badCommit))
	if _, statErr := os.Stat(cacheDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected incomplete cache dir %q to be deleted on failure, stat err: %v", cacheDir, statErr)
	}
}

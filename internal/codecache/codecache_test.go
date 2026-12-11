package codecache

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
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

func initTestRepoWithSymlink(t *testing.T, linkName, linkTarget string) (repoURL string, commitHash string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sindresorhus-awesome")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runTestGit(t, dir, "init")
	runTestGit(t, dir, "config", "core.symlinks", "true")
	runTestGit(t, dir, "config", "user.email", "test@example.com")
	runTestGit(t, dir, "config", "user.name", "Test User")
	runTestGit(t, dir, "config", "uploadpack.allowFilter", "true")

	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# sindresorhus/awesome\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	if err := os.Symlink(linkTarget, filepath.Join(dir, linkName)); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported in test environment: %v", err)
		}
		t.Fatalf("symlink %s: %v", linkName, err)
	}

	runTestGit(t, dir, "add", ".")
	indexEntry := strings.TrimSpace(runTestGit(t, dir, "ls-files", "-s", "--", linkName))
	if !strings.HasPrefix(indexEntry, "120000 ") {
		t.Fatalf("git index entry for %s = %q, want mode 120000 symlink", linkName, indexEntry)
	}
	runTestGit(t, dir, "commit", "-m", "add symlink")
	sha := strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD"))
	return "file://" + filepath.ToSlash(dir), sha
}

func TestEnsureReplacesMetadataSymlinkWithoutFollowing(t *testing.T) {
	cases := []struct {
		name       string
		mode       Mode
		citedFiles []string
		dangling   bool
	}{
		{
			name: "full-code existing outside target",
			mode: ModeFull,
		},
		{
			name:     "full-code dangling outside target",
			mode:     ModeFull,
			dangling: true,
		},
		{
			name:       "cited-code existing outside target",
			mode:       ModeCited,
			citedFiles: []string{metadataFilename, "README.md"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outsideDir := t.TempDir()
			outsideTarget := filepath.Join(outsideDir, "sentinel.txt")
			const sentinel = "original outside content\n"
			if !tc.dangling {
				if err := os.WriteFile(outsideTarget, []byte(sentinel), 0o644); err != nil {
					t.Fatalf("write outside target: %v", err)
				}
			}

			repoURL, sha := initTestRepoWithSymlink(t, metadataFilename, outsideTarget)

			gitBin, err := exec.LookPath("git")
			if err != nil {
				t.Fatalf("look up git: %v", err)
			}
			probeDir := filepath.Join(t.TempDir(), "probe")
			probeOpts := Options{
				GitHubURL:  repoURL,
				CommitHash: sha,
				Mode:       tc.mode,
				CitedFiles: tc.citedFiles,
			}
			if err := cloneAndCheckout(context.Background(), gitBin, probeOpts, probeDir, normalizeCitedFiles(tc.citedFiles)); err != nil {
				t.Fatalf("probe cloneAndCheckout(%s) error: %v", tc.mode, err)
			}
			probeMeta := filepath.Join(probeDir, metadataFilename)
			probeInfo, err := os.Lstat(probeMeta)
			if err != nil {
				t.Fatalf("probe lstat %s: %v", probeMeta, err)
			}
			if probeInfo.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("checkout did not materialize %s as a symlink (mode = %v)", metadataFilename, probeInfo.Mode())
			}
			if gotTarget, err := os.Readlink(probeMeta); err != nil || gotTarget != outsideTarget {
				t.Fatalf("probe readlink %s = %q (err=%v), want %q", metadataFilename, gotTarget, err, outsideTarget)
			}

			cacheRoot := t.TempDir()

			res, err := Ensure(context.Background(), Options{
				GitHubURL:  repoURL,
				CommitHash: sha,
				CacheRoot:  cacheRoot,
				Mode:       tc.mode,
				CitedFiles: tc.citedFiles,
			})
			if err != nil {
				t.Fatalf("Ensure(%s) error: %v", tc.mode, err)
			}

			if tc.dangling {
				if _, err := os.Lstat(outsideTarget); !os.IsNotExist(err) {
					t.Fatalf("outside dangling target was created: lstat err = %v", err)
				}
			} else {
				got, err := os.ReadFile(outsideTarget)
				if err != nil {
					t.Fatalf("read outside target: %v", err)
				}
				if string(got) != sentinel {
					t.Fatalf("outside target overwritten: got %q, want %q", string(got), sentinel)
				}
			}

			metaPath := filepath.Join(res.CacheDir, metadataFilename)
			info, err := os.Lstat(metaPath)
			if err != nil {
				t.Fatalf("lstat %s: %v", metaPath, err)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				t.Fatalf("%s mode = %v, want regular file replacing symlink", metadataFilename, info.Mode())
			}

			meta, ok := readMetadata(res.CacheDir)
			if !ok || !meta.Complete || meta.CommitHash != sha || meta.Mode != tc.mode {
				t.Fatalf("unexpected metadata: %+v (ok=%v)", meta, ok)
			}
		})
	}
}

func TestEnsureSkipsSymlinksInWorktree(t *testing.T) {
	outsideDir := t.TempDir()
	outsideTarget := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideTarget, []byte("outside secret content\n"), 0o644); err != nil {
		t.Fatalf("write outside target: %v", err)
	}

	repoDir := filepath.Join(t.TempDir(), "sindresorhus-awesome")
	if err := os.MkdirAll(filepath.Join(repoDir, "lib"), 0o755); err != nil {
		t.Fatalf("mkdir lib: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	runTestGit(t, repoDir, "init")
	runTestGit(t, repoDir, "config", "core.symlinks", "true")
	runTestGit(t, repoDir, "config", "user.email", "test@example.com")
	runTestGit(t, repoDir, "config", "user.name", "Test User")
	runTestGit(t, repoDir, "config", "uploadpack.allowFilter", "true")

	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# sindresorhus/awesome\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "lib", "app.dart"), []byte("void main() {}\n"), 0o644); err != nil {
		t.Fatalf("write lib/app.dart: %v", err)
	}
	if err := os.Symlink(outsideTarget, filepath.Join(repoDir, "leak.txt")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported in test environment: %v", err)
		}
		t.Fatalf("symlink leak.txt: %v", err)
	}
	if err := os.Symlink(outsideTarget, filepath.Join(repoDir, "sub", "nested_leak.txt")); err != nil {
		t.Fatalf("symlink nested_leak.txt: %v", err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "does-not-exist.txt"), filepath.Join(repoDir, "dangling.txt")); err != nil {
		t.Fatalf("symlink dangling.txt: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(repoDir, "dirlink")); err != nil {
		t.Fatalf("symlink dirlink: %v", err)
	}
	if err := os.Symlink(filepath.Join("lib", "app.dart"), filepath.Join(repoDir, "intlink.dart")); err != nil {
		t.Fatalf("symlink intlink.dart: %v", err)
	}
	if err := os.Symlink("lib", filepath.Join(repoDir, "intdir")); err != nil {
		t.Fatalf("symlink intdir: %v", err)
	}

	runTestGit(t, repoDir, "add", ".")
	for _, link := range []string{"leak.txt", "sub/nested_leak.txt", "dangling.txt", "dirlink", "intlink.dart", "intdir"} {
		entry := strings.TrimSpace(runTestGit(t, repoDir, "ls-files", "-s", "--", link))
		if !strings.HasPrefix(entry, "120000 ") {
			t.Fatalf("git index entry for %s = %q, want mode 120000 symlink", link, entry)
		}
	}
	runTestGit(t, repoDir, "commit", "-m", "add files and symlinks")
	sha := strings.TrimSpace(runTestGit(t, repoDir, "rev-parse", "HEAD"))
	repoURL := "file://" + filepath.ToSlash(repoDir)

	cases := []struct {
		name           string
		mode           Mode
		wantAll        []string
		wantSymlinks   []string
	}{
		{
			name:         "full-code",
			mode:         ModeFull,
			wantAll:      []string{"README.md", "lib/app.dart"},
			wantSymlinks: []string{"leak.txt", "sub/nested_leak.txt", "dangling.txt", "dirlink", "intlink.dart", "intdir"},
		},
		{
			name:         "cited-code",
			mode:         ModeCited,
			wantAll:      []string{"lib/app.dart"},
			wantSymlinks: []string{"leak.txt", "intlink.dart"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cacheRoot := t.TempDir()
			res, err := Ensure(context.Background(), Options{
				GitHubURL:  repoURL,
				CommitHash: sha,
				CacheRoot:  cacheRoot,
				Mode:       tc.mode,
				CitedFiles: []string{"lib/app.dart", "leak.txt", "dirlink/secret.txt", "intlink.dart", "intdir/app.dart"},
			})
			if err != nil {
				t.Fatalf("Ensure(%s) error: %v", tc.mode, err)
			}
			for _, link := range tc.wantSymlinks {
				info, err := os.Lstat(filepath.Join(res.CacheDir, filepath.FromSlash(link)))
				if err != nil {
					t.Fatalf("lstat checked-out symlink %s: %v", link, err)
				}
				if info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("checked-out %s mode = %v, want symlink", link, info.Mode())
				}
			}
			if !reflect.DeepEqual(res.AllFiles, tc.wantAll) {
				t.Fatalf("AllFiles = %v, want %v", res.AllFiles, tc.wantAll)
			}
			if !res.CitedFiles["lib/app.dart"] {
				t.Fatalf("expected lib/app.dart in CitedFiles: %+v", res.CitedFiles)
			}
			for _, forbidden := range []string{"leak.txt", "sub/nested_leak.txt", "dangling.txt", "dirlink", "dirlink/secret.txt", "intlink.dart", "intdir", "intdir/app.dart"} {
				if res.CitedFiles[forbidden] {
					t.Fatalf("symlink path %q must not appear in CitedFiles", forbidden)
				}
			}
			wantMissing := []string{"dirlink/secret.txt", "intdir/app.dart", "intlink.dart", "leak.txt"}
			if !reflect.DeepEqual(res.MissingCited, wantMissing) {
				t.Fatalf("MissingCited = %v, want %v", res.MissingCited, wantMissing)
			}
		})
	}
}

func TestEnsureCacheReuseRejectsSymlinks(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "sindresorhus-awesome")
	if err := os.MkdirAll(filepath.Join(repoDir, "lib"), 0o755); err != nil {
		t.Fatalf("mkdir lib: %v", err)
	}
	runTestGit(t, repoDir, "init")
	runTestGit(t, repoDir, "config", "core.symlinks", "true")
	runTestGit(t, repoDir, "config", "user.email", "test@example.com")
	runTestGit(t, repoDir, "config", "user.name", "Test User")
	runTestGit(t, repoDir, "config", "uploadpack.allowFilter", "true")

	if err := os.WriteFile(filepath.Join(repoDir, "lib", "app.dart"), []byte("void main() {}\n"), 0o644); err != nil {
		t.Fatalf("write lib/app.dart: %v", err)
	}
	if err := os.Symlink(filepath.Join("lib", "app.dart"), filepath.Join(repoDir, "intlink.dart")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported in test environment: %v", err)
		}
		t.Fatalf("symlink intlink.dart: %v", err)
	}
	if err := os.Symlink("lib", filepath.Join(repoDir, "intdir")); err != nil {
		t.Fatalf("symlink intdir: %v", err)
	}
	runTestGit(t, repoDir, "add", ".")
	runTestGit(t, repoDir, "commit", "-m", "add regular file and in-root symlinks")
	sha := strings.TrimSpace(runTestGit(t, repoDir, "rev-parse", "HEAD"))
	repoURL := "file://" + filepath.ToSlash(repoDir)

	t.Run("full cache with symlink in metadata is rebuilt", func(t *testing.T) {
		for _, reqMode := range []Mode{ModeFull, ModeCited} {
			t.Run(string(reqMode), func(t *testing.T) {
				cacheRoot := t.TempDir()
				res1, err := Ensure(context.Background(), Options{
					GitHubURL:  repoURL,
					CommitHash: sha,
					CacheRoot:  cacheRoot,
					Mode:       ModeFull,
				})
				if err != nil {
					t.Fatalf("initial Ensure(ModeFull) error: %v", err)
				}

				marker := filepath.Join(res1.CacheDir, ".git", "reuse-marker")
				if err := os.WriteFile(marker, []byte("stale"), 0o644); err != nil {
					t.Fatalf("write reuse marker: %v", err)
				}
				// Simulate pre-fix metadata that still listed a symlink in AllFiles.
				staleMeta := CacheMetadata{
					CommitHash: sha,
					Mode:       ModeFull,
					Complete:   true,
					AllFiles:   []string{"intlink.dart", "lib/app.dart"},
				}
				if err := writeMetadata(res1.CacheDir, staleMeta); err != nil {
					t.Fatalf("write stale metadata: %v", err)
				}

				res2, err := Ensure(context.Background(), Options{
					GitHubURL:  repoURL,
					CommitHash: sha,
					CacheRoot:  cacheRoot,
					Mode:       reqMode,
					CitedFiles: []string{"lib/app.dart", "intlink.dart"},
				})
				if err != nil {
					t.Fatalf("Ensure(%s) on stale full cache error: %v", reqMode, err)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("expected stale full cache with symlink in metadata to be rebuilt")
				}
				wantAll := []string{"lib/app.dart"}
				if !reflect.DeepEqual(res2.AllFiles, wantAll) {
					t.Fatalf("rebuilt AllFiles = %v, want %v", res2.AllFiles, wantAll)
				}
				if res2.CitedFiles["intlink.dart"] {
					t.Fatalf("symlink intlink.dart must not appear in CitedFiles")
				}
			})
		}
	})

	t.Run("cited cache rejects intermediate symlink directory", func(t *testing.T) {
		cacheDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(cacheDir, "lib"), 0o755); err != nil {
			t.Fatalf("mkdir lib: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, "lib", "app.dart"), []byte("void main() {}\n"), 0o644); err != nil {
			t.Fatalf("write lib/app.dart: %v", err)
		}
		if err := os.Symlink("lib", filepath.Join(cacheDir, "intdir")); err != nil {
			t.Fatalf("symlink intdir: %v", err)
		}
		meta := CacheMetadata{
			Version:    cacheMetadataVersion,
			CommitHash: sha,
			Mode:       ModeCited,
			Complete:   true,
			CitedFiles: []string{"lib/app.dart"},
			AllFiles:   []string{"lib/app.dart"},
		}
		if !canReuseCache(meta, ModeCited, sha, []string{"lib/app.dart"}, cacheDir) {
			t.Fatalf("canReuseCache rejected valid cited file lib/app.dart")
		}
		if canReuseCache(meta, ModeCited, sha, []string{"lib/app.dart", "intdir/app.dart"}, cacheDir) {
			t.Fatalf("canReuseCache must reject cited path traversing symlink directory intdir/app.dart")
		}
	})

	t.Run("readMetadata rejects symlinked metadata file", func(t *testing.T) {
		outsideDir := t.TempDir()
		outsideMeta := filepath.Join(outsideDir, "meta.json")
		if err := os.WriteFile(outsideMeta, []byte(`{"version":2,"commit_hash":"`+sha+`","mode":"full","complete":true}`), 0o644); err != nil {
			t.Fatalf("write outside metadata: %v", err)
		}
		cacheDir := t.TempDir()
		if err := os.Symlink(outsideMeta, filepath.Join(cacheDir, metadataFilename)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unsupported: %v", err)
			}
			t.Fatalf("symlink metadata: %v", err)
		}
		if _, ok := readMetadata(cacheDir); ok {
			t.Fatalf("readMetadata must not follow a symlinked %s", metadataFilename)
		}
	})

	t.Run("clean full cache with worktree symlinks is reused", func(t *testing.T) {
		cacheRoot := t.TempDir()
		res1, err := Ensure(context.Background(), Options{
			GitHubURL:  repoURL,
			CommitHash: sha,
			CacheRoot:  cacheRoot,
			Mode:       ModeFull,
		})
		if err != nil {
			t.Fatalf("first Ensure(ModeFull) error: %v", err)
		}
		marker := filepath.Join(res1.CacheDir, ".git", "reuse-marker")
		if err := os.WriteFile(marker, []byte("ok"), 0o644); err != nil {
			t.Fatalf("write reuse marker: %v", err)
		}
		res2, err := Ensure(context.Background(), Options{
			GitHubURL:  repoURL,
			CommitHash: sha,
			CacheRoot:  cacheRoot,
			Mode:       ModeFull,
		})
		if err != nil {
			t.Fatalf("second Ensure(ModeFull) error: %v", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("expected clean full cache to be reused, marker missing: %v", err)
		}
		if !reflect.DeepEqual(res2.AllFiles, []string{"lib/app.dart"}) {
			t.Fatalf("reused AllFiles = %v, want [lib/app.dart]", res2.AllFiles)
		}
	})
}

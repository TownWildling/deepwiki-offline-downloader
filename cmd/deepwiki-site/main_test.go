package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deepwiki-site/internal/schema"
)

func createSampleArchiveDir(t *testing.T, root, owner, repo, githubURL, commit string) string {
	t.Helper()
	archDir := filepath.Join(root, owner+"-"+repo+" (v1)")
	if err := os.MkdirAll(filepath.Join(archDir, "articles"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := schema.Manifest{
		SchemaVersion: 1,
		Owner:         owner,
		Repo:          repo,
		Title:         owner + "/" + repo,
		DeepWikiURL:   "https://deepwiki.com/" + owner + "/" + repo,
		GitHubURL:     githubURL,
		CommitHash:    commit,
		TOC: []schema.TocNode{
			{
				ID:    "1",
				Title: "Overview",
				Slug:  "1-overview",
				File:  "articles/1-overview.md",
			},
		},
	}
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archDir, "manifest.json"), mBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	md := "# Overview\n\nSee [src/app.go:1-3]() for startup.\n\n```mermaid\ngraph TD\n  A --> B\n```\n"
	if err := os.WriteFile(filepath.Join(archDir, "articles", "1-overview.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return archDir
}

func createSampleArchiveZip(t *testing.T, zipPath, owner, repo, githubURL, commit string) string {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)

	manifest := schema.Manifest{
		SchemaVersion: 1,
		Owner:         owner,
		Repo:          repo,
		Title:         owner + "/" + repo,
		DeepWikiURL:   "https://deepwiki.com/" + owner + "/" + repo,
		GitHubURL:     githubURL,
		CommitHash:    commit,
		TOC: []schema.TocNode{
			{
				ID:    "1",
				Title: "Overview",
				Slug:  "1-overview",
				File:  "articles/1-overview.md",
			},
		},
	}
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	w, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(mBytes); err != nil {
		t.Fatal(err)
	}
	w2, err := zw.Create("articles/1-overview.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w2.Write([]byte("# Overview\n\nHello from zip.\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func createLocalGitRepo(t *testing.T, root string) (string, string) {
	t.Helper()
	repoDir := filepath.Join(root, "repo (src)")
	if err := os.MkdirAll(filepath.Join(repoDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "src", "app.go"), []byte("package app\n\nfunc Run() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "extra.txt"), []byte("extra file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	sha := runGit("rev-parse", "HEAD")
	return repoDir, sha
}

func TestHelpFlags(t *testing.T) {
	cases := [][]string{
		{"-h"},
		{"--help"},
		{"build", "-h"},
		{"build", "--help"},
		{"serve", "-h"},
		{"serve", "--help"},
	}
	for _, args := range cases {
		var out, errBuf bytes.Buffer
		if err := run(context.Background(), args, &out, &errBuf); err != nil {
			t.Fatalf("run(%v) failed: %v", args, err)
		}
		if !strings.Contains(out.String(), "Usage:") {
			t.Fatalf("run(%v) missing Usage header: %s", args, out.String())
		}
	}
}

func TestBuildSingleAndFlagsAfterPositional(t *testing.T) {
	tmp := t.TempDir()
	archDir := createSampleArchiveDir(t, tmp, "acme", "demo", "https://github.com/acme/demo", "abc1234567890")
	outDir := filepath.Join(tmp, "dist (out)")

	var out, errBuf bytes.Buffer
	err := run(context.Background(), []string{"build", archDir, "--single", "-o", outDir, "--base-path", "/docs"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("build --single failed: %v\nstderr: %s", err, errBuf.String())
	}

	for _, rel := range []string{
		"index.html",
		"wiki/1-overview/index.html",
		"code/index.html",
		"search-index.json",
		"llms.txt",
		"llms-full.txt",
		"md/1-overview.md",
		"snippets/src/app.go/L1-L3.md",
	} {
		if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected output file %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outDir, "code-index.txt")); !os.IsNotExist(err) {
		t.Errorf("code-index.txt should not exist without --code/--full-code")
	}
}

func TestBuildMultiWikiDropInDirectory(t *testing.T) {
	tmp := t.TempDir()
	dropDir := filepath.Join(tmp, "archives")
	if err := os.MkdirAll(dropDir, 0o755); err != nil {
		t.Fatal(err)
	}
	createSampleArchiveDir(t, dropDir, "acme", "alpha", "https://github.com/acme/alpha", "1111111111111")
	createSampleArchiveZip(t, filepath.Join(dropDir, "beta-repo.zip"), "sindresorhus", "awesome", "https://github.com/sindresorhus/awesome", "c4919d35")
	// Dotfiles like .gitkeep must be ignored.
	if err := os.WriteFile(filepath.Join(dropDir, ".gitkeep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(tmp, "dist")
	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"build", dropDir, "-o", outDir}, &out, &errBuf); err != nil {
		t.Fatalf("library build failed: %v\nstderr: %s", err, errBuf.String())
	}

	for _, rel := range []string{
		"index.html",
		"llms.txt",
		"assets/style.css",
		"acme/alpha/index.html",
		"acme/alpha/wiki/1-overview/index.html",
		"acme/alpha/site-meta.json",
		"sindresorhus/awesome/index.html",
		"sindresorhus/awesome/wiki/1-overview/index.html",
		"sindresorhus/awesome/site-meta.json",
	} {
		if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected library output %s: %v", rel, err)
		}
	}

	catalogHTML, err := os.ReadFile(filepath.Join(outDir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(catalogHTML)
	for _, want := range []string{"acme/alpha", "sindresorhus/awesome", `href="/acme/alpha/"`, `href="/sindresorhus/awesome/"`} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("catalog index.html missing %q", want)
		}
	}

	wikiHTML, err := os.ReadFile(filepath.Join(outDir, "sindresorhus", "awesome", "wiki", "1-overview", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wikiHTML), `href="/"`) {
		t.Errorf("expected Library link back to root in wiki header")
	}

	rootLLMs, err := os.ReadFile(filepath.Join(outDir, "llms.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rootLLMs), "sindresorhus/awesome/llms.txt") || !strings.Contains(string(rootLLMs), "acme/alpha/llms.txt") {
		t.Errorf("root llms.txt missing wiki entries: %s", string(rootLLMs))
	}
}

func TestBuildEmptyDropInDirReturnsHelpfulError(t *testing.T) {
	tmp := t.TempDir()
	var out, errBuf bytes.Buffer
	err := run(context.Background(), []string{"build", tmp, "-o", filepath.Join(tmp, "out")}, &out, &errBuf)
	if err == nil {
		t.Fatalf("expected error for empty archive folder")
	}
}

func TestBuildFullCodeOverridesCode(t *testing.T) {
	tmp := t.TempDir()
	repoDir, sha := createLocalGitRepo(t, tmp)
	archDir := createSampleArchiveDir(t, tmp, "acme", "demo", repoDir, sha)
	outDir := filepath.Join(tmp, "out-full")
	cacheDir := filepath.Join(tmp, "cache (dir)")

	var out, errBuf bytes.Buffer
	err := run(context.Background(), []string{
		"build", archDir,
		"-o", outDir,
		"--cache-dir", cacheDir,
		"--code", "--full-code",
	}, &out, &errBuf)
	if err != nil {
		t.Fatalf("build --code --full-code failed: %v\nstderr: %s", err, errBuf.String())
	}

	if !strings.Contains(out.String(), "Code cache: full") {
		t.Fatalf("expected full code cache mode, got: %s", out.String())
	}
	codeIdxBytes, err := os.ReadFile(filepath.Join(outDir, "acme", "demo", "code-index.txt"))
	if err != nil {
		t.Fatalf("read code-index.txt: %v", err)
	}
	codeIdx := string(codeIdxBytes)
	if !strings.Contains(codeIdx, "code/src/app.go") || !strings.Contains(codeIdx, "code/extra.txt") {
		t.Errorf("expected full code-index.txt to include both cited and uncited files, got:\n%s", codeIdx)
	}
}

func TestClearCacheCommand(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "repos-cache")
	if err := os.MkdirAll(filepath.Join(cacheDir, "acme_demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "acme_demo", "file.txt"), []byte("cached"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"clear-cache", "--cache-dir", cacheDir}, &out, &errBuf); err != nil {
		t.Fatalf("clear-cache failed: %v\nstderr: %s", err, errBuf.String())
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("expected cache dir %q to be removed", cacheDir)
	}
	if !strings.Contains(out.String(), "Cleared code cache") {
		t.Fatalf("unexpected clear-cache output: %s", out.String())
	}

	// Running again on an already-empty cache succeeds cleanly.
	out.Reset()
	errBuf.Reset()
	if err := run(context.Background(), []string{"clear-cache", "--cache-dir", cacheDir}, &out, &errBuf); err != nil {
		t.Fatalf("second clear-cache failed: %v", err)
	}
	if !strings.Contains(out.String(), "already empty") {
		t.Fatalf("unexpected empty clear-cache output: %s", out.String())
	}
}

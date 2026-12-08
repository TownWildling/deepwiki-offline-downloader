package main

import (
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

func createSampleArchiveDir(t *testing.T, root, githubURL, commit string) string {
	t.Helper()
	archDir := filepath.Join(root, "archive (v1)")
	if err := os.MkdirAll(filepath.Join(archDir, "articles"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := schema.Manifest{
		SchemaVersion: 1,
		Owner:         "acme",
		Repo:          "demo",
		Title:         "acme/demo",
		DeepWikiURL:   "https://deepwiki.com/acme/demo",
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

func TestBuildNoCacheAndFlagsAfterPositional(t *testing.T) {
	tmp := t.TempDir()
	archDir := createSampleArchiveDir(t, tmp, "https://github.com/acme/demo", "abc1234567890")
	outDir := filepath.Join(tmp, "dist (out)")

	var out, errBuf bytes.Buffer
	err := run(context.Background(), []string{"build", archDir, "-o", outDir, "--base-path", "/docs"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("build failed: %v\nstderr: %s", err, errBuf.String())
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

func TestBuildFullCodeOverridesCode(t *testing.T) {
	tmp := t.TempDir()
	repoDir, sha := createLocalGitRepo(t, tmp)
	archDir := createSampleArchiveDir(t, tmp, repoDir, sha)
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
	codeIdxBytes, err := os.ReadFile(filepath.Join(outDir, "code-index.txt"))
	if err != nil {
		t.Fatalf("read code-index.txt: %v", err)
	}
	codeIdx := string(codeIdxBytes)
	if !strings.Contains(codeIdx, "code/src/app.go") || !strings.Contains(codeIdx, "code/extra.txt") {
		t.Errorf("expected full code-index.txt to include both cited and uncited files, got:\n%s", codeIdx)
	}
}

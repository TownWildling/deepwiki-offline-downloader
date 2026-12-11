package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

func sampleArchive() *schema.Archive {
	return &schema.Archive{
		Manifest: schema.Manifest{
			SchemaVersion: 1,
			Owner:         "sindresorhus",
			Repo:          "awesome",
			Title:         "sindresorhus/awesome",
			DeepWikiURL:   "https://deepwiki.com/sindresorhus/awesome",
			GitHubURL:     "https://github.com/sindresorhus/awesome",
			CommitHash:    "c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90",
			TOC: []schema.TocNode{
				{
					ID:    "1",
					Title: "Overview",
					Slug:  "1-overview",
					File:  "articles/1-overview.md",
					Children: []schema.TocNode{
						{
							ID:    "1.1",
							Title: "Getting Started",
							Slug:  "1.1-getting-started",
							File:  "articles/1.1-getting-started.md",
							Children: []schema.TocNode{
								{
									ID:    "1.1.1",
									Title: "Build Flags",
									Slug:  "1.1.1-build-flags",
									File:  "articles/1.1.1-build-flags.md",
								},
							},
						},
					},
				},
				{
					ID:    "2",
					Title: "Architecture",
					Slug:  "2-architecture",
					File:  "articles/2-architecture.md",
				},
			},
		},
		Articles: map[string]string{
			"1-overview": "# Overview\n\n" +
				"See [Getting Started](#1.1) and [local anchor](#unknown-section).\n\n" +
				"Inline code `[Getting Started](#1.1)` and `[lib/app.dart:1-2]()` must stay untouched.\n\n" +
				"Citations: [lib/app.dart:2-4]() and [lib/constants.dart:3]() and [lib/missing.dart:1-5]().\n\n" +
				"File links: [lib/app.dart](lib/app.dart) and [lib/missing.dart](lib/missing.dart).\n\n" +
				"[../assets/arch.png]\n\n" +
				"```mermaid\nflowchart TD\n  A[Start] --> B[End]\n```\n",
			"1.1-getting-started": "# Getting Started\n\n" +
				"Back to [Overview](#1) or check [Build Flags](#1.1.1).\n\n" +
				"Multi-range: [lib/app.dart:2-4,6-10]().\n",
			"1.1.1-build-flags": "# Build Flags\n\nNo citations here.\n",
			"2-architecture": "# Architecture\n\n" +
				"Short link: [const line](lib/constants.dart#L3).\n",
		},
		Assets: map[string][]byte{
			"assets/arch.png": []byte("PNGDATA"),
		},
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestBuildModeNone(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "site output (v1)")
	archive := sampleArchive()

	sum, err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   nil,
		OutDir:  outDir,
	})
	if err != nil {
		t.Fatalf("Build(ModeNone) failed: %v", err)
	}

	if sum.ArticleCount != 4 {
		t.Fatalf("ArticleCount = %d, want 4", sum.ArticleCount)
	}
	// Unique snippets: lib/app.dart L2-L4, L6-L10; lib/constants.dart L3-L3; lib/missing.dart L1-L5
	if sum.SnippetCount != 4 {
		t.Fatalf("SnippetCount = %d, want 4", sum.SnippetCount)
	}
	if sum.CachedFileCount != 0 {
		t.Fatalf("CachedFileCount = %d, want 0", sum.CachedFileCount)
	}
	if len(sum.MissingCitations) != 0 {
		t.Fatalf("MissingCitations = %v, want empty", sum.MissingCitations)
	}

	// Verify llms.txt metadata, exact TOC nesting, no snippets, no code-index.txt.
	llms := mustRead(t, filepath.Join(outDir, "llms.txt"))
	for _, want := range []string{
		"sindresorhus/awesome",
		"c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90",
		"https://github.com/sindresorhus/awesome",
		"https://deepwiki.com/sindresorhus/awesome",
		"Code cache: none",
		"- [Overview](md/1-overview.md)\n" +
			"  - [Getting Started](md/1.1-getting-started.md)\n" +
			"    - [Build Flags](md/1.1.1-build-flags.md)\n" +
			"- [Architecture](md/2-architecture.md)\n",
	} {
		if !strings.Contains(llms, want) {
			t.Errorf("llms.txt missing %q\ngot:\n%s", want, llms)
		}
	}
	if strings.Contains(llms, "snippets/") {
		t.Errorf("llms.txt must not list snippet links:\n%s", llms)
	}
	if strings.Contains(llms, "code-index.txt") {
		t.Errorf("llms.txt must not link code-index.txt when cache is absent:\n%s", llms)
	}

	// Verify code-index.txt, code-tree.txt, and code/ do not exist, while cited-files.txt lists repo-relative cited paths.
	if _, err := os.Stat(filepath.Join(outDir, "code-index.txt")); !os.IsNotExist(err) {
		t.Errorf("code-index.txt should not exist in ModeNone")
	}
	if _, err := os.Stat(filepath.Join(outDir, "code-tree.txt")); !os.IsNotExist(err) {
		t.Errorf("code-tree.txt should not exist in ModeNone")
	}
	if _, err := os.Stat(filepath.Join(outDir, "code")); !os.IsNotExist(err) {
		t.Errorf("code/ directory should not exist in ModeNone")
	}
	citedTxt := mustRead(t, filepath.Join(outDir, "cited-files.txt"))
	if !strings.Contains(citedTxt, "lib/app.dart\n") || !strings.Contains(citedTxt, "lib/constants.dart\n") {
		t.Errorf("cited-files.txt in ModeNone unexpected:\n%s", citedTxt)
	}

	// Verify llms-full.txt has exact DFS TOC order.
	full := mustRead(t, filepath.Join(outDir, "llms-full.txt"))
	i1 := strings.Index(full, "Article 1: Overview")
	i11 := strings.Index(full, "Article 1.1: Getting Started")
	i111 := strings.Index(full, "Article 1.1.1: Build Flags")
	i2 := strings.Index(full, "Article 2: Architecture")
	if !(i1 >= 0 && i1 < i11 && i11 < i111 && i111 < i2) {
		t.Errorf("llms-full.txt order wrong: %d, %d, %d, %d", i1, i11, i111, i2)
	}

	// Verify md/1-overview.md rewriting.
	overview := mustRead(t, filepath.Join(outDir, "md", "1-overview.md"))
	for _, want := range []string{
		"See [Getting Started](1.1-getting-started.md) and [local anchor](#unknown-section).",
		"Inline code `[Getting Started](#1.1)` and `[lib/app.dart:1-2]()` must stay untouched.",
		"[app.dart L2-4](../snippets/lib/app.dart/L2-L4.md)",
		"[constants.dart L3](../snippets/lib/constants.dart/L3-L3.md)",
		"[missing.dart L1-5](../snippets/lib/missing.dart/L1-L5.md)",
		"[lib/app.dart](lib/app.dart)",
		"```mermaid\nflowchart TD\n  A[Start] --> B[End]\n```",
	} {
		if !strings.Contains(overview, want) {
			t.Errorf("1-overview.md missing %q\ngot:\n%s", want, overview)
		}
	}

	// Verify snippet without cache contains quoted gh CLI command.
	snip := mustRead(t, filepath.Join(outDir, "snippets", "lib", "app.dart", "L2-L4.md"))
	wantGH := "gh api 'repos/sindresorhus/awesome/contents/lib/app.dart?ref=c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90' --jq .content | base64 -d | sed -n '2,4p'"
	if !strings.Contains(snip, wantGH) {
		t.Errorf("snippet missing gh command %q\ngot:\n%s", wantGH, snip)
	}

	// Verify assets copied.
	asset := mustRead(t, filepath.Join(outDir, "assets", "arch.png"))
	if asset != "PNGDATA" {
		t.Errorf("asset content = %q, want PNGDATA", asset)
	}
}

func TestBuildModeCitedWithMissingFile(t *testing.T) {
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache dir (cited)")
	outDir := filepath.Join(baseDir, "out dir (cited)")

	mustWrite(t, filepath.Join(cacheDir, "lib", "app.dart"), "line1\nline2\nline3\nline4\nline5\nline6\nline7\n")
	mustWrite(t, filepath.Join(cacheDir, "lib", "constants.dart"), "const a = 1;\nconst b = 2;\nconst c = 3;\n")

	archive := sampleArchive()
	cache := &codecache.Result{
		Mode:       codecache.ModeCited,
		CommitHash: archive.Manifest.CommitHash,
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{
			"lib/app.dart":       true,
			"lib/constants.dart": true,
		},
		AllFiles:     []string{"lib/app.dart", "lib/constants.dart"},
		MissingCited: []string{"lib/missing.dart"},
	}

	sum, err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   cache,
		OutDir:  outDir,
	})
	if err != nil {
		t.Fatalf("Build(ModeCited) failed: %v", err)
	}

	if sum.CachedFileCount != 2 {
		t.Fatalf("CachedFileCount = %d, want 2", sum.CachedFileCount)
	}
	if len(sum.MissingCitations) != 1 || sum.MissingCitations[0] != "lib/missing.dart" {
		t.Fatalf("MissingCitations = %v, want [lib/missing.dart]", sum.MissingCitations)
	}

	// llms.txt links code-index.txt and reports cited cache.
	llms := mustRead(t, filepath.Join(outDir, "llms.txt"))
	if !strings.Contains(llms, "Code cache: cited") {
		t.Errorf("llms.txt missing cited cache status:\n%s", llms)
	}
	if !strings.Contains(llms, "code-index.txt") {
		t.Errorf("llms.txt missing code-index.txt link:\n%s", llms)
	}

	// File-level link rewrites for present cited file, stays original for missing file.
	overview := mustRead(t, filepath.Join(outDir, "md", "1-overview.md"))
	if !strings.Contains(overview, "[lib/app.dart](../code/lib/app.dart)") {
		t.Errorf("expected cached file link rewrite in 1-overview.md:\n%s", overview)
	}
	if !strings.Contains(overview, "[lib/missing.dart](lib/missing.dart)") {
		t.Errorf("expected missing file link to stay relative path in 1-overview.md:\n%s", overview)
	}

	// Exact lines extracted into snippet with inferred language.
	snip := mustRead(t, filepath.Join(outDir, "snippets", "lib", "app.dart", "L2-L4.md"))
	wantBlock := "```dart\nline2\nline3\nline4\n```"
	if !strings.Contains(snip, wantBlock) {
		t.Errorf("snippet L2-L4 mismatch:\ngot:\n%s\nwant block:\n%s", snip, wantBlock)
	}

	// Clamped range (file has 7 lines, snippet requests 6-10).
	clamped := mustRead(t, filepath.Join(outDir, "snippets", "lib", "app.dart", "L6-L10.md"))
	wantClamped := "```dart\nline6\nline7\n```"
	if !strings.Contains(clamped, wantClamped) {
		t.Errorf("clamped snippet mismatch:\ngot:\n%s\nwant block:\n%s", clamped, wantClamped)
	}

	// Missing cited file snippet states not found at commit.
	missingSnip := mustRead(t, filepath.Join(outDir, "snippets", "lib", "missing.dart", "L1-L5.md"))
	if !strings.Contains(missingSnip, "not found") || !strings.Contains(missingSnip, archive.Manifest.CommitHash) {
		t.Errorf("missing snippet should note file not found at commit:\n%s", missingSnip)
	}

	// code-index.txt lists only cited files without [cited] marker.
	codeIdx := mustRead(t, filepath.Join(outDir, "code-index.txt"))
	wantIdx := "code/lib/app.dart\ncode/lib/constants.dart\n"
	if codeIdx != wantIdx {
		t.Errorf("code-index.txt = %q, want %q", codeIdx, wantIdx)
	}

	// Cached files copied to code/.
	if got := mustRead(t, filepath.Join(outDir, "code", "lib", "constants.dart")); !strings.Contains(got, "const c = 3;") {
		t.Errorf("copied code/lib/constants.dart unexpected: %q", got)
	}
}

func TestBuildModeFull(t *testing.T) {
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache (full build)")
	outDir := filepath.Join(baseDir, "out (full build)")

	mustWrite(t, filepath.Join(cacheDir, "lib", "app.dart"), "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n")
	mustWrite(t, filepath.Join(cacheDir, "lib", "constants.dart"), "1\n2\n3\n")
	mustWrite(t, filepath.Join(cacheDir, "lib", "uncited.dart"), "// uncited\n")
	mustWrite(t, filepath.Join(cacheDir, "README.md"), "# Repo\n")

	archive := sampleArchive()
	cache := &codecache.Result{
		Mode:       codecache.ModeFull,
		CommitHash: archive.Manifest.CommitHash,
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{
			"lib/app.dart":       true,
			"lib/constants.dart": true,
		},
		AllFiles:     []string{"README.md", "lib/app.dart", "lib/constants.dart", "lib/uncited.dart"},
		MissingCited: []string{"lib/missing.dart"},
	}

	sum, err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   cache,
		OutDir:  outDir,
	})
	if err != nil {
		t.Fatalf("Build(ModeFull) failed: %v", err)
	}

	if sum.CachedFileCount != 4 {
		t.Fatalf("CachedFileCount = %d, want 4", sum.CachedFileCount)
	}

	llms := mustRead(t, filepath.Join(outDir, "llms.txt"))
	if !strings.Contains(llms, "Code cache: full") {
		t.Errorf("llms.txt missing full cache status:\n%s", llms)
	}
	if !strings.Contains(llms, "code-index.txt") {
		t.Errorf("llms.txt missing code-index.txt link:\n%s", llms)
	}

	// Flat code-index.txt lists all files and marks cited files.
	codeIdx := mustRead(t, filepath.Join(outDir, "code-index.txt"))
	wantIdx := strings.Join([]string{
		"code/README.md",
		"code/lib/app.dart [cited]",
		"code/lib/constants.dart [cited]",
		"code/lib/uncited.dart",
	}, "\n") + "\n"
	if codeIdx != wantIdx {
		t.Errorf("code-index.txt =\n%s\nwant:\n%s", codeIdx, wantIdx)
	}

	// code-tree.txt summarizes the cached tree, and cited-files.txt separates cited paths in full mode.
	codeTree := mustRead(t, filepath.Join(outDir, "code-tree.txt"))
	if !strings.Contains(codeTree, "mode: full, 4 files, 2 cited") || !strings.Contains(codeTree, "app.dart [cited]") {
		t.Errorf("code-tree.txt unexpected:\n%s", codeTree)
	}
	citedFull := mustRead(t, filepath.Join(outDir, "cited-files.txt"))
	wantCitedFull := "code/lib/app.dart\ncode/lib/constants.dart\n"
	if citedFull != wantCitedFull {
		t.Errorf("cited-files.txt = %q, want %q", citedFull, wantCitedFull)
	}

	// Verify uncited file is copied into code/ and no per-directory index files exist.
	if got := mustRead(t, filepath.Join(outDir, "code", "lib", "uncited.dart")); got != "// uncited\n" {
		t.Errorf("uncited.dart content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(outDir, "code", "lib", "code-index.txt")); !os.IsNotExist(err) {
		t.Errorf("per-directory index file should not exist")
	}
}

func TestBuildSafeFenceAndValidation(t *testing.T) {
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache")
	outDir := filepath.Join(baseDir, "out")

	// Source containing triple backticks should use a 4-backtick fence.
	mustWrite(t, filepath.Join(cacheDir, "docs", "guide.md"), "intro\n```go\nfmt.Println()\n```\nend\n")

	archive := &schema.Archive{
		Manifest: schema.Manifest{
			SchemaVersion: 1,
			Owner:         "o",
			Repo:          "r",
			Title:         "o/r",
			DeepWikiURL:   "https://deepwiki.com/o/r",
			GitHubURL:     "https://github.com/o/r",
			CommitHash:    "abcdef1",
			TOC: []schema.TocNode{
				{ID: "1", Title: "Intro", Slug: "1-intro", File: "articles/1-intro.md"},
			},
		},
		Articles: map[string]string{
			"1-intro": "Check [docs/guide.md:2-4]().\n",
		},
	}
	cache := &codecache.Result{
		Mode:       codecache.ModeCited,
		CommitHash: "abcdef1",
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{"docs/guide.md": true},
		AllFiles:   []string{"docs/guide.md"},
	}

	if _, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	snip := mustRead(t, filepath.Join(outDir, "snippets", "docs", "guide.md", "L2-L4.md"))
	if !strings.Contains(snip, "````markdown\n```go\nfmt.Println()\n```\n````") {
		t.Errorf("expected 4-backtick fence for markdown containing triple backticks:\n%s", snip)
	}

	if _, err := Build(context.Background(), Options{Archive: nil, OutDir: outDir}); err == nil {
		t.Errorf("expected error for nil archive")
	}
	if _, err := Build(context.Background(), Options{Archive: archive, OutDir: ""}); err == nil {
		t.Errorf("expected error for empty OutDir")
	}
}

func TestBuildStripsRelevantSourceFilesFromLLMOutput(t *testing.T) {
	outDir := t.TempDir()
	archive := &schema.Archive{
		Manifest: schema.Manifest{
			SchemaVersion: 1,
			Owner:         "o",
			Repo:          "r",
			Title:         "o/r",
			DeepWikiURL:   "https://deepwiki.com/o/r",
			GitHubURL:     "https://github.com/o/r",
			CommitHash:    "abcdef1",
			TOC: []schema.TocNode{
				{ID: "1", Title: "Intro", Slug: "1-intro", File: "articles/1-intro.md"},
			},
		},
		Articles: map[string]string{
			"1-intro": "# Intro\n\n<details>\n<summary>Relevant source files</summary>\n\n- [a.go](a.go)\n\n</details>\n\nBody text [a.go:1-2]().\n",
		},
	}
	if _, err := Build(context.Background(), Options{Archive: archive, OutDir: outDir}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	md := mustRead(t, filepath.Join(outDir, "md", "1-intro.md"))
	if strings.Contains(md, "Relevant source files") {
		t.Errorf("md/1-intro.md should strip Relevant source files block:\n%s", md)
	}
	if !strings.Contains(md, "Body text") {
		t.Errorf("md/1-intro.md missing article body:\n%s", md)
	}
	full := mustRead(t, filepath.Join(outDir, "llms-full.txt"))
	if strings.Contains(full, "Relevant source files") {
		t.Errorf("llms-full.txt should strip Relevant source files block:\n%s", full)
	}
}

func TestBuildSkipsCodeCopyWhenCommitMarkerMatches(t *testing.T) {
	archive := sampleArchive()
	cacheDir := t.TempDir()
	mustWrite(t, filepath.Join(cacheDir, "lib", "app.dart"), "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n")
	mustWrite(t, filepath.Join(cacheDir, "lib", "constants.dart"), "a\nb\nc\n")
	cache := &codecache.Result{
		Mode:       codecache.ModeFull,
		CommitHash: archive.Manifest.CommitHash,
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{"lib/app.dart": true, "lib/constants.dart": true},
		AllFiles:   []string{"lib/app.dart", "lib/constants.dart"},
	}
	outDir := t.TempDir()
	if _, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir}); err != nil {
		t.Fatalf("initial Build failed: %v", err)
	}

	// Mutate destination file to prove second Build with matching commit+mode skips recopy.
	dstApp := filepath.Join(outDir, "code", "lib", "app.dart")
	mustWrite(t, dstApp, "sentinel")
	if _, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir}); err != nil {
		t.Fatalf("incremental Build failed: %v", err)
	}
	if got := mustRead(t, dstApp); got != "sentinel" {
		t.Fatalf("expected incremental Build to skip recopying code/, got %q", got)
	}

	// Refresh=true must force recopy.
	if _, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir, Refresh: true}); err != nil {
		t.Fatalf("refresh Build failed: %v", err)
	}
	if got := mustRead(t, dstApp); !strings.Contains(got, "line1") {
		t.Fatalf("expected Refresh=true to recopy code/, got %q", got)
	}
}

func TestBuildSkipsModelRewriteWhenArchiveUnchanged(t *testing.T) {
	archive := sampleArchive()
	outDir := t.TempDir()
	sum1, err := Build(context.Background(), Options{Archive: archive, OutDir: outDir})
	if err != nil {
		t.Fatalf("initial Build failed: %v", err)
	}

	// Mutate llms.txt to verify an unchanged incremental rebuild skips rewriting model outputs.
	llmsPath := filepath.Join(outDir, "llms.txt")
	mustWrite(t, llmsPath, "sentinel")
	sum2, err := Build(context.Background(), Options{Archive: archive, OutDir: outDir})
	if err != nil {
		t.Fatalf("incremental Build failed: %v", err)
	}
	if got := mustRead(t, llmsPath); got != "sentinel" {
		t.Fatalf("expected unchanged Build to skip rewriting llms.txt, got %q", got)
	}
	if sum2.ArticleCount != sum1.ArticleCount || sum2.SnippetCount != sum1.SnippetCount {
		t.Fatalf("cached summary mismatch: got %+v, want %+v", sum2, sum1)
	}

	// Refresh=true must force a full rebuild.
	if _, err := Build(context.Background(), Options{Archive: archive, OutDir: outDir, Refresh: true}); err != nil {
		t.Fatalf("refresh Build failed: %v", err)
	}
	if got := mustRead(t, llmsPath); got == "sentinel" || !strings.Contains(got, archive.Manifest.Title) {
		t.Fatalf("expected Refresh=true to rewrite llms.txt, got %q", got)
	}
}

func TestBuildRespectsCanceledContext(t *testing.T) {
	outDir := t.TempDir()
	archive := sampleArchive()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Build(ctx, Options{Archive: archive, OutDir: outDir})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Build(canceled) err = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, modelCacheMarkerName)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no model cache marker after cancel")
	}
}

func TestRenderSnippetWithoutCacheQuotesMetacharacterPath(t *testing.T) {
	outDir := t.TempDir()
	archive := sampleArchive()
	archive.Articles["1-overview"] = "# Overview\n\nSee [docs/note;1'2$a.md:3-5]() for details.\n"

	if _, err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   nil,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build(ModeNone) failed: %v", err)
	}

	snip := mustRead(t, filepath.Join(outDir, "snippets", "docs", "note;1'2$a.md", "L3-L5.md"))
	wantGH := `gh api 'repos/sindresorhus/awesome/contents/docs/note;1'\''2$a.md?ref=c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90' --jq .content | base64 -d | sed -n '3,5p'`
	if !strings.Contains(snip, wantGH) {
		t.Fatalf("snippet missing quoted gh command %q\ngot:\n%s", wantGH, snip)
	}
}

func TestBuildSkipsSymlinksInCodeCache(t *testing.T) {
	outsideDir := t.TempDir()
	outsideTarget := filepath.Join(outsideDir, "outside.txt")
	const secret = "outside-only-sentinel-bytes\n"
	mustWrite(t, outsideTarget, secret)

	modes := []codecache.Mode{codecache.ModeFull, codecache.ModeCited}
	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			baseDir := t.TempDir()
			cacheDir := filepath.Join(baseDir, "cache")
			outDir := filepath.Join(baseDir, "out")

			mustWrite(t, filepath.Join(cacheDir, "lib", "app.dart"), "line1\nline2\nline3\n")
			mustWrite(t, filepath.Join(cacheDir, "lib", "constants.dart"), "const a = 1;\n")
			if err := os.Symlink(outsideTarget, filepath.Join(cacheDir, "lib", "leak.dart")); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("symlinks unsupported in test environment: %v", err)
				}
				t.Fatalf("symlink leak.dart: %v", err)
			}
			if err := os.Symlink(filepath.Join(outsideDir, "missing.txt"), filepath.Join(cacheDir, "lib", "dangling.dart")); err != nil {
				t.Fatalf("symlink dangling.dart: %v", err)
			}
			if err := os.Symlink(outsideDir, filepath.Join(cacheDir, "dirlink")); err != nil {
				t.Fatalf("symlink dirlink: %v", err)
			}
			if err := os.Symlink(filepath.Join("lib", "app.dart"), filepath.Join(cacheDir, "intlink.dart")); err != nil {
				t.Fatalf("symlink intlink.dart: %v", err)
			}
			if err := os.Symlink("lib", filepath.Join(cacheDir, "intdir")); err != nil {
				t.Fatalf("symlink intdir: %v", err)
			}

			archive := &schema.Archive{
				Manifest: schema.Manifest{
					SchemaVersion: 1,
					Owner:         "sindresorhus",
					Repo:          "awesome",
					Title:         "sindresorhus/awesome",
					DeepWikiURL:   "https://deepwiki.com/sindresorhus/awesome",
					GitHubURL:     "https://github.com/sindresorhus/awesome",
					CommitHash:    "c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90",
					TOC: []schema.TocNode{
						{ID: "1", Title: "Overview", Slug: "1-overview", File: "articles/1-overview.md"},
					},
				},
				Articles: map[string]string{
					"1-overview": "# Overview\n\n" +
						"Regular: [lib/app.dart:1-2]() and [lib/leak.dart:1-2]() and [dirlink/outside.txt:1-2]() and [intlink.dart:1-2]() and [intdir/app.dart:1-2]().\n",
				},
			}
			cache := &codecache.Result{
				Mode:       mode,
				CommitHash: archive.Manifest.CommitHash,
				CacheDir:   cacheDir,
				CitedFiles: map[string]bool{
					"lib/app.dart":        true,
					"lib/leak.dart":       true,
					"dirlink/outside.txt": true,
					"intlink.dart":        true,
					"intdir/app.dart":     true,
				},
				AllFiles: []string{
					"dirlink/outside.txt",
					"intdir/app.dart",
					"intlink.dart",
					"lib/app.dart",
					"lib/constants.dart",
					"lib/dangling.dart",
					"lib/leak.dart",
				},
			}

			sum, err := Build(context.Background(), Options{
				Archive: archive,
				Cache:   cache,
				OutDir:  outDir,
			})
			if err != nil {
				t.Fatalf("Build(%s) failed: %v", mode, err)
			}

			wantCopied := 1
			if mode == codecache.ModeFull {
				wantCopied = 2
			}
			if sum.CachedFileCount != wantCopied {
				t.Fatalf("CachedFileCount = %d, want %d", sum.CachedFileCount, wantCopied)
			}

			if got := mustRead(t, filepath.Join(outDir, "code", "lib", "app.dart")); !strings.Contains(got, "line1") {
				t.Fatalf("regular file lib/app.dart not copied properly: %q", got)
			}
			if mode == codecache.ModeFull {
				if got := mustRead(t, filepath.Join(outDir, "code", "lib", "constants.dart")); !strings.Contains(got, "const a = 1;") {
					t.Fatalf("regular file lib/constants.dart not copied properly: %q", got)
				}
			}

			for _, rel := range []string{"lib/leak.dart", "lib/dangling.dart", "dirlink/outside.txt", "intlink.dart", "intdir/app.dart"} {
				if _, err := os.Lstat(filepath.Join(outDir, "code", filepath.FromSlash(rel))); !os.IsNotExist(err) {
					t.Fatalf("symlink path %q should not be copied into code/: lstat err = %v", rel, err)
				}
			}

			for _, rel := range []string{"intlink.dart", "intdir/app.dart"} {
				snip := mustRead(t, filepath.Join(outDir, "snippets", filepath.FromSlash(rel), "L1-L2.md"))
				if !strings.Contains(snip, "not found") || strings.Contains(snip, "line1") {
					t.Fatalf("snippet for symlink %q must not embed target bytes:\n%s", rel, snip)
				}
			}

			codeIdx := mustRead(t, filepath.Join(outDir, "code-index.txt"))
			for _, forbidden := range []string{"leak.dart", "dangling.dart", "outside.txt", "intlink.dart", "intdir/app.dart"} {
				if strings.Contains(codeIdx, forbidden) {
					t.Fatalf("code-index.txt must not list %q:\n%s", forbidden, codeIdx)
				}
			}

			if err := filepath.WalkDir(outDir, func(p string, d os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if d.IsDir() {
					return nil
				}
				data, rerr := os.ReadFile(p)
				if rerr != nil {
					return rerr
				}
				if strings.Contains(string(data), strings.TrimSpace(secret)) {
					t.Errorf("outside target bytes leaked into generated file %s", p)
				}
				return nil
			}); err != nil {
				t.Fatalf("walk outDir: %v", err)
			}
		})
	}
}

func TestBuildCodeCacheMarkerWithSkippedSymlinks(t *testing.T) {
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache")
	outDir := filepath.Join(baseDir, "out")

	mustWrite(t, filepath.Join(cacheDir, "lib", "app.dart"), "line1\nline2\n")
	if err := os.Symlink(filepath.Join("lib", "app.dart"), filepath.Join(cacheDir, "intlink.dart")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported in test environment: %v", err)
		}
		t.Fatalf("symlink intlink.dart: %v", err)
	}

	archive := sampleArchive()
	cache := &codecache.Result{
		Mode:       codecache.ModeFull,
		CommitHash: archive.Manifest.CommitHash,
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{"lib/app.dart": true, "intlink.dart": true},
		AllFiles:   []string{"intlink.dart", "lib/app.dart"},
	}

	sum1, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir})
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}
	if sum1.CachedFileCount != 1 {
		t.Fatalf("first Build CachedFileCount = %d, want 1", sum1.CachedFileCount)
	}

	dstApp := filepath.Join(outDir, "code", "lib", "app.dart")
	mustWrite(t, dstApp, "sentinel")

	sum2, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir})
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}
	if sum2.CachedFileCount != 1 {
		t.Fatalf("second Build CachedFileCount = %d, want 1", sum2.CachedFileCount)
	}
	if got := mustRead(t, dstApp); got != "sentinel" {
		t.Fatalf("expected incremental Build to reuse code cache marker when symlinks were skipped, got %q", got)
	}
}

func TestBuildCleansLeakedFilesFromStaleCodeCache(t *testing.T) {
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache")
	outDir := filepath.Join(baseDir, "out")

	mustWrite(t, filepath.Join(cacheDir, "lib", "app.dart"), "line1\nline2\n")
	if err := os.Symlink(filepath.Join("lib", "app.dart"), filepath.Join(cacheDir, "intlink.dart")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported in test environment: %v", err)
		}
		t.Fatalf("symlink intlink.dart: %v", err)
	}

	archive := sampleArchive()
	cache := &codecache.Result{
		Mode:       codecache.ModeFull,
		CommitHash: archive.Manifest.CommitHash,
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{"lib/app.dart": true},
		AllFiles:   []string{"intlink.dart", "lib/app.dart"},
	}

	// Simulate an output directory produced by a pre-fix build that leaked intlink.dart
	// and wrote unversioned markers matching the pre-skip file count.
	mustWrite(t, filepath.Join(outDir, "code", "lib", "app.dart"), "line1\nline2\n")
	mustWrite(t, filepath.Join(outDir, "code", "intlink.dart"), "line1\nline2\n")
	mustWrite(t, filepath.Join(outDir, "code-index.txt"), "code/intlink.dart\ncode/lib/app.dart\n")
	mustWrite(t, filepath.Join(outDir, "code-tree.txt"), "# tree\n")
	mustWrite(t, filepath.Join(outDir, "cited-files.txt"), "code/lib/app.dart\n")
	mustWrite(t, filepath.Join(outDir, "llms.txt"), "# llms\n")
	mustWrite(t, filepath.Join(outDir, "llms-full.txt"), "# full\n")
	mustWrite(t, filepath.Join(outDir, "code", codeCacheMarkerName),
		`{"commit_hash":"`+archive.Manifest.CommitHash+`","mode":"full","file_count":2}`)
	mustWrite(t, filepath.Join(outDir, modelCacheMarkerName),
		`{"archive_fingerprint":"`+archive.Fingerprint()+`","commit_hash":"`+archive.Manifest.CommitHash+`","cache_mode":"full","cached_file_count":2,"summary":{"ArticleCount":4,"SnippetCount":4,"CachedFileCount":2,"CitedFileCount":1}}`)

	sum, err := Build(context.Background(), Options{Archive: archive, Cache: cache, OutDir: outDir})
	if err != nil {
		t.Fatalf("Build on stale output failed: %v", err)
	}
	if sum.CachedFileCount != 1 {
		t.Fatalf("CachedFileCount = %d, want 1", sum.CachedFileCount)
	}
	if _, err := os.Lstat(filepath.Join(outDir, "code", "intlink.dart")); !os.IsNotExist(err) {
		t.Fatalf("stale leaked file code/intlink.dart was not removed: lstat err = %v", err)
	}
}

func TestBuildRejectsDotSpaceAssetSegments(t *testing.T) {
	for _, rawPath := range []string{
		"assets/.. /escape.txt",
		"assets/.. ./escape.txt",
		".. /escape.txt",
	} {
		t.Run(rawPath, func(t *testing.T) {
			parent := t.TempDir()
			outDir := filepath.Join(parent, "out")
			arch := sampleArchive()
			arch.Assets[rawPath] = []byte("data")

			_, err := Build(context.Background(), Options{
				Archive: arch,
				OutDir:  outDir,
			})
			if err == nil {
				t.Fatalf("Build() with asset %q succeeded, want error", rawPath)
			}
			if _, statErr := os.Stat(filepath.Join(parent, "escape.txt")); !os.IsNotExist(statErr) {
				t.Fatalf("unexpected file outside outDir: %v", statErr)
			}
			if _, statErr := os.Stat(filepath.Join(outDir, filepath.FromSlash(rawPath))); !os.IsNotExist(statErr) {
				t.Fatalf("unexpected file written for rejected asset %q: %v", rawPath, statErr)
			}
		})
	}
}

func TestBuildConfinesUnprefixedAssetsUnderAssetsDir(t *testing.T) {
	outDir := t.TempDir()
	arch := sampleArchive()
	arch.Assets["llms.txt"] = []byte("UNPREFIXED_ASSET")

	if _, err := Build(context.Background(), Options{
		Archive: arch,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build() failed: %v", err)
	}
	llms := mustRead(t, filepath.Join(outDir, "llms.txt"))
	if strings.Contains(llms, "UNPREFIXED_ASSET") {
		t.Fatalf("unprefixed asset overwrote root llms.txt")
	}
	if got := mustRead(t, filepath.Join(outDir, "assets", "llms.txt")); got != "UNPREFIXED_ASSET" {
		t.Fatalf("assets/llms.txt = %q, want UNPREFIXED_ASSET", got)
	}
}

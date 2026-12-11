package site

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/highlight"
	"deepwiki-site/internal/schema"
)

func makeTestArchive() *schema.Archive {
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
						},
					},
				},
			},
		},
		Articles: map[string]string{
			"1-overview": strings.Join([]string{
				"# Overview",
				"",
				"See [Getting Started](#1.1) and [lib/main.go:2-4]() for details.",
				"",
				"## Architecture",
				"",
				"!" + "[Architecture](../assets/arch.png)",
				"",
				"### Data Flow",
				"",
				"```mermaid",
				"flowchart TD",
				"  A[Start] --> B[End]",
				"```",
				"",
				"```go",
				"package main",
				"func main() {}",
				"```",
				"",
				"<details><summary>Relevant source files</summary>",
				"",
				"- [lib/main.go](lib/main.go)",
				"",
				"</details>",
			}, "\n"),
			"1.1-getting-started": strings.Join([]string{
				"# Getting Started",
				"",
				"## Installation",
				"",
				"Run the build command. Check [README.md:1]().",
			}, "\n"),
		},
		Assets: map[string][]byte{
			"assets/arch.png": []byte("fake-png-bytes"),
		},
	}
}

func makeTestCache(t *testing.T) *codecache.Result {
	t.Helper()
	cacheDir := t.TempDir()

	files := map[string]string{
		"lib/main.go": "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n",
		"README.md":   "# Awesome\n\nAwesome lists about all kinds of interesting topics.\n",
		"extra.txt":   "uncited helper file\n",
	}
	for rel, body := range files {
		full := filepath.Join(cacheDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	return &codecache.Result{
		Mode:       codecache.ModeFull,
		CommitHash: "c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90",
		CacheDir:   cacheDir,
		CitedFiles: map[string]bool{
			"lib/main.go": true,
			"README.md":   true,
		},
		AllFiles: []string{"README.md", "extra.txt", "lib/main.go"},
	}
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func assertNoExternalAssets(t *testing.T, htmlContent, cssContent string) {
	t.Helper()
	// Check that <script src=...>, <link href=...>, <img src=...>, and CSS url(...) never point to http:// or https://
	extAttrRe := regexp.MustCompile(`(?i)<(?:script|link|img)\b[^>]*\b(?:src|href)=["'](?:https?:)?//`)
	if match := extAttrRe.FindString(htmlContent); match != "" {
		t.Errorf("found external asset/script/stylesheet load in HTML: %s", match)
	}
	extCSSRe := regexp.MustCompile(`(?i)url\(\s*["']?(?:https?:)?//`)
	if match := extCSSRe.FindString(cssContent); match != "" {
		t.Errorf("found external font/asset URL in CSS: %s", match)
	}
}

func TestBuildWithCachedCode(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	cache := makeTestCache(t)

	if err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   cache,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	// 1. Directory URLs and root redirect
	rootHTML := readFileString(t, filepath.Join(outDir, "index.html"))
	if !strings.Contains(rootHTML, `<meta http-equiv="refresh" content="0; url=/wiki/1-overview/">`) {
		t.Errorf("root index.html missing meta refresh to /wiki/1-overview/:\n%s", rootHTML)
	}
	if !strings.Contains(rootHTML, `href="/wiki/1-overview/"`) {
		t.Errorf("root index.html missing clickable link to /wiki/1-overview/")
	}

	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	gettingStartedHTML := readFileString(t, filepath.Join(outDir, "wiki", "1.1-getting-started", "index.html"))
	codeHTML := readFileString(t, filepath.Join(outDir, "code", "index.html"))
	css := readFileString(t, filepath.Join(outDir, "assets", "style.css"))

	// 2. Dark mode default + light mode CSS + bundled Geist fonts
	if !strings.Contains(overviewHTML, `<html lang="en" class="dark">`) {
		t.Errorf("article HTML must default to dark mode (<html lang=\"en\" class=\"dark\">)")
	}
	for _, wantCSS := range []string{
		"font-family: 'Geist'",
		"font-family: 'Geist Mono'",
		"Geist-Variable.woff2",
		"Geist-Italic-Variable.woff2",
		"GeistMono-Variable.woff2",
		"GeistMono-Italic-Variable.woff2",
		"#101010",
		"#cbcbcb",
		".light {",
		"#f8f7f6",
		"#333333",
		".dark .chroma",
		".light .chroma",
		"max-width: 100%",
		"max-height: 70vh",
	} {
		if !strings.Contains(css, wantCSS) {
			t.Errorf("style.css missing expected rule/token %q", wantCSS)
		}
	}

	// 3. Zero external asset/script/font/stylesheet loads
	assertNoExternalAssets(t, overviewHTML, css)
	assertNoExternalAssets(t, codeHTML, css)

	// Verify embedded assets and archive assets exist on disk
	for _, rel := range []string{
		"assets/style.css",
		"assets/app.js",
		"assets/mermaid.min.js",
		"assets/fonts/Geist-Variable.woff2",
		"assets/fonts/Geist-Italic-Variable.woff2",
		"assets/fonts/GeistMono-Variable.woff2",
		"assets/fonts/GeistMono-Italic-Variable.woff2",
		"assets/licenses/geist-LICENSE.txt",
		"assets/licenses/mermaid-LICENSE.txt",
		"assets/arch.png",
	} {
		if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected emitted asset %s: %v", rel, err)
		}
	}

	// 4. Title is owner/repo and Code button reflects full cache mode
	if !strings.Contains(overviewHTML, `<a class="dw-brand" href="/wiki/1-overview/">sindresorhus/awesome</a>`) {
		t.Errorf("header missing owner/repo brand title")
	}
	if !strings.Contains(overviewHTML, `>Full code</a>`) {
		t.Errorf("full-cache build must label code button 'Full code'")
	}
	if !strings.Contains(overviewHTML, `href="https://github.com/sindresorhus/awesome"`) {
		t.Errorf("header missing GitHub repo link")
	}
	if !strings.Contains(overviewHTML, `href="https://deepwiki.com/sindresorhus/awesome"`) {
		t.Errorf("header missing DeepWiki link")
	}

	// 5. Internal #section-id link resolved, image rewritten, headings extracted
	if !strings.Contains(overviewHTML, `href="/wiki/1.1-getting-started/"`) {
		t.Errorf("internal #1.1 link was not resolved to /wiki/1.1-getting-started/")
	}
	if !strings.Contains(overviewHTML, `src="/assets/arch.png"`) {
		t.Errorf("relative ../assets/arch.png image was not rewritten to /assets/arch.png")
	}
	if !strings.Contains(overviewHTML, `href="#architecture"`) || !strings.Contains(overviewHTML, `href="#data-flow"`) {
		t.Errorf("On this page TOC missing h2/h3 headings")
	}

	// 6. Mermaid SVG container with no raw diagram <pre><code>
	if !strings.Contains(overviewHTML, `<div class="dw-diagram"`) {
		t.Errorf("missing interactive Mermaid .dw-diagram container")
	}
	if !strings.Contains(overviewHTML, `<script type="text/plain" class="dw-mermaid-src">flowchart TD`) {
		t.Errorf("missing hidden Mermaid script source")
	}
	if strings.Contains(overviewHTML, `language-mermaid`) || strings.Contains(overviewHTML, `<pre><code>flowchart TD`) {
		t.Errorf("raw mermaid code block must not appear in human site HTML")
	}
	// Non-mermaid fenced code block should be Chroma highlighted
	if !strings.Contains(overviewHTML, `class="chroma"`) {
		t.Errorf("expected Chroma syntax-highlighted code block")
	}

	// 7. Cached code citations point to local /code/ and NOT GitHub
	citationRe := regexp.MustCompile(`<a class="dw-cite"[^>]*href="([^"]+)"[^>]*>`)
	matches := citationRe.FindAllStringSubmatch(overviewHTML, -1)
	if len(matches) < 2 {
		t.Fatalf("expected at least 2 code citations in overview HTML, got %d", len(matches))
	}
	for _, m := range matches {
		href := m[1]
		if strings.Contains(href, "github.com") {
			t.Errorf("cached code citation must not link to GitHub: %s", href)
		}
		if !strings.HasPrefix(href, "/code/?file=") {
			t.Errorf("cached code citation must point to /code/?file=..., got %s", href)
		}
	}
	if !strings.Contains(overviewHTML, `/code/?file=lib%2Fmain.go#L2-L4`) {
		t.Errorf("expected line-range citation link /code/?file=lib%%2Fmain.go#L2-L4")
	}
	if !strings.Contains(gettingStartedHTML, `/code/?file=README.md#L1-L1`) {
		t.Errorf("expected single-line citation link /code/?file=README.md#L1-L1")
	}

	// 8. Code data JSON files and /code/index.html
	var codeIdx codeIndexJSON
	if err := json.Unmarshal([]byte(readFileString(t, filepath.Join(outDir, "code-data", "index.json"))), &codeIdx); err != nil {
		t.Fatalf("unmarshal code-data/index.json: %v", err)
	}
	if !codeIdx.Cached || len(codeIdx.Files) != 3 {
		t.Fatalf("unexpected code-data index: cached=%v files=%d", codeIdx.Cached, len(codeIdx.Files))
	}
	var mainSummary, extraSummary *codeFileSummary
	for i := range codeIdx.Files {
		switch codeIdx.Files[i].Path {
		case "lib/main.go":
			mainSummary = &codeIdx.Files[i]
		case "extra.txt":
			extraSummary = &codeIdx.Files[i]
		}
	}
	if mainSummary == nil || !mainSummary.Cited || mainSummary.DataFile != "" || mainSummary.Language != "Go" {
		t.Fatalf("expected lib/main.go to be present, cited, language=Go, and defer highlighting in code-data/index.json, got %+v", mainSummary)
	}
	if extraSummary == nil || extraSummary.Cited || extraSummary.DataFile != "" {
		t.Fatalf("expected uncited extra.txt to omit pre-highlighted DataFile in code-data/index.json, got %+v", extraSummary)
	}
	if _, err := os.Stat(filepath.Join(outDir, "code-data", "files")); !os.IsNotExist(err) {
		t.Errorf("expected build not to emit pre-highlighted code-data/files directory")
	}
	// Verify on-demand HighlightCodeFile produces Go tokens for lib/main.go
	rawMain, err := os.ReadFile(filepath.Join(cache.CacheDir, "lib", "main.go"))
	if err != nil {
		t.Fatalf("read cached lib/main.go: %v", err)
	}
	payloadBytes, err := highlight.CodeFile("lib/main.go", rawMain)
	if err != nil {
		t.Fatalf("highlight.CodeFile failed: %v", err)
	}
	var mainFile highlight.CodeFileJSON
	if err := json.Unmarshal(payloadBytes, &mainFile); err != nil {
		t.Fatalf("unmarshal highlighted payload: %v", err)
	}
	if mainFile.Language != "Go" || len(mainFile.Lines) < 5 {
		t.Errorf("unexpected highlighted file payload: lang=%q lines=%d", mainFile.Language, len(mainFile.Lines))
	}
	for _, want := range []string{
		`data-scope="all"`,
		`data-scope="cited"`,
		`id="dw-file-tree"`,
		`id="dw-file-filter"`,
		`id="dw-viewer-cited"`,
	} {
		if !strings.Contains(codeHTML, want) {
			t.Errorf("full-cache /code/index.html missing %q", want)
		}
	}

	// 9. search-index.json
	var searchItems []searchEntry
	if err := json.Unmarshal([]byte(readFileString(t, filepath.Join(outDir, "search-index.json"))), &searchItems); err != nil {
		t.Fatalf("unmarshal search-index.json: %v", err)
	}
	if len(searchItems) != 2 {
		t.Fatalf("expected 2 search index entries, got %d", len(searchItems))
	}
	if searchItems[0].Slug != "1-overview" || searchItems[0].Title != "Overview" || !strings.Contains(searchItems[0].Text, "Architecture") {
		t.Errorf("unexpected first search entry: %+v", searchItems[0])
	}
	if strings.Contains(searchItems[0].Text, "flowchart TD") {
		t.Errorf("mermaid diagram syntax should be excluded from search plain text")
	}
}

func TestBuildWithoutCodeCache(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()

	if err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   nil,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build without cache failed: %v", err)
	}

	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	codeHTML := readFileString(t, filepath.Join(outDir, "code", "index.html"))

	if strings.Contains(overviewHTML, "Full code") || strings.Contains(overviewHTML, "Cited code") {
		t.Errorf("uncached build must NOT display cached code button label")
	}
	if !strings.Contains(overviewHTML, `>Code</a>`) {
		t.Errorf("uncached build must label code button 'Code'")
	}
	if !strings.Contains(overviewHTML, `data-has-code-cache="false"`) {
		t.Errorf("uncached article HTML must mark data-has-code-cache=false")
	}

	// Uncached /code/index.html states files are not on disk, renders lazy tree + filter, and names gh CLI
	for _, want := range []string{
		"not on disk",
		"GitHub CLI",
		`id="dw-gh-clone-cmd"`,
		`id="dw-file-tree"`,
		`id="dw-file-filter"`,
		`id="dw-uncached-selected"`,
		"Cited files (2)",
	} {
		if !strings.Contains(codeHTML, want) {
			t.Errorf("uncached /code/index.html missing %q", want)
		}
	}
	cloneRe := regexp.MustCompile(`<pre[^>]*id="dw-gh-clone-cmd"[^>]*>([^<]*)</pre>`)
	m := cloneRe.FindStringSubmatch(codeHTML)
	if len(m) != 2 {
		t.Fatalf("uncached /code/index.html missing #dw-gh-clone-cmd content")
	}
	wantClone := "gh repo clone 'sindresorhus/awesome' && cd -- 'awesome' && git checkout 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90'"
	if got := html.UnescapeString(m[1]); got != wantClone {
		t.Errorf("#dw-gh-clone-cmd textContent = %q, want %q", got, wantClone)
	}
	var codeIdx codeIndexJSON
	if err := json.Unmarshal([]byte(readFileString(t, filepath.Join(outDir, "code-data", "index.json"))), &codeIdx); err != nil {
		t.Fatalf("unmarshal uncached code-data/index.json: %v", err)
	}
	if codeIdx.Cached || len(codeIdx.CitedFiles) != 2 {
		t.Fatalf("unexpected uncached code-data index: cached=%v cited=%v", codeIdx.Cached, codeIdx.CitedFiles)
	}
}

func TestBuildWithCitedOnlyCodeCache(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	cache := makeTestCache(t)
	cache.Mode = codecache.ModeCited
	// Simulate reusing a full-mode git cache where AllFiles also contains uncited files.
	cache.AllFiles = []string{"README.md", "extra.txt", "lib/main.go"}

	if err := Build(context.Background(), Options{
		Archive: archive,
		Cache:   cache,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build(ModeCited) failed: %v", err)
	}

	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	codeHTML := readFileString(t, filepath.Join(outDir, "code", "index.html"))
	if !strings.Contains(overviewHTML, `>Cited code</a>`) {
		t.Errorf("cited-cache build must label code button 'Cited code'")
	}
	if !strings.Contains(codeHTML, "Cited files (2)") {
		t.Errorf("cited-cache /code/index.html missing 'Cited files (2)' header")
	}
	if strings.Contains(codeHTML, `data-scope="all"`) {
		t.Errorf("cited-cache /code/index.html should not show full-mode scope tabs")
	}
	var codeIdx codeIndexJSON
	if err := json.Unmarshal([]byte(readFileString(t, filepath.Join(outDir, "code-data", "index.json"))), &codeIdx); err != nil {
		t.Fatalf("unmarshal cited code-data/index.json: %v", err)
	}
	if len(codeIdx.Files) != 2 {
		t.Errorf("cited-cache code-data/index.json should list only 2 cited files, got %d", len(codeIdx.Files))
	}
}

func TestBuildWithBasePath(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	cache := makeTestCache(t)

	if err := Build(context.Background(), Options{
		Archive:  archive,
		Cache:    cache,
		OutDir:   outDir,
		BasePath: "/docs/wiki-site/",
	}); err != nil {
		t.Fatalf("Build with BasePath failed: %v", err)
	}

	rootHTML := readFileString(t, filepath.Join(outDir, "index.html"))
	if !strings.Contains(rootHTML, `content="0; url=/docs/wiki-site/wiki/1-overview/"`) {
		t.Errorf("root redirect missing normalized base path: %s", rootHTML)
	}

	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	for _, want := range []string{
		`href="/docs/wiki-site/assets/style.css"`,
		`src="/docs/wiki-site/assets/mermaid.min.js"`,
		`src="/docs/wiki-site/assets/app.js"`,
		`data-base-path="/docs/wiki-site"`,
		`href="/docs/wiki-site/wiki/1.1-getting-started/"`,
		`href="/docs/wiki-site/code/"`,
		`href="/docs/wiki-site/code/?file=lib%2Fmain.go#L2-L4"`,
		`src="/docs/wiki-site/assets/arch.png"`,
	} {
		if !strings.Contains(overviewHTML, want) {
			t.Errorf("article HTML with BasePath missing %q", want)
		}
	}

	var searchItems []searchEntry
	if err := json.Unmarshal([]byte(readFileString(t, filepath.Join(outDir, "search-index.json"))), &searchItems); err != nil {
		t.Fatalf("unmarshal search-index.json: %v", err)
	}
	if len(searchItems) == 0 || searchItems[0].URL != "/docs/wiki-site/wiki/1-overview/" {
		t.Errorf("search-index.json URL did not include BasePath: %+v", searchItems)
	}
}

func TestNormalizeBasePath(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"/":          "",
		"docs":       "/docs",
		"/docs/":     "/docs",
		"/a/b/c/":    "/a/b/c",
		"  /sub/  ":  "/sub",
	}
	for in, want := range cases {
		if got := schema.NormalizeBasePath(in); got != want {
			t.Errorf("schema.NormalizeBasePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildValidationErrors(t *testing.T) {
	if err := Build(context.Background(), Options{OutDir: t.TempDir()}); err == nil {
		t.Errorf("expected error for nil Archive")
	}
	if err := Build(context.Background(), Options{Archive: makeTestArchive(), OutDir: ""}); err == nil {
		t.Errorf("expected error for empty OutDir")
	}
}

func TestRelevantSourceFilesMovedToFooter(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	articleEnd := strings.Index(overviewHTML, "</article>")
	footerStart := strings.Index(overviewHTML, `<footer class="dw-article-sources`)
	sourcesIdx := strings.Index(overviewHTML, "Relevant source files")
	if articleEnd == -1 || footerStart == -1 || sourcesIdx == -1 {
		t.Fatalf("missing expected article/footer/sources markers (articleEnd=%d, footerStart=%d, sourcesIdx=%d)", articleEnd, footerStart, sourcesIdx)
	}
	if !(articleEnd < footerStart && footerStart < sourcesIdx) {
		t.Errorf("expected Relevant source files inside footer after </article>, got articleEnd=%d footerStart=%d sourcesIdx=%d", articleEnd, footerStart, sourcesIdx)
	}
}

func TestBuildSkipsSiteRewriteWhenArchiveUnchanged(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir}); err != nil {
		t.Fatalf("initial Build failed: %v", err)
	}

	articlePath := filepath.Join(outDir, "wiki", "1-overview", "index.html")
	if err := os.WriteFile(articlePath, []byte("sentinel"), 0o644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	// Unchanged archive and options should skip rewriting HTML.
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir}); err != nil {
		t.Fatalf("incremental Build failed: %v", err)
	}
	if got := readFileString(t, articlePath); got != "sentinel" {
		t.Fatalf("expected unchanged Build to skip rewriting article HTML, got %q", got)
	}

	// Changing BasePath must invalidate the cache.
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir, BasePath: "/docs"}); err != nil {
		t.Fatalf("BasePath Build failed: %v", err)
	}
	if got := readFileString(t, articlePath); !strings.Contains(got, `data-base-path="/docs"`) {
		t.Fatalf("expected BasePath change to rebuild article HTML")
	}

	// Refresh=true must force a rebuild.
	if err := os.WriteFile(articlePath, []byte("sentinel"), 0o644); err != nil {
		t.Fatalf("write sentinel 2: %v", err)
	}
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir, BasePath: "/docs", Refresh: true}); err != nil {
		t.Fatalf("refresh Build failed: %v", err)
	}
	if got := readFileString(t, articlePath); got == "sentinel" {
		t.Fatalf("expected Refresh=true to rebuild article HTML")
	}
}

func TestLanguageForPathFastIndex(t *testing.T) {
	cases := map[string]string{
		"lib/main.go":    "Go",
		"src/app.ts":     "TypeScript",
		"Makefile":       "Makefile",
		"Dockerfile":     "Docker",
		"CMakeLists.txt": "CMake",
		"no_ext_unknown": "Plain Text",
	}
	for path, want := range cases {
		if got := highlight.LanguageForPath(path); got != want {
			t.Errorf("highlight.LanguageForPath(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestBuildRespectsCanceledContext(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := Build(ctx, Options{Archive: archive, OutDir: outDir})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Build(canceled) err = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, siteCacheMarkerName)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no site cache marker after cancel")
	}
}

func TestAppJSQuotesGHCommands(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	outDir := t.TempDir()
	archive := makeTestArchive()
	archive.Articles["1-overview"] = "# Overview\n\nSee [docs/note;1'2$a.md:5-8]() for details.\n"
	if err := Build(context.Background(), Options{Archive: archive, OutDir: outDir}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	appJSPath := filepath.Join(outDir, "assets", "app.js")
	script := `
const fs = require('fs');
const vm = require('vm');
const code = fs.readFileSync(process.argv[1], 'utf8');
const listeners = [];
const elements = {
  'dw-code-modal': { hidden: true, addEventListener() {} },
  'dw-modal-title': { textContent: '' },
  'dw-modal-lang': { textContent: '' },
  'dw-modal-range': { textContent: '', hidden: true },
  'dw-modal-open-page': { href: '', hidden: true },
  'dw-modal-body': { innerHTML: '' },
  'dw-modal-close': { addEventListener() {} },
};
const bodyAttrs = {
  'data-base-path': '',
  'data-has-code-cache': 'false',
  'data-cache-mode': 'none',
  'data-owner': 'sindresorhus',
  'data-repo': 'awesome',
  'data-commit': 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90',
  'data-page': 'article',
};
const sandbox = {
  window: { location: { search: '', hash: '' }, history: { replaceState() {} } },
  document: {
    body: { getAttribute: (k) => bodyAttrs[k] ?? null },
    documentElement: { classList: { contains: () => false, add() {}, remove() {} } },
    getElementById: (id) => elements[id] || null,
    querySelectorAll: () => [],
    addEventListener: (ev, fn) => { if (ev === 'click') listeners.push(fn); },
  },
  navigator: {},
  URLSearchParams,
  encodeURIComponent,
  parseInt,
  console,
};
vm.runInNewContext(code, sandbox);
const citeEl = {
  getAttribute(k) {
    return { 'data-path': "docs/note;1'2$a.md", 'data-start': '5', 'data-end': '8' }[k] || '';
  },
};
for (const fn of listeners) {
  fn({ target: { closest: (sel) => sel === 'a.dw-cite' ? citeEl : null }, preventDefault() {} });
}
const m = elements['dw-modal-body'].innerHTML.match(/<pre class="dw-gh-cmd">([\s\S]*?)<\/pre>/);
if (!m) {
  console.error('missing dw-gh-cmd in modal HTML:', elements['dw-modal-body'].innerHTML);
  process.exit(1);
}
process.stdout.write(m[1]);
`
	cmd := exec.Command(nodePath, "-e", script, appJSPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node harness failed: %v\n%s", err, out)
	}
	got := html.UnescapeString(string(out))
	want := `gh api 'repos/sindresorhus/awesome/contents/docs/note;1'\''2$a.md?ref=c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90' -q .content | base64 -d | sed -n '5,8p'`
	if got != want {
		t.Fatalf("modal gh command = %q, want %q", got, want)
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
			arch := makeTestArchive()
			arch.Assets[rawPath] = []byte("data")

			err := Build(context.Background(), Options{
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

func TestBuildPreservesEmbeddedAssetsOnArchiveCollision(t *testing.T) {
	outDir := t.TempDir()
	arch := makeTestArchive()

	marker := []byte("archive-marker-content")
	for _, colliding := range []string{
		"assets/app.js",
		"app.js",
		"assets/App.js",
		"App.js",
		"assets/STYLE.CSS",
		"assets/fonts/geist-variable.woff2",
		"assets/app.js.",
		"app.js.",
		"assets/app.js. ",
		"assets/style.css.",
		"assets/fonts/Geist-Variable.woff2.",
		"assets/fonts./Geist-Variable.woff2",
		"assets/fonts /Geist-Variable.woff2",
		"assets/app.j\u017f",
		"app.j\u017f",
		"assets/\u017ftyle.css",
		"assets/mermaid.m\u0131n.js",
		"assets/fonts/Ge\u0131st-Variable.woff2",
		"assets/l\u0131censes/geist-LICENSE.txt",
		"assets/app.js/extra",
		"assets/licenses/geist-LICENSE.txt./extra",
		"assets/licenses/mermaid-LICEN\u017fE.txt/extra",
		"assets/mermaid.min.js",
		"mermaid.min.js",
		"assets/style.css",
		"style.css",
		"assets/fonts/Geist-Variable.woff2",
		"fonts/Geist-Variable.woff2",
	} {
		arch.Assets[colliding] = marker
	}

	allowed := map[string][]byte{
		"assets/arch.png":        []byte("fake-png-bytes"),
		"assets/app-diagram.png": []byte("app-diagram-bytes"),
		"assets/style-guide.png": []byte("style-guide-bytes"),
		"assets/sub/app.js":      []byte("nested-app-marker"),
		"assets/app.json":        []byte("{}"),
		"assets/style.css.bak":   []byte("backup-style-marker"),
	}
	for p, data := range allowed {
		arch.Assets[p] = data
	}

	if err := Build(context.Background(), Options{
		Archive: arch,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	chromaCSS, err := highlight.GenerateChromaCSS()
	if err != nil {
		t.Fatalf("GenerateChromaCSS: %v", err)
	}
	for _, rel := range []string{
		"assets/app.js",
		"assets/mermaid.min.js",
		"assets/style.css",
		"assets/fonts/Geist-Variable.woff2",
	} {
		want, err := embeddedAssets.ReadFile(rel)
		if err != nil {
			t.Fatalf("read embedded %s: %v", rel, err)
		}
		if rel == "assets/style.css" && chromaCSS != "" {
			want = append(append(want, '\n'), chromaCSS...)
		}
		got, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read output %s: %v", rel, err)
		}
		if string(got) != string(want) {
			t.Errorf("embedded asset %s was overwritten by archive asset (got %d bytes, want %d bytes)", rel, len(got), len(want))
		}
	}

	expectedFiles := make(map[string]struct{})
	if err := fs.WalkDir(embeddedAssets, "assets", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			expectedFiles[p] = struct{}{}
		}
		return nil
	}); err != nil {
		t.Fatalf("walk embedded assets: %v", err)
	}
	for rel := range allowed {
		expectedFiles[rel] = struct{}{}
	}

	if err := filepath.WalkDir(filepath.Join(outDir, "assets"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(outDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if _, ok := expectedFiles[rel]; !ok {
			t.Errorf("unexpected asset written to output: %q", rel)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk output assets: %v", err)
	}

	for rel, want := range allowed {
		got, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("ordinary archive asset %s missing: %v", rel, err)
			continue
		}
		if string(got) != string(want) {
			t.Errorf("ordinary archive asset %s = %q, want %q", rel, string(got), string(want))
		}
	}
}

func TestBuildSanitizesArticleMarkdownHTML(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	archive.Articles["1-overview"] = strings.Join([]string{
		"# Overview",
		"",
		"Intro paragraph with [safe link](https://example.com/docs) and [blocked link](javascript:void(0)).",
		"",
		"<script>var dwSanitizeMarker = 1;</script>",
		"",
		"Inline <script>var dwInlineMarker = 1;</script> text.",
		"",
		`<iframe src="https://example.com/frame"></iframe>`,
		`<object data="https://example.com/obj"></object>`,
		`<embed src="https://example.com/emb">`,
		"",
		`<a href="javascript:void(0)" onclick="return false">Raw blocked link</a>`,
		`<a href="java&#x0a;script:alert(1)">Obfuscated link</a>`,
		`<svg><script>var dwSvgMarker = 1;</script></svg>`,
		`<img src="../assets/arch.png" alt="Arch diagram" onerror="return false">`,
		"",
		`<details open onclick="return false"><summary onmouseover="return false">Notes</summary>`,
		"",
		"Structural details body.",
		"",
		"</details>",
		"",
		"```mermaid",
		"flowchart TD",
		"  A[Start] --> B[End]",
		"```",
		"",
		"<details><summary>Relevant source files</summary>",
		"",
		"- [lib/main.go](lib/main.go)",
		"",
		"</details>",
	}, "\n")

	if err := Build(context.Background(), Options{
		Archive: archive,
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	pageHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	articleStart := strings.Index(pageHTML, `<article class="dw-content">`)
	articleEnd := strings.Index(pageHTML, "</article>")
	if articleStart == -1 || articleEnd == -1 || articleEnd <= articleStart {
		t.Fatalf("missing article body bounds in output HTML")
	}
	articleBody := pageHTML[articleStart:articleEnd]

	for _, forbidden := range []string{
		"dwSanitizeMarker",
		"dwInlineMarker",
		"dwSvgMarker",
		"<script>",
		"<svg",
		"<iframe",
		"<object",
		"<embed",
		"onclick=",
		"onmouseover=",
		"onerror=",
		"javascript:",
	} {
		if strings.Contains(strings.ToLower(articleBody), strings.ToLower(forbidden)) {
			t.Errorf("article body still contains forbidden substring %q:\n%s", forbidden, articleBody)
		}
	}

	for _, want := range []string{
		`<details open=""><summary>Notes</summary>`,
		"Structural details body.",
		"</details>",
		`href="https://example.com/docs"`,
		`<img src="/assets/arch.png" alt="Arch diagram">`,
		`<script type="text/plain" class="dw-mermaid-src">flowchart TD`,
	} {
		if !strings.Contains(articleBody, want) {
			t.Errorf("article body missing expected safe HTML %q:\n%s", want, articleBody)
		}
	}

	if !strings.Contains(pageHTML, "<details><summary>Relevant source files</summary>") {
		t.Errorf("footer missing Relevant source files details/summary block")
	}
}

type jsTokKind int

const (
	jsTokIdent jsTokKind = iota
	jsTokString
	jsTokPunct
	jsTokOther
)

type jsToken struct {
	kind jsTokKind
	text string
}

func isJSIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || ch == '$'
}

func isJSIdentPart(ch byte) bool {
	return isJSIdentStart(ch) || (ch >= '0' && ch <= '9')
}

func jsKeywordBeforeRegex(ident string) bool {
	switch ident {
	case "return", "case", "throw", "in", "of", "typeof", "void", "delete", "new", "else", "do", "yield", "await":
		return true
	default:
		return false
	}
}

func skipJSQuoted(src string, i int) int {
	quote := src[i]
	i++
	for i < len(src) {
		if src[i] == '\\' {
			i += 2
			continue
		}
		if src[i] == quote {
			return i + 1
		}
		i++
	}
	return len(src)
}

func skipJSRegex(src string, i int) int {
	i++
	inClass := false
	for i < len(src) {
		ch := src[i]
		if ch == '\\' {
			i += 2
			continue
		}
		if ch == '\n' || ch == '\r' {
			return i
		}
		if ch == '[' {
			inClass = true
		} else if ch == ']' {
			inClass = false
		} else if ch == '/' && !inClass {
			i++
			for i < len(src) && isJSIdentPart(src[i]) {
				i++
			}
			return i
		}
		i++
	}
	return len(src)
}

func tokenizeJS(src string) []jsToken {
	var tokens []jsToken
	canRegex := true
	for i := 0; i < len(src); {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			i++
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			end := skipJSQuoted(src, i)
			tokens = append(tokens, jsToken{kind: jsTokString, text: src[i:end]})
			i = end
			canRegex = false
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < len(src) {
					i += 2
				} else {
					i = len(src)
				}
				continue
			}
			if canRegex {
				end := skipJSRegex(src, i)
				tokens = append(tokens, jsToken{kind: jsTokOther, text: src[i:end]})
				i = end
				canRegex = false
				continue
			}
		}
		if isJSIdentStart(ch) {
			start := i
			i++
			for i < len(src) && isJSIdentPart(src[i]) {
				i++
			}
			ident := src[start:i]
			tokens = append(tokens, jsToken{kind: jsTokIdent, text: ident})
			canRegex = jsKeywordBeforeRegex(ident)
			continue
		}
		if ch >= '0' && ch <= '9' {
			start := i
			for i < len(src) && (isJSIdentPart(src[i]) || src[i] == '.') {
				i++
			}
			tokens = append(tokens, jsToken{kind: jsTokOther, text: src[start:i]})
			canRegex = false
			continue
		}
		tokens = append(tokens, jsToken{kind: jsTokPunct, text: src[i : i+1]})
		canRegex = ch != ')' && ch != ']' && ch != '}'
		i++
	}
	return tokens
}

func jsTokenIsKey(tok jsToken, name string) bool {
	if tok.kind == jsTokIdent && tok.text == name {
		return true
	}
	return tok.kind == jsTokString && (tok.text == "'"+name+"'" || tok.text == `"`+name+`"`)
}

func jsTokenIsStringValue(tok jsToken, val string) bool {
	return tok.kind == jsTokString && (tok.text == "'"+val+"'" || tok.text == `"`+val+`"`)
}

func checkMermaidStrictSecurityLevel(appJS string) error {
	tokens := tokenizeJS(appJS)

	for i := 0; i < len(tokens); i++ {
		if !jsTokenIsKey(tokens[i], "securityLevel") {
			continue
		}
		j := i + 1
		if j < len(tokens) && tokens[j].text == "]" {
			j++
		}
		if j+1 < len(tokens) && (tokens[j].text == ":" || tokens[j].text == "=") && jsTokenIsStringValue(tokens[j+1], "loose") {
			return fmt.Errorf("generated app.js must not set Mermaid securityLevel to loose (found %s %s %s)", tokens[i].text, tokens[j].text, tokens[j+1].text)
		}
	}

	var calls [][]jsToken
	for i := 0; i+3 < len(tokens); i++ {
		if tokens[i].kind != jsTokIdent || tokens[i].text != "mermaid" ||
			tokens[i+1].text != "." ||
			tokens[i+2].kind != jsTokIdent || tokens[i+2].text != "initialize" ||
			tokens[i+3].text != "(" {
			continue
		}
		depth := 1
		j := i + 4
		for j < len(tokens) && depth > 0 {
			switch tokens[j].text {
			case "(":
				depth++
			case ")":
				depth--
			}
			j++
		}
		if depth != 0 {
			return errors.New("unterminated mermaid.initialize(...) call")
		}
		calls = append(calls, tokens[i+4:j-1])
		i = j - 1
	}
	if len(calls) != 1 {
		return fmt.Errorf("generated app.js must contain exactly 1 mermaid.initialize(...) call, found %d", len(calls))
	}

	args := calls[0]
	if len(args) < 2 || args[0].text != "{" || args[len(args)-1].text != "}" {
		return errors.New("mermaid.initialize(...) must receive a single object literal")
	}

	var entries [][]jsToken
	start := 1
	depth := 0
	for i := 1; i < len(args)-1; i++ {
		switch args[i].text {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			if depth == 0 {
				return errors.New("mermaid.initialize(...) must receive a single object literal")
			}
			depth--
		case ",":
			if depth == 0 {
				entries = append(entries, args[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return errors.New("mermaid.initialize(...) object literal has unbalanced delimiters")
	}
	entries = append(entries, args[start:len(args)-1])

	foundStrict := false
	for _, entry := range entries {
		if len(entry) == 0 {
			continue
		}
		if len(entry) == 1 {
			if jsTokenIsKey(entry[0], "securityLevel") {
				return errors.New("mermaid.initialize(...) securityLevel must be 'strict' or \"strict\"")
			}
			continue
		}
		keyTok := entry[0]
		colonIdx := 1
		if entry[0].text == "[" && len(entry) >= 4 && entry[2].text == "]" {
			keyTok = entry[1]
			colonIdx = 3
		}
		if !jsTokenIsKey(keyTok, "securityLevel") {
			continue
		}
		if colonIdx >= len(entry) || entry[colonIdx].text != ":" {
			return errors.New("mermaid.initialize(...) securityLevel must use a property value")
		}
		val := entry[colonIdx+1:]
		if len(val) != 1 || !jsTokenIsStringValue(val[0], "strict") {
			return errors.New("mermaid.initialize(...) securityLevel must be 'strict' or \"strict\"")
		}
		foundStrict = true
	}
	if !foundStrict {
		return errors.New("mermaid.initialize(...) object must set securityLevel to 'strict' or \"strict\"")
	}
	return nil
}

func TestCheckMermaidStrictSecurityLevel(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		wantOK bool
	}{
		{
			name: "single-quoted strict",
			src: `window.mermaid.initialize({
				startOnLoad: false,
				securityLevel: 'strict',
				theme: isDark ? 'dark' : 'default'
			});`,
			wantOK: true,
		},
		{
			name: "double-quoted strict",
			src: `window.mermaid.initialize({
				startOnLoad: false,
				securityLevel: "strict",
				theme: "dark"
			});`,
			wantOK: true,
		},
		{
			name: "comment-like tokens inside strings before strict init",
			src: `var s = '// /*';
			window.mermaid.initialize({
				startOnLoad: false,
				securityLevel: 'strict'
			});`,
			wantOK: true,
		},
		{
			name: "strict only in line comment",
			src: `// securityLevel: 'strict'
			window.mermaid.initialize({
				startOnLoad: false,
				theme: isDark ? 'dark' : 'default'
			});`,
			wantOK: false,
		},
		{
			name: "strict only in block comment",
			src: `window.mermaid.initialize({
				/* securityLevel: 'strict', */
				startOnLoad: false,
				theme: isDark ? 'dark' : 'default'
			});`,
			wantOK: false,
		},
		{
			name: "strict in line comment with double-quoted loose",
			src: `// securityLevel: 'strict'
			window.mermaid.initialize({
				startOnLoad: false,
				securityLevel: "loose",
				theme: isDark ? 'dark' : 'default'
			});`,
			wantOK: false,
		},
		{
			name: "double-quoted loose without spaces",
			src: `window.mermaid.initialize({
				startOnLoad: false,
				securityLevel:"loose"
			});`,
			wantOK: false,
		},
		{
			name: "single-quoted loose without spaces",
			src: `window.mermaid.initialize({
				startOnLoad: false,
				securityLevel:'loose'
			});`,
			wantOK: false,
		},
		{
			name: "duplicate securityLevel overriding strict with double-quoted loose",
			src: `window.mermaid.initialize({
				securityLevel: 'strict',
				securityLevel: "loose"
			});`,
			wantOK: false,
		},
		{
			name: "strict in unrelated object while init omits securityLevel",
			src: `var other = { securityLevel: 'strict' };
			window.mermaid.initialize({
				startOnLoad: false
			});`,
			wantOK: false,
		},
		{
			name: "second mermaid.initialize call",
			src: `window.mermaid.initialize({ securityLevel: 'strict' });
			window.mermaid.initialize({ startOnLoad: false });`,
			wantOK: false,
		},
		{
			name: "regex with single quote before double-quoted loose",
			src: `var quoted = String(v).replace(/'/g, "'\\''");
			window.mermaid.initialize({
				startOnLoad: false,
				securityLevel: "loose"
			});`,
			wantOK: false,
		},
		{
			name: "double-quoted loose outside strict initialize",
			src: `window.mermaid.initialize({ securityLevel: 'strict' });
			var fallback = { securityLevel: "loose" };`,
			wantOK: false,
		},
		{
			name: "single-quoted loose outside strict initialize",
			src: `window.mermaid.initialize({ securityLevel: 'strict' });
			cfg.securityLevel = 'loose';`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkMermaidStrictSecurityLevel(tc.src)
			if tc.wantOK && err != nil {
				t.Fatalf("checkMermaidStrictSecurityLevel() unexpected error: %v", err)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("checkMermaidStrictSecurityLevel() succeeded, want error")
			}
		})
	}
}

func TestBuildMermaidUsesStrictSecurityLevel(t *testing.T) {
	outDir := t.TempDir()
	if err := Build(context.Background(), Options{
		Archive: makeTestArchive(),
		OutDir:  outDir,
	}); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	appJS := readFileString(t, filepath.Join(outDir, "assets", "app.js"))
	if err := checkMermaidStrictSecurityLevel(appJS); err != nil {
		t.Error(err)
	}

	overviewHTML := readFileString(t, filepath.Join(outDir, "wiki", "1-overview", "index.html"))
	for _, want := range []string{
		`<div class="dw-diagram"`,
		`<div class="dw-diagram-canvas"></div>`,
		`<script type="text/plain" class="dw-mermaid-src">flowchart TD`,
	} {
		if !strings.Contains(overviewHTML, want) {
			t.Errorf("overview page missing expected Mermaid SVG container markup %q", want)
		}
	}
}

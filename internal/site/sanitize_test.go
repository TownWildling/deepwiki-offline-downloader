package site

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSanitizesArticleMarkdownHTML(t *testing.T) {
	outDir := t.TempDir()
	archive := makeTestArchive()
	archive.Articles["1-overview"] = strings.Join([]string{
		"# Overview",
		"",
		"Intro paragraph with [safe link](https://example.com/docs), [blocked link](javascript:void(0)), [data link](data:text/html,hi), [vb link](vbscript:msgbox(1)), and ![bad img](javascript:alert(1)).",
		"",
		"| Name | Value |",
		"| :--- | ---: |",
		"| one | 1 |",
		"",
		"- [x] Completed item",
		"",
		`<input type="text" value="raw-input-marker">`,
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
		"raw-input-marker",
		"<script",
		"<svg",
		"<iframe",
		"<object",
		"<embed",
		"onclick=",
		"onmouseover=",
		"onerror=",
		"javascript:",
		"vbscript:",
		"data:text/html",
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
		`style="text-align: right"`,
		`<input checked="" disabled="" type="checkbox">`,
		`<pre class="dw-mermaid-src" hidden="">flowchart TD`,
		`data-action="zoom-in"`,
	} {
		if !strings.Contains(articleBody, want) {
			t.Errorf("article body missing expected safe HTML %q:\n%s", want, articleBody)
		}
	}

	if !strings.Contains(pageHTML, "<details><summary>Relevant source files</summary>") {
		t.Errorf("footer missing Relevant source files details/summary block")
	}
}

func TestRenderArticleMarkdownDoesNotBreakOutOfOpenAttribute(t *testing.T) {
	md := "<h1 id=\"\n\n- [x] item\n\n<div>\">Title</h1></div>\n"
	htmlOut, _, _, err := renderArticleMarkdown(md, nil, "", nil, nil, nil)
	if err != nil {
		t.Fatalf("renderArticleMarkdown error: %v", err)
	}
	if strings.Contains(htmlOut, `<input checked="" disabled="" type="checkbox">`) {
		t.Fatalf("post-sanitization splicing injected raw checkbox tag inside attribute:\n%s", htmlOut)
	}
}

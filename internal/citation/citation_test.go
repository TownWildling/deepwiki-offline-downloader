package citation

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParseMarkdownAllShapesAndExclusions(t *testing.T) {
	md := "# Overview\n\n" +
		"Range citation [lib/app.dart:10-25]() and single line [lib/constants.dart:4]().\n" +
		"Multi-range [src/api/client.go:27-35,46-58]().\n" +
		"File-level empty href [README.md]() and [Makefile]().\n" +
		"Short relative links [plugin.go](src/helpers/plugin.go#L20-L35) and [plugin.go](src/helpers/plugin.go#L20).\n" +
		"File-level relative link [lib/constants.dart](lib/constants.dart).\n" +
		"Excluded links: [Docs](https://example.com/docs), [HTTP](http://example.com), [Mail](mailto:a@b.com), [Section](#1.2), [Asset](../assets/diagram.png), [../assets/pic.png].\n" +
		"Inline code ignored: \x60[lib/ignored.dart:1-5]()\x60.\n\n" +
		"\x60\x60\x60dart\n" +
		"// Inside fenced code block:\n" +
		"// [ignored/fenced.dart:1-10]()\n" +
		"// [ignored.dart](lib/ignored.dart#L1-L2)\n" +
		"\x60\x60\x60\n\n" +
		"~~~markdown\n" +
		"[ignored/tilde.dart:3-4]()\n" +
		"~~~\n\n" +
		"After fence: [lib/final.dart:99]().\n"

	got := ParseMarkdown(md)
	want := []Citation{
		{
			Raw:       "[lib/app.dart:10-25]()",
			Label:     "lib/app.dart:10-25",
			Path:      "lib/app.dart",
			StartLine: 10,
			EndLine:   25,
			Kind:      KindRange,
		},
		{
			Raw:       "[lib/constants.dart:4]()",
			Label:     "lib/constants.dart:4",
			Path:      "lib/constants.dart",
			StartLine: 4,
			EndLine:   4,
			Kind:      KindRange,
		},
		{
			Raw:       "[src/api/client.go:27-35,46-58]()",
			Label:     "src/api/client.go:27-35",
			Path:      "src/api/client.go",
			StartLine: 27,
			EndLine:   35,
			Kind:      KindRange,
		},
		{
			Raw:       "[src/api/client.go:27-35,46-58]()",
			Label:     "src/api/client.go:46-58",
			Path:      "src/api/client.go",
			StartLine: 46,
			EndLine:   58,
			Kind:      KindRange,
		},
		{
			Raw:   "[README.md]()",
			Label: "README.md",
			Path:  "README.md",
			Kind:  KindFile,
		},
		{
			Raw:   "[Makefile]()",
			Label: "Makefile",
			Path:  "Makefile",
			Kind:  KindFile,
		},
		{
			Raw:       "[plugin.go](src/helpers/plugin.go#L20-L35)",
			Label:     "plugin.go",
			Path:      "src/helpers/plugin.go",
			StartLine: 20,
			EndLine:   35,
			Kind:      KindRange,
		},
		{
			Raw:       "[plugin.go](src/helpers/plugin.go#L20)",
			Label:     "plugin.go",
			Path:      "src/helpers/plugin.go",
			StartLine: 20,
			EndLine:   20,
			Kind:      KindRange,
		},
		{
			Raw:   "[lib/constants.dart](lib/constants.dart)",
			Label: "lib/constants.dart",
			Path:  "lib/constants.dart",
			Kind:  KindFile,
		},
		{
			Raw:       "[lib/final.dart:99]()",
			Label:     "lib/final.dart:99",
			Path:      "lib/final.dart",
			StartLine: 99,
			EndLine:   99,
			Kind:      KindRange,
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseMarkdown mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestRewriteMarkdownMultiRangeAndFences(t *testing.T) {
	md := "See [lib/a.dart:1-3,10-12]() and [lib/b.dart](lib/b.dart).\n\x60\x60\x60\n[lib/a.dart:1-3]()\n\x60\x60\x60\n"
	got := RewriteMarkdown(md, func(c Citation) string {
		if c.Kind == KindRange {
			return fmt.Sprintf("<%s:%d-%d>", c.Path, c.StartLine, c.EndLine)
		}
		return fmt.Sprintf("<%s>", c.Path)
	})
	want := "See <lib/a.dart:1-3> <lib/a.dart:10-12> and <lib/b.dart>.\n\x60\x60\x60\n[lib/a.dart:1-3]()\n\x60\x60\x60\n"
	if got != want {
		t.Fatalf("RewriteMarkdown =\n%q\nwant:\n%q", got, want)
	}
}

func TestCollectCitedFilesAndSnippets(t *testing.T) {
	articles := map[string]string{
		"1-overview": "[lib/z.dart:10-20]() [lib/a.dart:5]() [lib/a.dart](lib/a.dart)",
		"2-details":  "[lib/z.dart:10-20,30-35]() [a](lib/a.dart#L5) [README.md]()",
	}

	gotFiles := CollectCitedFiles(articles)
	wantFiles := []string{"README.md", "lib/a.dart", "lib/z.dart"}
	if !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatalf("CollectCitedFiles = %v, want %v", gotFiles, wantFiles)
	}

	gotSnippets := CollectSnippets(articles)
	wantSnippets := []SnippetKey{
		{Path: "lib/a.dart", StartLine: 5, EndLine: 5},
		{Path: "lib/z.dart", StartLine: 10, EndLine: 20},
		{Path: "lib/z.dart", StartLine: 30, EndLine: 35},
	}
	if !reflect.DeepEqual(gotSnippets, wantSnippets) {
		t.Fatalf("CollectSnippets = %v, want %v", gotSnippets, wantSnippets)
	}
}

func TestBareLineCitationsWithSourcesContext(t *testing.T) {
	md := "## Gates\n\n" +
		"| Gate | Line |\n" +
		"| --- | --- |\n" +
		"| No Draft PRs | [15]() |\n" +
		"| Peer Review | [17-18]() |\n\n" +
		"Sources: [pull_request_template.md:1-104]()\n\n" +
		"## Multi-Source\n\n" +
		"Ambiguous [10]() should not resolve.\n\n" +
		"Sources: [a.go:1-5](), [b.go:1-5]()\n"

	got := ParseMarkdown(md)
	want := []Citation{
		{
			Raw:       "[15]()",
			Label:     "15",
			Path:      "pull_request_template.md",
			StartLine: 15,
			EndLine:   15,
			Kind:      KindRange,
		},
		{
			Raw:       "[17-18]()",
			Label:     "17-18",
			Path:      "pull_request_template.md",
			StartLine: 17,
			EndLine:   18,
			Kind:      KindRange,
		},
		{
			Raw:       "[pull_request_template.md:1-104]()",
			Label:     "pull_request_template.md:1-104",
			Path:      "pull_request_template.md",
			StartLine: 1,
			EndLine:   104,
			Kind:      KindRange,
		},
		{
			Raw:       "[a.go:1-5]()",
			Label:     "a.go:1-5",
			Path:      "a.go",
			StartLine: 1,
			EndLine:   5,
			Kind:      KindRange,
		},
		{
			Raw:       "[b.go:1-5]()",
			Label:     "b.go:1-5",
			Path:      "b.go",
			StartLine: 1,
			EndLine:   5,
			Kind:      KindRange,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseMarkdown bare line context mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestExtractRelevantSourceFiles(t *testing.T) {
	md := "# Overview\n\n" +
		"<details>\n<summary>Relevant source files</summary>\n\n" +
		"- [a.go](a.go)\n\n</details>\n\n" +
		"## Intro\n\nBody text.\n"

	body, sources := ExtractRelevantSourceFiles(md)
	if strings.Contains(body, "Relevant source files") {
		t.Fatalf("expected Relevant source files removed from body, got:\n%s", body)
	}
	if !strings.Contains(body, "# Overview") || !strings.Contains(body, "Body text.") {
		t.Fatalf("body lost article content:\n%s", body)
	}
	if !strings.Contains(sources, "Relevant source files") || !strings.Contains(sources, "[a.go](a.go)") {
		t.Fatalf("unexpected extracted sources block:\n%s", sources)
	}

	// Unicode whose strings.ToLower changes UTF-8 byte length (e.g. İ U+0130) must not shift offsets.
	unicodeMD := "# İstanbul Overview\n\n<DETAILS>\n<SUMMARY>Relevant source files</SUMMARY>\n- [b.go](b.go)\n</DETAILS>\n\nAfter.\n"
	uBody, uSources := ExtractRelevantSourceFiles(unicodeMD)
	if !strings.Contains(uBody, "# İstanbul Overview") || !strings.Contains(uBody, "After.") || strings.Contains(uBody, "Relevant source files") {
		t.Fatalf("unicode body mismatch:\n%s", uBody)
	}
	if !strings.Contains(uSources, "[b.go](b.go)") {
		t.Fatalf("unicode sources mismatch:\n%s", uSources)
	}
}

func TestUnlinkedAndAlternativeCitationShapes(t *testing.T) {
	md := "## Overview\n\n" +
		"Table cell plain | Major Categories | 20+ | readme.md:93-121 |\n" +
		"Table cell backtick | Duplicate | `create-list.md:4` |\n" +
		"Bracketed without parens [src/vs/base/common/oauth.ts:15-99].\n" +
		"Inline code filename only `readme.md` should not link.\n" +
		"URL https://example.com:8080/path should not link.\n\n" +
		"**Sources**: readme.md:1-1191, contributing.md:1-31, license:1-121, High-level diagrams\n\n" +
		"Sources: `src/a.ts:10-20`, `.github/CODEOWNERS`\n\n" +
		"Sources: No authentication implementation files were included in the available excerpts.\n\n" +
		"## Multiline\n\n" +
		"Bare [15]() in multiline section.\n\n" +
		"Sources:\n" +
		"[pull_request_template.md:1-104]()\n"

	got := ParseMarkdown(md)
	want := []Citation{
		{
			Raw:       "readme.md:93-121",
			Label:     "readme.md:93-121",
			Path:      "readme.md",
			StartLine: 93,
			EndLine:   121,
			Kind:      KindRange,
		},
		{
			Raw:       "`create-list.md:4`",
			Label:     "create-list.md:4",
			Path:      "create-list.md",
			StartLine: 4,
			EndLine:   4,
			Kind:      KindRange,
		},
		{
			Raw:       "[src/vs/base/common/oauth.ts:15-99]",
			Label:     "src/vs/base/common/oauth.ts:15-99",
			Path:      "src/vs/base/common/oauth.ts",
			StartLine: 15,
			EndLine:   99,
			Kind:      KindRange,
		},
		{
			Raw:       "readme.md:1-1191",
			Label:     "readme.md:1-1191",
			Path:      "readme.md",
			StartLine: 1,
			EndLine:   1191,
			Kind:      KindRange,
		},
		{
			Raw:       "contributing.md:1-31",
			Label:     "contributing.md:1-31",
			Path:      "contributing.md",
			StartLine: 1,
			EndLine:   31,
			Kind:      KindRange,
		},
		{
			Raw:       "license:1-121",
			Label:     "license:1-121",
			Path:      "license",
			StartLine: 1,
			EndLine:   121,
			Kind:      KindRange,
		},
		{
			Raw:       "`src/a.ts:10-20`",
			Label:     "src/a.ts:10-20",
			Path:      "src/a.ts",
			StartLine: 10,
			EndLine:   20,
			Kind:      KindRange,
		},
		{
			Raw:   "`.github/CODEOWNERS`",
			Label: ".github/CODEOWNERS",
			Path:  ".github/CODEOWNERS",
			Kind:  KindFile,
		},
		{
			Raw:       "[15]()",
			Label:     "15",
			Path:      "pull_request_template.md",
			StartLine: 15,
			EndLine:   15,
			Kind:      KindRange,
		},
		{
			Raw:       "[pull_request_template.md:1-104]()",
			Label:     "pull_request_template.md:1-104",
			Path:      "pull_request_template.md",
			StartLine: 1,
			EndLine:   104,
			Kind:      KindRange,
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseMarkdown unlinked/alternative mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestCitationEdgeCasesRegression(t *testing.T) {
	t.Run("comma-joined plain citations without spaces", func(t *testing.T) {
		md := "**Sources**: readme.md:1-1191,contributing.md:1-31\n" +
			"Table: readme.md:93-121,High-level\n" +
			"Multi-range: a.ts:10-20,30-40\n"
		got := ParseMarkdown(md)
		want := []Citation{
			{Raw: "readme.md:1-1191", Label: "readme.md:1-1191", Path: "readme.md", StartLine: 1, EndLine: 1191, Kind: KindRange},
			{Raw: "contributing.md:1-31", Label: "contributing.md:1-31", Path: "contributing.md", StartLine: 1, EndLine: 31, Kind: KindRange},
			{Raw: "readme.md:93-121", Label: "readme.md:93-121", Path: "readme.md", StartLine: 93, EndLine: 121, Kind: KindRange},
			{Raw: "a.ts:10-20,30-40", Label: "a.ts:10-20", Path: "a.ts", StartLine: 10, EndLine: 20, Kind: KindRange},
			{Raw: "a.ts:10-20,30-40", Label: "a.ts:30-40", Path: "a.ts", StartLine: 30, EndLine: 40, Kind: KindRange},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
	})

	t.Run("sources line with inline citation plus continuation line", func(t *testing.T) {
		md := "## S\n\nSee [15]().\n\nSources: readme.md:1-10\nother.go:1-5\n"
		got := ParseMarkdown(md)
		want := []Citation{
			{Raw: "readme.md:1-10", Label: "readme.md:1-10", Path: "readme.md", StartLine: 1, EndLine: 10, Kind: KindRange},
			{Raw: "other.go:1-5", Label: "other.go:1-5", Path: "other.go", StartLine: 1, EndLine: 5, Kind: KindRange},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
	})

	t.Run("file-only backtick path on multiline sources continuation", func(t *testing.T) {
		md := "## S\n\nSee [15]().\n\nSources:\n`.github/CODEOWNERS`\n"
		got := ParseMarkdown(md)
		want := []Citation{
			{Raw: "[15]()", Label: "15", Path: ".github/CODEOWNERS", StartLine: 15, EndLine: 15, Kind: KindRange},
			{Raw: "`.github/CODEOWNERS`", Label: ".github/CODEOWNERS", Path: ".github/CODEOWNERS", Kind: KindFile},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
	})

	t.Run("prose line starting with Source: is not a sources closer", func(t *testing.T) {
		md := "## S\n\nSee [15]().\n\nSource: only `readme.md` is mentioned.\n"
		got := ParseMarkdown(md)
		if len(got) != 0 {
			t.Fatalf("expected no citations, got: %+v", got)
		}
	})

	t.Run("bare host:port and version strings are not citations", func(t *testing.T) {
		md := "Connect to api.service:443 or example.com:8080/health using go1.21:1-5 and Node.js:12.\n"
		got := ParseMarkdown(md)
		if len(got) != 0 {
			t.Fatalf("expected no citations, got: %+v", got)
		}
	})

	t.Run("scheme URLs including control-char obfuscation are excluded from citations", func(t *testing.T) {
		md := strings.Join([]string{
			"[js](javascript:alert(1))",
			"[obf](java\tscript:alert(1))",
			"[ent](java&#x0a;script:alert(1))",
			"[vbs](vbscript:msgbox(1))",
			"[data](data:text/html,hi)",
			"[file](file:///etc/passwd)",
			"[blob](blob:https://example.com/id)",
			"[custom](custom+scheme:path/file.go)",
			"[javascript:alert(1)]()",
		}, " ") + "\n"
		got := ParseMarkdown(md)
		if len(got) != 0 {
			t.Fatalf("expected no citations for scheme URLs, got: %+v", got)
		}
	})
}

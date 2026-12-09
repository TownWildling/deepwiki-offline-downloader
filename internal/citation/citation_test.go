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

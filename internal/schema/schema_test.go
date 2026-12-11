package schema

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sampleManifest() Manifest {
	return Manifest{
		SchemaVersion: 1,
		Owner:         "sindresorhus",
		Repo:          "awesome",
		Title:         "sindresorhus/awesome",
		DeepWikiURL:   "https://deepwiki.com/sindresorhus/awesome",
		GitHubURL:     "https://github.com/sindresorhus/awesome",
		CommitHash:    "c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90",
		ExtractedAt:   "2026-12-08T18:00:00Z",
		TOC: []TocNode{
			{
				ID:    "1",
				Title: "Overview",
				Slug:  "1-overview",
				File:  "articles/1-overview.md",
				Children: []TocNode{
					{
						ID:       "1.1",
						Title:    "Getting Started",
						Slug:     "1.1-getting-started",
						File:     "articles/1.1-getting-started.md",
						Children: []TocNode{},
					},
					{
						ID:    "1.2",
						Title: "Architecture",
						Slug:  "1.2-architecture",
						File:  "articles/1.2-architecture.md",
						Children: []TocNode{
							{
								ID:       "1.2.1",
								Title:    "State",
								Slug:     "1.2.1-state",
								File:     "articles/1.2.1-state.md",
								Children: []TocNode{},
							},
						},
					},
				},
			},
			{
				ID:       "2",
				Title:    "Data Layer",
				Slug:     "2-data-layer",
				File:     "articles/2-data-layer.md",
				Children: []TocNode{},
			},
		},
		Assets: []AssetEntry{
			{
				Path:        "assets/architecture.png",
				OriginalURL: "https://example.com/architecture.png",
				MimeType:    "image/png",
			},
		},
		Diagrams: []DiagramEntry{
			{
				ArticleSlug: "1-overview",
				Index:       1,
				Format:      "mermaid",
				File:        "diagrams/1-overview-1.mmd",
			},
		},
	}
}

func TestExpandPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"tilde only", "~", home},
		{"tilde with spaces and parens", "~/My Docs (2026)/deepwiki (v1)/archive.zip", filepath.Join(home, "My Docs (2026)/deepwiki (v1)/archive.zip")},
		{"relative path unchanged", "relative/path (1)/dir", "relative/path (1)/dir"},
		{"non-leading tilde unchanged", "/tmp/~user/file", "/tmp/~user/file"},
		{"tilde user prefix unchanged", "~other/file", "~other/file"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ExpandPath(tc.in)
			if err != nil {
				t.Fatalf("ExpandPath(%q) error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("ExpandPath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFlattenTOCAndIDToSlugMap(t *testing.T) {
	m := sampleManifest()
	flat := FlattenTOC(m.TOC)
	gotIDs := make([]string, len(flat))
	for i, n := range flat {
		gotIDs[i] = n.ID
	}
	wantIDs := []string{"1", "1.1", "1.2", "1.2.1", "2"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("FlattenTOC order = %v, want %v", gotIDs, wantIDs)
	}

	idMap := BuildIDToSlugMap(m.TOC)
	wantMap := map[string]string{
		"1":     "1-overview",
		"1.1":   "1.1-getting-started",
		"1.2":   "1.2-architecture",
		"1.2.1": "1.2.1-state",
		"2":     "2-data-layer",
	}
	if !reflect.DeepEqual(idMap, wantMap) {
		t.Fatalf("BuildIDToSlugMap = %v, want %v", idMap, wantMap)
	}
}

func TestManifestValidateRepoAndCommitAlphabets(t *testing.T) {
	invalidCases := []struct {
		name   string
		mutate func(*Manifest)
		errSub string
	}{
		{"owner with semicolon", func(m *Manifest) { m.Owner = "sindre;sorhus" }, "owner"},
		{"owner with slash", func(m *Manifest) { m.Owner = "sindre/sorhus" }, "owner"},
		{"owner with space", func(m *Manifest) { m.Owner = "sindre sorhus" }, "owner"},
		{"owner leading hyphen", func(m *Manifest) { m.Owner = "-sindresorhus" }, "owner"},
		{"owner trailing hyphen", func(m *Manifest) { m.Owner = "sindresorhus-" }, "owner"},
		{"repo with semicolon", func(m *Manifest) { m.Repo = "awesome;1" }, "repo"},
		{"repo with quote", func(m *Manifest) { m.Repo = "awesome'1" }, "repo"},
		{"repo with slash", func(m *Manifest) { m.Repo = "awesome/sub" }, "repo"},
		{"repo dot", func(m *Manifest) { m.Repo = "." }, "repo"},
		{"repo dotdot", func(m *Manifest) { m.Repo = ".." }, "repo"},
		{"commit non-hex", func(m *Manifest) { m.CommitHash = "main" }, "commit_hash"},
		{"commit with semicolon", func(m *Manifest) { m.CommitHash = "c4919d35;1" }, "commit_hash"},
		{"commit too short", func(m *Manifest) { m.CommitHash = "abc" }, "commit_hash"},
		{"commit too long", func(m *Manifest) { m.CommitHash = strings.Repeat("a", 65) }, "commit_hash"},
	}
	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			m := sampleManifest()
			tc.mutate(&m)
			err := m.Validate()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errSub)
			}
			if !strings.Contains(err.Error(), tc.errSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.errSub)
			}
		})
	}

	validCases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"dotted repo", func(m *Manifest) { m.Repo = ".github" }},
		{"repo with dot and dash", func(m *Manifest) { m.Repo = "awesome.js-1" }},
		{"owner with hyphen and underscore", func(m *Manifest) { m.Owner = "my-org_1" }},
		{"single-char owner and repo", func(m *Manifest) { m.Owner = "o"; m.Repo = "r" }},
		{"short hex commit", func(m *Manifest) { m.CommitHash = "c4919d3" }},
		{"sha256 hex commit", func(m *Manifest) { m.CommitHash = strings.Repeat("a1b2", 16) }},
	}
	for _, tc := range validCases {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			m := sampleManifest()
			tc.mutate(&m)
			if err := m.Validate(); err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}
}

func TestCleanRelRejectsTrailingDotSpaceSegments(t *testing.T) {
	invalid := []string{
		"assets/.. /escape.txt",
		"assets/..  /escape.txt",
		"assets/.. ./escape.txt",
		"assets/.. ../escape.txt",
		"assets/. /escape.txt",
		"assets/.  /escape.txt",
		"assets/. ./escape.txt",
		"assets/.. .",
		".. /escape.txt",
		"assets\\.. \\escape.txt",
		"diagrams/.. /1-overview-1.mmd",
	}
	for _, raw := range invalid {
		t.Run("reject_"+raw, func(t *testing.T) {
			if got, err := CleanRel(raw); err == nil {
				t.Fatalf("CleanRel(%q) = %q, want error", raw, got)
			}
		})
	}

	valid := []struct {
		in   string
		want string
	}{
		{"assets/app.js", "assets/app.js"},
		{"assets/foo..bar", "assets/foo..bar"},
		{"assets/foo..bar/baz.png", "assets/foo..bar/baz.png"},
		{"assets/.hidden", "assets/.hidden"},
		{"assets/..hidden", "assets/..hidden"},
		{"assets/.../escape.txt", "assets/.../escape.txt"},
		{"assets/..../escape.txt", "assets/..../escape.txt"},
		{"assets/   /escape.txt", "assets/   /escape.txt"},
		{"diagrams/1-overview-1.mmd", "diagrams/1-overview-1.mmd"},
	}
	for _, tc := range valid {
		t.Run("accept_"+tc.in, func(t *testing.T) {
			got, err := CleanRel(tc.in)
			if err != nil {
				t.Fatalf("CleanRel(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("CleanRel(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestURLSchemeAndIsSafeArticleURL(t *testing.T) {
	cases := []struct {
		raw        string
		wantScheme string
		wantHas    bool
		wantSafe   bool
	}{
		{"https://example.com/docs", "https", true, true},
		{"HTTP://example.com", "http", true, true},
		{"mailto:user@example.com", "mailto", true, true},
		{"../assets/arch.png", "", false, true},
		{"lib/main.go#L10", "", false, true},
		{"#section", "", false, true},
		{"?query=a:b", "", false, true},
		{"javascript:void(0)", "javascript", true, false},
		{"java\nscript:alert(1)", "javascript", true, false},
		{"java\tscript:alert(1)", "javascript", true, false},
		{"java&#x0a;script:alert(1)", "javascript", true, false},
		{"vbscript:msgbox(1)", "vbscript", true, false},
		{"data:text/html,<script>", "data", true, false},
		{"file:///etc/passwd", "file", true, false},
		{"", "", false, false},
		{"   \t\n ", "", false, false},
	}
	for _, tc := range cases {
		scheme, has := URLScheme(tc.raw)
		if scheme != tc.wantScheme || has != tc.wantHas {
			t.Errorf("URLScheme(%q) = (%q, %v), want (%q, %v)", tc.raw, scheme, has, tc.wantScheme, tc.wantHas)
		}
		if got := IsSafeArticleURL(tc.raw); got != tc.wantSafe {
			t.Errorf("IsSafeArticleURL(%q) = %v, want %v", tc.raw, got, tc.wantSafe)
		}
	}
}

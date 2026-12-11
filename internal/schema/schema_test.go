package schema

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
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

func sampleArchiveFiles(t *testing.T, m Manifest) map[string][]byte {
	t.Helper()
	manifestBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return map[string][]byte{
		"manifest.json":                  manifestBytes,
		"articles/1-overview.md":         []byte("# Overview\n\nHello world.\n"),
		"articles/1.1-getting-started.md": []byte("# Getting Started\n"),
		"articles/1.2-architecture.md":   []byte("# Architecture\n"),
		"articles/1.2.1-state.md":        []byte("# State\n"),
		"articles/2-data-layer.md":       []byte("# Data Layer\n"),
		"assets/architecture.png":        []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a},
		"diagrams/1-overview-1.mmd":      []byte("flowchart TD\n  A --> B\n"),
	}
}

func writeDirArchive(t *testing.T, root string, files map[string][]byte) {
	t.Helper()
	for rel, data := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func writeZipArchive(t *testing.T, zipPath, prefix string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip %s: %v", zipPath, err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for rel, data := range files {
		w, err := zw.Create(prefix + rel)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", rel, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("write zip entry %s: %v", rel, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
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

func TestLoadArchiveDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "archive dir (v1)")
	m := sampleManifest()
	files := sampleArchiveFiles(t, m)
	writeDirArchive(t, dir, files)

	arch, err := LoadArchive(context.Background(), dir)
	if err != nil {
		t.Fatalf("LoadArchive(context.Background(), dir) error: %v", err)
	}
	assertArchiveLoaded(t, arch, m)
}

func TestLoadArchiveZipAtRoot(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "awesome list (root).zip")
	m := sampleManifest()
	writeZipArchive(t, zipPath, "", sampleArchiveFiles(t, m))

	arch, err := LoadArchive(context.Background(), zipPath)
	if err != nil {
		t.Fatalf("LoadArchive(context.Background(), zip root) error: %v", err)
	}
	assertArchiveLoaded(t, arch, m)
}

func TestLoadArchiveZipWithWrapperDir(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "awesome list (wrapped).zip")
	m := sampleManifest()
	files := sampleArchiveFiles(t, m)
	writeZipArchive(t, zipPath, "awesome-archive/", files)

	arch, err := LoadArchive(context.Background(), zipPath)
	if err != nil {
		t.Fatalf("LoadArchive(context.Background(), zip wrapper) error: %v", err)
	}
	assertArchiveLoaded(t, arch, m)
}

func assertArchiveLoaded(t *testing.T, arch *Archive, want Manifest) {
	t.Helper()
	if arch.Manifest.Owner != want.Owner || arch.Manifest.Repo != want.Repo || arch.Manifest.CommitHash != want.CommitHash {
		t.Fatalf("unexpected manifest metadata: %+v", arch.Manifest)
	}
	if len(arch.Articles) != 5 {
		t.Fatalf("len(Articles) = %d, want 5", len(arch.Articles))
	}
	if !strings.Contains(arch.Articles["1-overview"], "Hello world.") {
		t.Fatalf("unexpected 1-overview content: %q", arch.Articles["1-overview"])
	}
	if got := arch.Assets["assets/architecture.png"]; len(got) != 6 {
		t.Fatalf("unexpected asset bytes: %v", got)
	}
	if got := arch.Diagrams["diagrams/1-overview-1.mmd"]; !strings.Contains(got, "flowchart TD") {
		t.Fatalf("unexpected diagram content: %q", got)
	}
}

func TestLoadArchiveValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m *Manifest, files map[string][]byte)
		errSub string
	}{
		{
			name: "wrong schema version",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.SchemaVersion = 2
			},
			errSub: "schema_version",
		},
		{
			name: "missing owner",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.Owner = ""
			},
			errSub: "owner",
		},
		{
			name: "missing repo",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.Repo = ""
			},
			errSub: "repo",
		},
		{
			name: "missing title",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.Title = ""
			},
			errSub: "title",
		},
		{
			name: "missing deepwiki_url",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.DeepWikiURL = ""
			},
			errSub: "deepwiki_url",
		},
		{
			name: "missing github_url",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.GitHubURL = ""
			},
			errSub: "github_url",
		},
		{
			name: "missing commit_hash",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.CommitHash = ""
			},
			errSub: "commit_hash",
		},
		{
			name: "empty toc",
			mutate: func(m *Manifest, _ map[string][]byte) {
				m.TOC = nil
			},
			errSub: "toc",
		},
		{
			name: "missing article file",
			mutate: func(_ *Manifest, files map[string][]byte) {
				delete(files, "articles/1.2.1-state.md")
			},
			errSub: "1.2.1-state.md",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := sampleManifest()
			files := sampleArchiveFiles(t, m)
			tc.mutate(&m, files)
			manifestBytes, err := json.Marshal(m)
			if err != nil {
				t.Fatalf("marshal manifest: %v", err)
			}
			files["manifest.json"] = manifestBytes

			dir := t.TempDir()
			writeDirArchive(t, dir, files)

			_, err = LoadArchive(context.Background(), dir)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errSub)
			}
			if !strings.Contains(err.Error(), tc.errSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.errSub)
			}
		})
	}
}

func TestLoadArchiveSanitizesUnsafeSlugs(t *testing.T) {
	m := sampleManifest()
	m.TOC = []TocNode{
		{
			ID:    "1.3",
			Title: "Getting Started: Development Environment",
			Slug:  "1.3-getting-started:-development-environment",
			File:  "articles/1.3-getting-started:-development-environment.md",
		},
		{
			ID:    "13.2",
			Title: "CLI Tunnel Client (Rust)",
			Slug:  "13.2-cli-tunnel-client-(rust)",
			File:  "articles/13.2-cli-tunnel-client-(rust).md",
		},
	}
	m.Assets = nil
	m.Diagrams = []DiagramEntry{
		{
			ArticleSlug: "1.3-getting-started:-development-environment",
			Index:       1,
			Format:      "mermaid",
			File:        "diagrams/1.3-getting-started:-development-environment-1.mmd",
		},
	}

	manifestBytes, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	files := map[string][]byte{
		"manifest.json":                                            manifestBytes,
		"articles/1.3-getting-started:-development-environment.md": []byte("# Dev Env\n"),
		"articles/13.2-cli-tunnel-client-(rust).md":                []byte("# Tunnel\n"),
	}

	zipPath := filepath.Join(t.TempDir(), "unsafe-slugs.zip")
	writeZipArchive(t, zipPath, "", files)

	arch, err := LoadArchive(context.Background(), zipPath)
	if err != nil {
		t.Fatalf("LoadArchive error: %v", err)
	}

	wantSlug1 := "1.3-getting-started-development-environment"
	wantSlug2 := "13.2-cli-tunnel-client-rust"
	if arch.Manifest.TOC[0].Slug != wantSlug1 {
		t.Fatalf("TOC[0].Slug = %q, want %q", arch.Manifest.TOC[0].Slug, wantSlug1)
	}
	if arch.Manifest.TOC[1].Slug != wantSlug2 {
		t.Fatalf("TOC[1].Slug = %q, want %q", arch.Manifest.TOC[1].Slug, wantSlug2)
	}
	if arch.Manifest.Diagrams[0].ArticleSlug != wantSlug1 {
		t.Fatalf("Diagrams[0].ArticleSlug = %q, want %q", arch.Manifest.Diagrams[0].ArticleSlug, wantSlug1)
	}
	if _, ok := arch.Articles[wantSlug1]; !ok {
		t.Fatalf("missing sanitized article key %q", wantSlug1)
	}
	if _, ok := arch.Articles[wantSlug2]; !ok {
		t.Fatalf("missing sanitized article key %q", wantSlug2)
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

func TestLoadArchiveSkipsDotSpaceAssetAndDiagramSegments(t *testing.T) {
	m := sampleManifest()
	files := sampleArchiveFiles(t, m)
	files["assets/app.js"] = []byte("console.log(1);\n")
	files["assets/foo..bar"] = []byte("ok")
	files["assets/.. /escape.txt"] = []byte("bad")
	files["assets/.. ./escape.txt"] = []byte("bad")
	files["diagrams/.. /escape.mmd"] = []byte("flowchart TD\n")

	t.Run("zip", func(t *testing.T) {
		zipPath := filepath.Join(t.TempDir(), "awesome.zip")
		writeZipArchive(t, zipPath, "", files)
		arch, err := LoadArchive(context.Background(), zipPath)
		if err != nil {
			t.Fatalf("LoadArchive(zip) error: %v", err)
		}
		for _, bad := range []string{"assets/.. /escape.txt", "assets/.. ./escape.txt"} {
			if _, ok := arch.Assets[bad]; ok {
				t.Fatalf("zip archive loaded unsafe asset %q", bad)
			}
		}
		if _, ok := arch.Diagrams["diagrams/.. /escape.mmd"]; ok {
			t.Fatalf("zip archive loaded unsafe diagram")
		}
		if _, ok := arch.Assets["assets/app.js"]; !ok {
			t.Fatalf("zip archive dropped legitimate asset assets/app.js")
		}
		if _, ok := arch.Assets["assets/foo..bar"]; !ok {
			t.Fatalf("zip archive dropped legitimate asset assets/foo..bar")
		}
	})

	t.Run("dir", func(t *testing.T) {
		dir := t.TempDir()
		writeDirArchive(t, dir, files)
		arch, err := LoadArchive(context.Background(), dir)
		if err != nil {
			t.Fatalf("LoadArchive(dir) error: %v", err)
		}
		for _, bad := range []string{"assets/.. /escape.txt", "assets/.. ./escape.txt"} {
			if _, ok := arch.Assets[bad]; ok {
				t.Fatalf("dir archive loaded unsafe asset %q", bad)
			}
		}
		if _, ok := arch.Diagrams["diagrams/.. /escape.mmd"]; ok {
			t.Fatalf("dir archive loaded unsafe diagram")
		}
		if _, ok := arch.Assets["assets/app.js"]; !ok {
			t.Fatalf("dir archive dropped legitimate asset assets/app.js")
		}
		if _, ok := arch.Assets["assets/foo..bar"]; !ok {
			t.Fatalf("dir archive dropped legitimate asset assets/foo..bar")
		}
	})
}

func TestLoadArchiveRejectsOversizedZipEntry(t *testing.T) {
	m := sampleManifest()
	files := sampleArchiveFiles(t, m)
	files["articles/1-overview.md"] = bytes.Repeat([]byte("a"), 32<<20+1)

	zipPath := filepath.Join(t.TempDir(), "oversized.zip")
	writeZipArchive(t, zipPath, "", files)

	_, err := LoadArchive(context.Background(), zipPath)
	if err == nil {
		t.Fatalf("LoadArchive(oversized zip) = nil error, want uncompressed size limit error")
	}
}

func TestLoadFromZipWithLimits(t *testing.T) {
	m := sampleManifest()
	files := sampleArchiveFiles(t, m)
	var exactTotal int64
	var maxFile int64
	for _, data := range files {
		n := int64(len(data))
		exactTotal += n
		if n > maxFile {
			maxFile = n
		}
	}

	zipPath := filepath.Join(t.TempDir(), "exact.zip")
	writeZipArchive(t, zipPath, "", files)

	t.Run("exact boundary without double-counting manifest assets", func(t *testing.T) {
		arch, err := loadFromZipWithLimits(context.Background(), zipPath, maxFile, exactTotal)
		if err != nil {
			t.Fatalf("loadFromZipWithLimits at exact limits failed: %v", err)
		}
		assertArchiveLoaded(t, arch, m)
	})

	t.Run("rejects archive exceeding total limit", func(t *testing.T) {
		_, err := loadFromZipWithLimits(context.Background(), zipPath, maxFile, exactTotal-1)
		if err == nil {
			t.Fatalf("expected error when archive exceeds total limit, got nil")
		}
		if !strings.Contains(err.Error(), "max total uncompressed size") {
			t.Fatalf("error = %q, want substring %q", err.Error(), "max total uncompressed size")
		}
	})

	t.Run("rejects entry with understated central-directory size", func(t *testing.T) {
		spoofFiles := sampleArchiveFiles(t, m)
		spoofFiles["articles/1-overview.md"] = bytes.Repeat([]byte("x"), 4096)
		spoofPath := filepath.Join(t.TempDir(), "spoofed.zip")
		writeZipArchive(t, spoofPath, "", spoofFiles)

		raw, err := os.ReadFile(spoofPath)
		if err != nil {
			t.Fatalf("read zip: %v", err)
		}
		patched := patchZipCentralDirUncompressedSize(t, raw, "articles/1-overview.md", 1)
		if err := os.WriteFile(spoofPath, patched, 0o644); err != nil {
			t.Fatalf("write patched zip: %v", err)
		}

		// Allow manifest.json and other small files, but cap each entry below 4096 bytes.
		_, err = loadFromZipWithLimits(context.Background(), spoofPath, 2048, 65536)
		if err == nil {
			t.Fatalf("expected error for understated entry size, got nil")
		}
		if !errors.Is(err, zip.ErrFormat) && !strings.Contains(err.Error(), "max uncompressed size") {
			t.Fatalf("error = %q, want zip.ErrFormat or size limit error", err.Error())
		}
	})
}

func patchZipCentralDirUncompressedSize(t *testing.T, raw []byte, entryName string, fakeSize uint32) []byte {
	t.Helper()
	out := append([]byte(nil), raw...)
	// Patch local file header (PK\x03\x04) so archive/zip's Open() header check passes.
	localSig := []byte{0x50, 0x4b, 0x03, 0x04}
	localPatched := false
	for i := 0; i+30 <= len(out); i++ {
		if !bytes.Equal(out[i:i+4], localSig) {
			continue
		}
		nameLen := int(binary.LittleEndian.Uint16(out[i+26 : i+28]))
		if i+30+nameLen <= len(out) && string(out[i+30:i+30+nameLen]) == entryName {
			binary.LittleEndian.PutUint32(out[i+22:i+26], fakeSize)
			localPatched = true
			break
		}
	}
	if !localPatched {
		t.Fatalf("local header entry %q not found", entryName)
	}
	// Patch central directory header (PK\x01\x02) so f.UncompressedSize64 understates the stream.
	centralSig := []byte{0x50, 0x4b, 0x01, 0x02}
	for i := 0; i+46 <= len(out); i++ {
		if !bytes.Equal(out[i:i+4], centralSig) {
			continue
		}
		nameLen := int(binary.LittleEndian.Uint16(out[i+28 : i+30]))
		if i+46+nameLen <= len(out) && string(out[i+46:i+46+nameLen]) == entryName {
			binary.LittleEndian.PutUint32(out[i+24:i+28], fakeSize)
			return out
		}
	}
	t.Fatalf("central directory entry %q not found", entryName)
	return nil
}

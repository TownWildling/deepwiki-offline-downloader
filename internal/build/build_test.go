package build

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

func TestWikiConfinesArchiveAssetsAndSkipsEmbeddedCollisions(t *testing.T) {
	archiveDir := t.TempDir()
	m := schema.Manifest{
		SchemaVersion: 1,
		Owner:         "sindresorhus",
		Repo:          "awesome",
		Title:         "sindresorhus/awesome",
		DeepWikiURL:   "https://deepwiki.com/sindresorhus/awesome",
		GitHubURL:     "https://github.com/sindresorhus/awesome",
		CommitHash:    "c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90",
		TOC: []schema.TocNode{
			{
				ID:       "1",
				Title:    "Overview",
				Slug:     "1-overview",
				File:     "articles/1-overview.md",
				Children: []schema.TocNode{},
			},
		},
		Assets: []schema.AssetEntry{
			{Path: "assets/arch.png"},
			{Path: "llms.txt"},
			{Path: "wiki/evil/index.html"},
			{Path: "assets/App.js"},
			{Path: "assets/app.js."},
			{Path: "assets/fonts"},
			{Path: "assets/licenses"},
		},
	}
	manifestBytes, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	files := map[string][]byte{
		"manifest.json":          manifestBytes,
		"articles/1-overview.md": []byte("# Overview\n\n![Arch](../assets/arch.png)\n"),
		"assets/arch.png":        []byte("PNGDATA"),
		"llms.txt":               []byte("HIJACKED_LLMS"),
		"wiki/evil/index.html":   []byte("<script>alert(1)</script>"),
		"assets/App.js":          []byte("HIJACKED_APP_JS"),
		"assets/app.js.":         []byte("HIJACKED_APP_DOT"),
		"assets/fonts":           []byte("COLLIDES_WITH_FONTS_DIR"),
		"assets/licenses":        []byte("COLLIDES_WITH_LICENSES_DIR"),
	}
	for rel, data := range files {
		full := filepath.Join(archiveDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	outDir := t.TempDir()
	res, err := Wiki(context.Background(), WikiOptions{
		ArchivePath: archiveDir,
		OutDir:      outDir,
		Single:      true,
		CacheMode:   codecache.ModeNone,
	})
	if err != nil {
		t.Fatalf("Wiki() failed: %v", err)
	}

	llms, err := os.ReadFile(filepath.Join(res.TargetDir, "llms.txt"))
	if err != nil {
		t.Fatalf("read llms.txt: %v", err)
	}
	if strings.Contains(string(llms), "HIJACKED_LLMS") {
		t.Errorf("archive manifest asset overwrote llms.txt")
	}

	if _, err := os.Stat(filepath.Join(res.TargetDir, "wiki", "evil", "index.html")); !os.IsNotExist(err) {
		t.Errorf("unprefixed archive asset wrote wiki/evil/index.html: %v", err)
	}

	for _, alias := range []string{"assets/App.js", "assets/app.js."} {
		if _, err := os.Stat(filepath.Join(res.TargetDir, filepath.FromSlash(alias))); !os.IsNotExist(err) {
			t.Errorf("colliding embedded asset alias %q was written to output dir", alias)
		}
	}

	appJS, err := os.ReadFile(filepath.Join(res.TargetDir, "assets", "app.js"))
	if err != nil {
		t.Fatalf("read assets/app.js: %v", err)
	}
	if strings.Contains(string(appJS), "HIJACKED") {
		t.Errorf("embedded assets/app.js was overwritten")
	}

	gotArch, err := os.ReadFile(filepath.Join(res.TargetDir, "assets", "arch.png"))
	if err != nil {
		t.Fatalf("read assets/arch.png: %v", err)
	}
	if string(gotArch) != "PNGDATA" {
		t.Errorf("assets/arch.png = %q, want PNGDATA", string(gotArch))
	}
}

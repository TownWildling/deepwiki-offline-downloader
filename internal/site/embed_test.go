package site

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"deepwiki-site/internal/highlight"
)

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
		"assets/fonts",
		"assets/fonts.",
		"assets/licenses",
		"assets/l\u0131censes",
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

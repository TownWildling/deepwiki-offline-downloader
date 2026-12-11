package site

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed assets
var embeddedAssets embed.FS

var (
	embeddedAssetPathsOnce sync.Once
	embeddedAssetPathSet   map[string]struct{}
	embeddedAssetPathErr   error
)

// embeddedAssetSet returns the lowercase slash-separated set of all file paths
// owned by embeddedAssets (e.g. "assets/app.js", "assets/style.css").
func embeddedAssetSet() (map[string]struct{}, error) {
	embeddedAssetPathsOnce.Do(func() {
		set := make(map[string]struct{})
		embeddedAssetPathErr = fs.WalkDir(embeddedAssets, "assets", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				set[strings.ToLower(p)] = struct{}{}
			}
			return nil
		})
		embeddedAssetPathSet = set
	})
	return embeddedAssetPathSet, embeddedAssetPathErr
}

// isEmbeddedAssetCollision reports whether an output-relative slash path under
// assets/ collides with an embedded asset file (exact match, case-insensitive
// match for Windows/macOS, or a path beneath an embedded file).
func isEmbeddedAssetCollision(rel string, reserved map[string]struct{}) bool {
	lower := strings.ToLower(rel)
	if _, ok := reserved[lower]; ok {
		return true
	}
	for p := range reserved {
		if strings.HasPrefix(lower, p+"/") {
			return true
		}
	}
	return false
}

func writeEmbeddedAssets(outDir, chromaCSS string, onlyFiles []string) error {
	writeOne := func(p string) error {
		data, err := embeddedAssets.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read embedded asset %s: %w", p, err)
		}
		if p == "assets/style.css" && chromaCSS != "" {
			combined := make([]byte, 0, len(data)+1+len(chromaCSS))
			combined = append(combined, data...)
			combined = append(combined, '\n')
			combined = append(combined, chromaCSS...)
			data = combined
		}
		dest := filepath.Join(outDir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("create asset dir %s: %w", dest, err)
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return fmt.Errorf("write asset %s: %w", dest, err)
		}
		return nil
	}

	if len(onlyFiles) > 0 {
		for _, p := range onlyFiles {
			if err := writeOne(p); err != nil {
				return err
			}
		}
		return nil
	}

	return fs.WalkDir(embeddedAssets, "assets", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(outDir, filepath.FromSlash(p)), 0o755)
		}
		return writeOne(p)
	})
}

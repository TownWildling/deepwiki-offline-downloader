package site

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed assets
var embeddedAssets embed.FS

func writeEmbeddedAssets(outDir, chromaCSS string) error {
	return fs.WalkDir(embeddedAssets, "assets", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dest := filepath.Join(outDir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		if p == "assets/style.css" && chromaCSS != "" {
			data, err := embeddedAssets.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read embedded asset %s: %w", p, err)
			}
			combined := make([]byte, 0, len(data)+1+len(chromaCSS))
			combined = append(combined, data...)
			combined = append(combined, '\n')
			combined = append(combined, chromaCSS...)
			if err := os.WriteFile(dest, combined, 0o644); err != nil {
				return fmt.Errorf("write asset %s: %w", dest, err)
			}
			return nil
		}
		f, err := embeddedAssets.Open(p)
		if err != nil {
			return fmt.Errorf("open embedded asset %s: %w", p, err)
		}
		defer f.Close()
		out, err := os.Create(dest)
		if err != nil {
			return fmt.Errorf("create asset %s: %w", dest, err)
		}
		if _, err := io.Copy(out, f); err != nil {
			_ = out.Close()
			return fmt.Errorf("write asset %s: %w", dest, err)
		}
		if err := out.Close(); err != nil {
			return fmt.Errorf("close asset %s: %w", dest, err)
		}
		return nil
	})
}

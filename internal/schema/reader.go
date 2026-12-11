package schema

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	// Cap uncompressed zip reads per entry (32 MiB) and per archive (256 MiB)
	// so real DeepWiki archives load while bounding decompression memory.
	maxZipEntryBytes int64 = 32 << 20
	maxZipTotalBytes int64 = 256 << 20
)

var errNotRegularFile = errors.New("not a regular file")

// LoadArchive reads and validates a DeepWiki archive from either a plain directory or a .zip file.
// Zip archives may store manifest.json at the root or inside a single top-level wrapper directory.
func LoadArchive(ctx context.Context, archivePath string) (*Archive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	expanded, err := ExpandPath(archivePath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(expanded)
	if err != nil {
		return nil, fmt.Errorf("stat archive %q: %w", expanded, err)
	}
	if info.IsDir() {
		return loadFromDir(ctx, expanded)
	}
	return loadFromZip(ctx, expanded)
}

func loadFromDir(ctx context.Context, root string) (*Archive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dirRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open archive dir %q: %w", root, err)
	}
	defer dirRoot.Close()

	manifestBytes, err := readRegularNoFollow(dirRoot, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}

	readFile := func(rel string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cleaned, err := CleanRel(rel)
		if err != nil {
			return nil, err
		}
		return readRegularNoFollow(dirRoot, cleaned)
	}

	arch, err := assembleArchive(ctx, manifestBytes, readFile)
	if err != nil {
		return nil, err
	}

	// Load all files present under assets/ and diagrams/.
	if err := walkDirSubtree(ctx, dirRoot, "assets", func(rel string, data []byte) {
		arch.Assets[rel] = data
	}); err != nil {
		return nil, err
	}
	if err := walkDirSubtree(ctx, dirRoot, "diagrams", func(rel string, data []byte) {
		arch.Diagrams[rel] = string(data)
	}); err != nil {
		return nil, err
	}

	return arch, nil
}

func readRegularNoFollow(dirRoot *os.Root, rel string) ([]byte, error) {
	parts := strings.Split(rel, "/")
	cur := ""
	var info os.FileInfo
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		var err error
		info, err = dirRoot.Lstat(filepath.FromSlash(cur))
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errNotRegularFile
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, errNotRegularFile
		}
	}
	if info == nil || !info.Mode().IsRegular() {
		return nil, errNotRegularFile
	}
	f, err := dirRoot.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(info, finfo) {
		return nil, errNotRegularFile
	}
	return io.ReadAll(f)
}

func walkDirSubtree(ctx context.Context, dirRoot *os.Root, subdir string, fn func(rel string, data []byte)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := dirRoot.Lstat(subdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", subdir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil
	}
	return fs.WalkDir(dirRoot.FS(), subdir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		cleaned, err := CleanRel(p)
		if err != nil {
			return nil
		}
		data, err := readRegularNoFollow(dirRoot, cleaned)
		if err != nil {
			if errors.Is(err, errNotRegularFile) {
				return nil
			}
			return fmt.Errorf("read %s: %w", cleaned, err)
		}
		fn(cleaned, data)
		return nil
	})
}

func loadFromZip(ctx context.Context, zipPath string) (*Archive, error) {
	return loadFromZipWithLimits(ctx, zipPath, maxZipEntryBytes, maxZipTotalBytes)
}

func loadFromZipWithLimits(ctx context.Context, zipPath string, maxEntryBytes, maxTotalBytes int64) (*Archive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("open zip archive %q: %w", zipPath, err)
	}
	defer zr.Close()

	prefix, err := findZipRootPrefix(zr.File)
	if err != nil {
		return nil, err
	}

	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		name := normalizeZipEntryName(f.Name)
		if name == "" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		if prefix != "" {
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			name = strings.TrimPrefix(name, prefix)
		}
		cleaned, err := CleanRel(name)
		if err != nil {
			continue
		}
		entries[cleaned] = f
	}

	var totalRead int64
	readZipEntry := func(f *zip.File) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		remaining := maxTotalBytes - totalRead
		if f.UncompressedSize64 > uint64(maxEntryBytes) {
			return nil, fmt.Errorf("zip entry %q exceeds max uncompressed size (%d bytes)", f.Name, maxEntryBytes)
		}
		if f.UncompressedSize64 > uint64(remaining) {
			return nil, fmt.Errorf("zip archive exceeds max total uncompressed size (%d bytes)", maxTotalBytes)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		limit := maxEntryBytes
		if remaining < limit {
			limit = remaining
		}
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxEntryBytes {
			return nil, fmt.Errorf("zip entry %q exceeds max uncompressed size (%d bytes)", f.Name, maxEntryBytes)
		}
		if int64(len(data)) > remaining {
			return nil, fmt.Errorf("zip archive exceeds max total uncompressed size (%d bytes)", maxTotalBytes)
		}
		totalRead += int64(len(data))
		return data, nil
	}

	manifestEntry, ok := entries["manifest.json"]
	if !ok {
		return nil, errors.New("zip archive missing manifest.json")
	}
	manifestBytes, err := readZipEntry(manifestEntry)
	if err != nil {
		return nil, fmt.Errorf("read manifest.json from zip: %w", err)
	}

	readFile := func(rel string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cleaned, err := CleanRel(rel)
		if err != nil {
			return nil, err
		}
		f, ok := entries[cleaned]
		if !ok {
			return nil, fmt.Errorf("%w: %s", os.ErrNotExist, cleaned)
		}
		return readZipEntry(f)
	}

	arch, err := assembleArchive(ctx, manifestBytes, readFile)
	if err != nil {
		return nil, err
	}

	for rel, f := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch {
		case strings.HasPrefix(rel, "assets/"):
			if _, loaded := arch.Assets[rel]; loaded {
				continue
			}
			data, err := readZipEntry(f)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("read asset %s: %w", rel, err)
			}
			arch.Assets[rel] = data
		case strings.HasPrefix(rel, "diagrams/"):
			if _, loaded := arch.Diagrams[rel]; loaded {
				continue
			}
			data, err := readZipEntry(f)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("read diagram %s: %w", rel, err)
			}
			arch.Diagrams[rel] = string(data)
		}
	}

	return arch, nil
}

func normalizeZipEntryName(name string) string {
	s := strings.ReplaceAll(name, "\\", "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	return path.Clean(s)
}

func findZipRootPrefix(files []*zip.File) (string, error) {
	var depthOnePrefixes []string
	for _, f := range files {
		if f.FileInfo().IsDir() {
			continue
		}
		name := normalizeZipEntryName(f.Name)
		if strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		if name == "manifest.json" {
			return "", nil
		}
		parts := strings.Split(name, "/")
		if len(parts) == 2 && parts[1] == "manifest.json" {
			depthOnePrefixes = append(depthOnePrefixes, parts[0]+"/")
		}
	}
	if len(depthOnePrefixes) == 1 {
		return depthOnePrefixes[0], nil
	}
	if len(depthOnePrefixes) > 1 {
		return "", fmt.Errorf("zip archive contains multiple top-level manifest.json files: %v", depthOnePrefixes)
	}
	return "", errors.New("zip archive missing manifest.json at root or top-level wrapper directory")
}

func assembleArchive(ctx context.Context, manifestBytes []byte, readFile func(rel string) ([]byte, error)) (*Archive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(manifestBytes, &m); err != nil {
		return nil, fmt.Errorf("parse manifest.json: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}

	arch := &Archive{
		Manifest: m,
		Articles: make(map[string]string),
		Assets:   make(map[string][]byte),
		Diagrams: make(map[string]string),
	}

	usedSlugs := make(map[string]bool)
	rawToSafe := make(map[string]string)
	var loadNodes func(nodes []TocNode) error
	loadNodes = func(nodes []TocNode) error {
		for i := range nodes {
			if err := ctx.Err(); err != nil {
				return err
			}
			node := &nodes[i]
			data, err := readFile(node.File)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("missing or unreadable article file %q for toc node %q: %w", node.File, node.Slug, err)
			}
			base := SanitizeSlug(node.Slug)
			safeSlug := base
			for n := 2; usedSlugs[safeSlug]; n++ {
				safeSlug = fmt.Sprintf("%s-%d", base, n)
			}
			usedSlugs[safeSlug] = true
			rawToSafe[node.Slug] = safeSlug
			node.Slug = safeSlug
			arch.Articles[safeSlug] = string(data)
			if len(node.Children) > 0 {
				if err := loadNodes(node.Children); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := loadNodes(arch.Manifest.TOC); err != nil {
		return nil, err
	}

	for i := range arch.Manifest.Diagrams {
		if safe, ok := rawToSafe[arch.Manifest.Diagrams[i].ArticleSlug]; ok {
			arch.Manifest.Diagrams[i].ArticleSlug = safe
		}
	}

	for _, asset := range m.Assets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cleaned, err := CleanRel(asset.Path)
		if err != nil {
			continue
		}
		if _, loaded := arch.Assets[cleaned]; loaded {
			continue
		}
		data, err := readFile(cleaned)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("read asset %s: %w", cleaned, err)
		}
		arch.Assets[cleaned] = data
	}

	for _, diag := range m.Diagrams {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cleaned, err := CleanRel(diag.File)
		if err != nil {
			continue
		}
		if _, loaded := arch.Diagrams[cleaned]; loaded {
			continue
		}
		data, err := readFile(cleaned)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("read diagram %s: %w", cleaned, err)
		}
		arch.Diagrams[cleaned] = string(data)
	}

	return arch, nil
}

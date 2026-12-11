package schema

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotRegularFile reports that a path component was a symlink or did not match
// the expected regular file or directory kind.
var ErrNotRegularFile = errors.New("not a regular file")

type openKind int

const (
	openDir openKind = iota
	openRegularFile
)

// NoFollowDir confines relative reads and walks under a root directory without
// following symlinks at any path component.
type NoFollowDir struct {
	file *os.File
	path string
}

// OpenNoFollowDir opens root as a directory handle for symlink-refusing reads.
func OpenNoFollowDir(root string) (*NoFollowDir, error) {
	f, err := openNoFollowRoot(root)
	if err != nil {
		return nil, err
	}
	return &NoFollowDir{file: f, path: root}, nil
}

// Close releases the underlying directory handle.
func (d *NoFollowDir) Close() error {
	if d == nil || d.file == nil {
		return nil
	}
	f := d.file
	d.file = nil
	return f.Close()
}

// OpenRegular opens a slash-separated relative path under d if every intermediate
// component is a real directory and the final component is a regular file.
func (d *NoFollowDir) OpenRegular(rel string) (*os.File, error) {
	parts, err := splitNoFollowRel(rel)
	if err != nil {
		return nil, err
	}
	cur := d
	for i := 0; i < len(parts)-1; i++ {
		next, err := cur.openChildDir(parts[i])
		if cur != d {
			_ = cur.Close()
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	f, err := openNoFollow(cur, parts[len(parts)-1], openRegularFile)
	if cur != d {
		_ = cur.Close()
	}
	return f, err
}

func (d *NoFollowDir) openChildDir(name string) (*NoFollowDir, error) {
	f, err := openNoFollow(d, name, openDir)
	if err != nil {
		return nil, err
	}
	return &NoFollowDir{file: f, path: filepath.Join(d.path, name)}, nil
}

func (d *NoFollowDir) readRegularFile(rel string) ([]byte, error) {
	f, err := d.OpenRegular(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (d *NoFollowDir) walkSubtree(ctx context.Context, subdir string, fn func(rel string, data []byte)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sub, err := d.openChildDir(subdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrNotRegularFile) {
			return nil
		}
		return fmt.Errorf("open %s: %w", subdir, err)
	}
	return walkNoFollowDir(ctx, sub, subdir, fn)
}

func walkNoFollowDir(ctx context.Context, dir *NoFollowDir, relPrefix string, fn func(rel string, data []byte)) error {
	defer dir.Close()

	entries, err := dir.file.ReadDir(-1)
	if err != nil {
		return fmt.Errorf("read dir %s: %w", relPrefix, err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		childRel := relPrefix + "/" + name
		typ := entry.Type()
		if typ&fs.ModeSymlink != 0 {
			continue
		}
		if entry.IsDir() {
			childDir, err := dir.openChildDir(name)
			if err != nil {
				if errors.Is(err, ErrNotRegularFile) || errors.Is(err, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("open %s: %w", childRel, err)
			}
			if err := walkNoFollowDir(ctx, childDir, childRel, fn); err != nil {
				return err
			}
			continue
		}
		if typ != 0 && !typ.IsRegular() {
			continue
		}
		cleaned, err := CleanRel(childRel)
		if err != nil {
			continue
		}
		f, err := openNoFollow(dir, name, openRegularFile)
		if err != nil {
			if errors.Is(err, ErrNotRegularFile) || errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("read %s: %w", cleaned, err)
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("read %s: %w", cleaned, err)
		}
		fn(cleaned, data)
	}
	return nil
}

func splitNoFollowRel(rel string) ([]string, error) {
	if rel == "" {
		return nil, ErrNotRegularFile
	}
	parts := strings.Split(rel, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, ErrNotRegularFile
		}
	}
	return parts, nil
}

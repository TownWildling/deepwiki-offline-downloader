package safefs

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

// ErrNotRegularFile reports that a path was invalid, traversed a symlink, or
// did not match the expected regular file or directory kind.
var ErrNotRegularFile = errors.New("not a regular file")

type openKind int

const (
	openDir openKind = iota
	openRegularFile
)

// Dir confines relative reads and walks under a root directory without
// following symlinks. On Linux every step uses FD-anchored openat with
// O_NOFOLLOW; on non-Linux Unix and Windows each open rejects symlinks and
// reparse points at the opened component.
type Dir struct {
	file *os.File
	path string
}

// OpenDir opens root as a directory handle for symlink-refusing reads.
func OpenDir(root string) (*Dir, error) {
	f, err := openRoot(root)
	if err != nil {
		return nil, err
	}
	return &Dir{file: f, path: root}, nil
}

// Close releases the underlying directory handle.
func (d *Dir) Close() error {
	if d == nil || d.file == nil {
		return nil
	}
	f := d.file
	d.file = nil
	return f.Close()
}

// OpenRegular opens a relative path under d after validating it with CleanRel,
// requiring every intermediate component to be a real directory and the final
// component to be a regular file.
func (d *Dir) OpenRegular(rel string) (*os.File, error) {
	cleaned, err := CleanRel(rel)
	if err != nil {
		return nil, ErrNotRegularFile
	}
	parts := strings.Split(cleaned, "/")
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
	f, err := cur.openChildRegular(parts[len(parts)-1])
	if cur != d {
		_ = cur.Close()
	}
	return f, err
}

// ReadRegularFile opens rel with OpenRegular and returns its bytes.
func (d *Dir) ReadRegularFile(rel string) ([]byte, error) {
	f, err := d.OpenRegular(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// WalkRegularFiles walks subdir under d without following symlinks and invokes
// fn for each regular file not skipped by skip. Missing or symlinked subdirs
// are ignored.
func (d *Dir) WalkRegularFiles(ctx context.Context, subdir string, skip func(rel string) bool, fn func(rel string, data []byte)) error {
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
	return walkDir(ctx, sub, subdir, skip, fn)
}

func (d *Dir) openChildDir(name string) (*Dir, error) {
	f, err := openChild(d, name, openDir)
	if err != nil {
		return nil, err
	}
	return &Dir{file: f, path: filepath.Join(d.path, name)}, nil
}

func (d *Dir) openChildRegular(name string) (*os.File, error) {
	f, err := openChild(d, name, openRegularFile)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, ErrNotRegularFile
	}
	return f, nil
}

func walkDir(ctx context.Context, dir *Dir, relPrefix string, skip func(rel string) bool, fn func(rel string, data []byte)) error {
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
			if err := walkDir(ctx, childDir, childRel, skip, fn); err != nil {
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
		if skip != nil && skip(cleaned) {
			continue
		}
		f, err := dir.openChildRegular(name)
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

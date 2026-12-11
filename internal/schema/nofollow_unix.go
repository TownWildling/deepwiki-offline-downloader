//go:build unix && !linux

package schema

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

type noFollowDir struct {
	root string
}

func openNoFollowDir(root string) (*noFollowDir, error) {
	f, err := os.OpenFile(root, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	return &noFollowDir{root: root}, nil
}

func (d *noFollowDir) Close() error {
	return nil
}

func (d *noFollowDir) readRegularFile(rel string) ([]byte, error) {
	parts, err := splitNoFollowRel(rel)
	if err != nil {
		return nil, err
	}
	cur := d.root
	for i := 0; i < len(parts)-1; i++ {
		cur = filepath.Join(cur, parts[i])
		dirFile, err := openDirNoFollowPath(cur)
		if err != nil {
			return nil, err
		}
		_ = dirFile.Close()
	}
	f, err := openRegularNoFollowPath(filepath.Join(cur, parts[len(parts)-1]))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (d *noFollowDir) walkSubtree(ctx context.Context, subdir string, fn func(rel string, data []byte)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dirFile, err := openDirNoFollowPath(filepath.Join(d.root, subdir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotRegularFile) {
			return nil
		}
		return fmt.Errorf("open %s: %w", subdir, err)
	}
	return walkNoFollowDirFile(ctx, dirFile, filepath.Join(d.root, subdir), subdir, fn)
}

func walkNoFollowDirFile(ctx context.Context, dirFile *os.File, fullDir, relPrefix string, fn func(rel string, data []byte)) error {
	defer dirFile.Close()

	entries, err := dirFile.ReadDir(-1)
	if err != nil {
		return fmt.Errorf("read dir %s: %w", relPrefix, err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		childFull := filepath.Join(fullDir, name)
		childRel := relPrefix + "/" + name
		typ := entry.Type()
		if typ&fs.ModeSymlink != 0 {
			continue
		}
		if entry.IsDir() {
			childDir, err := openDirNoFollowPath(childFull)
			if err != nil {
				if errors.Is(err, errNotRegularFile) || errors.Is(err, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("open %s: %w", childRel, err)
			}
			if err := walkNoFollowDirFile(ctx, childDir, childFull, childRel, fn); err != nil {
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
		f, err := openRegularNoFollowPath(childFull)
		if err != nil {
			if errors.Is(err, errNotRegularFile) || errors.Is(err, os.ErrNotExist) {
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

func isNoFollowUnixErr(err error) bool {
	return errors.Is(err, syscall.ELOOP) ||
		errors.Is(err, syscall.EMLINK) ||
		errors.Is(err, syscall.ENOTDIR) ||
		errors.Is(err, syscall.EISDIR)
}

func openDirNoFollowPath(fullPath string) (*os.File, error) {
	f, err := os.OpenFile(fullPath, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if isNoFollowUnixErr(err) {
			return nil, errNotRegularFile
		}
		return nil, err
	}
	return f, nil
}

func openRegularNoFollowPath(fullPath string) (*os.File, error) {
	f, err := os.OpenFile(fullPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if isNoFollowUnixErr(err) {
			return nil, errNotRegularFile
		}
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errNotRegularFile
	}
	return f, nil
}

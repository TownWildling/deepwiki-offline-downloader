//go:build windows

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
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &os.PathError{Op: "open", Path: root, Err: errors.New("not a directory")}
	}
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
		dirFile, err := openNoFollowWindows(cur, true)
		if err != nil {
			return nil, err
		}
		_ = dirFile.Close()
	}
	f, err := openNoFollowWindows(filepath.Join(cur, parts[len(parts)-1]), false)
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
	fullSubdir := filepath.Join(d.root, subdir)
	dirFile, err := openNoFollowWindows(fullSubdir, true)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotRegularFile) {
			return nil
		}
		return fmt.Errorf("open %s: %w", subdir, err)
	}
	return walkNoFollowWindowsDir(ctx, dirFile, fullSubdir, subdir, fn)
}

func walkNoFollowWindowsDir(ctx context.Context, dirFile *os.File, fullDir, relPrefix string, fn func(rel string, data []byte)) error {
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
			childDir, err := openNoFollowWindows(childFull, true)
			if err != nil {
				if errors.Is(err, errNotRegularFile) || errors.Is(err, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("open %s: %w", childRel, err)
			}
			if err := walkNoFollowWindowsDir(ctx, childDir, childFull, childRel, fn); err != nil {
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
		f, err := openNoFollowWindows(childFull, false)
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

func openNoFollowWindows(fullPath string, expectDir bool) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(fullPath)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: fullPath, Err: err}
	}
	flags := uint32(syscall.FILE_ATTRIBUTE_NORMAL | syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	if expectDir {
		flags = syscall.FILE_FLAG_BACKUP_SEMANTICS | syscall.FILE_FLAG_OPEN_REPARSE_POINT
	}
	h, err := syscall.CreateFile(
		p,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		flags,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: fullPath, Err: err}
	}
	var fi syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &fi); err != nil {
		_ = syscall.CloseHandle(h)
		return nil, &os.PathError{Op: "stat", Path: fullPath, Err: err}
	}
	if fi.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = syscall.CloseHandle(h)
		return nil, errNotRegularFile
	}
	isDir := fi.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
	if expectDir != isDir {
		_ = syscall.CloseHandle(h)
		return nil, errNotRegularFile
	}
	return os.NewFile(uintptr(h), fullPath), nil
}

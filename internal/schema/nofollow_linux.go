//go:build linux

package schema

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

type noFollowDir struct {
	fd   int
	name string
}

func openNoFollowDir(root string) (*noFollowDir, error) {
	fd, err := openRetry(root, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: root, Err: err}
	}
	return &noFollowDir{fd: fd, name: root}, nil
}

func (d *noFollowDir) Close() error {
	if d == nil || d.fd < 0 {
		return nil
	}
	fd := d.fd
	d.fd = -1
	return syscall.Close(fd)
}

func (d *noFollowDir) readRegularFile(rel string) ([]byte, error) {
	f, err := d.openRegular(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (d *noFollowDir) openRegular(rel string) (*os.File, error) {
	parts, err := splitNoFollowRel(rel)
	if err != nil {
		return nil, err
	}
	curFD := d.fd
	for i := 0; i < len(parts)-1; i++ {
		nextFD, err := openDirComponent(curFD, parts[i])
		if curFD != d.fd {
			_ = syscall.Close(curFD)
		}
		if err != nil {
			return nil, err
		}
		curFD = nextFD
	}
	f, err := openRegularAt(curFD, parts[len(parts)-1])
	if curFD != d.fd {
		_ = syscall.Close(curFD)
	}
	return f, err
}

func (d *noFollowDir) walkSubtree(ctx context.Context, subdir string, fn func(rel string, data []byte)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	subFD, err := openDirComponent(d.fd, subdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotRegularFile) {
			return nil
		}
		return fmt.Errorf("open %s: %w", subdir, err)
	}
	return walkNoFollowDirFD(ctx, subFD, subdir, fn)
}

func walkNoFollowDirFD(ctx context.Context, dirFD int, relPrefix string, fn func(rel string, data []byte)) error {
	dirFile := os.NewFile(uintptr(dirFD), relPrefix)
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
		childRel := relPrefix + "/" + name
		typ := entry.Type()
		if typ&fs.ModeSymlink != 0 {
			continue
		}
		if entry.IsDir() {
			childFD, err := openDirComponent(dirFD, name)
			if err != nil {
				if errors.Is(err, errNotRegularFile) || errors.Is(err, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("open %s: %w", childRel, err)
			}
			if err := walkNoFollowDirFD(ctx, childFD, childRel, fn); err != nil {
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
		f, err := openRegularAt(dirFD, name)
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

func openDirComponent(parentFD int, name string) (int, error) {
	fd, err := openatRetry(parentFD, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC)
	if err != nil {
		if err == syscall.ELOOP || err == syscall.ENOTDIR {
			return -1, errNotRegularFile
		}
		return -1, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return fd, nil
}

func openRegularAt(parentFD int, name string) (*os.File, error) {
	fd, err := openatRetry(parentFD, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK)
	if err != nil {
		if err == syscall.ELOOP || err == syscall.EISDIR || err == syscall.ENOTDIR {
			return nil, errNotRegularFile
		}
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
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

func openRetry(path string, flags int) (int, error) {
	for {
		fd, err := syscall.Open(path, flags, 0)
		if err == syscall.EINTR {
			continue
		}
		return fd, err
	}
}

func openatRetry(dirfd int, name string, flags int) (int, error) {
	for {
		fd, err := syscall.Openat(dirfd, name, flags, 0)
		if err == syscall.EINTR {
			continue
		}
		return fd, err
	}
}

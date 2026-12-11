//go:build unix && !linux

package schema

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func openNoFollowRoot(root string) (*os.File, error) {
	return os.OpenFile(root, os.O_RDONLY|syscall.O_DIRECTORY, 0)
}

func openNoFollow(parent *NoFollowDir, name string, kind openKind) (*os.File, error) {
	fullPath := filepath.Join(parent.path, name)
	flags := os.O_RDONLY | syscall.O_NOFOLLOW
	if kind == openDir {
		flags |= syscall.O_DIRECTORY
	} else {
		flags |= syscall.O_NONBLOCK
	}
	f, err := os.OpenFile(fullPath, flags, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) ||
			errors.Is(err, syscall.EMLINK) ||
			errors.Is(err, syscall.ENOTDIR) ||
			errors.Is(err, syscall.EISDIR) {
			return nil, ErrNotRegularFile
		}
		return nil, err
	}
	if kind == openRegularFile {
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		if !info.Mode().IsRegular() {
			_ = f.Close()
			return nil, ErrNotRegularFile
		}
	}
	return f, nil
}

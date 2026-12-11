//go:build unix && !linux

package safefs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func openRoot(root string) (*os.File, error) {
	return os.OpenFile(root, os.O_RDONLY|syscall.O_DIRECTORY, 0)
}

func openChild(parent *Dir, name string, kind openKind) (*os.File, error) {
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
	return f, nil
}

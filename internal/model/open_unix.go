//go:build unix

package model

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func isELOOP(err error) bool {
	for err != nil {
		if err == syscall.ELOOP {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func openRegularNoFollow(root *os.Root, rel string) (*os.File, error) {
	f, err := root.OpenFile(filepath.FromSlash(rel), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if isELOOP(err) || hasSymlinkComponent(root, rel) {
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

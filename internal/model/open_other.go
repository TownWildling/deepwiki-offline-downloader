//go:build !unix

package model

import (
	"os"
	"path/filepath"
)

func openRegularNoFollow(root *os.Root, rel string) (*os.File, error) {
	if hasSymlinkComponent(root, rel) {
		return nil, errNotRegularFile
	}
	nativeRel := filepath.FromSlash(rel)
	info, err := root.Lstat(nativeRel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegularFile
	}
	f, err := root.Open(nativeRel)
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, errNotRegularFile
	}
	return f, nil
}

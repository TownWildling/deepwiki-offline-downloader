//go:build windows

package schema

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func openNoFollowRoot(root string) (*os.File, error) {
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.IsDir() {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: root, Err: errors.New("not a directory")}
	}
	return f, nil
}

func openNoFollow(parent *NoFollowDir, name string, kind openKind) (*os.File, error) {
	fullPath := filepath.Join(parent.path, name)
	p, err := syscall.UTF16PtrFromString(fullPath)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: fullPath, Err: err}
	}
	expectDir := kind == openDir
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
		return nil, ErrNotRegularFile
	}
	isDir := fi.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
	if expectDir != isDir {
		_ = syscall.CloseHandle(h)
		return nil, ErrNotRegularFile
	}
	return os.NewFile(uintptr(h), fullPath), nil
}

//go:build linux

package schema

import (
	"os"
	"syscall"
)

func openNoFollowRoot(root string) (*os.File, error) {
	fd, err := openRetry(root, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: root, Err: err}
	}
	return os.NewFile(uintptr(fd), root), nil
}

func openNoFollow(parent *NoFollowDir, name string, kind openKind) (*os.File, error) {
	flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	if kind == openDir {
		flags |= syscall.O_DIRECTORY
	} else {
		flags |= syscall.O_NONBLOCK
	}
	raw, err := parent.file.SyscallConn()
	if err != nil {
		return nil, err
	}
	var (
		fd      int
		openErr error
	)
	if ctrlErr := raw.Control(func(dirFD uintptr) {
		fd, openErr = openatRetry(int(dirFD), name, flags)
	}); ctrlErr != nil {
		return nil, ctrlErr
	}
	if openErr != nil {
		if openErr == syscall.ELOOP || openErr == syscall.ENOTDIR || (kind == openRegularFile && openErr == syscall.EISDIR) {
			return nil, ErrNotRegularFile
		}
		return nil, &os.PathError{Op: "openat", Path: name, Err: openErr}
	}
	f := os.NewFile(uintptr(fd), name)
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

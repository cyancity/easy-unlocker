//go:build !windows

package cli

import (
	"errors"
	"os"
	"syscall"
)

func openRegularFileFlag(path string, flags int) (*os.File, os.FileInfo, error) {
	fd, err := syscall.Open(path, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, errors.New("path must not be a symlink")
		}
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, errors.New("path is not a regular file")
	}
	return file, info, nil
}

// OpenRegularFile opens a credential source read-only without following a final
// symlink and without blocking on FIFOs. The caller must close the file.
func OpenRegularFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_RDONLY|syscall.O_NONBLOCK)
}

func openRegularWriteFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_WRONLY)
}

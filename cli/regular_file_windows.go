//go:build windows

package cli

import (
	"errors"
	"os"
)

func openRegularFileFlag(path string, flags int) (*os.File, os.FileInfo, error) {
	if reparse, err := isWindowsReparsePoint(path); err != nil {
		return nil, nil, err
	} else if reparse {
		return nil, nil, errors.New("path must not be a reparse point")
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, nil, err
	}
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

// OpenRegularFile opens a credential source read-only after rejecting Windows
// reparse points, then verifies the opened handle is a regular file.
func OpenRegularFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_RDONLY)
}

func openRegularWriteFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_WRONLY)
}

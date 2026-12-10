//go:build !windows

package dotenv

import (
	"errors"
	"os"
	"syscall"
)

// openRegular opens path read-only without blocking: O_NONBLOCK keeps a FIFO
// with no writer from hanging the open, and the Stat right after rejects it.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errors.New("无法只读打开 .env 文件")
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, errNotRegular
	}
	return file, info, nil
}

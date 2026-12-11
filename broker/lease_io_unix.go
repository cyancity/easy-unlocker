//go:build !windows

package broker

import (
	"errors"
	"io"
	"os"
	"syscall"
)

const maxLeaseFileBytes = 16 << 20

// readRegularFileSafe 安全读取本地普通文件：拒绝符号链接、非阻塞防止 FIFO 卡死，并限制最大读取字节数。
func readRegularFileSafe(path string, maxBytes int64) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	f := os.NewFile(uintptr(fd), path)
	if f == nil {
		_ = syscall.Close(fd)
		return nil, errors.New("cannot wrap lease file descriptor")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("lease file is not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		clearBytes(raw)
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		clearBytes(raw)
		return nil, errors.New("lease file exceeds size limit")
	}
	return raw, nil
}

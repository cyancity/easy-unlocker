//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

var errNotRegularFile = errors.New("不是普通文件或为符号链接")

// openRegularNoFollow 以只读、不跟随符号链接、不阻塞（防 FIFO 挂起）的方式打开普通文件。
func openRegularNoFollow(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, errNotRegularFile
		}
		return nil, nil, errors.New("无法只读打开文件")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errNotRegularFile
	}
	return f, info, nil
}

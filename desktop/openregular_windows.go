//go:build windows

package main

import (
	"errors"
	"os"
)

var errNotRegularFile = errors.New("不是普通文件或为符号链接")

// openRegularNoFollow 在 Windows 上通过 Lstat 拒绝符号链接/非普通文件，打开后用句柄二次校验防替换。
func openRegularNoFollow(path string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, errors.New("无法只读打开文件")
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, nil, errNotRegularFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, errors.New("无法只读打开文件")
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, errNotRegularFile
	}
	return f, finfo, nil
}

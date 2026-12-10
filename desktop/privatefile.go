package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/cyancity/easy-unlocker/cli"
)

var hardenPrivateFileFn = cli.HardenPrivateFile

// writePrivateFile atomically writes data to path with private permissions (0600 on Unix,
// protected current-user NTFS ACL on Windows) applied before any bytes are written.
func writePrivateFile(path string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o600
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("无法创建配置目录")
	}
	tmp, err := os.CreateTemp(dir, ".eu-tmp-*")
	if err != nil {
		return errors.New("无法写临时文件")
	}
	name := tmp.Name()
	discard := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		discard()
		return errors.New("无法保护文件权限")
	}
	if err := hardenPrivateFileFn(name); err != nil {
		discard()
		return errors.New("无法保护文件权限")
	}
	if _, err := tmp.Write(data); err != nil {
		discard()
		return errors.New("无法写入文件")
	}
	if err := tmp.Sync(); err != nil {
		discard()
		return errors.New("无法持久化文件")
	}
	if perm != 0o600 {
		if err := tmp.Chmod(perm); err != nil {
			discard()
			return errors.New("无法保留文件权限")
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return errors.New("无法关闭文件")
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return errors.New("无法替换文件")
	}
	return nil
}

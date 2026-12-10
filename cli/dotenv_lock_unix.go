//go:build !windows

package cli

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func rejectSymlinkOrReparsePoint(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("目标路径不能是符号链接")
	}
	if info.IsDir() {
		return errors.New("目标路径不能是目录")
	}
	return nil
}

func lockDotEnvPath(targetPath string) (func(), error) {
	dir := filepath.Dir(targetPath)
	lockPath := filepath.Join(dir, "."+filepath.Base(targetPath)+".lock")
	if err := rejectSymlinkOrReparsePoint(lockPath); err != nil {
		return nil, errors.New("锁文件路径不安全（不能是符号链接或目录）")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, errors.New("无法打开 .env 锁文件")
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, errors.New("无法保护 .env 锁文件")
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, errors.New("无法锁定 .env 写入")
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, nil
}

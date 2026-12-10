//go:build windows

package cli

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func rejectSymlinkOrReparsePoint(path string) error {
	reparse, err := isWindowsReparsePoint(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return err
	}
	if reparse {
		return errors.New("目标路径不能是符号链接或重解析点")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("目标路径不能是符号链接或重解析点")
	}
	if info.IsDir() {
		return errors.New("目标路径不能是目录")
	}
	return nil
}

func readDotEnvNoFollow(path string) ([]byte, os.FileMode, error) {
	if err := rejectSymlinkOrReparsePoint(path); err != nil {
		return nil, 0, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, errors.New("无法读取现有 .env 文件")
	}
	return raw, 0o600, nil
}

func lockDotEnvPath(targetPath string) (func(), error) {
	dir := filepath.Dir(targetPath)
	lockPath := filepath.Join(dir, "."+filepath.Base(targetPath)+".lock")
	if err := rejectSymlinkOrReparsePoint(lockPath); err != nil {
		return nil, errors.New("锁文件路径不安全（不能是符号链接或重解析点）")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, errors.New("无法打开 .env 锁文件")
	}
	if err := hardenPrivateFile(lockPath); err != nil {
		_ = f.Close()
		return nil, errors.New("无法保护 .env 锁文件")
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, errors.New("无法锁定 .env 写入")
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}, nil
}

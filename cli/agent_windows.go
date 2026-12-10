//go:build windows

package cli

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	maxAgentSocketPathBytes = 107
	// Windows AF_UNIX sockets are stored on NTFS as reparse points with this tag.
	ioReparseTagAFUnix = 0x80000023
)

func isWindowsReparsePoint(path string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func isWindowsUnsafeSocketReparsePoint(path string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(ptr, &data)
	if err != nil {
		return false, err
	}
	_ = windows.FindClose(h)
	if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false, nil
	}
	return data.Reserved0 != ioReparseTagAFUnix, nil
}

func checkPrivateAgentDir(dir string) error {
	reparse, err := isWindowsReparsePoint(dir)
	if err != nil {
		return err
	}
	if reparse {
		return errors.New("agent directory must not be a reparse point")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("agent directory path is not a directory")
	}
	return checkConfigPrivate(dir, info)
}

func ensurePrivateAgentDir(dir string) error {
	_, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return mkErr
		}
		if hErr := hardenPrivateDir(dir); hErr != nil {
			return hErr
		}
		return checkPrivateAgentDir(dir)
	}
	if err != nil {
		return err
	}
	if err := checkPrivateAgentDir(dir); err != nil {
		return err
	}
	if err := hardenPrivateDir(dir); err != nil {
		return err
	}
	return checkPrivateAgentDir(dir)
}

func verifyAgentSocketPath(sockPath string) error {
	if err := checkPrivateAgentDir(filepath.Dir(sockPath)); err != nil {
		return err
	}
	info, err := os.Stat(sockPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	unsafeReparse, err := isWindowsUnsafeSocketReparsePoint(sockPath)
	if err != nil {
		return err
	}
	if unsafeReparse {
		return errors.New("agent socket must not be a reparse point")
	}
	return checkConfigPrivate(sockPath, info)
}

func hardenAgentSocket(sockPath string) error {
	if err := hardenPrivateFile(sockPath); err != nil {
		return err
	}
	info, err := os.Stat(sockPath)
	if err != nil {
		return err
	}
	return checkConfigPrivate(sockPath, info)
}

func lockAgentStart(dir string) (func(), error) {
	lockPath := filepath.Join(dir, "agent.lock")
	if reparse, err := isWindowsReparsePoint(lockPath); err == nil && reparse {
		return nil, errors.New("agent lock path must not be a reparse point")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = hardenPrivateFile(lockPath)
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}, nil
}

func verifyAgentPeer(_ net.Conn) error {
	return nil
}

func detachAgentSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}

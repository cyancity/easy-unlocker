//go:build !windows

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func checkPrivateAgentDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("agent directory must not be a symlink")
	}
	if !info.IsDir() {
		return errors.New("agent directory path is not a directory")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot verify agent directory owner")
	}
	if st.Uid != uint32(os.Getuid()) {
		return errors.New("agent directory owner uid mismatch")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return errors.New("agent directory is not private")
	}
	return nil
}

func ensurePrivateAgentDir(dir string) error {
	_, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return mkErr
		}
		if chmodErr := os.Chmod(dir, 0o700); chmodErr != nil {
			return chmodErr
		}
	} else if err != nil {
		return err
	}
	return checkPrivateAgentDir(dir)
}

func verifyAgentSocketPath(sockPath string) error {
	if err := checkPrivateAgentDir(filepath.Dir(sockPath)); err != nil {
		return err
	}
	info, err := os.Lstat(sockPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("agent socket must not be a symlink")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot verify agent socket owner")
	}
	if st.Uid != uint32(os.Getuid()) {
		return errors.New("agent socket owner uid mismatch")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return errors.New("agent socket is not private")
	}
	return nil
}

func hardenAgentSocket(sockPath string) error {
	if err := os.Chmod(sockPath, 0o600); err != nil {
		return err
	}
	return verifyAgentSocketPath(sockPath)
}

func lockAgentStart(dir string) (func(), error) {
	lockPath := filepath.Join(dir, "agent.lock")
	if info, err := os.Lstat(lockPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("agent lock path must not be a symlink")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, nil
}

func detachAgentSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func isAgentNotRunningDialErr(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}

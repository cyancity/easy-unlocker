//go:build !linux && !windows

package cli

import (
	"errors"
	"net"
	"os"
	"syscall"
)

func ensurePrivateAgentDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("agent directory path is not a directory")
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return errors.New("agent directory is not private")
		}
		info, err = os.Stat(dir)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			return errors.New("agent directory is not private")
		}
	}
	return nil
}

func hardenAgentSocket(sockPath string) error {
	return os.Chmod(sockPath, 0o600)
}

func verifyAgentPeer(_ net.Conn) error {
	return nil
}

func detachAgentSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

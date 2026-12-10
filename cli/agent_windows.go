//go:build windows

package cli

import (
	"errors"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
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
	if err := hardenPrivateFile(dir); err != nil {
		return err
	}
	return checkConfigPrivate(dir, info)
}

func hardenAgentSocket(sockPath string) error {
	return hardenPrivateFile(sockPath)
}

func verifyAgentPeer(_ net.Conn) error {
	return nil
}

func detachAgentSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}

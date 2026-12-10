//go:build linux

package cli

import (
	"errors"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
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

func verifyAgentPeer(conn net.Conn) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("non-unix connection")
	}
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		return err
	}
	var peerErr error
	err = rawConn.Control(func(fd uintptr) {
		cred, cerr := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if cerr != nil {
			peerErr = cerr
			return
		}
		if cred.Uid != uint32(os.Getuid()) {
			peerErr = errors.New("peer uid mismatch")
		}
	})
	if err != nil {
		return err
	}
	return peerErr
}

func detachAgentSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

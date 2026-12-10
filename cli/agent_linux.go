//go:build linux

package cli

import (
	"errors"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

const maxAgentSocketPathBytes = 107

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

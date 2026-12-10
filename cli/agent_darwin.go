//go:build darwin

package cli

import (
	"errors"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

const maxAgentSocketPathBytes = 103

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
		cred, cerr := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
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

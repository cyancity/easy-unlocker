//go:build !linux && !darwin && !windows

package cli

import (
	"errors"
	"net"
)

func verifyAgentPeer(_ net.Conn) error {
	return errors.New("peer credential verification unsupported on this platform")
}

//go:build windows

package cli

import (
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	maxAgentSocketPathBytes = 107
	// SIO_AF_UNIX_GETPEERPID = _WSAIOR(IOC_VENDOR, 256) from Windows SDK <afunix.h>.
	sioAFUnixGetPeerPID = 0x58000100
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
	// On Windows, AF_UNIX sockets use IO_REPARSE_TAG_AF_UNIX which Go's os.Lstat maps strictly to os.ModeSocket,
	// whereas symlinks/junctions map to ModeSymlink/ModeIrregular/ModeDir.
	info, err := os.Lstat(sockPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeType != os.ModeSocket {
		return errors.New("agent socket path is not a unix socket")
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

func verifyAgentPeer(conn net.Conn) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("non-unix connection")
	}
	pid, err := queryWindowsUnixPeerPID(unixConn)
	if err != nil {
		return fmt.Errorf("windows peer pid lookup failed: %w", err)
	}
	return verifyWindowsPeerPID(pid)
}

func queryWindowsUnixPeerPID(unixConn *net.UnixConn) (uint32, error) {
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var peerPID uint32
	var ctlErr error
	err = rawConn.Control(func(fd uintptr) {
		var pid32 uint32
		var bytes32 uint32
		werr := windows.WSAIoctl(
			windows.Handle(fd),
			sioAFUnixGetPeerPID,
			nil,
			0,
			(*byte)(unsafe.Pointer(&pid32)),
			uint32(unsafe.Sizeof(pid32)),
			&bytes32,
			nil,
			0,
		)
		if werr == nil && pid32 != 0 && (bytes32 == 0 || bytes32 == uint32(unsafe.Sizeof(pid32))) {
			peerPID = pid32
			return
		}
		var pidPtr uintptr
		var bytesPtr uint32
		werrPtr := windows.WSAIoctl(
			windows.Handle(fd),
			sioAFUnixGetPeerPID,
			nil,
			0,
			(*byte)(unsafe.Pointer(&pidPtr)),
			uint32(unsafe.Sizeof(pidPtr)),
			&bytesPtr,
			nil,
			0,
		)
		if werrPtr == nil && pidPtr > 0 && pidPtr <= math.MaxUint32 && (bytesPtr == 0 || bytesPtr == uint32(unsafe.Sizeof(pid32)) || bytesPtr == uint32(unsafe.Sizeof(pidPtr))) {
			peerPID = uint32(pidPtr)
			return
		}
		ctlErr = fmt.Errorf("WSAIoctl(SIO_AF_UNIX_GETPEERPID) failed (u32: err=%v pid=%d bytes=%d; ptr: err=%v pid=%d bytes=%d)", werr, pid32, bytes32, werrPtr, pidPtr, bytesPtr)
	})
	if err != nil {
		return 0, err
	}
	if ctlErr != nil {
		return 0, ctlErr
	}
	return peerPID, nil
}

func verifyWindowsPeerPID(pid uint32) error {
	if pid == 0 {
		return errors.New("invalid peer pid")
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("cannot open peer process: %w", err)
	}
	defer func() { _ = windows.CloseHandle(hProc) }()

	var tok windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("cannot open peer process token: %w", err)
	}
	defer func() { _ = tok.Close() }()

	peerUser, err := tok.GetTokenUser()
	if err != nil || peerUser == nil || peerUser.User.Sid == nil {
		return errors.New("cannot read peer token user SID")
	}
	selfSID, err := currentUserSID()
	if err != nil {
		return err
	}
	if !peerUser.User.Sid.Equals(selfSID) {
		return errors.New("peer user SID mismatch")
	}
	return nil
}

func detachAgentSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}

func isAgentNotRunningDialErr(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, windows.WSAECONNREFUSED)
}

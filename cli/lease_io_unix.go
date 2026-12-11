//go:build !windows

package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const maxLeaseStoreFileBytes = 4 << 20

func checkPrivateLeaseDir(dir string, create bool) error {
	if create {
		return ensurePrivateAgentDir(dir)
	}
	err := checkPrivateAgentDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	return err
}

func readPrivateNoFollow(path string) ([]byte, error) {
	if err := checkPrivateAgentDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("private lease file must not be a symlink")
		}
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("private lease file must be a regular file")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) {
		return nil, errors.New("private lease file owner mismatch")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("private lease file is not private")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLeaseStoreFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLeaseStoreFileBytes {
		return nil, errors.New("private lease file exceeds size limit")
	}
	return data, nil
}

func writePrivateAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivateAgentDir(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("private lease target must not be a symlink")
	}
	tmp, err := os.CreateTemp(dir, ".easyget-lease-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	removeTmp := true
	defer func() {
		_ = tmp.Close()
		if removeTmp {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := atomicReplaceFile(tmpName, path); err != nil {
		return err
	}
	removeTmp = false
	return nil
}

func lockLeaseStore(dir string) (func(), error) {
	if err := ensurePrivateAgentDir(dir); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, "leases.lock")
	if info, err := os.Lstat(lockPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("lease lock path must not be a symlink")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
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

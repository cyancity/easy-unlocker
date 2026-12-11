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

func checkLeaseDirNotSymlink(dir string) error {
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
	return nil
}

func readPrivateNoFollow(path string) ([]byte, error) {
	dir := filepath.Dir(path)
	// Always reject a symlink parent directory even when target file does not exist.
	if err := checkLeaseDirNotSymlink(dir); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("private lease file must not be a symlink")
		}
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()

	// Target file actually exists: strictly enforce private 0700 dir + owner + 0600 file.
	if err := checkPrivateLeaseDir(dir, false); err != nil {
		return nil, err
	}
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
	fd, err := syscall.Open(lockPath, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("lease lock path must not be a symlink")
		}
		return nil, err
	}
	f := os.NewFile(uintptr(fd), lockPath)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.New("lease lock path must be a regular file")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) {
		_ = f.Close()
		return nil, errors.New("lease lock owner mismatch")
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

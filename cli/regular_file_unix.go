//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func openParentDirNoFollow(path string) (int, string, error) {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return -1, "", errors.New("parent directory must not be a symlink")
		}
		return -1, "", err
	}
	return fd, base, nil
}

func openRegularFileFlag(path string, flags int) (*os.File, os.FileInfo, error) {
	dirFD, base, err := openParentDirNoFollow(path)
	if err != nil {
		return nil, nil, err
	}
	defer unix.Close(dirFD)
	fd, err := unix.Openat(dirFD, base, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, errors.New("path must not be a symlink")
		}
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, errors.New("path is not a regular file")
	}
	return file, info, nil
}

func statRegularFile(file *os.File) (unix.Stat_t, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return unix.Stat_t{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return unix.Stat_t{}, errors.New("path is not a regular file")
	}
	return st, nil
}

func regularFileLocationFromStat(st unix.Stat_t) string {
	return fmt.Sprintf("%x:%x", uint64(st.Dev), uint64(st.Ino))
}

func regularFileIdentityFromStat(st unix.Stat_t) string {
	return fmt.Sprintf("%x:%x:%x:%x", uint64(st.Dev), uint64(st.Ino), uint64(st.Ctim.Sec), uint64(st.Ctim.Nsec))
}

func regularFileLinkCount(file *os.File) (uint64, error) {
	st, err := statRegularFile(file)
	if err != nil {
		return 0, err
	}
	return uint64(st.Nlink), nil
}

// RegularFileIdentity returns the Unix (dev, ino, ctime) identity used to detect replacement or modification.
func RegularFileIdentity(file *os.File) (string, error) {
	st, err := statRegularFile(file)
	if err != nil {
		return "", err
	}
	return regularFileIdentityFromStat(st), nil
}

// OpenRegularFile opens a credential source read-only without following a final
// symlink and without blocking on FIFOs. The caller must close the file.
func OpenRegularFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_RDONLY|syscall.O_NONBLOCK)
}

func openRegularWriteFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_WRONLY|syscall.O_NONBLOCK)
}

// SecureDeleteVerifiedFile verifies that path still names the originally read file,
// compares its bytes, refuses hard-linked files, then overwrites and unlinks it using
// one open file handle plus parent-dir-relative unlinkat. It never follows a symlinked
// final parent directory or final path component.
func SecureDeleteVerifiedFile(path string, original *os.File, expectedIdentity string, expected []byte) error {
	if original == nil {
		return errors.New("missing original file handle")
	}
	if expectedIdentity == "" {
		return errors.New("missing original file identity")
	}
	originalSt, err := statRegularFile(original)
	if err != nil {
		return errors.New("cannot stat original source handle")
	}
	if regularFileIdentityFromStat(originalSt) != expectedIdentity {
		return errors.New("source file changed while waiting, not deleting")
	}
	if len(expected) == 0 {
		return errors.New("missing original file contents")
	}
	dirFD, base, err := openParentDirNoFollow(path)
	if err != nil {
		return err
	}
	defer unix.Close(dirFD)
	fd, err := unix.Openat(dirFD, base, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return errors.New("path must not be a symlink")
		}
		return err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	st, err := statRegularFile(file)
	if err != nil {
		return err
	}
	if regularFileIdentityFromStat(st) != expectedIdentity {
		return errors.New("source file was replaced while waiting, not deleting")
	}
	if st.Nlink != 1 {
		return errors.New("source file has other hard links; refusing to overwrite shared contents")
	}
	if st.Size != int64(len(expected)) {
		return errors.New("source file changed while waiting, not deleting")
	}
	current := make([]byte, len(expected))
	if len(current) > 0 {
		if _, err := file.ReadAt(current, 0); err != nil {
			ClearBytes(current)
			return errors.New("cannot re-read source file before deletion")
		}
	}
	if !bytes.Equal(current, expected) {
		ClearBytes(current)
		return errors.New("source file changed while waiting, not deleting")
	}
	ClearBytes(current)
	if err := overwriteFileWithZeros(file, int64(len(expected))); err != nil {
		return err
	}
	var before unix.Stat_t
	if err := unix.Fstatat(dirFD, base, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return errors.New("cannot verify source directory entry before unlink")
	}
	if regularFileLocationFromStat(before) != regularFileLocationFromStat(st) {
		return errors.New("source file was replaced while deleting, not unlinking")
	}
	if err := unix.Unlinkat(dirFD, base, 0); err != nil {
		return err
	}
	_ = original.Close()
	return nil
}

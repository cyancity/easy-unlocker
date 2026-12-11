//go:build windows

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func windowsShareAll() uint32 {
	return windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
}

func openWindowsRegularFile(path string, access uint32) (*os.File, windows.ByHandleFileInformation, error) {
	parent := filepath.Dir(filepath.Clean(path))
	if reparse, err := isWindowsReparsePoint(parent); err == nil && reparse {
		return nil, windows.ByHandleFileInformation{}, errors.New("parent directory must not be a reparse point")
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, windows.ByHandleFileInformation{}, err
	}
	handle, err := windows.CreateFile(
		name,
		access,
		windowsShareAll(),
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, windows.ByHandleFileInformation{}, err
	}
	file := os.NewFile(uintptr(handle), path)
	fileType, err := windows.GetFileType(handle)
	if err != nil {
		_ = file.Close()
		return nil, windows.ByHandleFileInformation{}, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = file.Close()
		return nil, windows.ByHandleFileInformation{}, err
	}
	if fileType != windows.FILE_TYPE_DISK || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = file.Close()
		return nil, windows.ByHandleFileInformation{}, errors.New("path is not a regular file")
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = file.Close()
		return nil, windows.ByHandleFileInformation{}, errors.New("path must not be a reparse point")
	}
	return file, info, nil
}

func windowsFileIdentity(info windows.ByHandleFileInformation) string {
	return fmt.Sprintf("%x:%x%x:%x%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime)
}

func windowsFileInfoSize(info windows.ByHandleFileInformation) int64 {
	return int64(uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow))
}

func openRegularFileFlag(path string, flags int) (*os.File, os.FileInfo, error) {
	access := uint32(windows.GENERIC_READ)
	if flags&os.O_WRONLY != 0 || flags&os.O_RDWR != 0 {
		access = windows.GENERIC_WRITE
		if flags&os.O_RDWR != 0 {
			access |= windows.GENERIC_READ
		}
	}
	file, _, err := openWindowsRegularFile(path, access)
	if err != nil {
		return nil, nil, err
	}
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

func regularFileLinkCount(file *os.File) (uint64, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return 0, err
	}
	return uint64(info.NumberOfLinks), nil
}

// RegularFileIdentity returns the NTFS volume/file-index/creation-time identity used to detect path replacement.
func RegularFileIdentity(file *os.File) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return "", err
	}
	return windowsFileIdentity(info), nil
}

// OpenRegularFile opens a credential source read-only with FILE_FLAG_OPEN_REPARSE_POINT,
// then verifies the opened handle is a non-reparse regular disk file.
func OpenRegularFile(path string) (*os.File, os.FileInfo, error) {
	return openRegularFileFlag(path, os.O_RDONLY)
}

func openRegularWriteFile(path string) (*os.File, os.FileInfo, error) {
	file, _, err := openWindowsRegularFile(path, windows.GENERIC_WRITE|windows.DELETE)
	if err != nil {
		return nil, nil, err
	}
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

// SecureDeleteVerifiedFile verifies path identity and bytes on one NTFS handle, refuses
// hard-linked files, zeroes that handle, and marks deletion on the same handle. Opening
// with DELETE access up front fail-closed before overwriting when another process holds
// the file open without delete sharing.
func SecureDeleteVerifiedFile(path string, original *os.File, expectedIdentity string, expected []byte) error {
	if original == nil {
		return errors.New("missing original file handle")
	}
	if expectedIdentity == "" {
		return errors.New("missing original file identity")
	}
	originalIdentity, err := RegularFileIdentity(original)
	if err != nil {
		return errors.New("cannot stat original source handle")
	}
	if originalIdentity != expectedIdentity {
		return errors.New("source file changed while waiting, not deleting")
	}
	if len(expected) == 0 {
		return errors.New("missing original file contents")
	}
	file, info, err := openWindowsRegularFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE)
	if err != nil {
		return err
	}
	defer file.Close()
	identity := windowsFileIdentity(info)
	if identity != expectedIdentity {
		return errors.New("source file was replaced while waiting, not deleting")
	}
	if info.NumberOfLinks != 1 {
		return errors.New("source file has other hard links; refusing to overwrite shared contents")
	}
	if windowsFileInfoSize(info) != int64(len(expected)) {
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
	verify, verifyInfo, err := openWindowsRegularFile(path, windows.GENERIC_READ)
	if err != nil {
		return errors.New("cannot verify source directory entry before delete")
	}
	_ = verify.Close()
	if windowsFileIdentity(verifyInfo) != identity {
		return errors.New("source file was replaced while deleting, not unlinking")
	}
	deleteMe := byte(1)
	if err := windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &deleteMe, 1); err != nil {
		return err
	}
	// Windows completes a handle-level deletion only after every open handle closes.
	// Close both handles here so the directory entry is gone before returning; callers'
	// deferred closes are harmless no-ops after this ownership-consuming success path.
	_ = original.Close()
	_ = file.Close()
	return nil
}

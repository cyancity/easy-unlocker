package cli

import (
	"errors"
	"os"
)

// OpenRegularFileWithIdentity opens a regular file and captures its stable identity.
// Callers that plan verified deletion must keep the returned handle open until deletion:
// besides making the initial identity available, the open handle prevents inode/index
// reuse from disguising a replacement as the original file.
func OpenRegularFileWithIdentity(path string) (*os.File, os.FileInfo, string, error) {
	file, info, err := OpenRegularFile(path)
	if err != nil {
		return nil, nil, "", err
	}
	identity, err := RegularFileIdentity(file)
	if err != nil {
		_ = file.Close()
		return nil, nil, "", err
	}
	return file, info, identity, nil
}

func overwriteFileWithZeros(file *os.File, size int64) error {
	if size < 0 {
		return errors.New("invalid source file size")
	}
	buf := make([]byte, 32*1024)
	remaining := size
	offset := int64(0)
	for remaining > 0 {
		chunk := int64(len(buf))
		if remaining < chunk {
			chunk = remaining
		}
		n, err := file.WriteAt(buf[:chunk], offset)
		if err != nil {
			return errors.New("cannot overwrite source file")
		}
		if n == 0 {
			return errors.New("cannot overwrite source file")
		}
		offset += int64(n)
		remaining -= int64(n)
	}
	if err := file.Sync(); err != nil {
		return errors.New("cannot sync overwritten source file")
	}
	return nil
}

// SecureDeleteFile best-effort erases a small credential source file before unlinking it.
// It is intentionally simple and portable: one zero overwrite, fsync, then remove.
// Copy-on-write/SSD wear leveling can keep physical remnants, so callers must describe
// this as best-effort rather than cryptographic erasure.
func SecureDeleteFile(path string) error {
	file, info, err := openRegularWriteFile(path)
	if err != nil {
		return err
	}
	links, err := regularFileLinkCount(file)
	if err != nil {
		_ = file.Close()
		return errors.New("cannot inspect source file links")
	}
	if links != 1 {
		_ = file.Close()
		return errors.New("source file has other hard links; refusing to overwrite shared contents")
	}
	if err := overwriteFileWithZeros(file, info.Size()); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return errors.New("cannot close overwritten source file")
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return nil
}

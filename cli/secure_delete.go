package cli

import (
	"errors"
	"os"
)

// SecureDeleteFile best-effort erases a small credential source file before unlinking it.
// It is intentionally simple and portable: one zero overwrite, fsync, then remove.
// Copy-on-write/SSD wear leveling can keep physical remnants, so callers must describe
// this as best-effort rather than cryptographic erasure.
func SecureDeleteFile(path string) error {
	file, info, err := openRegularWriteFile(path)
	if err != nil {
		return err
	}
	size := info.Size()
	buf := make([]byte, 32*1024)
	remaining := size
	for remaining > 0 {
		chunk := int64(len(buf))
		if remaining < chunk {
			chunk = remaining
		}
		if _, err := file.Write(buf[:chunk]); err != nil {
			_ = file.Close()
			return errors.New("cannot overwrite source file")
		}
		remaining -= chunk
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return errors.New("cannot sync overwritten source file")
	}
	if err := file.Close(); err != nil {
		return errors.New("cannot close overwritten source file")
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return nil
}

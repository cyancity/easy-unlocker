//go:build windows

package cli

import "golang.org/x/sys/windows"

// AtomicReplaceFile atomically replaces dst with src using MoveFileEx with write-through.
func AtomicReplaceFile(src, dst string) error {
	return atomicReplaceFile(src, dst)
}

func atomicReplaceFile(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

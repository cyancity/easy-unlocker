//go:build !windows

package cli

import "os"

// AtomicReplaceFile atomically replaces dst with src in the same directory.
func AtomicReplaceFile(src, dst string) error {
	return atomicReplaceFile(src, dst)
}

func atomicReplaceFile(src, dst string) error {
	return os.Rename(src, dst)
}

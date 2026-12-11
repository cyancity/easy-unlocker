//go:build !windows

package cli

import "os"

func prepareMountDirForRemoval(path string) error {
	return os.Chmod(path, 0o700)
}

func prepareMountFileForRemoval(path string) error {
	return os.Chmod(path, 0o600)
}

//go:build !windows

package cli

import "os"

func hardenMountDir(path string) error {
	return os.Chmod(path, 0o700)
}

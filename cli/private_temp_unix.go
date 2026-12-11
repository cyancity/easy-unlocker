//go:build !windows

package cli

import "path/filepath"

func canonicalPathForCompare(path string) string {
	return filepath.Clean(path)
}

//go:build linux

package cli

import (
	"fmt"
	"os"
	"syscall"
)

func platformPrivateTempRoot() (string, error) {
	candidate := fmt.Sprintf("/run/user/%d", os.Geteuid())
	if validLinuxUserRuntimeDir(candidate, os.Geteuid()) {
		return candidate, nil
	}
	return "/tmp", nil
}

func validLinuxUserRuntimeDir(path string, euid int) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == euid
}

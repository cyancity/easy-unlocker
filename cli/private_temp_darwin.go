//go:build darwin

package cli

import (
	"os"
	"os/exec"
	"strings"
)

func platformPrivateTempRoot() (string, error) {
	out, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").Output()
	if err == nil {
		candidate := strings.TrimSpace(string(out))
		if info, statErr := os.Stat(candidate); candidate != "" && statErr == nil && info.IsDir() {
			return candidate, nil
		}
	}
	return "/tmp", nil
}

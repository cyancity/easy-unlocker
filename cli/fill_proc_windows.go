//go:build windows

package cli

import (
	"os/exec"
	"strconv"
	"time"
)

func configureBrowserCmd(cmd *exec.Cmd) {
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
			return cmd.Process.Kill()
		}
		return nil
	}
}

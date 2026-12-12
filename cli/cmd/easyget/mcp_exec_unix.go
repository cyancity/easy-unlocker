//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// configureExecProcessGroup puts the child in its own process group so a
// timeout kills the whole tree, not just the direct child (which could
// otherwise leave grandchildren holding the output pipes or the secret).
func configureExecProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

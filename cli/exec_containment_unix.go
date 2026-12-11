//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"syscall"
)

type processGroupContainment struct {
	process *os.Process
	pid     int
}

func prepareProcessContainment(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachProcessContainment(cmd *exec.Cmd) (processContainment, error) {
	return &processGroupContainment{process: cmd.Process, pid: cmd.Process.Pid}, nil
}

func (c *processGroupContainment) forward(sig os.Signal) {
	if c == nil || c.pid <= 0 {
		return
	}
	if sysSig, ok := sig.(syscall.Signal); ok {
		if err := syscall.Kill(-c.pid, sysSig); err == nil {
			return
		}
	}
	if c.process != nil {
		_ = c.process.Signal(sig)
	}
}

func (c *processGroupContainment) kill() {
	if c == nil || c.pid <= 0 {
		return
	}
	if err := syscall.Kill(-c.pid, syscall.SIGKILL); err != nil && c.process != nil {
		_ = c.process.Kill()
	}
}

func (c *processGroupContainment) close() {}

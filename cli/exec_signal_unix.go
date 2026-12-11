//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"syscall"
)

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT}
}

func terminationExitCode(sig os.Signal) int {
	if sysSig, ok := sig.(syscall.Signal); ok {
		return 128 + int(sysSig)
	}
	return 130
}

func managedProcessExitCode(exitErr *exec.ExitError) int {
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return exitErr.ExitCode()
}

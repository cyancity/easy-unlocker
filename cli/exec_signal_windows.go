//go:build windows

package cli

import (
	"os"
	"os/exec"
)

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func terminationExitCode(_ os.Signal) int {
	return 130
}

func managedProcessExitCode(exitErr *exec.ExitError) int {
	return exitErr.ExitCode()
}

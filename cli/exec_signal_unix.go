//go:build !windows

package cli

import (
	"os"
	"syscall"
)

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

func forwardTerminationSignal(process *os.Process, sig os.Signal) {
	if process != nil {
		_ = process.Signal(sig)
	}
}

func terminationExitCode(sig os.Signal) int {
	if sig == syscall.SIGTERM {
		return 143
	}
	return 130
}

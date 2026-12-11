//go:build windows

package cli

import "os"

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func forwardTerminationSignal(_ *os.Process, _ os.Signal) {
	// Windows cannot deliver os.Interrupt through Process.Signal. Console Ctrl+C
	// already reaches the child process group; waiting here is what matters.
}

func terminationExitCode(_ os.Signal) int {
	return 130
}

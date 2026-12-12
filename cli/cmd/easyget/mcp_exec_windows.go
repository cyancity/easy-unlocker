//go:build windows

package main

import "os/exec"

// configureExecProcessGroup is a no-op on Windows: CommandContext kills the
// direct child on timeout and cmd.WaitDelay (set by the caller) bounds how
// long Run can block on pipes inherited by grandchildren.
func configureExecProcessGroup(cmd *exec.Cmd) {}

package cli

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"time"
)

// runManagedCommand starts cmd and keeps the parent alive long enough to run
// cleanup defers when the terminal sends SIGINT/SIGTERM. Without signal.Notify
// the Go process would exit immediately and leave mounted credential files behind.
func runManagedCommand(cmd *exec.Cmd) (int, error) {
	signals := terminationSignals()
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, signals...)
	defer signal.Stop(sigCh)

	prepareProcessContainment(cmd)
	if err := cmd.Start(); err != nil {
		return 0, errors.New("无法执行目标命令")
	}
	containment, err := attachProcessContainment(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, err
	}
	defer containment.close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		return commandExitResult(err)
	case sig := <-sigCh:
		containment.forward(sig)
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-done:
			_ = timer.Stop()
			containment.kill()
		case <-timer.C:
			containment.kill()
			<-done
		}
		return terminationExitCode(sig), nil
	}
}

func commandExitResult(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return managedProcessExitCode(exitErr), nil
	}
	return 0, errors.New("无法执行目标命令")
}

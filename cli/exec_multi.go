package cli

import (
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// RunCommandWithEnv launches argv directly without a shell and injects extraEnv variables.
// The child's exit code is returned verbatim.
func RunCommandWithEnv(argv []string, extraEnv map[string]string) (int, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return 0, errors.New("缺少要执行的命令")
	}
	for k := range extraEnv {
		if err := protocol.ValidateEnvName(k); err != nil {
			return 0, err
		}
	}
	base := os.Environ()
	merged := make([]string, 0, len(base)+len(extraEnv))
	for _, kv := range base {
		if eq := strings.IndexByte(kv, '='); eq > 0 {
			if _, override := extraEnv[kv[:eq]]; override {
				continue
			}
		}
		merged = append(merged, kv)
	}
	for k, v := range extraEnv {
		merged = append(merged, k+"="+v)
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = merged
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 0, errors.New("无法执行目标命令")
}

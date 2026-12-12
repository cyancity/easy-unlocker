package cli

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed browser_common.mjs
var browserCommonScript []byte

const maxSubprocessCaptureBytes = 64 << 10

// BrowserCommandRunner runs the browser injector process; nil uses default ego-browser execution.
type BrowserCommandRunner func(ctx context.Context, bin string, args []string) (stdout, stderr []byte, err error)

// FillCommandRunner is kept as the public fill-facing alias for the shared browser runner.
type FillCommandRunner = BrowserCommandRunner

// writeBrowserScriptBundle writes one config and the exact ES module files the
// browser-side script imports. The files are create-once and private because
// config contains the one-shot bridge address and nonce-file path.
func writeBrowserScriptBundle(workDir, scriptName string, script, config []byte) (string, error) {
	if err := WriteProtectedFile(filepath.Join(workDir, "config.json"), config, 0o600); err != nil {
		return "", err
	}
	if err := WriteProtectedFile(filepath.Join(workDir, "browser_common.mjs"), browserCommonScript, 0o600); err != nil {
		return "", err
	}
	scriptPath := filepath.Join(workDir, scriptName)
	if err := WriteProtectedFile(scriptPath, script, 0o600); err != nil {
		return "", err
	}
	return scriptPath, nil
}

// runBrowserScript invokes ego-browser with the shared time bound and output
// caps. Raw child output remains in memory only; callers must clear it and must
// never echo it verbatim.
func runBrowserScript(ctx context.Context, timeout time.Duration, serverName, bin, scriptPath string, runner BrowserCommandRunner) ([]byte, []byte, error) {
	if strings.TrimSpace(bin) == "" {
		bin = "ego-browser"
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	if runner == nil {
		runner = defaultBrowserCommandRunner
	}
	return runner(runCtx, bin, buildEgoNodeArgs(serverName, scriptPath))
}

func buildEgoNodeArgs(serverName, scriptPath string) []string {
	var args []string
	if name := strings.TrimSpace(serverName); name != "" {
		args = append(args, "--ego-server-name="+name)
	}
	abs, err := filepath.Abs(scriptPath)
	if err == nil {
		scriptPath = abs
	}
	slashed := filepath.ToSlash(scriptPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	urlLit, _ := json.Marshal((&url.URL{Scheme: "file", Path: slashed}).String())
	return append(args, "nodejs", "-e", "await import("+string(urlLit)+")")
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if remain := l.max - l.buf.Len(); remain > 0 {
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = l.buf.Write(p)
	}
	return len(p), nil
}

func defaultBrowserCommandRunner(ctx context.Context, bin string, args []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	configureBrowserCmd(cmd)
	stdout := &limitedBuffer{max: maxSubprocessCaptureBytes}
	stderr := &limitedBuffer{max: maxSubprocessCaptureBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

type browserRawOutput struct {
	Status           string `json:"status"`
	Submitted        bool   `json:"submitted"`
	ErrorCode        string `json:"error_code"`
	RedactionWarning bool   `json:"redaction_warning"`
}

// parseBrowserOutput finds the last allow-listed JSON status line. Console noise
// around it is ignored, but callers still require the one-shot bridge state so a
// forged success line cannot mark an operation complete.
func parseBrowserOutput(raw []byte, successStatus string) (browserRawOutput, bool) {
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var out browserRawOutput
		if err := json.Unmarshal(line, &out); err == nil && (out.Status == successStatus || out.Status == "error") {
			return out, true
		}
	}
	return browserRawOutput{}, false
}

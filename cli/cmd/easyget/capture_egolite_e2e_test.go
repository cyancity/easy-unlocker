//go:build egolite_e2e

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// TestCaptureEgoLiteE2E exercises the selector slice against a real Ego Lite browser,
// the Go broker, and a simulated phone receipt. It is opt-in because it needs ego-browser:
//
//	go test -tags egolite_e2e -run TestCaptureEgoLiteE2E -v ./cli/cmd/easyget
func TestCaptureEgoLiteE2E(t *testing.T) {
	egoBin := os.Getenv("EASYGET_EGO_BINARY")
	if egoBin == "" {
		egoBin = "ego-browser"
	}
	if _, err := exec.LookPath(egoBin); err != nil {
		t.Fatalf("ego-browser binary %q not found on PATH: %v", egoBin, err)
	}
	egoServerName := os.Getenv("EASYGET_EGO_SERVER_NAME")

	binary := filepath.Join(t.TempDir(), "easyGet")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build easyGet: %v\n%s", err, out)
	}

	fixture, _ := newFillFixtureServers(t)
	brokerSrv, _ := listBroker(t)
	approver := pairApprover(t, brokerSrv.URL)
	intake, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer intake.Clear()
	intakePub := intake.PublicBase64()
	code, raw := postPutCmdJSON(t, http.MethodPut, brokerSrv.URL+"/v1/vault/intake-key", approver, protocol.IntakeKeyPut{IntakePub: intakePub})
	if code != http.StatusOK {
		t.Fatalf("intake put status=%d body=%s", code, raw)
	}
	requester := claimPutCmdRequester(t, brokerSrv.URL, approver)

	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config")
	if err := cli.WriteConfig(configPath, brokerSrv.URL, requester); err != nil {
		t.Fatal(err)
	}

	runEgoJS := func(script string) string {
		t.Helper()
		var args []string
		if egoServerName != "" {
			args = append(args, "--ego-server-name="+egoServerName)
		}
		args = append(args, "nodejs", "-e", script)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, egoBin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("ego-browser nodejs failed: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}

	spaceName := fmt.Sprintf("easyget-capture-e2e-%d-%d", os.Getpid(), time.Now().UnixNano())
	setupOut := runEgoJS(fmt.Sprintf(`
const name = %q;
const task = await taskSpace(name);
let spaceId = String(task?.id ?? task?.spaceId ?? "");
if (!spaceId) throw new Error("empty task space id");
cliLog(JSON.stringify({ id: spaceId, page_label: "p1" }));
`, spaceName))
	var setupInfo struct {
		ID        string `json:"id"`
		PageLabel string `json:"page_label"`
	}
	for _, line := range strings.Split(setupOut, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &setupInfo) == nil && setupInfo.ID != "" {
			break
		}
	}
	spaceID := setupInfo.ID
	pageLabel := setupInfo.PageLabel
	if spaceID == "" {
		t.Fatalf("failed to obtain Ego Lite task space ID from output: %q", setupOut)
	}
	if pageLabel == "" {
		pageLabel = "p1"
	}
	t.Cleanup(func() {
		var args []string
		if egoServerName != "" {
			args = append(args, "--ego-server-name="+egoServerName)
		}
		cleanupJS := fmt.Sprintf(`
const task = await taskSpace(%q);
if (typeof task.finish === "function") {
  try { await task.finish({ keep: [] }); } catch { await task.finish(); }
} else if (typeof task.close === "function") {
  await task.close();
}
`, spaceID)
		args = append(args, "nodejs", "-e", cleanupJS)
		_ = exec.Command(egoBin, args...).Run()
	})

	gotoPage := func(targetURL string) {
		t.Helper()
		runEgoJS(fmt.Sprintf(`const task = await taskSpace(%q); const page = await task.page(%q); await page.goto(%q);`, spaceID, pageLabel, targetURL))
	}

	type cmdRes struct {
		stdout string
		stderr string
		err    error
	}
	runCaptureCLI := func(extraArgs ...string) (chan cmdRes, chan error) {
		args := []string{
			"capture", "CAPTURED_BROWSER_TOKEN",
			"--config", configPath,
			"--origin", fixture.URL,
			"--selector", "#token",
			"--space-id", spaceID,
			"--page", pageLabel,
			"--for", "capture e2e",
			"--ttl", "15",
			"--no-proxy",
		}
		if egoServerName != "" {
			args = append(args, "--ego-server-name", egoServerName)
		}
		args = append(args, extraArgs...)
		resultCh := make(chan cmdRes, 1)
		errCh := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			var outBuf, errBuf bytes.Buffer
			cmd.Stdout = &outBuf
			cmd.Stderr = &errBuf
			err := cmd.Run()
			result := cmdRes{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
			resultCh <- result
			errCh <- result.err
		}()
		return resultCh, errCh
	}

	t.Run("selector_capture_end_to_end_encrypted_put", func(t *testing.T) {
		gotoPage(fixture.URL + "/capture-token")
		resultCh, errCh := runCaptureCLI(
			"--filename", "token.txt", "--content-type", "text/plain",
			"--category", protocol.PutCategoryToken, "--aliases", "captured-browser-alias",
		)
		requestID, requestKey, sealKey, putPayload, item := waitPutCmdPending(t, brokerSrv.URL, errCh)
		payload := approvePutCmd(t, brokerSrv.URL, approver, intake, requestID, requestKey, sealKey, putPayload, item, protocol.PutActionAdded, 0)
		if payload.Value != fillE2ESentinelCaptureToken {
			t.Fatal("approval-side captured value mismatch")
		}
		if payload.Origin != "browser-capture:"+fixture.URL {
			t.Fatalf("capture origin = %q", payload.Origin)
		}
		if payload.Filename != "token.txt" || payload.ContentType != "text/plain" || payload.Category != protocol.PutCategoryToken ||
			len(payload.Aliases) != 1 || payload.Aliases[0] != "captured-browser-alias" {
			t.Fatalf("capture metadata mismatch: %+v", payload)
		}

		result := <-resultCh
		if result.err != nil {
			t.Fatalf("capture CLI failed: %v\nstdout=%s\nstderr=%s", result.err, result.stdout, result.stderr)
		}
		if strings.Contains(result.stdout, fillE2ESentinelCaptureToken) || strings.Contains(result.stderr, fillE2ESentinelCaptureToken) {
			t.Fatal("capture CLI output leaked sentinel token")
		}
		var parsed cli.CaptureResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(result.stdout)), &parsed); err != nil {
			t.Fatalf("capture stdout is not valid result JSON: %v (%q)", err, result.stdout)
		}
		if parsed.Status != "stored" || parsed.Action != protocol.PutActionAdded || parsed.Bytes != len(fillE2ESentinelCaptureToken) || parsed.VaultRev != 11 {
			t.Fatalf("unexpected capture result: %+v", parsed)
		}
	})

	t.Run("redirect_rejected_before_put", func(t *testing.T) {
		gotoPage(fixture.URL + "/capture-redirect")
		resultCh, _ := runCaptureCLI()
		result := <-resultCh
		if result.err == nil {
			t.Fatalf("redirect capture unexpectedly succeeded: %s", result.stdout)
		}
		if strings.Contains(result.stdout, fillE2ESentinelCaptureToken) || strings.Contains(result.stderr, fillE2ESentinelCaptureToken) {
			t.Fatal("redirect failure output leaked sentinel token")
		}
		var parsed cli.CaptureResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(result.stdout)), &parsed); err != nil {
			t.Fatalf("failure stdout is not valid result JSON: %v (%q)", err, result.stdout)
		}
		if parsed.ErrorCode != cli.ErrCodeOriginMismatch {
			t.Fatalf("redirect error_code = %q, want %q (raw=%s)", parsed.ErrorCode, cli.ErrCodeOriginMismatch, result.stdout)
		}
	})
}

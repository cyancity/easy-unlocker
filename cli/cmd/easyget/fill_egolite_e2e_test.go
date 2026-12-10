//go:build egolite_e2e

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
)

// TestFillEgoLiteE2E runs the MVP §3.5 B Ego Lite fixture scenarios (E1-E4) against a local
// loopback fixture HTTP server and fake broker (no external network, no physical phone).
//
// Run on a machine with Ego Lite (`ego-browser`) installed and running:
//
//	go test -tags egolite_e2e -run TestFillEgoLiteE2E -v ./cli/cmd/easyget
//
// Optional environment variables:
//
//	EASYGET_EGO_BINARY       path to ego-browser binary (default "ego-browser")
//	EASYGET_EGO_SERVER_NAME  optional --ego-server-name value
func TestFillEgoLiteE2E(t *testing.T) {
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
	brokerSrv, notifications := listBroker(t)
	configPath := filepath.Join(t.TempDir(), "config")
	if err := cli.WriteConfig(configPath, brokerSrv.URL, "pairing-token"); err != nil {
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

	// Create a unique agent-owned task space directly via taskSpace(uniqueName), which auto-creates p1
	// without leaving an unmanaged extra tab open at finish time.
	spaceName := fmt.Sprintf("easyget-fill-e2e-%d-%d", os.Getpid(), time.Now().UnixNano())
	setupOut := runEgoJS(fmt.Sprintf(`
const name = %q;
const task = await taskSpace(name);
let spaceId = String(task?.id ?? task?.spaceId ?? "");
if (!spaceId && typeof listTaskSpaces === "function") {
  const spaces = await listTaskSpaces();
  const match = Array.isArray(spaces) && spaces.find((s) => s?.name === name || s?.title === name);
  if (match?.id !== undefined) spaceId = String(match.id);
}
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

	pageText := func() string {
		t.Helper()
		return runEgoJS(fmt.Sprintf(`const task = await taskSpace(%q); const page = await task.page(%q); cliLog(await page.evaluate(() => document.body.innerText));`, spaceID, pageLabel))
	}

	parseSafeResult := func(stdout string) (cli.FillResult, bool) {
		var res cli.FillResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &res); err != nil {
			return cli.FillResult{}, false
		}
		return res, true
	}

	runFillApproved := func(extraArgs ...string) (string, cli.FillResult, error) {
		t.Helper()
		args := []string{
			"fill", "demo-pass",
			"--config", configPath,
			"--space-id", spaceID,
			"--page", pageLabel,
			"--for", "e2e",
			"--ttl", "15",
			"--no-proxy",
		}
		if egoServerName != "" {
			args = append(args, "--ego-server-name", egoServerName)
		}
		args = append(args, extraArgs...)

		type cmdRes struct {
			stdout string
			stderr string
			err    error
		}
		done := make(chan cmdRes, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			var outBuf, errBuf bytes.Buffer
			cmd.Stdout = &outBuf
			cmd.Stderr = &errBuf
			err := cmd.Run()
			done <- cmdRes{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
		}()

		select {
		case n := <-notifications:
			view := pendingViewFor(t, brokerSrv.URL, n.RequestID)
			approveWith(t, brokerSrv.URL, view.RequestID, n.ApproveSig,
				sealAsPhone(t, view.SealPublicKey, view.RequestID, fillE2ESentinelPassword))
		case early := <-done:
			t.Fatalf("CLI exited before requesting approval: %v\nstdout=%s\nstderr=%s", early.err, early.stdout, early.stderr)
		case <-time.After(10 * time.Second):
			t.Fatal("CLI did not send broker request")
		}

		res := <-done
		if strings.Contains(res.stdout, fillE2ESentinelPassword) || strings.Contains(res.stderr, fillE2ESentinelPassword) {
			t.Fatalf("CLI output leaked sentinel password")
		}
		parsed, ok := parseSafeResult(res.stdout)
		if !ok {
			t.Logf("diag: fill stdout not valid FillResult JSON (err=%v)", res.err)
		}
		return res.stdout, parsed, res.err
	}

	t.Run("E1_normal_fill_and_submit", func(t *testing.T) {
		gotoPage(fixture.URL + "/login")
		out, res, err := runFillApproved("--origin", fixture.URL, "--selector", "#pass", "--submit", "#submit")
		if err != nil {
			t.Fatalf("E1 failed (error_code=%q): %v\n%s", res.ErrorCode, err, out)
		}
		if res.Status != "filled" || !res.Submitted || res.RedactionWarning {
			t.Fatalf("E1 unexpected result (error_code=%q): %+v", res.ErrorCode, res)
		}
		time.Sleep(300 * time.Millisecond)
		if text := pageText(); !strings.Contains(text, "LOGIN_OK") {
			t.Fatalf("E1 page text = %q, want LOGIN_OK", text)
		}
	})

	t.Run("E2_ambiguous_selector_rejected", func(t *testing.T) {
		gotoPage(fixture.URL + "/ambiguous")
		out, res, err := runFillApproved("--origin", fixture.URL, "--selector", `input[type="password"]`)
		if err == nil {
			t.Fatalf("E2 expected non-zero exit, got output: %s", out)
		}
		if res.ErrorCode != cli.ErrCodeAmbiguousTarget {
			t.Fatalf("E2 error_code = %q, want %q (raw=%s)", res.ErrorCode, cli.ErrCodeAmbiguousTarget, out)
		}
		vals := runEgoJS(fmt.Sprintf(`const task = await taskSpace(%q); const page = await task.page(%q); cliLog(await page.evaluate(() => [document.querySelector('#pass1')?.value||'', document.querySelector('#pass2')?.value||''].join(',')));`, spaceID, pageLabel))
		if vals != "," {
			t.Fatalf("E2 ambiguous page inputs must remain empty, got %q", vals)
		}
	})

	t.Run("E3_origin_mismatch_after_preflight_redirect", func(t *testing.T) {
		// Navigate to /redirect (which redirects after 250ms) and invoke fill immediately
		// so the redirect races with preflight/consume rather than completing beforehand.
		gotoPage(fixture.URL + "/redirect")
		out, res, err := runFillApproved("--origin", fixture.URL, "--selector", "#pass")
		if err == nil {
			t.Fatalf("E3 expected non-zero exit, got output: %s", out)
		}
		if res.ErrorCode != cli.ErrCodeOriginMismatch {
			t.Fatalf("E3 error_code = %q, want %q (raw=%s)", res.ErrorCode, cli.ErrCodeOriginMismatch, out)
		}
		time.Sleep(350 * time.Millisecond)
		val := runEgoJS(fmt.Sprintf(`const task = await taskSpace(%q); const page = await task.page(%q); cliLog(await page.evaluate(() => document.querySelector('#pass')?.value || ''));`, spaceID, pageLabel))
		if val != "" {
			t.Fatalf("E3 redirected target input must remain empty, got non-empty value")
		}
	})

	t.Run("E4_non_password_guard_and_redaction_warning", func(t *testing.T) {
		gotoPage(fixture.URL + "/text-token")
		out, res, err := runFillApproved("--origin", fixture.URL, "--selector", "#token")
		if err == nil {
			t.Fatalf("E4 without --allow-non-password should fail: %s", out)
		}
		if res.ErrorCode != cli.ErrCodeNonPasswordTarget {
			t.Fatalf("E4 error_code = %q, want %q (raw=%s)", res.ErrorCode, cli.ErrCodeNonPasswordTarget, out)
		}

		out2, res2, err2 := runFillApproved("--origin", fixture.URL, "--selector", "#token", "--allow-non-password")
		if err2 != nil {
			t.Fatalf("E4 with --allow-non-password failed (error_code=%q): %v\n%s", res2.ErrorCode, err2, out2)
		}
		if res2.Status != "filled" || !res2.RedactionWarning {
			t.Fatalf("E4 expected redaction_warning=true (error_code=%q), got %+v", res2.ErrorCode, res2)
		}
	})
}

package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// TestMCPExecHelperProcess is the child program for exec tests: it echoes the
// injected env var (simulating a leaky tool) and exits with a fixed code.
// EU_MCP_HELPER_MODE=hex|reverse transforms the secret before printing.
func TestMCPExecHelperProcess(t *testing.T) {
	// Activation and mode travel via argv: the exec child environment is
	// intentionally minimal and does not inherit test markers.
	helperActive := false
	helperMode := ""
	for _, arg := range os.Args {
		if arg == "EU_MCP_HELPER=1" {
			helperActive = true
		}
		if strings.HasPrefix(arg, "EU_MCP_HELPER_MODE=") {
			helperMode = strings.TrimPrefix(arg, "EU_MCP_HELPER_MODE=")
		}
	}
	if !helperActive {
		return
	}
	secret := os.Getenv("EU_MCP_TEST_SECRET")
	switch helperMode {
	case "hex":
		fmt.Print("hex:" + hex.EncodeToString([]byte(secret)))
	case "reverse":
		runes := []rune(secret)
		for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
			runes[i], runes[j] = runes[j], runes[i]
		}
		fmt.Print("rev:" + string(runes))
	default:
		fmt.Print("helper-out:" + secret + ":" + os.Getenv("EU_MCP_TEST_FILE_CONTENT"))
	}
	fmt.Print("|parent:" + os.Getenv("EU_MCP_PARENT_SENTINEL"))
	if p := os.Getenv("EU_MCP_TEST_FILE"); p != "" {
		raw, _ := os.ReadFile(p)
		fmt.Print("|file:" + string(raw))
	}
	os.Exit(3)
}

func TestMCPExecBannedCommands(t *testing.T) {
	banned := []string{
		`{"argv":["sh","-c","echo hi"]}`,
		`{"argv":["/bin/bash","-c","id"]}`,
		`{"argv":["env"]}`,
		`{"argv":["cat","/etc/passwd"]}`,
		`{"argv":["base64","file"]}`,
		`{"argv":["powershell","-Command","x"]}`,
		`{"argv":["CMD.EXE","/c","set"],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`,
		`{"argv":["PowerShell.EXE","-Command","x"],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`,
		`{"argv":["build.bat"],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`,
		`{"argv":["C:/tools/run.CMD"],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`,
		`{"argv":["git","status"]}`,
	}
	for _, raw := range banned {
		if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
	if runtime.GOOS == "windows" {
		if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(`{"argv":["C:\\Windows\\System32\\cmd.exe","/c","set"],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`)); err == nil {
			t.Fatal("expected rejection for backslash path to cmd.exe")
		}
	}
	if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(`{"argv":["git","status"],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`)); err != nil {
		t.Fatalf("ordinary argv rejected: %v", err)
	}
}

func TestMCPExecRedactionVariants(t *testing.T) {
	secret := "sk-redact-probe-1234567890"
	encoded := base64.StdEncoding.EncodeToString([]byte(secret))
	text := "raw=" + secret + " b64=" + encoded + ` json="sk-redact-probe-1234567890" other=ok`
	out, count := redactMCPOutput(text, []mcpRedactSecret{{item: "OPENAI_API_KEY", value: []byte(secret)}})
	if strings.Contains(out, secret) || strings.Contains(out, encoded) {
		t.Fatalf("redaction leaked a variant: %s", out)
	}
	if !strings.Contains(out, "[REDACTED:EASYGET:OPENAI_API_KEY]") || count < 2 {
		t.Fatalf("expected >=2 redactions with marker, got count=%d out=%s", count, out)
	}
	if !strings.Contains(out, "other=ok") {
		t.Fatal("non-secret text must pass through")
	}
}

func TestMCPExecApprovalThenLeaseRedactsLeakyChild(t *testing.T) {
	t.Setenv("EU_MCP_HELPER", "1")
	t.Setenv("EU_MCP_PARENT_SENTINEL", "parent-env-secret-probe")
	const secret = "sk-mcp-exec-test-secret"
	mb := newMockPhase3Broker(t, map[string]string{"OPENAI_API_KEY": secret})
	h := mcpTestHandler(t, mb.server.URL)
	argv, _ := json.Marshal([]string{os.Args[0], "-test.run", "^TestMCPExecHelperProcess$", "--", "EU_MCP_HELPER=1"})
	args := json.RawMessage(fmt.Sprintf(
		`{"argv":%s,"bindings":[{"item":"OPENAI_API_KEY","env":"EU_MCP_TEST_SECRET"}],"purpose":"mcp exec test","lease":"30d"}`,
		string(argv),
	))

	first, err := h.callCredentialsExec(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if first.ExitCode != 3 {
		t.Fatalf("exit_code=%d, want 3 (helper)", first.ExitCode)
	}
	if strings.Contains(first.Stdout, secret) {
		t.Fatalf("exec stdout leaked the secret: %s", first.Stdout)
	}
	if strings.Contains(first.Stdout, "parent-env-secret-probe") {
		t.Fatal("child inherited a non-allowlisted parent environment variable")
	}
	if !strings.Contains(first.Stdout, "[REDACTED:EASYGET:OPENAI_API_KEY]") || first.RedactedCount < 1 {
		t.Fatalf("expected redaction marker, got %+v", first)
	}
	if first.LeaseUsed {
		t.Fatal("first exec must be approval-backed, not lease")
	}
	mb.mu.Lock()
	requestCalls := len(mb.requestCalls)
	var firstReq protocol.Request
	if requestCalls > 0 {
		firstReq = mb.requestCalls[0]
	}
	mb.mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("broker calls=%d, want 1", requestCalls)
	}
	if !strings.Contains(firstReq.CommandDisplay, strconv.Quote(os.Args[0])) {
		t.Fatalf("approval must carry the full argv display, got %q", firstReq.CommandDisplay)
	}
	if !strings.Contains(firstReq.Purpose, "MCP exec") || !strings.Contains(firstReq.Purpose, "无沙箱") {
		t.Fatalf("approval purpose must state the exec threat model, got %q", firstReq.Purpose)
	}
	if !strings.Contains(firstReq.Purpose, firstReq.CommandDisplay) {
		t.Fatalf("approval purpose must show the full command until approvers render command_display, got %q", firstReq.Purpose)
	}

	second, err := h.callCredentialsExec(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !second.LeaseUsed {
		t.Fatal("second exec must reuse the 30d lease")
	}
	if strings.Contains(second.Stdout, secret) {
		t.Fatalf("lease exec stdout leaked the secret: %s", second.Stdout)
	}
	mb.mu.Lock()
	requestCalls = len(mb.requestCalls)
	mb.mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("lease exec must not ask the phone again, broker calls=%d", requestCalls)
	}
}

func TestMCPExecWithRefAndMount(t *testing.T) {
	t.Setenv("EU_MCP_HELPER", "1")
	const secret = "sk-mcp-exec-mount-secret"
	mb := newMockPhase3Broker(t, map[string]string{"OPENAI_API_KEY": secret})
	h := mcpTestHandler(t, mb.server.URL)

	req, err := h.callCredentialsRequest(context.Background(), json.RawMessage(
		`{"items":[{"item":"OPENAI_API_KEY"}],"purpose":"mcp mount test","lease":"0"}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{os.Args[0], "-test.run", "^TestMCPExecHelperProcess$", "--", "EU_MCP_HELPER=1"})
	// The mount env name matches the helper's file-path env, so the helper
	// reads and echoes the mounted file (simulating a tool that dumps it).
	args := json.RawMessage(fmt.Sprintf(
		`{"argv":%s,"bindings":[{"ref":%q,"env":"EU_MCP_TEST_FILE","mount_filename":"google-services.json"}]}`,
		string(argv), req.Handles[0].Ref,
	))
	res, err := h.callCredentialsExec(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Stdout, secret) {
		t.Fatalf("mounted secret leaked into stdout: %s", res.Stdout)
	}
	if res.RedactedCount < 1 {
		t.Fatalf("mounted file content was not redacted: %+v", res)
	}
}

func TestMCPExecRedactsHexAndReverseEncodings(t *testing.T) {
	t.Setenv("EU_MCP_HELPER", "1")
	const secret = "sk-mcp-exec-transform-secret"
	mb := newMockPhase3Broker(t, map[string]string{"OPENAI_API_KEY": secret})
	h := mcpTestHandler(t, mb.server.URL)
	mkArgs := func(mode string) json.RawMessage {
		modeArgv, _ := json.Marshal([]string{os.Args[0], "-test.run", "^TestMCPExecHelperProcess$", "--", "EU_MCP_HELPER=1", "EU_MCP_HELPER_MODE=" + mode})
		return json.RawMessage(fmt.Sprintf(
			`{"argv":%s,"bindings":[{"item":"OPENAI_API_KEY","env":"EU_MCP_TEST_SECRET"}],"purpose":"mcp transform test","lease":"30d"}`,
			string(modeArgv),
		))
	}
	// First run seeds the lease via a normal approval.
	if _, err := h.callCredentialsExec(context.Background(), mkArgs("")); err != nil {
		t.Fatal(err)
	}
	reversed := []rune(secret)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	for mode, forbidden := range map[string]string{
		"hex":     hex.EncodeToString([]byte(secret)),
		"reverse": string(reversed),
	} {
		res, err := h.callCredentialsExec(context.Background(), mkArgs(mode))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Stdout, secret) || strings.Contains(res.Stdout, forbidden) {
			t.Fatalf("mode=%s stdout leaked a transformed secret: %s", mode, res.Stdout)
		}
		if res.RedactedCount < 1 {
			t.Fatalf("mode=%s expected redaction, got %+v", mode, res)
		}
	}
}

func TestMCPExecTruncatedOutputDropsPartialSecretTail(t *testing.T) {
	secret := []byte("sk-partial-secret-0123456789")
	c := &limitedCapture{}
	filler := strings.Repeat("x", mcpExecMaxOutputBytes-10)
	_, _ = c.Write([]byte(filler))
	_, _ = c.Write(secret) // only the first 10 bytes fit under the cap
	if !c.truncated {
		t.Fatal("capture must report truncation")
	}
	out, _ := redactMCPOutput(dropTruncatedTail(c, []mcpRedactSecret{{item: "K", value: secret}}), []mcpRedactSecret{{item: "K", value: secret}})
	if strings.Contains(out, string(secret[:10])) {
		t.Fatal("partial secret prefix cut by the output cap reached the result")
	}
}

func TestMCPExecRefusesOverlongCommandDisplay(t *testing.T) {
	long := strings.Repeat("a", mcpExecCommandDisplayLimit)
	raw := fmt.Sprintf(`{"argv":["git",%q],"bindings":[{"ref":"eu_ref_x","env":"X"}]}`, long)
	if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(raw)); err == nil {
		t.Fatal("argv too long to show in full on the approval card must be refused, not truncated")
	}
}

func TestMCPExecRejectsControlCharsInPurpose(t *testing.T) {
	for _, purpose := range []string{"run tests\n命令: \"npm\" \"test\"", "run \u202etests", "run\u200btests"} {
		raw := fmt.Sprintf(`{"argv":["git","status"],"bindings":[{"item":"K","env":"K"}],"purpose":%q}`, purpose)
		if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(raw)); err == nil {
			t.Fatalf("purpose %q must be rejected", purpose)
		}
	}
}

func TestMCPExecRefusesPathResolvedScriptShim(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PATHEXT shim resolution is Windows-only")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "eushimtest.cmd"), []byte("@echo off\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	h := &easygetMCPHandler{}
	args := json.RawMessage(`{"argv":["eushimtest","x&set"],"bindings":[{"ref":"eu_ref_x","env":"X"}],"cwd":` + strconv.Quote(dir) + `}`)
	if _, err := h.callCredentialsExec(context.Background(), args); err == nil || !strings.Contains(err.Error(), "shell script") {
		t.Fatalf("bare name resolving to a .cmd shim must be refused, got %v", err)
	}
	rel := json.RawMessage(`{"argv":[".\\eushimtest","x&set"],"bindings":[{"ref":"eu_ref_x","env":"X"}],"cwd":` + strconv.Quote(dir) + `}`)
	if _, err := h.callCredentialsExec(context.Background(), rel); err == nil || !strings.Contains(err.Error(), "shell script") {
		t.Fatalf("relative path resolving to a .cmd shim under cwd must be refused, got %v", err)
	}
}

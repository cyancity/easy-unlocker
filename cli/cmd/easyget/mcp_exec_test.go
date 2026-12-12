package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestMCPExecHelperProcess is the child program for exec tests: it echoes the
// injected env var (simulating a leaky tool) and exits with a fixed code.
func TestMCPExecHelperProcess(t *testing.T) {
	if os.Getenv("EU_MCP_HELPER") != "1" {
		return
	}
	fmt.Print("helper-out:" + os.Getenv("EU_MCP_TEST_SECRET") + ":" + os.Getenv("EU_MCP_TEST_FILE_CONTENT"))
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
	}
	for _, raw := range banned {
		if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
	if _, _, _, _, _, _, _, _, _, err := parseMCPExecArguments(json.RawMessage(`{"argv":["git","status"]}`)); err != nil {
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
	const secret = "sk-mcp-exec-test-secret"
	mb := newMockPhase3Broker(t, map[string]string{"OPENAI_API_KEY": secret})
	h := mcpTestHandler(t, mb.server.URL)
	argv, _ := json.Marshal([]string{os.Args[0], "-test.run", "^TestMCPExecHelperProcess$", "--", "arg1"})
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
	if !strings.Contains(first.Stdout, "[REDACTED:EASYGET:OPENAI_API_KEY]") || first.RedactedCount < 1 {
		t.Fatalf("expected redaction marker, got %+v", first)
	}
	if first.LeaseUsed {
		t.Fatal("first exec must be approval-backed, not lease")
	}
	mb.mu.Lock()
	requestCalls := len(mb.requestCalls)
	mb.mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("broker calls=%d, want 1", requestCalls)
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
	argv, _ := json.Marshal([]string{os.Args[0], "-test.run", "^TestMCPExecHelperProcess$", "--", "arg1"})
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

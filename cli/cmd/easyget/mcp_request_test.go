package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
)

func mcpTestHandler(t *testing.T, brokerURL string) *easygetMCPHandler {
	t.Helper()
	// LeaseStore requires a private (0700) config directory; mirror phase3b tests.
	cfgDir := filepath.Join(t.TempDir(), "cfg")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &easygetMCPHandler{
		settings:   cli.Settings{BrokerURL: brokerURL, PairingToken: "dev-tok-mcp", Requester: "dev@host"},
		configPath: filepath.Join(cfgDir, "config"),
		ttl:        300,
	}
}

func TestMCPRequestStrictArguments(t *testing.T) {
	cases := map[string]string{
		"value in item":   `{"items":[{"item":"x","value":"sk-probe"}],"purpose":"test"}`,
		"unknown top":     `{"items":[{"item":"x"}],"purpose":"test","get_secret":true}`,
		"missing purpose": `{"items":[{"item":"x"}]}`,
		"empty items":     `{"items":[],"purpose":"test"}`,
		"bad env":         `{"items":[{"item":"x","env":"1BAD"}],"purpose":"test"}`,
		"bad field":       `{"items":[{"item":"x","field":"middle"}],"purpose":"test"}`,
	}
	for name, raw := range cases {
		if _, _, _, _, _, err := parseMCPRequestArguments(json.RawMessage(raw)); err == nil {
			t.Fatalf("%s: expected strict rejection", name)
		}
	}
	if _, _, _, _, _, err := parseMCPRequestArguments(json.RawMessage(`{"items":[{"item":"x"}],"purpose":"test"}`)); err != nil {
		t.Fatalf("valid arguments rejected: %v", err)
	}
}

func TestMCPRequestApprovalThenLeaseHandles(t *testing.T) {
	const secret = "sk-mcp-request-test"
	mb := newMockPhase3Broker(t, map[string]string{"OPENAI_API_KEY": secret})
	h := mcpTestHandler(t, mb.server.URL)
	args := json.RawMessage(`{"items":[{"item":"OPENAI_API_KEY","env":"OPENAI_API_KEY"}],"purpose":"mcp request test","lease":"30d"}`)

	first, err := h.callCredentialsRequest(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Handles) != 1 {
		t.Fatalf("handles=%v", first.Handles)
	}
	handle := first.Handles[0]
	if !strings.HasPrefix(handle.Ref, "eu_ref_") || handle.Source != "approved" || handle.Env != "OPENAI_API_KEY" {
		t.Fatalf("unexpected first handle: %+v", handle)
	}
	encoded, _ := json.Marshal(first)
	if strings.Contains(string(encoded), secret) {
		t.Fatal("credentials_request result leaked the secret value")
	}
	mb.mu.Lock()
	requestCalls := len(mb.requestCalls)
	mb.mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("broker request calls=%d, want 1 bundle approval", requestCalls)
	}

	approved, ok := h.takeHandleFor(handle.Ref, "credentials_exec")
	if !ok || string(approved.value) != secret {
		t.Fatal("approved handle must carry the value exactly once in-process")
	}
	cli.ClearBytes(approved.value)
	if _, ok := h.takeHandleFor(handle.Ref, "credentials_exec"); ok {
		t.Fatal("handle must be single-use")
	}

	second, err := h.callCredentialsRequest(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Handles) != 1 || second.Handles[0].Source != "lease" {
		t.Fatalf("second request must hit the local lease: %+v", second.Handles)
	}
	mb.mu.Lock()
	requestCalls = len(mb.requestCalls)
	mb.mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("lease hit must not ask the phone again, broker calls=%d", requestCalls)
	}
	leaseHandle, ok := h.takeHandleFor(second.Handles[0].Ref, "credentials_exec")
	if !ok {
		t.Fatal("lease handle missing")
	}
	if len(leaseHandle.value) != 0 {
		t.Fatal("lease handle must not retain plaintext in the MCP process")
	}
	if leaseHandle.LeaseID == "" {
		t.Fatal("lease handle should carry the lease id")
	}
	encoded, _ = json.Marshal(second)
	if strings.Contains(string(encoded), secret) {
		t.Fatal("lease handle result leaked the secret value")
	}
}

func TestMCPHandleExpiry(t *testing.T) {
	h := &easygetMCPHandler{}
	h.handleMu.Lock()
	h.initHandlesLocked()
	h.handles["eu_ref_expired"] = &mcpHandle{
		Ref:          "eu_ref_expired",
		Item:         "x",
		Source:       "approved",
		ExpiresAt:    time.Now().Add(-time.Minute),
		AllowedTools: []string{"credentials_exec"},
		value:        []byte("sk-expired-probe"),
	}
	h.handles["eu_ref_live"] = &mcpHandle{
		Ref:          "eu_ref_live",
		Item:         "x",
		Source:       "approved",
		ExpiresAt:    time.Now().Add(time.Minute),
		AllowedTools: []string{"credentials_exec"},
		value:        []byte("sk-live-probe"),
	}
	h.handleMu.Unlock()
	if _, ok := h.takeHandleFor("eu_ref_expired", "credentials_exec"); ok {
		t.Fatal("expired handle must not be usable")
	}
	if _, ok := h.takeHandleFor("eu_ref_live", "credentials_fill"); ok {
		t.Fatal("handle must not be consumable by a tool it was not issued for")
	}
	got, ok := h.takeHandleFor("eu_ref_live", "credentials_exec")
	if !ok || string(got.value) != "sk-live-probe" {
		t.Fatal("wrong-tool attempt must not consume the handle")
	}
	cli.ClearBytes(got.value)
}

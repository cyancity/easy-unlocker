package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestRunEnvReportsLeaseAgentErrorsAndFallsBackToApproval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh to verify child env value")
	}
	const sentinel = "FALLBACK_ENV_SENTINEL_4411"
	httpServer, notifications := listBroker(t)

	// Socket path > 107 bytes forces both agent.Get and agent.EnsureAndPut to return explicit errors.
	longDir := filepath.Join(t.TempDir(), strings.Repeat("a", 110))
	if err := os.MkdirAll(longDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(longDir, "config")
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	stdout := captureStdout(t)
	stderr := captureStderrLocal(t)
	outFile := filepath.Join(t.TempDir(), "env-out.txt")

	done := make(chan error, 1)
	go func() {
		used, err := runEnv(settings, cfgPath, "api-item", []string{
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outFile + `"`,
			"--lease", "2h",
			"--for", "lease error fallback test",
			"--ttl", "10",
		}, "easyGet env")
		if err == nil && !used {
			t.Errorf("expected broker approval fallback when agent.Get fails")
		}
		done <- err
	}()

	note := <-notifications
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	raw, err := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items:    []protocol.BundlePayloadItem{{Env: "EASYGET_SECRET", Item: "api-item", Value: sentinel}},
		LeaseTTL: 7200,
	})
	if err != nil {
		t.Fatal(err)
	}
	approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, string(raw)))
	if err := <-done; err != nil {
		t.Fatalf("runEnv failed: %v", err)
	}
	got, _ := os.ReadFile(outFile)
	if string(got) != sentinel {
		t.Fatalf("child output mismatch")
	}
	errOut := stderr()
	if !strings.Contains(errOut, "读取本机租约失败") || !strings.Contains(errOut, "写入本机租约失败") || !strings.Contains(errOut, "回退到正常审批") {
		t.Fatalf("expected explicit lease error & fallback notices on stderr, got: %q", errOut)
	}
	if strings.Contains(errOut, sentinel) || strings.Contains(stdout(), sentinel) {
		t.Fatal("secret leaked into stdout or stderr on lease error")
	}
}

func TestRunBatchReportsLeaseAgentErrorsAndFallsBackToApproval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh to verify child env value")
	}
	const sentinel = "FALLBACK_BATCH_SENTINEL_5522"
	httpServer, notifications := listBroker(t)
	approver := pairApprover(t, httpServer.URL)

	longDir := filepath.Join(t.TempDir(), strings.Repeat("b", 110))
	if err := os.MkdirAll(longDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(longDir, "config")
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	stdout := captureStdout(t)
	stderr := captureStderrLocal(t)
	outFile := filepath.Join(t.TempDir(), "batch-out.txt")

	done := make(chan error, 1)
	go func() {
		used, err := runBatch(settings, cfgPath, []string{
			"--items", "MY_KEY=my-item",
			"--lease", "2h",
			"--for", "batch lease error fallback test",
			"--ttl", "10",
			"--", "sh", "-c", `printf '%s' "$MY_KEY" > "` + outFile + `"`,
		})
		if err == nil && !used {
			t.Errorf("expected broker approval fallback when agent.Get fails")
		}
		done <- err
	}()

	note := <-notifications
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	raw, err := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items:    []protocol.BundlePayloadItem{{Env: "MY_KEY", Item: "my-item", Value: sentinel}},
		LeaseTTL: 7200,
	})
	if err != nil {
		t.Fatal(err)
	}
	decBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: sealAsPhone(t, view.SealPublicKey, view.RequestID, string(raw))})
	decReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/decision/"+view.RequestID, bytes.NewReader(decBody))
	decReq.Header.Set("Authorization", "Bearer "+approver)
	resp, err := http.DefaultClient.Do(decReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := <-done; err != nil {
		t.Fatalf("runBatch failed: %v", err)
	}
	got, _ := os.ReadFile(outFile)
	if string(got) != sentinel {
		t.Fatalf("batch child output mismatch")
	}
	errOut := stderr()
	if !strings.Contains(errOut, "读取本机租约失败") || !strings.Contains(errOut, "写入本机租约失败") || !strings.Contains(errOut, "回退到正常审批") {
		t.Fatalf("expected explicit batch lease error & fallback notices on stderr, got: %q", errOut)
	}
	if strings.Contains(errOut, sentinel) || strings.Contains(stdout(), sentinel) {
		t.Fatal("secret leaked into stdout or stderr on batch lease error")
	}
}

func TestEnvWriteEnvKeyEndToEndPreservesOtherLinesAndRequiresFileApproval(t *testing.T) {
	const sentinel = "WEBHOOK_SENTINEL_7799"
	httpServer, notifications := listBroker(t)

	// Populate a warm local lease for the same item to prove --write-env-key ALWAYS bypasses leases.
	cfgDir := shortCfgDir(t)
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, httpServer.URL, "pairing-token"); err != nil {
		t.Fatal(err)
	}
	agent, err := cli.StartLeaseAgent(cli.LeaseAgentConfig{
		SocketPath:  cli.AgentSocketPath(cfgPath),
		LogPath:     cli.LeaseLogPath(cfgPath),
		IdleTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	agentClient := cli.NewAgentClientWithScope(cfgPath, httpServer.URL, "pairing-token")
	if _, _, err := agentClient.Put([]cli.LeaseEntryInput{
		{Env: "WEBHOOK_SECRET", Item: "webhook-item", Value: "CACHED_MUST_NOT_BE_USED"},
	}, 3600, "agent@example-host", ""); err != nil {
		t.Fatal(err)
	}

	envPath := filepath.Join(t.TempDir(), ".env")
	initial := "# bridge config\nOTHER_VAR=keep-me\nWEBHOOK_SECRET=old-value\nTHIRD=3\n"
	if err := os.WriteFile(envPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout := captureStdout(t)
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host", LeaseTTL: 7200}

	done := make(chan error, 1)
	go func() {
		used, err := runEnv(settings, cfgPath, "webhook-item", []string{
			"--write-to", envPath,
			"--write-env-key", "WEBHOOK_SECRET",
			"--for", "update webhook key",
			"--ttl", "10",
		}, "easyGet env")
		if err == nil && !used {
			t.Errorf("--write-env-key unexpectedly skipped broker approval")
		}
		done <- err
	}()

	var note = <-notifications
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	if view.Delivery != protocol.DeliveryFile || view.Target != envPath || view.LeaseTTL != 0 {
		t.Fatalf("unexpected pending view for --write-env-key: delivery=%q target=%q lease_ttl=%d", view.Delivery, view.Target, view.LeaseTTL)
	}
	approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, sentinel))
	if err := <-done; err != nil {
		t.Fatalf("runEnv --write-env-key failed: %v", err)
	}

	gotBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "# bridge config\nOTHER_VAR=keep-me\nWEBHOOK_SECRET=" + sentinel + "\nTHIRD=3\n"
	if string(gotBytes) != want {
		t.Fatalf(".env content mismatch:\ngot:\n%s\nwant:\n%s", string(gotBytes), want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(envPath)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("env mode = %v err=%v, want 0600", info.Mode().Perm(), err)
		}
	}
	if strings.Contains(stdout(), sentinel) || !strings.Contains(stdout(), "已完成") {
		t.Fatalf("unexpected stdout: %q", stdout())
	}
}

func TestEnvWriteEnvKeyValidationRejectsBadFlagsBeforeBroker(t *testing.T) {
	httpServer, notifications := listBroker(t)
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}
	envPath := filepath.Join(t.TempDir(), ".env")
	orig := "KEEP_ME=untouched\n"
	if err := os.WriteFile(envPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{"explicit empty write-env-key", []string{"--write-to", envPath, "--write-env-key", "", "--for", "test"}},
		{"explicit whitespace write-env-key", []string{"--write-to", envPath, "--write-env-key", "   ", "--for", "test"}},
		{"explicit padded key", []string{"--write-to", envPath, "--write-env-key", " MY_KEY ", "--for", "test"}},
		{"explicit newline key", []string{"--write-to", envPath, "--write-env-key", "MY_KEY\n", "--for", "test"}},
		{"missing write-to", []string{"--write-env-key", "MY_KEY", "--for", "test"}},
		{"combined with exec", []string{"--exec", "true", "--write-env-key", "MY_KEY", "--for", "test"}},
		{"combined with lease", []string{"--write-to", envPath, "--write-env-key", "MY_KEY", "--lease", "2h", "--for", "test"}},
		{"invalid key name", []string{"--write-to", envPath, "--write-env-key", "BAD-KEY", "--for", "test"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runEnv(settings, "", "item", tc.args, "easyGet env"); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
	select {
	case n := <-notifications:
		t.Fatalf("validation errors must not contact broker, got: %+v", n)
	case <-time.After(150 * time.Millisecond):
	}
	got, _ := os.ReadFile(envPath)
	if string(got) != orig {
		t.Fatalf("existing .env modified after rejected flags: %q", string(got))
	}
}

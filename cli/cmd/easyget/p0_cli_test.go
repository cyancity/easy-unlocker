package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/broker"
	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func shortCfgDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "eu-cli-*")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func captureStderrLocal(t *testing.T) func() string {
	t.Helper()
	orig := os.Stderr
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = f
	t.Cleanup(func() {
		os.Stderr = orig
		_ = f.Close()
	})
	return func() string {
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestRunBatchLeaseHitMakesZeroBrokerRequestsAndNoLeak(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh to inspect injected env vars")
	}
	const sentinelA = "RUN_SENTINEL_ALPHA_881"
	const sentinelB = "RUN_SENTINEL_BETA_882"

	httpServer, notifications := listBroker(t)
	approver := pairApprover(t, httpServer.URL)
	cfgDir := shortCfgDir(t)
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, httpServer.URL, "pairing-token"); err != nil {
		t.Fatal(err)
	}

	// Start in-process lease agent so EnsureRunning finds it immediately.
	agent, err := cli.StartLeaseAgent(cli.LeaseAgentConfig{
		SocketPath:  cli.AgentSocketPath(cfgPath),
		LogPath:     cli.LeaseLogPath(cfgPath),
		IdleTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	workDir := t.TempDir()
	manifest := "ALPHA_KEY = alpha\nBETA_KEY = beta field=note\n"
	if err := os.WriteFile(filepath.Join(workDir, ".easyget"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	outFile := filepath.Join(workDir, "env-out.txt")
	stdout := captureStdout(t)
	stderr := captureStderrLocal(t)

	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}
	done := make(chan error, 1)
	go func() {
		done <- runBatch(settings, cfgPath, []string{
			"--for", "batch job",
			"--lease", "2h",
			"--ttl", "10",
			"--",
			"sh", "-c", `printf '%s|%s' "$ALPHA_KEY" "$BETA_KEY" > "` + outFile + `"`,
		})
	}()

	var note broker.Notification
	select {
	case note = <-notifications:
	case <-time.After(5 * time.Second):
		t.Fatal("broker did not notify for #bundle")
	}
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	if view.Item != protocol.ReservedBundleItem || view.LeaseTTL != 7200 || len(view.Items) != 2 {
		t.Fatalf("unexpected bundle pending view: %+v", view)
	}
	bundleRaw, err := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items: []protocol.BundlePayloadItem{
			{Env: "ALPHA_KEY", Item: "alpha", Value: sentinelA},
			{Env: "BETA_KEY", Item: "beta", Field: protocol.FieldNote, Value: sentinelB},
		},
		LeaseTTL: 7200,
	})
	if err != nil {
		t.Fatal(err)
	}
	envelope := sealAsPhone(t, view.SealPublicKey, view.RequestID, string(bundleRaw))
	decBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: envelope})
	decReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/decision/"+view.RequestID, bytes.NewReader(decBody))
	decReq.Header.Set("Authorization", "Bearer "+approver)
	decResp, err := http.DefaultClient.Do(decReq)
	if err != nil {
		t.Fatal(err)
	}
	decResp.Body.Close()
	if decResp.StatusCode != http.StatusOK {
		t.Fatalf("bundle approve status=%d", decResp.StatusCode)
	}
	if err := <-done; err != nil {
		t.Fatalf("first runBatch failed: %v", err)
	}
	gotEnv, _ := os.ReadFile(outFile)
	if string(gotEnv) != sentinelA+"|"+sentinelB {
		t.Fatalf("child env mismatch")
	}

	// Second run must hit local lease agent and send ZERO requests to broker.
	outFile2 := filepath.Join(workDir, "env-out-2.txt")
	if err := runBatch(settings, cfgPath, []string{
		"--for", "second job",
		"--",
		"sh", "-c", `printf '%s|%s' "$ALPHA_KEY" "$BETA_KEY" > "` + outFile2 + `"`,
	}); err != nil {
		t.Fatalf("second runBatch (lease hit) failed: %v", err)
	}
	select {
	case n := <-notifications:
		t.Fatalf("lease hit must not contact broker, got notification: %+v", n)
	case <-time.After(150 * time.Millisecond):
	}
	gotEnv2, _ := os.ReadFile(outFile2)
	if string(gotEnv2) != sentinelA+"|"+sentinelB {
		t.Fatalf("lease hit child env mismatch")
	}

	// Also verify env --exec hits the same lease with zero broker calls.
	outFile3 := filepath.Join(workDir, "env-out-3.txt")
	if err := runEnv(settings, cfgPath, "ALPHA_KEY", []string{
		"--exec", `printf '%s' "$ALPHA_KEY" > "` + outFile3 + `"`,
		"--env-name", "ALPHA_KEY",
		"--for", "env hit",
	}, "easyGet env"); err != nil {
		t.Fatalf("env --exec lease hit failed: %v", err)
	}
	select {
	case n := <-notifications:
		t.Fatalf("env lease hit must not contact broker: %+v", n)
	case <-time.After(100 * time.Millisecond):
	}

	// Sentinel values must never appear in lease.log, stdout, or stderr.
	logRaw, err := os.ReadFile(cli.LeaseLogPath(cfgPath))
	if err != nil {
		t.Fatalf("read lease.log: %v", err)
	}
	for _, secret := range []string{sentinelA, sentinelB} {
		if strings.Contains(string(logRaw), secret) {
			t.Fatalf("lease.log leaked secret")
		}
		if strings.Contains(stdout(), secret) || strings.Contains(stderr(), secret) {
			t.Fatalf("stdout/stderr leaked secret")
		}
	}
}

func TestRunBatchPartialApprovalFailsAndLegacyRawPayloadRejected(t *testing.T) {
	const sentinel = "PARTIAL_OR_LEGACY_SENTINEL_77"

	t.Run("partial approval fails closed without leaking", func(t *testing.T) {
		httpServer, notifications := listBroker(t)
		approver := pairApprover(t, httpServer.URL)
		cfgPath := filepath.Join(shortCfgDir(t), "config")
		settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}
		stdout := captureStdout(t)
		stderr := captureStderrLocal(t)

		done := make(chan error, 1)
		go func() {
			done <- runBatch(settings, cfgPath, []string{
				"--items", "A=a,B=b",
				"--for", "partial test",
				"--ttl", "10",
				"--", "true",
			})
		}()
		note := <-notifications
		view := pendingViewFor(t, httpServer.URL, note.RequestID)
		raw, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
			Items:    []protocol.BundlePayloadItem{{Env: "A", Item: "a", Value: sentinel}},
			LeaseTTL: 0,
		})
		env := sealAsPhone(t, view.SealPublicKey, view.RequestID, string(raw))
		decBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: env})
		decReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/decision/"+view.RequestID, bytes.NewReader(decBody))
		decReq.Header.Set("Authorization", "Bearer "+approver)
		resp, _ := http.DefaultClient.Do(decReq)
		resp.Body.Close()

		err := <-done
		if err == nil {
			t.Fatal("expected error on partial approval without --allow-partial")
		}
		if !strings.Contains(stderr(), "B") {
			t.Fatalf("stderr should list missing env B: %q", stderr())
		}
		if strings.Contains(stdout(), sentinel) || strings.Contains(stderr(), sentinel) {
			t.Fatal("output leaked approved value on partial failure")
		}
	})

	t.Run("legacy app raw secret rejected and discarded", func(t *testing.T) {
		httpServer, notifications := listBroker(t)
		approver := pairApprover(t, httpServer.URL)
		cfgPath := filepath.Join(shortCfgDir(t), "config")
		settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}
		stdout := captureStdout(t)
		stderr := captureStderrLocal(t)

		done := make(chan error, 1)
		go func() {
			done <- runBatch(settings, cfgPath, []string{
				"--items", "A=a",
				"--for", "legacy test",
				"--ttl", "10",
				"--", "true",
			})
		}()
		note := <-notifications
		view := pendingViewFor(t, httpServer.URL, note.RequestID)
		env := sealAsPhone(t, view.SealPublicKey, view.RequestID, sentinel)
		decBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: env})
		decReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/decision/"+view.RequestID, bytes.NewReader(decBody))
		decReq.Header.Set("Authorization", "Bearer "+approver)
		resp, _ := http.DefaultClient.Do(decReq)
		resp.Body.Close()

		err := <-done
		if err == nil || !strings.Contains(err.Error(), "没有落盘也没有打印") {
			t.Fatalf("expected legacy payload rejection error, got %v", err)
		}
		if strings.Contains(stdout(), sentinel) || strings.Contains(stderr(), sentinel) || strings.Contains(err.Error(), sentinel) {
			t.Fatal("legacy rejection leaked raw secret")
		}
	})
}

func TestJoinEndToEndPreservesExistingConfigKeys(t *testing.T) {
	httpServer, _ := listBroker(t)
	approver := pairApprover(t, httpServer.URL)

	// Create join link via approver.
	linkReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/device/join-link", bytes.NewBufferString(`{}`))
	linkReq.Header.Set("Authorization", "Bearer "+approver)
	linkResp, err := http.DefaultClient.Do(linkReq)
	if err != nil {
		t.Fatal(err)
	}
	var linkOut struct {
		JoinID string `json:"join_id"`
	}
	_ = json.NewDecoder(linkResp.Body).Decode(&linkOut)
	linkResp.Body.Close()
	if linkOut.JoinID == "" {
		t.Fatal("missing join_id")
	}

	cfgPath := filepath.Join(t.TempDir(), "config")
	initialCfg := "# keep comment\nrequester=dev@example-vps\nlease=2h\n"
	if err := os.WriteFile(cfgPath, []byte(initialCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var printedSAS string
	done := make(chan error, 1)
	go func() {
		brokerURL, grant, err := cli.RunJoin(ctx, cli.JoinOptions{
			JoinURL:      httpServer.URL + "/j/" + linkOut.JoinID,
			DeviceName:   "dev@example-vps",
			NoProxy:      true,
			PollInterval: 50 * time.Millisecond,
			OnSubmitted: func(sas, _ string) {
				printedSAS = sas
			},
		})
		if err != nil {
			done <- err
			return
		}
		done <- cli.WriteConfig(cfgPath, brokerURL, grant.DeviceToken)
	}()

	// Approver polls join-requests, verifies SAS matches CLI's SAS, and approves.
	var reqID, reqPub, reqSession string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		listReq, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/v1/device/join-requests", nil)
		listReq.Header.Set("Authorization", "Bearer "+approver)
		listResp, err := http.DefaultClient.Do(listReq)
		if err != nil {
			t.Fatal(err)
		}
		var reqs []struct {
			ID      string `json:"id"`
			Session string `json:"session"`
			Pub     string `json:"pub"`
		}
		_ = json.NewDecoder(listResp.Body).Decode(&reqs)
		listResp.Body.Close()
		if len(reqs) == 1 {
			reqID, reqSession, reqPub = reqs[0].ID, reqs[0].Session, reqs[0].Pub
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("approver did not see join request")
	}
	phoneSAS := cli.ComputeJoinSAS(reqSession, reqPub)
	if printedSAS != phoneSAS {
		t.Fatalf("SAS mismatch: cli=%q phone=%q", printedSAS, phoneSAS)
	}

	appBody, _ := json.Marshal(map[string]string{"decision": "approve", "pub": reqPub})
	appReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/device/join-requests/"+reqID, bytes.NewReader(appBody))
	appReq.Header.Set("Authorization", "Bearer "+approver)
	appResp, err := http.DefaultClient.Do(appReq)
	if err != nil {
		t.Fatal(err)
	}
	appResp.Body.Close()
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("approve join status=%d", appResp.StatusCode)
	}

	if err := <-done; err != nil {
		t.Fatalf("RunJoin failed: %v", err)
	}

	// Verify WriteConfig preserved comments, requester, and lease=2h while writing new broker_url & pairing_token.
	finalCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(finalCfg)
	if !strings.Contains(text, "# keep comment") || !strings.Contains(text, "requester=dev@example-vps") || !strings.Contains(text, "lease=2h") || !strings.Contains(text, "pairing_token=") {
		t.Fatalf("WriteConfig lost existing keys:\n%s", text)
	}
}

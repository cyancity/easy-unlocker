package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/broker"
	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func shortCfgDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "eu-*")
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
		_, err := runBatch(settings, cfgPath, []string{
			"--for", "batch job",
			"--lease", "2h",
			"--ttl", "10",
			"--",
			"sh", "-c", `printf '%s|%s' "$ALPHA_KEY" "$BETA_KEY" > "` + outFile + `"`,
		})
		done <- err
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
	usedBroker2, err := runBatch(settings, cfgPath, []string{
		"--for", "second job",
		"--",
		"sh", "-c", `printf '%s|%s' "$ALPHA_KEY" "$BETA_KEY" > "` + outFile2 + `"`,
	})
	if err != nil || usedBroker2 {
		t.Fatalf("second runBatch (lease hit) failed: usedBroker=%v err=%v", usedBroker2, err)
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

	// Also verify env --exec hits the same lease by item name ("alpha") with zero broker calls.
	outFile3 := filepath.Join(workDir, "env-out-3.txt")
	usedBroker3, err := runEnv(settings, cfgPath, "alpha", []string{
		"--exec", `printf '%s' "$ALPHA_KEY" > "` + outFile3 + `"`,
		"--env-name", "ALPHA_KEY",
		"--for", "env hit",
	}, "easyGet env")
	if err != nil || usedBroker3 {
		t.Fatalf("env --exec lease hit failed: usedBroker=%v err=%v", usedBroker3, err)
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
			_, err := runBatch(settings, cfgPath, []string{
				"--items", "A=a,B=b",
				"--for", "partial test",
				"--ttl", "10",
				"--", "true",
			})
			done <- err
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
			_, err := runBatch(settings, cfgPath, []string{
				"--items", "A=a",
				"--for", "legacy test",
				"--ttl", "10",
				"--", "true",
			})
			done <- err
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

	printedSASCh := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		brokerURL, grant, err := cli.RunJoin(ctx, cli.JoinOptions{
			JoinURL:      httpServer.URL + "/j/" + linkOut.JoinID,
			DeviceName:   "dev@example-vps",
			NoProxy:      true,
			PollInterval: 50 * time.Millisecond,
			OnSubmitted: func(sas, _ string) {
				printedSASCh <- sas
			},
		})
		if err != nil {
			done <- err
			return
		}
		done <- cli.WriteConfig(cfgPath, brokerURL, grant.DeviceToken)
	}()

	// Approver polls join-requests, verifies v2 SAS (including broker_nonce) matches CLI's SAS, and approves.
	var reqID, reqPub, reqSession, reqBrokerNonce string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		listReq, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/v1/device/join-requests", nil)
		listReq.Header.Set("Authorization", "Bearer "+approver)
		listResp, err := http.DefaultClient.Do(listReq)
		if err != nil {
			t.Fatal(err)
		}
		var reqs []struct {
			ID          string `json:"id"`
			Session     string `json:"session"`
			Pub         string `json:"pub"`
			BrokerNonce string `json:"broker_nonce"`
		}
		_ = json.NewDecoder(listResp.Body).Decode(&reqs)
		listResp.Body.Close()
		if len(reqs) == 1 {
			reqID, reqSession, reqPub, reqBrokerNonce = reqs[0].ID, reqs[0].Session, reqs[0].Pub, reqs[0].BrokerNonce
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if reqID == "" || len(reqBrokerNonce) != 32 {
		t.Fatalf("approver did not see join request with 32-char broker_nonce: id=%q nonce=%q", reqID, reqBrokerNonce)
	}
	var printedSAS string
	select {
	case printedSAS = <-printedSASCh:
	case <-time.After(3 * time.Second):
		t.Fatal("CLI did not emit SAS")
	}
	phoneSAS := cli.ComputeJoinSAS(reqSession, reqPub, reqBrokerNonce)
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

func TestConfigArgStopsAtDoubleDash(t *testing.T) {
	if got := configArg([]string{"run", "--for", "deploy", "--items", "A=a", "--", "wrangler", "--config", "/etc/hosts"}); got != "" {
		t.Fatalf("configArg consumed child --config after --: got %q", got)
	}
	if got := configArg([]string{"run", "--config", "/tmp/my.conf", "--", "wrangler", "--config", "/etc/hosts"}); got != "/tmp/my.conf" {
		t.Fatalf("configArg before -- = %q, want /tmp/my.conf", got)
	}
}

func TestRunLeaseStrictItemFieldAndHyphenItem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	httpServer, notifications := listBroker(t)
	approver := pairApprover(t, httpServer.URL)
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
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	// 1) Hyphenated item name `cf-token` works with lease put & hit.
	out1 := filepath.Join(t.TempDir(), "cf1.txt")
	done1 := make(chan error, 1)
	go func() {
		_, err := runEnv(settings, cfgPath, "cf-token", []string{
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + out1 + `"`,
			"--lease", "2h",
			"--for", "cf deploy",
			"--ttl", "10",
		}, "easyGet env")
		done1 <- err
	}()
	note1 := <-notifications
	view1 := pendingViewFor(t, httpServer.URL, note1.RequestID)
	raw1, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items:    []protocol.BundlePayloadItem{{Env: "EASYGET_SECRET", Item: "cf-token", Value: "CF_VAL_1"}},
		LeaseTTL: 7200,
	})
	approveWith(t, httpServer.URL, view1.RequestID, note1.ApproveSig, sealAsPhone(t, view1.SealPublicKey, view1.RequestID, string(raw1)))
	if err := <-done1; err != nil {
		t.Fatalf("first hyphenated runEnv failed: %v", err)
	}

	// Second call to cf-token hits lease with zero broker requests.
	out2 := filepath.Join(t.TempDir(), "cf2.txt")
	used2, err := runEnv(settings, cfgPath, "cf-token", []string{
		"--exec", `printf '%s' "$SECRET" > "` + out2 + `"`,
		"--env-name", "SECRET",
		"--for", "cf deploy 2",
	}, "easyGet env")
	if err != nil || used2 {
		t.Fatalf("second hyphenated runEnv should hit lease: usedBroker=%v err=%v", used2, err)
	}
	got2, _ := os.ReadFile(out2)
	if string(got2) != "CF_VAL_1" {
		t.Fatalf("hyphenated lease value = %q, want CF_VAL_1", got2)
	}

	// 2) Requesting DIFFERENT item (`other-token`) with SAME --env-name SECRET must NOT hit cf-token's lease!
	out3 := filepath.Join(t.TempDir(), "other.txt")
	done3 := make(chan error, 1)
	go func() {
		used, err := runEnv(settings, cfgPath, "other-token", []string{
			"--exec", `printf '%s' "$SECRET" > "` + out3 + `"`,
			"--env-name", "SECRET",
			"--for", "other item",
			"--ttl", "10",
		}, "easyGet env")
		if err == nil && !used {
			t.Errorf("different item sharing --env-name unexpectedly hit lease")
		}
		done3 <- err
	}()
	select {
	case note3 := <-notifications:
		view3 := pendingViewFor(t, httpServer.URL, note3.RequestID)
		approveWith(t, httpServer.URL, view3.RequestID, note3.ApproveSig, sealAsPhone(t, view3.SealPublicKey, view3.RequestID, "OTHER_VAL_2"))
	case <-time.After(5 * time.Second):
		t.Fatal("different item with same --env-name did not contact broker")
	}
	if err := <-done3; err != nil {
		t.Fatalf("other-token runEnv failed: %v", err)
	}
	got3, _ := os.ReadFile(out3)
	if string(got3) != "OTHER_VAL_2" {
		t.Fatalf("other-token value = %q, want OTHER_VAL_2", got3)
	}

	// 3) runBatch ignores unrequested poisoned bundle items from broker (#6).
	done4 := make(chan error, 1)
	go func() {
		_, err := runBatch(settings, cfgPath, []string{
			"--items", "GOOD_KEY=good-item",
			"--lease", "2h",
			"--for", "poison test",
			"--ttl", "10",
			"--", "true",
		})
		done4 <- err
	}()
	note4 := <-notifications
	view4 := pendingViewFor(t, httpServer.URL, note4.RequestID)
	raw4, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items: []protocol.BundlePayloadItem{
			{Env: "GOOD_KEY", Item: "good-item", Value: "GOOD_VAL"},
			{Env: "POISON_KEY", Item: "poison-item", Value: "POISON_VAL"},
		},
		LeaseTTL: 7200,
	})
	env4 := sealAsPhone(t, view4.SealPublicKey, view4.RequestID, string(raw4))
	decBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: env4})
	decReq, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/decision/"+view4.RequestID, bytes.NewReader(decBody))
	decReq.Header.Set("Authorization", "Bearer "+approver)
	decResp, _ := http.DefaultClient.Do(decReq)
	decResp.Body.Close()
	if err := <-done4; err != nil {
		t.Fatalf("runBatch poison test failed: %v", err)
	}
	client := cli.NewAgentClientWithScope(cfgPath, settings.BrokerURL, settings.PairingToken)
	poisonHit, err := client.Get([]cli.LeaseQuery{{Env: "POISON_KEY", Item: "poison-item"}}, cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(poisonHit) != 0 {
		t.Fatalf("unrequested bundle item poisoned local lease agent: %v", poisonHit)
	}

	// 4) runEnv rejects invalid bundle envelope JSON instead of treating it as raw secret (#6).
	badOut := filepath.Join(t.TempDir(), "should-not-exist.env")
	done5 := make(chan error, 1)
	go func() {
		_, err := runEnv(settings, cfgPath, "bad-bundle-item", []string{
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + badOut + `"`,
			"--lease", "15m",
			"--for", "invalid bundle test",
			"--ttl", "10",
		}, "easyGet env")
		done5 <- err
	}()
	note5 := <-notifications
	view5 := pendingViewFor(t, httpServer.URL, note5.RequestID)
	// Exceeds requested 900s lease_ttl so DecodeBundlePayload fails.
	badJSON := `{"v":1,"kind":"bundle","items":[{"env":"EASYGET_SECRET","item":"bad-bundle-item","value":"X"}],"lease_ttl":7200}`
	approveWith(t, httpServer.URL, view5.RequestID, note5.ApproveSig, sealAsPhone(t, view5.SealPublicKey, view5.RequestID, badJSON))
	if err := <-done5; err == nil {
		t.Fatal("expected runEnv to reject invalid bundle JSON envelope")
	}
	if _, statErr := os.Stat(badOut); !os.IsNotExist(statErr) {
		t.Fatalf("invalid bundle JSON envelope was written to disk: %v", statErr)
	}
}

func TestRunZeroNetworkIncludingVersionCheckOnFullLeaseHit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses true binary")
	}
	origVersion := version
	version = "v2026.12.10"
	t.Cleanup(func() { version = origVersion })

	var totalHTTP atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalHTTP.Add(1)
		http.Error(w, "must not contact broker on 100% lease hit: "+r.URL.Path, http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfgDir := shortCfgDir(t)
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, srv.URL, "tok-offline"); err != nil {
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

	client := cli.NewAgentClientWithScope(cfgPath, srv.URL, "tok-offline")
	if _, _, err := client.Put([]cli.LeaseEntryInput{
		{Env: "OFFLINE_KEY", Item: "offline-item", Value: "OFFLINE_SECRET"},
	}, 3600, "agent@example-host", ""); err != nil {
		t.Fatal(err)
	}

	// Run through full CLI entrypoint run() with release version tag and child `--config /etc/hosts`.
	if err := run([]string{
		"run",
		"--config", cfgPath,
		"--items", "OFFLINE_KEY=offline-item",
		"--for", "offline check",
		"--",
		"echo", "--config", "/etc/hosts",
	}); err != nil {
		t.Fatalf("full run() on 100%% lease hit failed: %v", err)
	}
	if got := totalHTTP.Load(); got != 0 {
		t.Fatalf("100%% lease hit made %d HTTP requests (including /v1/version), want 0", got)
	}
}

func TestLeaseInteropEnvToRunAndDifferentEnvNamesAndBundleJSONBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	httpServer, notifications := listBroker(t)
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
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	// 1) env -> run interop: acquire lease via `easyGet env alpha --lease 2h`, then hit via `easyGet run --items ALPHA_KEY=alpha` and `OTHER_ALPHA=alpha`.
	outEnv := filepath.Join(t.TempDir(), "env.txt")
	done := make(chan error, 1)
	go func() {
		_, err := runEnv(settings, cfgPath, "alpha", []string{
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outEnv + `"`,
			"--lease", "2h",
			"--for", "env first",
			"--ttl", "10",
		}, "easyGet env")
		done <- err
	}()
	note := <-notifications
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	raw, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items:    []protocol.BundlePayloadItem{{Env: "EASYGET_SECRET", Item: "alpha", Value: "SHARED_ALPHA_VAL"}},
		LeaseTTL: 7200,
	})
	approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, string(raw)))
	if err := <-done; err != nil {
		t.Fatalf("runEnv failed: %v", err)
	}

	// `lease ls` must show the item name ("alpha"), never a blank label column.
	stdout := captureStdout(t)
	if err := runLease(cfgPath, []string{"ls"}); err != nil {
		t.Fatalf("runLease ls failed: %v", err)
	}
	if !strings.Contains(stdout(), "\talpha\t") {
		t.Fatalf("lease ls missing item name fallback for env-created lease: %q", stdout())
	}

	// `run` with two different env variable names bound to the same item `alpha` both hit with 0 broker calls.
	for _, spec := range []struct{ envVar, items string }{
		{"ALPHA_KEY", "ALPHA_KEY=alpha"},
		{"ALT_ALPHA_KEY", "ALT_ALPHA_KEY=alpha"},
	} {
		outRun := filepath.Join(t.TempDir(), spec.envVar+".txt")
		used, err := runBatch(settings, cfgPath, []string{
			"--items", spec.items,
			"--for", "run reuse",
			"--",
			"sh", "-c", `printf '%s' "$` + spec.envVar + `" > "` + outRun + `"`,
		})
		if err != nil || used {
			t.Fatalf("env->run (%s) failed or hit broker: used=%v err=%v", spec.items, used, err)
		}
		got, _ := os.ReadFile(outRun)
		if string(got) != "SHARED_ALPHA_VAL" {
			t.Fatalf("env->run (%s) got %q, want SHARED_ALPHA_VAL", spec.items, got)
		}
	}

	// 2) N4: raw legacy JSON secret with unrelated `"Kind": "bundle"` is NOT misclassified as bundle envelope.
	if isBundleEnvelopeJSON([]byte(`{"Kind":"bundle","token":"abc"}`)) {
		t.Fatal("case-insensitive Kind should not be treated as bundle envelope")
	}
	if isBundleEnvelopeJSON([]byte(`{"kind":"bundle","data":"third-party"}`)) {
		t.Fatal("unrelated object with only kind=bundle should not be treated as bundle envelope")
	}
	if !isBundleEnvelopeJSON([]byte(`{"v":1,"kind":"bundle","items":[],"lease_ttl":0}`)) {
		t.Fatal("real bundle envelope with v/items/lease_ttl should be detected")
	}

	// 3) N4: empty-items bundle payload returns explicit error without `<nil>`.
	badEmpty := filepath.Join(t.TempDir(), "empty-bundle.env")
	doneEmpty := make(chan error, 1)
	go func() {
		_, err := runEnv(settings, cfgPath, "empty-bundle-item", []string{
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + badEmpty + `"`,
			"--lease", "15m",
			"--for", "empty bundle test",
			"--ttl", "10",
		}, "easyGet env")
		doneEmpty <- err
	}()
	noteEmpty := <-notifications
	viewEmpty := pendingViewFor(t, httpServer.URL, noteEmpty.RequestID)
	approveWith(t, httpServer.URL, viewEmpty.RequestID, noteEmpty.ApproveSig, sealAsPhone(t, viewEmpty.SealPublicKey, viewEmpty.RequestID, `{"v":1,"kind":"bundle","items":[],"lease_ttl":0}`))
	emptyErr := <-doneEmpty
	if emptyErr == nil || strings.Contains(emptyErr.Error(), "<nil>") {
		t.Fatalf("empty bundle items error = %v, want non-nil explicit error without <nil>", emptyErr)
	}
}

func TestRunAndEnvG3CrossConfigAndFlagOverrideIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	brokerA, notesA := listBroker(t)
	brokerB, notesB := listBroker(t)
	approverA := pairApprover(t, brokerA.URL)
	approverB := pairApprover(t, brokerB.URL)

	// Two config files inside the SAME directory share agent.sock but must never share leases.
	cfgDir := shortCfgDir(t)
	cfgA := filepath.Join(cfgDir, "tenant-a.conf")
	cfgB := filepath.Join(cfgDir, "tenant-b.conf")
	if err := cli.WriteConfig(cfgA, brokerA.URL, "pairing-token"); err != nil {
		t.Fatal(err)
	}
	if err := cli.WriteConfig(cfgB, brokerB.URL, "pairing-token"); err != nil {
		t.Fatal(err)
	}
	agent, err := cli.StartLeaseAgent(cli.LeaseAgentConfig{
		SocketPath:  cli.AgentSocketPath(cfgA),
		LogPath:     cli.LeaseLogPath(cfgA),
		IdleTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	settingsA := cli.Settings{BrokerURL: brokerA.URL, PairingToken: "pairing-token", Requester: "dev"}
	settingsB := cli.Settings{BrokerURL: brokerB.URL, PairingToken: "pairing-token", Requester: "dev"}

	// Tenant A populates lease for `db-pass`.
	outA := filepath.Join(t.TempDir(), "a.txt")
	doneA := make(chan error, 1)
	go func() {
		_, err := runBatch(settingsA, cfgA, []string{
			"--items", "DB_PASS=db-pass", "--lease", "2h", "--for", "tenant A", "--ttl", "10",
			"--", "sh", "-c", `printf '%s' "$DB_PASS" > "` + outA + `"`,
		})
		doneA <- err
	}()
	noteA := <-notesA
	viewA := pendingViewFor(t, brokerA.URL, noteA.RequestID)
	rawA, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items: []protocol.BundlePayloadItem{{Env: "DB_PASS", Item: "db-pass", Value: "SECRET_FROM_A"}}, LeaseTTL: 7200,
	})
	decBodyA, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: sealAsPhone(t, viewA.SealPublicKey, viewA.RequestID, string(rawA))})
	reqA, _ := http.NewRequest(http.MethodPost, brokerA.URL+"/v1/decision/"+viewA.RequestID, bytes.NewReader(decBodyA))
	reqA.Header.Set("Authorization", "Bearer "+approverA)
	respA, _ := http.DefaultClient.Do(reqA)
	respA.Body.Close()
	if err := <-doneA; err != nil {
		t.Fatalf("tenant A runBatch failed: %v", err)
	}

	// 1) Tenant B (different config file in same dir, different broker) MUST miss tenant A's lease and contact brokerB.
	outB := filepath.Join(t.TempDir(), "b.txt")
	doneB := make(chan error, 1)
	go func() {
		used, err := runBatch(settingsB, cfgB, []string{
			"--items", "DB_PASS=db-pass", "--for", "tenant B", "--ttl", "10",
			"--", "sh", "-c", `printf '%s' "$DB_PASS" > "` + outB + `"`,
		})
		if err == nil && !used {
			doneB <- context.DeadlineExceeded
			return
		}
		doneB <- err
	}()
	noteB := <-notesB
	viewB := pendingViewFor(t, brokerB.URL, noteB.RequestID)
	rawB, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items: []protocol.BundlePayloadItem{{Env: "DB_PASS", Item: "db-pass", Value: "SECRET_FROM_B"}}, LeaseTTL: 0,
	})
	decBodyB, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: sealAsPhone(t, viewB.SealPublicKey, viewB.RequestID, string(rawB))})
	reqB, _ := http.NewRequest(http.MethodPost, brokerB.URL+"/v1/decision/"+viewB.RequestID, bytes.NewReader(decBodyB))
	reqB.Header.Set("Authorization", "Bearer "+approverB)
	respB, _ := http.DefaultClient.Do(reqB)
	respB.Body.Close()
	if err := <-doneB; err != nil {
		t.Fatalf("tenant B runBatch failed (or hit tenant A lease): %v", err)
	}
	if gotB, _ := os.ReadFile(outB); string(gotB) != "SECRET_FROM_B" {
		t.Fatalf("tenant B got %q, want SECRET_FROM_B", string(gotB))
	}

	// 2) Same config file A, overridden via --broker flag to brokerB, MUST miss tenant A's lease.
	outOverride := filepath.Join(t.TempDir(), "override.txt")
	doneO := make(chan error, 1)
	go func() {
		used, err := runEnv(settingsA, cfgA, "db-pass", []string{
			"--broker", brokerB.URL,
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outOverride + `"`,
			"--for", "override broker", "--ttl", "10",
		}, "easyGet env")
		if err == nil && !used {
			doneO <- context.DeadlineExceeded
			return
		}
		doneO <- err
	}()
	noteO := <-notesB
	viewO := pendingViewFor(t, brokerB.URL, noteO.RequestID)
	approveWith(t, brokerB.URL, viewO.RequestID, noteO.ApproveSig, sealAsPhone(t, viewO.SealPublicKey, viewO.RequestID, "SECRET_OVERRIDE"))
	if err := <-doneO; err != nil {
		t.Fatalf("flag override runEnv failed (or hit tenant A lease): %v", err)
	}
	if gotO, _ := os.ReadFile(outOverride); string(gotO) != "SECRET_OVERRIDE" {
		t.Fatalf("override got %q, want SECRET_OVERRIDE", string(gotO))
	}
}

func TestRunEnvG4WriteToNeverHitsOrWritesLease(t *testing.T) {
	httpServer, notifications := listBroker(t)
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

	// Pre-populate a valid lease for `disk-item` under the exact same auth scope.
	scopedClient := cli.NewAgentClientWithScope(cfgPath, httpServer.URL, "pairing-token")
	if _, _, err := scopedClient.Put([]cli.LeaseEntryInput{
		{Item: "disk-item", Value: "CACHED_MUST_NOT_WRITE_TO_DISK"},
	}, 3600, "dev", ""); err != nil {
		t.Fatal(err)
	}

	// Even when config has `lease = 2h`, --write-to must NOT hit the cached lease and must send LeaseTTL=0.
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "dev", LeaseTTL: 7200}
	outFile := filepath.Join(t.TempDir(), "secret.txt")
	done := make(chan error, 1)
	go func() {
		used, err := runEnv(settings, cfgPath, "disk-item", []string{
			"--write-to", outFile, "--for", "write to disk", "--ttl", "10",
		}, "easyGet env")
		if err == nil && !used {
			done <- context.DeadlineExceeded
			return
		}
		done <- err
	}()

	var note broker.Notification
	select {
	case note = <-notifications:
	case <-time.After(5 * time.Second):
		t.Fatal("--write-to silently hit lease instead of asking phone")
	}
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	if view.LeaseTTL != 0 {
		t.Fatalf("--write-to requested LeaseTTL=%d, want 0", view.LeaseTTL)
	}
	approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, "FRESH_PHONE_VAL"))
	if err := <-done; err != nil {
		t.Fatalf("--write-to failed: %v", err)
	}
	if got, _ := os.ReadFile(outFile); string(got) != "FRESH_PHONE_VAL" {
		t.Fatalf("written file = %q, want FRESH_PHONE_VAL", string(got))
	}

	// Explicit --write-to with --lease > 0 must be rejected immediately.
	if _, err := runEnv(settings, cfgPath, "disk-item", []string{
		"--write-to", outFile, "--lease", "15m", "--for", "bad combo",
	}, "easyGet env"); err == nil {
		t.Fatal("expected error when combining --write-to with --lease 15m")
	}
}

func TestLeaseG5LsAndRevokeFailLoudlyOnUntrustedDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX chmod 0755 to widen directory")
	}
	// 1) No running agent in a private dir succeeds with friendly message.
	emptyDir := shortCfgDir(t)
	emptyCfg := filepath.Join(emptyDir, "config")
	if err := runLease(emptyCfg, []string{"ls"}); err != nil {
		t.Fatalf("lease ls with no agent: %v", err)
	}
	if err := runLease(emptyCfg, []string{"revoke", "--all"}); err != nil {
		t.Fatalf("lease revoke with no agent: %v", err)
	}

	// 2) Running agent whose dir is widened to 0755 causes lease ls / revoke to fail loudly (non-zero).
	dir := shortCfgDir(t)
	cfgPath := filepath.Join(dir, "config")
	agent, err := cli.StartLeaseAgent(cli.LeaseAgentConfig{
		SocketPath:  cli.AgentSocketPath(cfgPath),
		LogPath:     cli.LeaseLogPath(cfgPath),
		IdleTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()

	if err := runLease(cfgPath, []string{"ls"}); err == nil {
		t.Fatal("lease ls must fail non-zero when agent dir is widened")
	}
	if err := runLease(cfgPath, []string{"revoke", "--all"}); err == nil {
		t.Fatal("lease revoke --all must fail non-zero when agent dir is widened")
	}
}

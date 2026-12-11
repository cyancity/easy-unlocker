package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func postPutCmdJSON(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func claimPutCmdRequester(t *testing.T, baseURL, approver string) string {
	t.Helper()
	code := newPairCode(t, baseURL, approver)
	claim, err := cli.PairClaimFull(baseURL, code, "put-command-test")
	if err != nil {
		t.Fatal(err)
	}
	return claim.DeviceToken
}

func waitPutCmdPending(t *testing.T, baseURL string, done <-chan error) (requestID, requestKey, sealKey, putPayload, item string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodGet, baseURL+"/v1/admin/pending", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Admin-Token", "Bearer admin-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var views []struct {
			RequestID     string `json:"request_id"`
			RequestKey    string `json:"request_key"`
			SealPublicKey string `json:"seal_public_key"`
			PutPayload    string `json:"put_payload"`
			Item          string `json:"item"`
			Mode          string `json:"mode"`
			State         string `json:"state"`
		}
		if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &views) == nil {
			for _, view := range views {
				if view.Mode == protocol.ModePut && view.State == "waiting" {
					return view.RequestID, view.RequestKey, view.SealPublicKey, view.PutPayload, view.Item
				}
			}
		}
		select {
		case err := <-done:
			t.Fatalf("runPut finished before creating pending request: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for mode=put pending request")
	return "", "", "", "", ""
}

func denyPutCmd(t *testing.T, baseURL, approver, requestID string) {
	t.Helper()
	code, raw := postPutCmdJSON(t, http.MethodPost, baseURL+"/v1/decision/"+requestID, approver, protocol.Decision{Decision: "deny"})
	if code != http.StatusOK {
		t.Fatalf("deny decision status=%d body=%s", code, raw)
	}
}

func approvePutCmd(t *testing.T, baseURL, approver string, intake boxpayload.KeyPair, requestID, requestKey, sealKey, putPayload, item string, action string, leaseTTL int) protocol.PutPayload {
	t.Helper()
	raw, err := boxpayload.Open(intake, protocol.PutBinding(requestKey), putPayload)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.ClearBytes(raw)
	payload, err := protocol.DecodePutPayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	leaseID := ""
	if leaseTTL > 0 && action != protocol.PutActionSkipped {
		leaseID = strings.Repeat("cd", 16)
	}
	receipt, err := protocol.EncodePutReceipt(protocol.PutReceipt{
		Item: payload.Item, Field: payload.Field, Action: action, VaultRev: 11, LeaseID: leaseID, LeaseTTL: leaseTTL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.ClearBytes(receipt)
	pub, err := boxpayload.ParsePublic(sealKey)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := boxpayload.Seal(pub, requestID, receipt)
	if err != nil {
		t.Fatal(err)
	}
	decision := protocol.Decision{Decision: "approve", DecisionKind: protocol.DecisionKindPutReceipt, Payload: sealed}
	if leaseID != "" {
		decision.LeaseGrants = []protocol.LeaseGrant{{ID: leaseID, Item: payload.Item, Field: payload.Field, RequestedField: payload.Field, TTL: leaseTTL}}
	}
	code, rawResp := postPutCmdJSON(t, http.MethodPost, baseURL+"/v1/decision/"+requestID, approver, decision)
	if code != http.StatusOK {
		t.Fatalf("decision status=%d body=%s", code, rawResp)
	}
	if payload.Item != item {
		t.Fatalf("outer item %q != payload item %q", item, payload.Item)
	}
	return payload
}

func TestRunPutEndToEndDeletesSourceUpdatesCacheAndHidesValue(t *testing.T) {
	httpServer, notifications := listBroker(t)
	approver := pairApprover(t, httpServer.URL)
	intake, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer intake.Clear()
	intakePub := intake.PublicBase64()
	code, raw := postPutCmdJSON(t, http.MethodPut, httpServer.URL+"/v1/vault/intake-key", approver, protocol.IntakeKeyPut{IntakePub: intakePub})
	if code != http.StatusOK {
		t.Fatalf("intake put status=%d body=%s", code, raw)
	}
	requester := claimPutCmdRequester(t, httpServer.URL, approver)

	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config")
	if err := cli.SaveItems(cli.ItemsCachePath(configPath), cli.ItemList{Version: 1, FetchedAt: time.Now().UTC().Format(time.RFC3339), Items: []cli.ItemEntry{{Name: "EXISTING"}}}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(configDir, "google-services.json")
	secret := `{"project_id":"dummy-cmd-test","private_key":"dummy-not-real"}`
	if err := os.WriteFile(source, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}

	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: requester, Requester: "put-command-test", NoProxy: true}
	args := []string{
		"GOOGLE_SERVICES", "--from-file", source, "--category", "key",
		"--aliases", "firebase, google-services", "--for", "command put test", "--delete-source", "--ttl", "30",
	}
	stdout := captureStdout(t)
	stderr := captureStderr(t)
	done := make(chan error, 1)
	go func() { done <- runPut(settings, configPath, args) }()

	requestID, requestKey, sealKey, putPayload, item := waitPutCmdPending(t, httpServer.URL, done)
	payload := approvePutCmd(t, httpServer.URL, approver, intake, requestID, requestKey, sealKey, putPayload, item, protocol.PutActionAdded, 0)
	if payload.Value != secret {
		t.Fatal("approval-side value mismatch")
	}
	if payload.Field != protocol.FieldNote {
		t.Fatalf("--from-file must default to note field, got %q", payload.Field)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	printed := stdout()
	if strings.Contains(printed, "dummy-not-real") || strings.Contains(printed, secret) {
		t.Fatalf("plaintext leaked to stdout: %q", printed)
	}
	if strings.Contains(stderr(), "dummy-not-real") || strings.Contains(stderr(), secret) {
		t.Fatalf("plaintext leaked to stderr: %q", stderr())
	}
	if !strings.Contains(printed, "已新增入库") {
		t.Fatalf("missing safe success output: %q", printed)
	}
	select {
	case <-notifications:
	default:
		t.Fatal("first put did not reach the broker notifier")
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source file was not deleted: %v", err)
	}
	items, err := cli.LoadItems(cli.ItemsCachePath(configPath))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range items.Items {
		if entry.Name == "GOOGLE_SERVICES" {
			found = true
			if len(entry.Aliases) != 2 || entry.Aliases[0] != "firebase" || entry.Aliases[1] != "google-services" {
				t.Fatalf("bad cached aliases: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("new item missing from cache: %+v", items.Items)
	}
	// skip 回执不是“已入库”：来源文件必须保留，本地缓存也不得当作新写入处理。
	source2 := filepath.Join(configDir, "second-secret.txt")
	secret2 := "dummy-second-not-real"
	if err := os.WriteFile(source2, []byte(secret2), 0o600); err != nil {
		t.Fatal(err)
	}
	args2 := []string{
		"GOOGLE_SERVICES", "--from-file", source2, "--field", "note", "--category", "key",
		"--for", "command skip test", "--on-conflict", "skip", "--delete-source", "--ttl", "30",
	}
	done2 := make(chan error, 1)
	go func() { done2 <- runPut(settings, configPath, args2) }()
	requestID, requestKey, sealKey, putPayload, item = waitPutCmdPending(t, httpServer.URL, done2)
	approvePutCmd(t, httpServer.URL, approver, intake, requestID, requestKey, sealKey, putPayload, item, protocol.PutActionSkipped, 0)
	if err := <-done2; err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(source2); err != nil || string(raw) != secret2 {
		t.Fatalf("skip wrongly changed or deleted source: %q err=%v", raw, err)
	}
	if strings.Contains(stdout(), secret2) || strings.Contains(stderr(), secret2) {
		t.Fatal("skip plaintext leaked to output")
	}
	select {
	case <-notifications:
	default:
		t.Fatal("skip put did not reach the broker notifier")
	}

	// 拒绝/失败不是入库确认；即使显式 --delete-source，也必须保留源文件。
	source3 := filepath.Join(configDir, "denied-secret.txt")
	secret3 := "dummy-denied-not-real"
	if err := os.WriteFile(source3, []byte(secret3), 0o600); err != nil {
		t.Fatal(err)
	}
	args3 := []string{"DENIED_ITEM", "--from-file", source3, "--for", "command deny test", "--delete-source", "--ttl", "30"}
	done3 := make(chan error, 1)
	go func() { done3 <- runPut(settings, configPath, args3) }()
	requestID, _, _, _, _ = waitPutCmdPending(t, httpServer.URL, done3)
	denyPutCmd(t, httpServer.URL, approver, requestID)
	if err := <-done3; err == nil {
		t.Fatal("denied put unexpectedly succeeded")
	}
	if raw, err := os.ReadFile(source3); err != nil || string(raw) != secret3 {
		t.Fatalf("denied put wrongly changed or deleted source: %q err=%v", raw, err)
	}
	select {
	case <-notifications:
	default:
		t.Fatal("denied put did not reach the broker notifier")
	}

	// 入库已成功但清理失败必须是退出码 2。硬链接源文件会被拒绝覆零，
	// 两个路径上的原文都必须保留，避免静默破坏另一份文件。
	source4 := filepath.Join(configDir, "hardlinked-secret.txt")
	link4 := filepath.Join(configDir, "hardlinked-other-name.txt")
	secret4 := "dummy-hardlinked-not-real"
	if err := os.WriteFile(source4, []byte(secret4), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source4, link4); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	args4 := []string{"HARDLINKED_ITEM", "--from-file", source4, "--for", "command cleanup failure test", "--delete-source", "--ttl", "30"}
	done4 := make(chan error, 1)
	go func() { done4 <- runPut(settings, configPath, args4) }()
	requestID, requestKey, sealKey, putPayload, item = waitPutCmdPending(t, httpServer.URL, done4)
	approvePutCmd(t, httpServer.URL, approver, intake, requestID, requestKey, sealKey, putPayload, item, protocol.PutActionAdded, 0)
	err = <-done4
	var exitErr exitError
	if !errors.As(err, &exitErr) || exitErr.code != putSourceCleanupFailedExitCode {
		t.Fatalf("cleanup failure must return exit code %d, got %v", putSourceCleanupFailedExitCode, err)
	}
	for _, candidate := range []string{source4, link4} {
		if raw, err := os.ReadFile(candidate); err != nil || string(raw) != secret4 {
			t.Fatalf("hard-linked source damaged at %s: %q err=%v", candidate, raw, err)
		}
	}
}

func TestRunPutValidationRejectsMissingSourceDeleteWithoutFileAndExtraArgs(t *testing.T) {
	settings := cli.Settings{BrokerURL: "http://127.0.0.1:1", PairingToken: "token"}
	if err := runPut(settings, filepath.Join(t.TempDir(), "config"), []string{"OPENAI_API_KEY", "--for", "test"}); err == nil {
		t.Fatal("missing source accepted")
	}
	if err := runPut(settings, filepath.Join(t.TempDir(), "config"), []string{"OPENAI_API_KEY", "--stdin", "--for", "test", "--grant-lease", "2h"}); err == nil {
		t.Fatal("removed --grant-lease flag accepted")
	}
	source := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(source, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runPut(settings, filepath.Join(t.TempDir(), "config"), []string{"OPENAI_API_KEY", "--stdin", "--delete-source", "--for", "test"}); err == nil {
		t.Fatal("--delete-source without --from-file accepted")
	}
	secret := "dummy-positional-secret"
	err := runPut(settings, filepath.Join(t.TempDir(), "config"), []string{"OPENAI_API_KEY", "--stdin", "--for", "test", secret})
	if err == nil {
		t.Fatal("extra positional argument accepted")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("positional plaintext echoed in error: %v", err)
	}
}

func TestUpdateItemsCacheAfterPutCreatesCacheAndPreservesAliasesWhenOmitted(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config")
	if err := updateItemsCacheAfterPut(configPath, "OPENAI_API_KEY", []string{"openai"}); err != nil {
		t.Fatal(err)
	}
	list, err := cli.LoadItems(cli.ItemsCachePath(configPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Name != "OPENAI_API_KEY" || len(list.Items[0].Aliases) != 1 {
		t.Fatalf("cache not created correctly: %+v", list.Items)
	}
	if err := updateItemsCacheAfterPut(configPath, "openai_api_key", nil); err != nil {
		t.Fatal(err)
	}
	list, err = cli.LoadItems(cli.ItemsCachePath(configPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || len(list.Items[0].Aliases) != 1 || list.Items[0].Aliases[0] != "openai" {
		t.Fatalf("omitted aliases must preserve cache: %+v", list.Items)
	}
}

func TestRunPairPinsIntakeKeyFromClaimGrant(t *testing.T) {
	httpServer, _ := listBroker(t)
	approver := pairApprover(t, httpServer.URL)
	intake, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer intake.Clear()
	intakePub := intake.PublicBase64()
	code, raw := postPutCmdJSON(t, http.MethodPut, httpServer.URL+"/v1/vault/intake-key", approver, protocol.IntakeKeyPut{IntakePub: intakePub})
	if code != http.StatusOK {
		t.Fatalf("intake put status=%d body=%s", code, raw)
	}
	pairCode := newPairCode(t, httpServer.URL, approver)
	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config")
	settings := cli.Settings{BrokerURL: httpServer.URL, Requester: "pair-pin-test"}
	stdout := captureStdout(t)
	if err := runPair(settings, configPath, []string{"--code", pairCode}); err != nil {
		t.Fatal(err)
	}
	_ = stdout()
	loaded, err := cli.LoadSettings(configPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := cli.FindIntakePin(cli.IntakePinPath(configPath), cli.LeaseScopeID(httpServer.URL, loaded.PairingToken))
	if err != nil || pin.IntakePub != intakePub {
		t.Fatalf("pairing grant did not pin intake key: %+v err=%v", pin, err)
	}
}

func TestAutoPutFieldRoutesStructuredLongAndMultilineValues(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{"short-token", protocol.FieldPassword},
		{`"json-scalar-but-short"`, protocol.FieldPassword},
		{"line1\nline2", protocol.FieldNote},
		{`{"dummy":true}`, protocol.FieldNote},
		{`["dummy"]`, protocol.FieldNote},
		{strings.Repeat("x", 257), protocol.FieldNote},
	}
	for _, tc := range cases {
		if got := autoPutField([]byte(tc.value)); got != tc.want {
			t.Errorf("autoPutField(%q)=%s want %s", tc.value, got, tc.want)
		}
	}
}

func TestRunPutRejectsValueFlagWithoutEchoingIt(t *testing.T) {
	settings := cli.Settings{BrokerURL: "http://127.0.0.1:1", PairingToken: "token"}
	secret := "dummy-argv-secret-never-echo"
	stderr := captureStderr(t)
	err := runPut(settings, filepath.Join(t.TempDir(), "config"), []string{"OPENAI_API_KEY", "--stdin", "--value", secret, "--for", "test"})
	if err == nil {
		t.Fatal("--value accepted")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(stderr(), secret) {
		t.Fatalf("argument plaintext echoed in error output: err=%v stderr=%q", err, stderr())
	}
}

func TestReadPutFileRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := readPutFile(link); err == nil {
		t.Fatal("symlink source accepted")
	}
}

func TestReadPutEnvAndParseAliases(t *testing.T) {
	t.Setenv("EASYGET_PUT_TEST_DUMMY", "dummy-env-value")
	got, err := readPutEnv("EASYGET_PUT_TEST_DUMMY")
	if err != nil || string(got) != "dummy-env-value" {
		t.Fatalf("readPutEnv=%q err=%v", got, err)
	}
	for i := range got {
		got[i] = 0
	}
	if _, err := readPutEnv("EASYGET_PUT_TEST_MISSING"); err == nil {
		t.Fatal("missing env accepted")
	}
	aliases, err := parsePutAliases("one, two,three")
	if err != nil || len(aliases) != 3 || aliases[1] != "two" {
		t.Fatalf("aliases=%v err=%v", aliases, err)
	}
	if _, err := parsePutAliases("one,,two"); err == nil {
		t.Fatal("empty alias accepted")
	}
}

func openPutTestSource(t *testing.T, path string) (*os.File, string) {
	t.Helper()
	file, _, identity, err := cli.OpenRegularFileWithIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file, identity
}

func TestDeletePutSourceIfUnchangedRefusesChangedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.txt")
	original := []byte("dummy-original")
	if err := os.WriteFile(path, []byte("dummy-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	originalFile, identity := openPutTestSource(t, path)
	if err := deletePutSourceIfUnchanged(path, originalFile, identity, original); err == nil {
		t.Fatal("changed source accepted for deletion")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "dummy-changed" {
		t.Fatalf("changed source was altered: %q err=%v", raw, err)
	}

	unchanged := filepath.Join(dir, "unchanged.txt")
	if err := os.WriteFile(unchanged, original, 0o600); err != nil {
		t.Fatal(err)
	}
	unchangedFile, unchangedIdentity := openPutTestSource(t, unchanged)
	if err := deletePutSourceIfUnchanged(unchanged, unchangedFile, unchangedIdentity, original); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(unchanged); !os.IsNotExist(err) {
		t.Fatalf("unchanged source was not deleted: %v", err)
	}
	for i := range original {
		original[i] = 0
	}
}

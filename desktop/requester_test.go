package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateConfig(t *testing.T) (desktopDir, cliCfgPath string) {
	t.Helper()
	origDirFn, origCLI := configDirFn, easyGetConfigPathFn
	t.Cleanup(func() {
		configDirFn = origDirFn
		easyGetConfigPathFn = origCLI
	})
	root := t.TempDir()
	desktopDir = filepath.Join(root, "desktop")
	cliCfgPath = filepath.Join(root, "cli", "config")
	configDirFn = func() (string, error) { return desktopDir, nil }
	easyGetConfigPathFn = func() string { return cliCfgPath }
	return desktopDir, cliCfgPath
}

func readSavedConfig(t *testing.T, desktopDir string) config {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(desktopDir, "desktop.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPairApproverMintsSeparateRequesterToken(t *testing.T) {
	desktopDir, cliCfgPath := isolateConfig(t)
	fb := newFakeBroker(t)
	app := &App{emit: func(string) {}}

	if _, err := app.Pair(fb.URL(), "APPROVER-CODE"); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if len(fb.roles()) != 1 || fb.roles()[0] != "requester" {
		t.Fatalf("pair-code roles = %v, want one requester code", fb.roles())
	}
	saved := readSavedConfig(t, desktopDir)
	if saved.Token != fbApproverToken || saved.Role != "approver" {
		t.Fatalf("approver identity not kept: %+v", saved)
	}
	if saved.RequesterToken != fbRequesterToken || saved.RequesterDeviceID != fbRequesterID {
		t.Fatalf("requester token/device not saved: %+v", saved)
	}
	cliRaw, err := os.ReadFile(cliCfgPath)
	if err != nil {
		t.Fatalf("easyGet config not written: %v", err)
	}
	if !strings.Contains(string(cliRaw), "pairing_token="+fbRequesterToken) || strings.Contains(string(cliRaw), fbApproverToken) {
		t.Fatalf("easyGet config must hold only the requester token:\n%s", cliRaw)
	}
	app.mu.Lock()
	reqTok := app.requester.PairingToken
	app.mu.Unlock()
	if reqTok != fbRequesterToken {
		t.Fatalf("GUI requester token = %q, want requester token", reqTok)
	}
}

func TestPairRequesterRoleWritesItsOwnTokenWithoutMinting(t *testing.T) {
	desktopDir, cliCfgPath := isolateConfig(t)
	fb := newFakeBroker(t)
	app := &App{emit: func(string) {}}
	if _, err := app.Pair(fb.URL(), "REQUESTER-CODE"); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if len(fb.roles()) != 0 {
		t.Fatalf("requester pairing minted extra codes: %v", fb.roles())
	}
	saved := readSavedConfig(t, desktopDir)
	if saved.Role != "requester" || saved.Token != fbRequesterToken || saved.RequesterToken != "" {
		t.Fatalf("requester config = %+v", saved)
	}
	cliRaw, _ := os.ReadFile(cliCfgPath)
	if !strings.Contains(string(cliRaw), "pairing_token="+fbRequesterToken) {
		t.Fatalf("easyGet config missing requester token:\n%s", cliRaw)
	}
}

func TestStartupUpgradeMintsRequesterTokenForLegacyApprover(t *testing.T) {
	desktopDir, cliCfgPath := isolateConfig(t)
	fb := newFakeBroker(t)
	legacy := config{BrokerURL: fb.URL(), Token: fbApproverToken, Role: "approver", DeviceName: "ws"}
	if err := saveConfig(legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cliCfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	leaked := "broker_url=" + fb.URL() + "\npairing_token=" + fbApproverToken + "\nlease=2h\n"
	if err := os.WriteFile(cliCfgPath, []byte(leaked), 0o600); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	app.emit = func(string) {}
	if err := app.ensureRequesterToken(); err != nil {
		t.Fatalf("ensureRequesterToken: %v", err)
	}
	cliRaw, _ := os.ReadFile(cliCfgPath)
	text := string(cliRaw)
	if strings.Contains(text, fbApproverToken) || !strings.Contains(text, "pairing_token="+fbRequesterToken) || !strings.Contains(text, "lease=2h") {
		t.Fatalf("upgrade must swap leaked approver token for a requester token and keep other keys:\n%s", text)
	}
	if saved := readSavedConfig(t, desktopDir); saved.RequesterToken != fbRequesterToken {
		t.Fatalf("requester token not persisted: %+v", saved)
	}
	if err := app.ensureRequesterToken(); err != nil || len(fb.roles()) != 1 {
		t.Fatalf("second ensure must be a no-op, err=%v codes=%v", err, fb.roles())
	}
}

func TestStartupUpgradeKeepsUsersIndependentEasyGetToken(t *testing.T) {
	desktopDir, cliCfgPath := isolateConfig(t)
	fb := newFakeBroker(t)
	if err := saveConfig(config{BrokerURL: fb.URL(), Token: fbApproverToken, Role: "approver"}); err != nil {
		t.Fatal(err)
	}
	own := "broker_url=https://other.example.com\npairing_token=users-own-requester\n"
	if err := os.MkdirAll(filepath.Dir(cliCfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliCfgPath, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	if err := app.ensureRequesterToken(); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(cliCfgPath); string(raw) != own {
		t.Fatalf("independent easyGet config was rewritten:\n%s", raw)
	}
	if saved := readSavedConfig(t, desktopDir); saved.RequesterToken != fbRequesterToken {
		t.Fatalf("GUI still needs its own requester token: %+v", saved)
	}
}

func TestRequestValueNeverUsesApproverToken(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	app := &App{cfg: config{BrokerURL: fb.URL(), Token: fbApproverToken, Role: "approver"}}
	app.requester = app.cfg.requesterClient()
	if _, err := app.RequestValue("OPENAI_API_KEY", "test", 5); err == nil {
		t.Fatal("RequestValue without requester token must fail")
	}
	if len(fb.auths()) != 0 {
		t.Fatalf("approver token reached /v1/request: %v", fb.auths())
	}

	app.cfg.RequesterToken = fbRequesterToken
	app.requester = app.cfg.requesterClient()
	if _, err := app.RequestValue("OPENAI_API_KEY", "test", 5); err == nil || !strings.Contains(err.Error(), "未被批准") {
		t.Fatalf("RequestValue = %v, want denied", err)
	}
	if len(fb.auths()) != 1 || fb.auths()[0] != fbRequesterToken {
		t.Fatalf("/v1/request auth = %v, want requester token only", fb.auths())
	}
}

func TestUnpairRevokesMintedRequesterDevice(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	fb := newFakeBroker(t)
	fb.setVault(sealTestBlob(t, testVaultKey, testPlainJSON), "wrap-fixture")
	app := &App{emit: func(string) {}}
	if _, err := app.Pair(fb.URL(), "APPROVER-CODE"); err != nil {
		t.Fatal(err)
	}
	if err := app.Unpair(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fb.revokedIDs(), ",")
	if !strings.Contains(got, fbApproverID) || !strings.Contains(got, fbRequesterID) {
		t.Fatalf("revoked = %v, want approver and minted requester", fb.revokedIDs())
	}
	gets := len(fb.getQueries())
	if changed, err := app.pullVault(); changed || err != nil || len(fb.getQueries()) != gets {
		t.Fatalf("background pull after unpair must be a no-op: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(filepath.Join(desktopDir, "vault-cache.json")); !os.IsNotExist(err) {
		t.Fatalf("vault cache must stay deleted after unpair: %v", err)
	}
}

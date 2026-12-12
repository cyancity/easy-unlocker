package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func testVaultFixture() *vault {
	return &vault{
		key: []byte("0123456789abcdef0123456789abcdef"),
		plain: vaultPlaintext{
			VaultID: "vault-test-1",
			Items: []vaultItem{
				{ID: "1", Name: "my-ca", Secret: "CA_PRIVATE_KEY_MUST_NOT_LEAVE", Note: "CA_NOTE_MUST_NOT_LEAVE"},
				{ID: "2", Name: "OPENAI_API_KEY", Aliases: []string{"openai"}, Secret: "sk-fixture-secret", Note: "note-fixture"},
			},
		},
		updated: "2026-12-10T00:00:00Z",
	}
}

func TestApproveSignRequiresFreshPasswordWithoutDeciding(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()

	var decideCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/device/pending":
			_ = json.NewEncoder(w).Encode([]pendingView{{
				RequestID:     "req-sign-1",
				Item:          "my-ca",
				Mode:          protocol.ModeSign,
				Purpose:       "ssh prod",
				State:         "waiting",
				SealPublicKey: key.PublicBase64(),
				PublicKey:     "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest",
				SSHUser:       "ubuntu",
				CertTTL:       300,
			}})
		case "/v1/decision/req-sign-1":
			decideCount.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app := &App{
		cfg:    config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"},
		vault:  testVaultFixture(),
		cached: vaultCache{Wrap: mustTestWrapJSON(testVaultFixture().key, testVaultPassword)},
	}
	err = app.Approve("req-sign-1", "my-ca", "secret")
	if err == nil || !strings.Contains(err.Error(), "重新输入库密码") {
		t.Fatalf("Approve(sign) = %v, want fresh-password rejection error", err)
	}
	if decideCount.Load() != 0 {
		t.Fatalf("decision endpoint called %d times for sign request, want 0", decideCount.Load())
	}
}

func TestPendingDecodesDeliveryTargetLeaseAndItems(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/device/pending" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[
			{
				"request_id": "req-file-1",
				"item": "WEBHOOK_SECRET",
				"mode": "write",
				"purpose": "write bridge env",
				"ttl": 300,
				"target": "/srv/app/.env",
				"requester": "agent@host",
				"delivery": "file",
				"state": "waiting",
				"lease_ttl": 0
			},
			{
				"request_id": "req-bundle-1",
				"item": "#bundle",
				"mode": "write",
				"purpose": "run tests",
				"ttl": 600,
				"requester": "agent@host",
				"delivery": "ephemeral",
				"state": "waiting",
				"lease_ttl": 7200,
				"items": [
					{"env": "OPENAI_API_KEY", "item": "openai"},
					{"env": "DEPLOY_KEY", "item": "deploy", "field": "note"}
				]
			}
		]`))
	}))
	defer srv.Close()

	app := &App{cfg: config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"}}
	list, err := app.Pending()
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(list) = %d, want 2", len(list))
	}
	if list[0].Delivery != protocol.DeliveryFile || list[0].Target != "/srv/app/.env" {
		t.Fatalf("file pending mismatch: %+v", list[0])
	}
	if list[1].Delivery != protocol.DeliveryEphemeral || list[1].LeaseTTL != 7200 || len(list[1].Items) != 2 {
		t.Fatalf("bundle pending mismatch: %+v", list[1])
	}
	if list[1].Items[1].Env != "DEPLOY_KEY" || list[1].Items[1].Field != "note" {
		t.Fatalf("bundle items[1] mismatch: %+v", list[1].Items[1])
	}
}

func TestApproveSingleItemLeaseEncodingAndFileDeliveryRequiresFreshPassword(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()

	var mu sync.Mutex
	envelopes := make(map[string]string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/device/pending":
			_ = json.NewEncoder(w).Encode([]pendingView{
				{
					RequestID:     "req-eph-lease",
					Item:          "OPENAI_API_KEY",
					Mode:          protocol.ModeWrite,
					Delivery:      protocol.DeliveryEphemeral,
					LeaseTTL:      7200,
					State:         "waiting",
					SealPublicKey: key.PublicBase64(),
				},
				{
					RequestID:     "req-file-reject",
					Item:          "OPENAI_API_KEY",
					Mode:          protocol.ModeWrite,
					Delivery:      protocol.DeliveryFile,
					Target:        "/tmp/out.env",
					LeaseTTL:      7200,
					State:         "waiting",
					SealPublicKey: key.PublicBase64(),
				},
				{
					RequestID:     "req-empty-delivery-reject",
					Item:          "OPENAI_API_KEY",
					Mode:          protocol.ModeWrite,
					Delivery:      "",
					Target:        "/tmp/out.env",
					State:         "waiting",
					SealPublicKey: key.PublicBase64(),
				},
			})
		default:
			if strings.HasPrefix(r.URL.Path, "/v1/decision/") {
				rid := strings.TrimPrefix(r.URL.Path, "/v1/decision/")
				var body struct {
					Decision string `json:"decision"`
					Payload  string `json:"payload"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				envelopes[rid] = body.Payload
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app := &App{
		cfg:    config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"},
		vault:  testVaultFixture(),
		cached: vaultCache{Wrap: mustTestWrapJSON(testVaultFixture().key, testVaultPassword)},
	}

	if err := app.Approve("req-eph-lease", "", ""); err == nil || !strings.Contains(err.Error(), "重新输入库密码") {
		t.Fatalf("Approve(ephemeral+lease) without fresh password = %v, want fresh-password rejection", err)
	}
	if err := app.ApproveConfirmed("req-eph-lease", "", "", 7200, testVaultPassword); err != nil {
		t.Fatalf("ApproveConfirmed(ephemeral+lease): %v", err)
	}
	plainEph, err := boxpayload.Open(key, "req-eph-lease", envelopes["req-eph-lease"])
	if err != nil {
		t.Fatalf("Open(ephemeral+lease): %v", err)
	}
	bundle, err := protocol.DecodeBundlePayload(plainEph, 7200)
	if err != nil {
		t.Fatalf("DecodeBundlePayload(ephemeral+lease): %v", err)
	}
	if bundle.LeaseTTL != 7200 || len(bundle.Items) != 1 || bundle.Items[0].Value != "sk-fixture-secret" {
		t.Fatalf("unexpected bundle payload: %+v", bundle)
	}

	for _, rid := range []string{"req-file-reject", "req-empty-delivery-reject"} {
		err := app.Approve(rid, "", "")
		if err == nil || !strings.Contains(err.Error(), "重新输入库密码") {
			t.Fatalf("Approve(%s) without fresh password = %v, want fresh-password rejection", rid, err)
		}
		mu.Lock()
		_, decided := envelopes[rid]
		mu.Unlock()
		if decided {
			t.Fatalf("decision endpoint was called for unconfirmed file request %s", rid)
		}
		if err := app.ApproveConfirmed(rid, "", "", leaseUnchosen, testVaultPassword); err != nil {
			t.Fatalf("ApproveConfirmed(%s): %v", rid, err)
		}
		plain, err := boxpayload.Open(key, rid, envelopes[rid])
		if err != nil {
			t.Fatalf("Open(%s): %v", rid, err)
		}
		if string(plain) != "sk-fixture-secret" {
			t.Fatalf("file delivery envelope plain = %q, want fixture secret", plain)
		}
	}
}

func TestSaveConfigRoleSeparationAndStartupCleanupNotice(t *testing.T) {
	origDirFn := configDirFn
	origCLICfgFn := easyGetConfigPathFn
	t.Cleanup(func() {
		configDirFn = origDirFn
		easyGetConfigPathFn = origCLICfgFn
	})

	tmpDir := t.TempDir()
	desktopDir := filepath.Join(tmpDir, "desktop")
	cliCfgPath := filepath.Join(tmpDir, "cli", "config")
	configDirFn = func() (string, error) { return desktopDir, nil }
	easyGetConfigPathFn = func() string { return cliCfgPath }

	// 1) Saving approver config must NOT write token into easyGet config.
	approverCfg := config{
		BrokerURL:  "https://broker.example.com",
		Token:      "approver-token-fixture",
		Role:       "approver",
		DeviceName: "workstation",
	}
	if err := saveConfig(approverCfg); err != nil {
		t.Fatalf("saveConfig(approver): %v", err)
	}
	if _, err := os.Stat(cliCfgPath); !os.IsNotExist(err) {
		t.Fatalf("approver saveConfig unexpectedly created easyGet config: %v", err)
	}

	// 2) A requester config writes its own token into easyGet config.
	requesterCfg := config{
		BrokerURL:  "https://broker.example.com",
		Token:      "requester-token-fixture",
		Role:       "requester",
		DeviceName: "workstation-req",
	}
	if err := saveConfig(requesterCfg); err != nil {
		t.Fatalf("saveConfig(requester): %v", err)
	}
	if err := writeEasyGetConfig(approverCfg); err != nil {
		t.Fatalf("writeEasyGetConfig(approver): %v", err)
	}
	if _, err := os.Stat(cliCfgPath); !os.IsNotExist(err) {
		t.Fatalf("approver without requester token must not create easyGet config: %v", err)
	}
	if err := writeEasyGetConfig(requesterCfg); err != nil {
		t.Fatalf("writeEasyGetConfig(requester): %v", err)
	}
	cliRaw, err := os.ReadFile(cliCfgPath)
	if err != nil || !strings.Contains(string(cliRaw), "pairing_token=requester-token-fixture") {
		t.Fatalf("requester saveConfig did not write easyGet config: %q %v", cliRaw, err)
	}

	// 3) Simulate upgraded install where old desktop leaked approver token into easyGet config.
	if err := saveConfig(approverCfg); err != nil {
		t.Fatalf("saveConfig(approver re-save): %v", err)
	}
	leaked := strings.Join([]string{
		"# user comment",
		"broker_url=https://broker.example.com",
		"requester=dev@host",
		"pairing_token=approver-token-fixture",
		"lease=2h",
		"",
	}, "\n")
	if err := os.WriteFile(cliCfgPath, []byte(leaked), 0o600); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	notice := app.ConsumeStartupNotice()
	if notice == "" || !strings.Contains(notice, "approver") || !strings.Contains(notice, "requester") {
		t.Fatalf("ConsumeStartupNotice() = %q, want clear security notice", notice)
	}
	if again := app.ConsumeStartupNotice(); again != "" {
		t.Fatalf("second ConsumeStartupNotice() = %q, want empty", again)
	}
	cleanedRaw, err := os.ReadFile(cliCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cleanedText := string(cleanedRaw)
	if strings.Contains(cleanedText, "approver-token-fixture") || strings.Contains(cleanedText, "pairing_token") {
		t.Fatalf("leaked approver token still present in easyGet config:\n%s", cleanedText)
	}
	if !strings.Contains(cleanedText, "# user comment") || !strings.Contains(cleanedText, "requester=dev@host") || !strings.Contains(cleanedText, "lease=2h") {
		t.Fatalf("cleanup dropped unrelated easyGet config keys:\n%s", cleanedText)
	}

	// 4) Subsequent startup finds nothing to clean and shows no notice.
	app2 := NewApp()
	if notice2 := app2.ConsumeStartupNotice(); notice2 != "" {
		t.Fatalf("subsequent startup should not repeat notice, got %q", notice2)
	}

	// 5) Separate requester token in easyGet config must remain untouched.
	separate := "broker_url=https://broker.example.com\npairing_token=independent-requester-tok\n"
	if err := os.WriteFile(cliCfgPath, []byte(separate), 0o600); err != nil {
		t.Fatal(err)
	}
	app3 := NewApp()
	if notice3 := app3.ConsumeStartupNotice(); notice3 != "" {
		t.Fatalf("independent requester token triggered notice: %q", notice3)
	}
	afterRaw, _ := os.ReadFile(cliCfgPath)
	if string(afterRaw) != separate {
		t.Fatalf("independent requester config was modified: %q", string(afterRaw))
	}
}

func TestSaveConfigAndVaultCacheHardenPrivateFileAndFailClosed(t *testing.T) {
	origDirFn := configDirFn
	origCLICfgFn := easyGetConfigPathFn
	origHardenFn := hardenPrivateFileFn
	t.Cleanup(func() {
		configDirFn = origDirFn
		easyGetConfigPathFn = origCLICfgFn
		hardenPrivateFileFn = origHardenFn
	})

	desktopDir := filepath.Join(t.TempDir(), "desktop")
	configDirFn = func() (string, error) { return desktopDir, nil }
	easyGetConfigPathFn = func() string { return filepath.Join(t.TempDir(), "cli", "config") }

	var hardened []string
	hardenPrivateFileFn = func(path string) error {
		hardened = append(hardened, path)
		return origHardenFn(path)
	}

	if err := saveConfig(config{BrokerURL: "https://broker.example.com", Token: "tok", Role: "approver"}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	if err := saveVaultCache(vaultCache{Blob: "blob-data", Wrap: "wrap-data", UpdatedAt: "2026-12-10T00:00:00Z"}); err != nil {
		t.Fatalf("saveVaultCache: %v", err)
	}
	if len(hardened) != 2 {
		t.Fatalf("hardenPrivateFile called %d times, want 2 (desktop.json + vault-cache.json)", len(hardened))
	}
	if runtime.GOOS != "windows" {
		for _, fname := range []string{"desktop.json", "vault-cache.json"} {
			info, err := os.Stat(filepath.Join(desktopDir, fname))
			if err != nil {
				t.Fatalf("stat %s: %v", fname, err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode = %o, want 0600", fname, info.Mode().Perm())
			}
		}
	}

	// Fail closed when ACL hardening fails: do not write target or leave temp files.
	failDir := filepath.Join(t.TempDir(), "fail-desktop")
	configDirFn = func() (string, error) { return failDir, nil }
	hardenPrivateFileFn = func(string) error { return errors.New("simulated ACL failure") }

	if err := saveConfig(config{BrokerURL: "https://broker.example.com", Token: "tok", Role: "approver"}); err == nil {
		t.Fatal("saveConfig succeeded despite hardenPrivateFile error")
	}
	if err := saveVaultCache(vaultCache{Blob: "blob"}); err == nil {
		t.Fatal("saveVaultCache succeeded despite hardenPrivateFile error")
	}
	entries, err := os.ReadDir(failDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed private writes left %d files behind", len(entries))
	}
}

func TestNewAppHardensExistingFilesAndWarnsOnFailure(t *testing.T) {
	origDirFn := configDirFn
	origCLICfgFn := easyGetConfigPathFn
	origHardenFn := hardenPrivateFileFn
	t.Cleanup(func() {
		configDirFn = origDirFn
		easyGetConfigPathFn = origCLICfgFn
		hardenPrivateFileFn = origHardenFn
	})

	desktopDir := filepath.Join(t.TempDir(), "desktop")
	if err := os.MkdirAll(desktopDir, 0o700); err != nil {
		t.Fatal(err)
	}
	desktopJSON := filepath.Join(desktopDir, "desktop.json")
	vaultCacheJSON := filepath.Join(desktopDir, "vault-cache.json")
	if err := os.WriteFile(desktopJSON, []byte(`{"broker_url":"https://broker.example.com","token":"approver-tok","role":"approver"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultCacheJSON, []byte(`{"blob":"b","wrap":"w"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	configDirFn = func() (string, error) { return desktopDir, nil }
	easyGetConfigPathFn = func() string { return filepath.Join(t.TempDir(), "cli", "config") }

	var hardened []string
	hardenPrivateFileFn = func(path string) error {
		hardened = append(hardened, path)
		return origHardenFn(path)
	}
	app := NewApp()
	if notice := app.ConsumeStartupNotice(); notice != "" {
		t.Fatalf("unexpected startup notice when hardening succeeds: %q", notice)
	}
	if len(hardened) != 2 || hardened[0] != desktopJSON || hardened[1] != vaultCacheJSON {
		t.Fatalf("startup hardened paths = %v, want [%s %s]", hardened, desktopJSON, vaultCacheJSON)
	}

	// Hardening failure on startup must surface a startupNotice.
	hardenPrivateFileFn = func(string) error { return errors.New("simulated startup ACL error") }
	appFail := NewApp()
	notice := appFail.ConsumeStartupNotice()
	if !strings.Contains(notice, "desktop.json") || !strings.Contains(notice, "vault-cache.json") {
		t.Fatalf("startup hardening failure notice = %q, want both files mentioned", notice)
	}
}

func TestNewAppWarnsOnSymlinkedAndFailedEasyGetCleanup(t *testing.T) {
	origDirFn := configDirFn
	origCLICfgFn := easyGetConfigPathFn
	origHardenFn := hardenPrivateFileFn
	t.Cleanup(func() {
		configDirFn = origDirFn
		easyGetConfigPathFn = origCLICfgFn
		hardenPrivateFileFn = origHardenFn
	})

	desktopDir := filepath.Join(t.TempDir(), "desktop")
	configDirFn = func() (string, error) { return desktopDir, nil }
	if err := saveConfig(config{BrokerURL: "https://broker.example.com", Token: "approver-sym-tok", Role: "approver"}); err != nil {
		t.Fatal(err)
	}

	// 1) Cleanup write failure produces warning startupNotice.
	cliCfgFail := filepath.Join(t.TempDir(), "config")
	leaked := "broker_url=https://broker.example.com\npairing_token=approver-sym-tok\n"
	if err := os.WriteFile(cliCfgFail, []byte(leaked), 0o600); err != nil {
		t.Fatal(err)
	}
	easyGetConfigPathFn = func() string { return cliCfgFail }
	hardenPrivateFileFn = func(path string) error {
		if strings.HasPrefix(filepath.Base(path), ".eu-tmp-") {
			return errors.New("simulated cleanup ACL error")
		}
		return origHardenFn(path)
	}
	appFail := NewApp()
	noticeFail := appFail.ConsumeStartupNotice()
	if !strings.Contains(noticeFail, "清理 easyGet 配置") || !strings.Contains(noticeFail, "失败") {
		t.Fatalf("cleanup failure notice = %q, want failure warning", noticeFail)
	}
	hardenPrivateFileFn = origHardenFn

	// 2) Symlinked CLI config is not clobbered and warns user to clean real target.
	if runtime.GOOS == "windows" {
		return
	}
	realTarget := filepath.Join(t.TempDir(), "dotfiles-config")
	if err := os.WriteFile(realTarget, []byte(leaked), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(t.TempDir(), "config")
	if err := os.Symlink(realTarget, linkPath); err != nil {
		t.Fatal(err)
	}
	easyGetConfigPathFn = func() string { return linkPath }
	appSym := NewApp()
	noticeSym := appSym.ConsumeStartupNotice()
	if !strings.Contains(noticeSym, "符号链接") {
		t.Fatalf("symlinked CLI config notice = %q, want symlink warning", noticeSym)
	}
	linfo, err := os.Lstat(linkPath)
	if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink should remain untouched on refusal, got mode=%v err=%v", linfo, err)
	}
}

func TestVaultConcurrentReadApproveLockUnlockRace(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/device/pending":
			_ = json.NewEncoder(w).Encode([]pendingView{{
				RequestID:     "req-race-1",
				Item:          "OPENAI_API_KEY",
				Mode:          protocol.ModeWrite,
				Delivery:      protocol.DeliveryEphemeral,
				State:         "waiting",
				SealPublicKey: key.PublicBase64(),
			}})
		case "/v1/decision/req-race-1":
			var body struct {
				Payload string `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			plain, oerr := boxpayload.Open(key, "req-race-1", body.Payload)
			if oerr != nil || string(plain) != "sk-fixture-secret" {
				http.Error(w, "bad payload", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app := &App{
		cfg:   config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"},
		vault: testVaultFixture(),
		clipboardSet: func(_ context.Context, _ string) error {
			return nil
		},
	}

	const loops = 60
	var wg sync.WaitGroup
	wg.Add(5)

	go func() {
		defer wg.Done()
		for i := 0; i < loops; i++ {
			app.Lock()
			app.mu.Lock()
			app.vault = testVaultFixture()
			app.mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < loops; i++ {
			items, err := app.Items()
			if err == nil && len(items) != 2 {
				t.Errorf("unexpected item count: %d", len(items))
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < loops; i++ {
			_ = app.CopyItem("OPENAI_API_KEY", "secret")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < loops; i++ {
			err := app.Approve("req-race-1", "", "")
			if err != nil && err.Error() != "库已锁上，请先解锁" {
				t.Errorf("unexpected Approve error under lock race: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < loops; i++ {
			_ = app.Status()
		}
	}()

	wg.Wait()
}

func TestFrontendPendingCardRendering(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node binary required to test frontend/dist/approve.js: %v", err)
	}
	script := `
const fs = require("fs");
const vm = require("vm");
const code = fs.readFileSync("frontend/dist/approve.js", "utf8");
const sandbox = {
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c])),
  ic: (name) => "<svg>" + name + "</svg>",
  fmtTtl: (s) => String(s),
  setInterval: () => 0,
  document: { querySelectorAll: () => [] },
};
vm.createContext(sandbox);
vm.runInContext(code, sandbox);

const signHtml = sandbox.pendingCard({
  request_id: "r-sign", item: "prod-ca", mode: "sign", purpose: "ssh login",
  requester: "dev@host", ssh_user: "ubuntu", cert_ttl: 300, expires_at: "2026-12-10T12:00:00Z"
}, []);
if (!signHtml.includes("approve-btn") || !signHtml.includes("req-alt") || !signHtml.includes("approve-password") || !signHtml.includes("deny-btn")) {
  throw new Error("sign card must render approve button, CA selector, password confirm and deny button: " + signHtml);
}
if (signHtml.includes("请在手机上批准")) {
  throw new Error("sign card must not claim phone-only approval: " + signHtml);
}

const fileHtml = sandbox.pendingCard({
  request_id: "r-file", item: "WEBHOOK_SECRET", mode: "write", purpose: "bridge",
  delivery: "file", target: "/srv/app/.env", lease_ttl: 7200, requester: "agent@host", expires_at: "2026-12-10T12:00:00Z"
}, []);
if (!fileHtml.includes("file-delivery") || !fileHtml.includes("落盘写入") || !fileHtml.includes("/srv/app/.env") || !fileHtml.includes("approve-btn") || !fileHtml.includes("approve-password") || !fileHtml.includes("deny-btn")) {
  throw new Error("file delivery card missing risk markers, target path, approve button or password confirm: " + fileHtml);
}
if (fileHtml.includes("请在手机上批准") || fileHtml.includes("免批租约") || fileHtml.includes("2 小时")) {
  throw new Error("file delivery card must not claim phone-only approval or lease labels: " + fileHtml);
}

const ephHtml = sandbox.pendingCard({
  request_id: "r-eph", item: "OPENAI_API_KEY", mode: "write", purpose: "job",
  delivery: "ephemeral", lease_ttl: 7200, requester: "agent@host", expires_at: "2026-12-10T12:00:00Z"
}, []);
if (!ephHtml.includes("不落盘") || !ephHtml.includes("2 小时") || !ephHtml.includes("approve-btn") || ephHtml.includes("file-delivery")) {
  throw new Error("ephemeral lease card mismatch: " + ephHtml);
}

const bundleHtml = sandbox.pendingCard({
  request_id: "r-bundle", item: "#bundle", mode: "write", purpose: "tests",
  delivery: "ephemeral", lease_ttl: 900, requester: "agent@host",
  items: [{ env: "OPENAI_API_KEY", item: "openai" }, { env: "DEPLOY_KEY", item: "deploy", field: "note" }],
  expires_at: "2026-12-10T12:00:00Z"
}, []);
if (!bundleHtml.includes("approve-btn") || !bundleHtml.includes("approve-password") || !bundleHtml.includes("OPENAI_API_KEY = openai") || !bundleHtml.includes("DEPLOY_KEY = deploy") || !bundleHtml.includes("15 分钟")) {
  throw new Error("bundle card mismatch: " + bundleHtml);
}

const anomalousBundleHtml = sandbox.pendingCard({
  request_id: "r-bundle-bad", item: "#bundle", mode: "write", purpose: "bad",
  delivery: "file", lease_ttl: 900, requester: "agent@host",
  items: [{ env: "A", item: "a" }], expires_at: "2026-12-10T12:00:00Z"
}, []);
if (anomalousBundleHtml.includes("不落盘") || anomalousBundleHtml.includes("approve-btn") || anomalousBundleHtml.includes("15 分钟")) {
  throw new Error("non-ephemeral #bundle must not display ephemeral or lease labels: " + anomalousBundleHtml);
}

const unknownModeHtml = sandbox.pendingCard({
  request_id: "r-unknown", item: "X", mode: "other", purpose: "weird",
  delivery: "ephemeral", requester: "agent@host", expires_at: "2026-12-10T12:00:00Z"
}, []);
if (unknownModeHtml.includes("approve-btn") || !unknownModeHtml.includes("桌面端不支持该请求模式")) {
  throw new Error("unknown mode must be blocked in UI: " + unknownModeHtml);
}

const cardMalformedHtml = sandbox.pendingCard({
  request_id: "r-malformed", item: "#ITEMS", mode: "write", purpose: "bad",
  delivery: "ephemeral", requester: "agent@host", expires_at: "2026-12-10T12:00:00Z",
  card: { kind: "malformed", title: "#ITEMS", delivery_kind: "memory", approvable: false, block_reason: "保留条目名格式不规范，已拒绝批准", highlights: [] }
}, []);
if (cardMalformedHtml.includes("approve-btn") || !cardMalformedHtml.includes("保留条目名格式不规范，已拒绝批准")) {
  throw new Error("malformed card from backend must be blocked in UI: " + cardMalformedHtml);
}

const cardOverrideBlockHtml = sandbox.pendingCard({
  request_id: "r-override", item: "OPENAI_API_KEY", mode: "write", purpose: "ok",
  delivery: "ephemeral", requester: "agent@host", expires_at: "2026-12-10T12:00:00Z",
  card: { kind: "single", title: "OPENAI_API_KEY", delivery_kind: "disk", target: "/srv/.env", approvable: false, block_reason: "落盘写入请求请在手机上批准", highlights: [] }
}, []);
if (cardOverrideBlockHtml.includes("approve-btn") || !cardOverrideBlockHtml.includes("落盘写入请求请在手机上批准") || !cardOverrideBlockHtml.includes("/srv/.env")) {
  throw new Error("backend r.card verdict must take precedence over raw fields: " + cardOverrideBlockHtml);
}
console.log("OK");
`
	cmd := exec.Command(nodeBin, "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("approve.js test failed: %v\n%s", err, string(out))
	}
}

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

func TestApproveEndToEndRejectsSignWithoutDeciding(t *testing.T) {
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
		cfg:   config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"},
		vault: testVaultFixture(),
	}
	err = app.Approve("req-sign-1", "my-ca", "secret")
	if err == nil || !strings.Contains(err.Error(), "SSH") {
		t.Fatalf("Approve(sign) = %v, want SSH sign rejection error", err)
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

func TestApproveSingleItemLeaseEncodingAndNoLeaseOnFileDelivery(t *testing.T) {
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
					RequestID:     "req-file-nolease",
					Item:          "OPENAI_API_KEY",
					Mode:          protocol.ModeWrite,
					Delivery:      protocol.DeliveryFile,
					Target:        "/tmp/out.env",
					LeaseTTL:      7200,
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
		cfg:   config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"},
		vault: testVaultFixture(),
	}

	if err := app.Approve("req-eph-lease", "", ""); err != nil {
		t.Fatalf("Approve(ephemeral+lease): %v", err)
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

	if err := app.Approve("req-file-nolease", "", ""); err != nil {
		t.Fatalf("Approve(file): %v", err)
	}
	plainFile, err := boxpayload.Open(key, "req-file-nolease", envelopes["req-file-nolease"])
	if err != nil {
		t.Fatalf("Open(file): %v", err)
	}
	if string(plainFile) != "sk-fixture-secret" {
		t.Fatalf("file delivery payload = %q, want raw secret without lease bundle", string(plainFile))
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

	// 2) Saving requester config MAY write token into easyGet config.
	requesterCfg := config{
		BrokerURL:  "https://broker.example.com",
		Token:      "requester-token-fixture",
		Role:       "requester",
		DeviceName: "workstation-req",
	}
	if err := saveConfig(requesterCfg); err != nil {
		t.Fatalf("saveConfig(requester): %v", err)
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
if (signHtml.includes("approve-btn") || signHtml.includes("req-alt")) {
  throw new Error("sign card must not render approve button or alt selector: " + signHtml);
}
if (!signHtml.includes("SSH 签名请求请在手机上批准") || !signHtml.includes("deny-btn")) {
  throw new Error("sign card missing phone-only notice or deny button: " + signHtml);
}

const fileHtml = sandbox.pendingCard({
  request_id: "r-file", item: "WEBHOOK_SECRET", mode: "write", purpose: "bridge",
  delivery: "file", target: "/srv/app/.env", requester: "agent@host", expires_at: "2026-12-10T12:00:00Z"
}, []);
if (!fileHtml.includes("file-delivery") || !fileHtml.includes("落盘写入") || !fileHtml.includes("/srv/app/.env") || !fileHtml.includes("确认落盘并批准")) {
  throw new Error("file delivery card missing risk markers or target path: " + fileHtml);
}

const ephHtml = sandbox.pendingCard({
  request_id: "r-eph", item: "OPENAI_API_KEY", mode: "write", purpose: "job",
  delivery: "ephemeral", lease_ttl: 7200, requester: "agent@host", expires_at: "2026-12-10T12:00:00Z"
}, []);
if (!ephHtml.includes("不落盘") || !ephHtml.includes("2 小时") || ephHtml.includes("file-delivery")) {
  throw new Error("ephemeral lease card mismatch: " + ephHtml);
}

const bundleHtml = sandbox.pendingCard({
  request_id: "r-bundle", item: "#bundle", mode: "write", purpose: "tests",
  delivery: "ephemeral", lease_ttl: 900, requester: "agent@host",
  items: [{ env: "OPENAI_API_KEY", item: "openai" }, { env: "DEPLOY_KEY", item: "deploy", field: "note" }],
  expires_at: "2026-12-10T12:00:00Z"
}, []);
if (bundleHtml.includes("approve-btn") || !bundleHtml.includes("OPENAI_API_KEY = openai") || !bundleHtml.includes("DEPLOY_KEY = deploy") || !bundleHtml.includes("15 分钟")) {
  throw new Error("bundle card mismatch: " + bundleHtml);
}
console.log("OK");
`
	cmd := exec.Command(nodeBin, "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("approve.js test failed: %v\n%s", err, string(out))
	}
}

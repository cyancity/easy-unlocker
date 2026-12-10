package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/cyancity/easy-unlocker/broker"
	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
)

const (
	importPassword = "unlock-pw-SENTINEL-0001"
	existingValue  = "existing-SENTINEL-value-0002"
)

// sentinelValues are plaintext values that must never appear in stdout or stderr.
var sentinelValues = []string{
	importPassword,
	existingValue,
	"sk-openai-SENTINEL-0003",
	"rotated-SENTINEL-0004",
	"pem-line-SENTINEL-0005",
	"db-SENTINEL-0006",
	"gh-SENTINEL-0007",
	manualValue,
}

const manualValue = "manual-SENTINEL-0008"

const importDotEnv = "\xef\xbb\xbf# project env\r\n" +
	"export OPENAI_API_KEY=\"sk-openai-SENTINEL-0003\"\r\n" +
	"EXISTING=rotated-SENTINEL-0004 # rotated\r\n" +
	"PEM=\"-----BEGIN-----\\npem-line-SENTINEL-0005\\n-----END-----\"\r\n" +
	"DATABASE_URL='db-SENTINEL-0006'\r\n" +
	"GH_TOKEN=gh-SENTINEL-0007\r\n" +
	"EMPTY=\r\n"

type importHarness struct {
	brokerURL string
	approver  string
	key       []byte
	wrap      string
	envPath   string
}

func b64s(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func gcmSeal(t *testing.T, key, plain []byte, aad string) ([]byte, []byte) {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	return nonce, aead.Seal(nil, nonce, plain, []byte(aad))
}

// newImportHarness starts a real Broker, pairs an approver and uploads a vault
// shaped like the Android one, with one existing item.
func newImportHarness(t *testing.T) *importHarness {
	t.Helper()
	server, err := broker.NewServer(broker.ServerConfig{
		PairingToken: "pairing-token", AdminToken: "admin-token",
		Store: broker.NewMapStore(nil), Audit: listAudit{}, MaxTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	h := &importHarness{brokerURL: httpServer.URL}

	status, body := h.call(t, http.MethodPost, "/v1/device/pair", "pairing-token", map[string]string{"name": "phone"})
	var paired struct {
		DeviceToken string `json:"device_token"`
	}
	if err := json.Unmarshal(body, &paired); status != http.StatusOK || err != nil {
		t.Fatalf("pair status=%d", status)
	}
	h.approver = paired.DeviceToken

	h.key = make([]byte, 32)
	salt := make([]byte, 16)
	_, _ = rand.Read(h.key)
	_, _ = rand.Read(salt)
	iv, ct := gcmSeal(t, argon2.IDKey([]byte(importPassword), salt, 1, 1024, 1, 32), h.key, "easy-unlocker-password-wrap")
	wrap, _ := json.Marshal(map[string]any{"v": 1, "kdf": "argon2id", "salt": b64s(salt), "ops": 1, "memKiB": 1024, "iv": b64s(iv), "ct": b64s(ct)})
	h.wrap = string(wrap)
	plain := `{"items":[{"id":"keep-id","name":"EXISTING","aliases":[],"secret":"` + existingValue + `","note":"","origin":"dotenv","updated_at":1},` +
		`{"id":"manual-id","name":"Prod Admin Login","aliases":["GH_TOKEN"],"secret":"` + manualValue + `","note":"manual-note"}],"vault_id":"vault-xyz"}`
	nonce, vct := gcmSeal(t, h.key, []byte(plain), "easy-unlocker-vault")
	blob, _ := json.Marshal(map[string]any{"v": 1, "kdf": "argon2id", "salt": b64s(salt), "nonce": b64s(nonce), "ciphertext": b64s(vct), "ops": 1, "memKiB": 1024})
	if status, _ := h.call(t, http.MethodPost, "/v1/vault", h.approver, map[string]any{"blob": string(blob), "wrap": h.wrap}); status != http.StatusOK {
		t.Fatalf("seed vault status=%d", status)
	}

	dir := t.TempDir()
	h.envPath = filepath.Join(dir, ".env")
	if err := os.WriteFile(h.envPath, []byte(importDotEnv), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EASY_UNLOCKER_CONFIG", filepath.Join(dir, "no-config"))
	t.Setenv("EASY_UNLOCKER_APPROVER_TOKEN", h.approver)
	return h
}

func (h *importHarness) call(t *testing.T, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.brokerURL+path, reader)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

// vault decrypts what the Broker currently holds, the way a phone would.
func (h *importHarness) vault(t *testing.T) (int64, string, map[string]map[string]string) {
	t.Helper()
	snapshot, err := (cli.VaultClient{BrokerURL: h.brokerURL, Token: h.approver}).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := vaultfile.ParseSealed(snapshot.Blob)
	plain, err := sealed.Open(h.key)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Items   []map[string]any `json:"items"`
		VaultID string           `json:"vault_id"`
	}
	if err := json.Unmarshal(plain, &doc); err != nil {
		t.Fatal(err)
	}
	items := map[string]map[string]string{}
	for _, item := range doc.Items {
		fields := map[string]string{}
		for k, v := range item {
			if s, ok := v.(string); ok {
				fields[k] = s
			}
		}
		items[fields["name"]] = fields
	}
	if snapshot.Wrap != h.wrap {
		t.Fatal("password.wrap must be re-uploaded unchanged")
	}
	return snapshot.Rev, doc.VaultID, items
}

// runImport drives the real `easyGet import-env` entry point with the password on stdin.
func runImport(t *testing.T, brokerURL string, extra ...string) (string, string, error) {
	t.Helper()
	stdin, err := os.CreateTemp(t.TempDir(), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = stdin.WriteString(importPassword + "\n")
	_, _ = stdin.Seek(0, io.SeekStart)
	origIn := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = origIn; _ = stdin.Close() }()
	readOut := captureStdout(t)
	readErr := captureStderrLocal(t)
	args := append([]string{"import-env"}, extra...)
	args = append(args, "--broker", brokerURL, "--password-stdin")
	runErr := run(args)
	errText := readErr()
	if runErr != nil {
		errText += runErr.Error()
	}
	return readOut(), errText, runErr
}

func assertNoPlaintext(t *testing.T, outputs ...string) {
	t.Helper()
	for _, out := range outputs {
		for _, value := range sentinelValues {
			if strings.Contains(out, value) || strings.Contains(out, "SENTINEL") {
				t.Fatalf("plaintext leaked into output: %q", out)
			}
		}
	}
}

func assertEnvUntouched(t *testing.T, path string, before os.FileInfo) {
	t.Helper()
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("source .env must still exist: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != importDotEnv || !after.ModTime().Equal(before.ModTime()) || after.Mode() != before.Mode() {
		t.Fatal("source .env must stay byte-for-byte unchanged")
	}
}

func TestImportEnvDryRunUploadsNothing(t *testing.T) {
	h := newImportHarness(t)
	before, _ := os.Stat(h.envPath)
	stdout, stderr, err := runImport(t, h.brokerURL, h.envPath, "--dry-run")
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	assertNoPlaintext(t, stdout, stderr)
	assertEnvUntouched(t, h.envPath, before)
	for _, want := range []string{"ADD       OPENAI_API_KEY", "SKIP      EXISTING", "ADD       PEM", "ADD       DATABASE_URL", "SKIP      EMPTY", "SKIP      GH_TOKEN", "「Prod Admin Login」的别名", "[api]", "[db]", "[key]", "[token]", "分组建议：login 0，totp 0，api 1，token 1，db 1，key 3", "新增 3，更新 0，未变 0，跳过 3", "明文值出本机：0", "dry-run：没有上传", "rev=1"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	rev, _, items := h.vault(t)
	if rev != 1 || len(items) != 2 {
		t.Fatalf("dry-run changed the broker: rev=%d items=%d", rev, len(items))
	}
}

func TestImportEnvUploadsWithExpectedRevAndKeepsSource(t *testing.T) {
	h := newImportHarness(t)
	before, _ := os.Stat(h.envPath)
	stdout, stderr, err := runImport(t, h.brokerURL, h.envPath, "--on-conflict", "overwrite")
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	assertNoPlaintext(t, stdout, stderr)
	assertEnvUntouched(t, h.envPath, before)
	if !strings.Contains(stdout, "rev 1 → 2") || !strings.Contains(stdout, "UPDATE    EXISTING") || !strings.Contains(stdout, "SKIP      GH_TOKEN") || !strings.Contains(stdout, "Prod Admin Login") {
		t.Fatalf("stdout:\n%s", stdout)
	}
	rev, vaultID, items := h.vault(t)
	if rev != 2 || vaultID != "vault-xyz" || len(items) != 5 {
		t.Fatalf("rev=%d vault_id=%s items=%d", rev, vaultID, len(items))
	}
	if items["OPENAI_API_KEY"]["secret"] != "sk-openai-SENTINEL-0003" || items["DATABASE_URL"]["secret"] != "db-SENTINEL-0006" {
		t.Fatal("single-line values must land in secret")
	}
	if items["PEM"]["note"] != "-----BEGIN-----\npem-line-SENTINEL-0005\n-----END-----" || items["PEM"]["secret"] != "" {
		t.Fatal("multi-line value must land in note")
	}
	existing := items["EXISTING"]
	if existing["id"] != "keep-id" || existing["secret"] != "rotated-SENTINEL-0004" || existing["note"] != "" || existing["origin"] != "dotenv" {
		t.Fatalf("overwrite must update the dotenv item in place: %v", existing["id"])
	}
	if manual := items["Prod Admin Login"]; manual["secret"] != manualValue || manual["note"] != "manual-note" {
		t.Fatal("GH_TOKEN must not overwrite the manual item through its alias")
	}
	for _, name := range []string{"OPENAI_API_KEY", "PEM", "DATABASE_URL"} {
		if items[name]["origin"] != "dotenv" {
			t.Fatalf("%s must be tagged origin dotenv", name)
		}
	}

	stdout, _, err = runImport(t, h.brokerURL, h.envPath, "--on-conflict", "overwrite")
	if err != nil || !strings.Contains(stdout, "没有新增或更新，不上传") {
		t.Fatalf("re-import must be a no-op, err=%v stdout:\n%s", err, stdout)
	}
	if rev, _, _ := h.vault(t); rev != 2 {
		t.Fatalf("no-op re-import bumped rev to %d", rev)
	}
}

func TestImportEnvConflictRefusesToOverwrite(t *testing.T) {
	h := newImportHarness(t)
	target, _ := url.Parse(h.brokerURL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	var raced atomic.Bool
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/vault" && raced.CompareAndSwap(false, true) {
			_, blobRaw := h.call(t, http.MethodGet, "/v1/vault", h.approver, nil)
			var current map[string]any
			_ = json.Unmarshal(blobRaw, &current)
			h.call(t, http.MethodPost, "/v1/vault", h.approver, map[string]any{"blob": current["blob"], "wrap": h.wrap})
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)

	stdout, stderr, err := runImport(t, front.URL, h.envPath)
	var conflict *cli.VaultConflictError
	if !errors.As(err, &conflict) || conflict.Rev != 2 {
		t.Fatalf("want 409 conflict at rev 2, got %v", err)
	}
	assertNoPlaintext(t, stdout, stderr)
	if !strings.Contains(stderr, "没有覆盖") {
		t.Fatalf("conflict message must say nothing was overwritten: %s", stderr)
	}
	rev, _, items := h.vault(t)
	if rev != 2 || len(items) != 2 {
		t.Fatalf("conflicting import must not land: rev=%d items=%d", rev, len(items))
	}
}

func TestImportEnvFailPolicyAndBadInputsLeakNothing(t *testing.T) {
	h := newImportHarness(t)
	stdout, stderr, err := runImport(t, h.brokerURL, h.envPath, "--on-conflict", "fail")
	if !errors.Is(err, vaultfile.ErrConflict) || !strings.Contains(stdout, "SKIP      EXISTING") {
		t.Fatalf("fail policy err=%v stdout:\n%s", err, stdout)
	}
	assertNoPlaintext(t, stdout, stderr)
	if rev, _, _ := h.vault(t); rev != 1 {
		t.Fatalf("fail policy must not upload, rev=%d", rev)
	}

	bad := filepath.Join(t.TempDir(), "bad.env")
	_ = os.WriteFile(bad, []byte("GOOD=1\nsk-SENTINEL-raw-secret-line\n"), 0o600)
	_, stderr, err = runImport(t, h.brokerURL, bad)
	if err == nil || !strings.Contains(stderr, "第 2 行") {
		t.Fatalf("bad line err=%v", err)
	}
	assertNoPlaintext(t, stderr)

	t.Setenv("EASY_UNLOCKER_APPROVER_TOKEN", "")
	_, stderr, err = runImport(t, h.brokerURL, h.envPath, "--dry-run")
	if err == nil || !strings.Contains(stderr, "EASY_UNLOCKER_APPROVER_TOKEN") {
		t.Fatalf("missing token err=%v", err)
	}
}

func TestImportEnvWrongPasswordAndRequesterToken(t *testing.T) {
	h := newImportHarness(t)
	status, body := h.call(t, http.MethodPost, "/v1/device/pair-code", h.approver, nil)
	var code struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &code)
	status, body = h.call(t, http.MethodPost, "/v1/pair/claim", "", map[string]string{"code": code.Code, "name": "laptop"})
	var claimed struct {
		DeviceToken string `json:"device_token"`
	}
	if err := json.Unmarshal(body, &claimed); status != http.StatusOK || err != nil || claimed.DeviceToken == "" {
		t.Fatalf("claim status=%d", status)
	}
	t.Setenv("EASY_UNLOCKER_APPROVER_TOKEN", claimed.DeviceToken)
	if _, _, err := runImport(t, h.brokerURL, h.envPath, "--dry-run"); !errors.Is(err, cli.ErrNotApprover) {
		t.Fatalf("requester token must be refused, err=%v", err)
	}

	t.Setenv("EASY_UNLOCKER_APPROVER_TOKEN", h.approver)
	stdin, err := os.CreateTemp(t.TempDir(), "pw-*")
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	_, _ = stdin.WriteString("wrong-password\n")
	_, _ = stdin.Seek(0, io.SeekStart)
	err = runImportEnv(cli.Settings{BrokerURL: h.brokerURL}, []string{h.envPath, "--password-stdin"}, importStdio{In: stdin, Out: io.Discard, Err: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "解锁密码不对") {
		t.Fatalf("wrong password err=%v", err)
	}
}

func TestImportEnvPasswordStdinIsBounded(t *testing.T) {
	h := newImportHarness(t)
	stdin, err := os.CreateTemp(t.TempDir(), "pw-*")
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	_, _ = stdin.WriteString(strings.Repeat("p", 64<<10))
	_, _ = stdin.Seek(0, io.SeekStart)
	err = runImportEnv(cli.Settings{BrokerURL: h.brokerURL}, []string{h.envPath, "--password-stdin", "--dry-run"}, importStdio{In: stdin, Out: io.Discard, Err: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "4096 字节上限") {
		t.Fatalf("oversized stdin password must be refused, err=%v", err)
	}
	if rev, _, _ := h.vault(t); rev != 1 {
		t.Fatalf("rev changed to %d", rev)
	}
}

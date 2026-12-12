package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
	"golang.org/x/crypto/ssh"
)

const testVaultPassword = "fixture-vault-password"

func mustTestWrapJSON(key []byte, password string) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	derived := argonKey([]byte(password), salt, 1, 8192)
	defer cli.ClearBytes(derived)
	block, err := aes.NewCipher(derived)
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		panic(err)
	}
	ct := gcm.Seal(nil, iv, key, wrapAAD)
	wf := wrapFileJSON{
		KDF:    "argon2id",
		Salt:   base64.StdEncoding.EncodeToString(salt),
		IV:     base64.StdEncoding.EncodeToString(iv),
		CT:     base64.StdEncoding.EncodeToString(ct),
		Ops:    1,
		MemKiB: 8192,
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

type capturedDecision struct {
	decision    string
	payload     string
	leaseGrants []protocol.LeaseGrant
}

func newApproveTestBroker(t *testing.T, pending []pendingView) (*httptest.Server, func(string) (capturedDecision, bool)) {
	t.Helper()
	var mu sync.Mutex
	decisions := map[string]capturedDecision{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/device/pending":
			_ = json.NewEncoder(w).Encode(pending)
		case strings.HasPrefix(r.URL.Path, "/v1/decision/"):
			rid := strings.TrimPrefix(r.URL.Path, "/v1/decision/")
			var body struct {
				Decision    string                `json:"decision"`
				Payload     string                `json:"payload"`
				LeaseGrants []protocol.LeaseGrant `json:"lease_grants"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			decisions[rid] = capturedDecision{decision: body.Decision, payload: body.Payload, leaseGrants: body.LeaseGrants}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func(rid string) (capturedDecision, bool) {
		mu.Lock()
		defer mu.Unlock()
		d, ok := decisions[rid]
		return d, ok
	}
}

func approverAppWithWrap(url string, v *vault) *App {
	return &App{
		cfg:    config{BrokerURL: url, Token: "approver-tok", Role: "approver"},
		vault:  v,
		cached: vaultCache{Wrap: mustTestWrapJSON(v.key, testVaultPassword)},
	}
}

func TestDesktopApproveDiskWriteEndToEnd(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()
	srv, decided := newApproveTestBroker(t, []pendingView{
		{RequestID: "req-disk-1", Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/tmp/out.env", State: "waiting", SealPublicKey: key.PublicBase64()},
		{RequestID: "req-disk-deny", Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/tmp/out.env", State: "waiting", SealPublicKey: key.PublicBase64()},
	})
	app := approverAppWithWrap(srv.URL, testVaultFixture())

	if err := app.Approve("req-disk-1", "", ""); err == nil || !strings.Contains(err.Error(), "重新输入库密码") {
		t.Fatalf("Approve(disk) without fresh password = %v, want fresh-password rejection", err)
	}
	if _, ok := decided("req-disk-1"); ok {
		t.Fatal("decision sent before fresh password confirmation")
	}
	if err := app.ApproveConfirmed("req-disk-1", "", "", leaseUnchosen, "wrong-password"); err == nil || !strings.Contains(err.Error(), "解锁密码不正确") {
		t.Fatalf("ApproveConfirmed(disk, wrong password) = %v, want incorrect-password rejection", err)
	}
	if _, ok := decided("req-disk-1"); ok {
		t.Fatal("decision sent with wrong password")
	}
	if err := app.ApproveConfirmed("req-disk-1", "", "", leaseUnchosen, testVaultPassword); err != nil {
		t.Fatalf("ApproveConfirmed(disk): %v", err)
	}
	d, ok := decided("req-disk-1")
	if !ok || d.decision != "approve" {
		t.Fatalf("disk decision = %+v ok=%v", d, ok)
	}
	plain, err := boxpayload.Open(key, "req-disk-1", d.payload)
	if err != nil {
		t.Fatalf("Open(disk envelope): %v", err)
	}
	if string(plain) != "sk-fixture-secret" {
		t.Fatalf("disk envelope plain = %q, want fixture secret", plain)
	}

	if err := app.Deny("req-disk-deny"); err != nil {
		t.Fatalf("Deny(disk): %v", err)
	}
	if d, ok := decided("req-disk-deny"); !ok || d.decision != "deny" {
		t.Fatalf("deny decision = %+v ok=%v", d, ok)
	}
}

func TestDesktopApproveDiskFailsClosedWithoutPasswordWrap(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()
	srv, decided := newApproveTestBroker(t, []pendingView{
		{RequestID: "req-disk-2", Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/tmp/out.env", State: "waiting", SealPublicKey: key.PublicBase64()},
	})
	app := &App{
		cfg:   config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"},
		vault: testVaultFixture(),
	}
	err = app.ApproveConfirmed("req-disk-2", "", "", leaseUnchosen, testVaultPassword)
	if err == nil || !strings.Contains(err.Error(), "没有可复验的密码包裹") {
		t.Fatalf("ApproveConfirmed(disk) without wrap = %v, want fail-closed rejection", err)
	}
	if _, ok := decided("req-disk-2"); ok {
		t.Fatal("decision sent without password wrap")
	}
}

func TestDesktopApproveBundleEndToEnd(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()
	v := testVaultFixture()
	v.plain.Items = append(v.plain.Items, vaultItem{ID: "3", Name: "DEPLOY_KEY", Secret: "deploy-secret", Note: "deploy-note"})
	srv, decided := newApproveTestBroker(t, []pendingView{
		{RequestID: "req-bundle-1", Item: "#bundle", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, LeaseTTL: 7200, State: "waiting", SealPublicKey: key.PublicBase64(),
			Items: []protocol.BundleItem{{Env: "OPENAI_API_KEY", Item: "openai"}, {Env: "DEPLOY_KEY", Item: "DEPLOY_KEY", Field: "note"}}},
		{RequestID: "req-bundle-disk", Item: "#bundle", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/tmp/x.env", State: "waiting", SealPublicKey: key.PublicBase64(),
			Items: []protocol.BundleItem{{Env: "OPENAI_API_KEY", Item: "openai"}}},
		{RequestID: "req-bundle-revocable", Item: "#bundle", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, LeaseTTL: 7200, LeaseMode: protocol.LeaseModeRevocable, DeviceID: "dev-r", State: "waiting", SealPublicKey: key.PublicBase64(),
			Items: []protocol.BundleItem{{Env: "OPENAI_API_KEY", Item: "openai"}, {Env: "DEPLOY_KEY", Item: "DEPLOY_KEY", Field: "note"}}},
	})
	app := approverAppWithWrap(srv.URL, v)

	if err := app.Approve("req-bundle-1", "", ""); err == nil || !strings.Contains(err.Error(), "重新输入库密码") {
		t.Fatalf("Approve(bundle+lease) without fresh password = %v, want fresh-password rejection", err)
	}
	if _, ok := decided("req-bundle-1"); ok {
		t.Fatal("bundle decision sent before fresh password confirmation")
	}
	if err := app.ApproveConfirmed("req-bundle-1", "", "", 7200, testVaultPassword); err != nil {
		t.Fatalf("ApproveConfirmed(bundle): %v", err)
	}
	d, ok := decided("req-bundle-1")
	if !ok || d.decision != "approve" {
		t.Fatalf("bundle decision = %+v ok=%v", d, ok)
	}
	plain, err := boxpayload.Open(key, "req-bundle-1", d.payload)
	if err != nil {
		t.Fatalf("Open(bundle envelope): %v", err)
	}
	bundle, err := protocol.DecodeBundlePayload(plain, 7200)
	if err != nil {
		t.Fatalf("DecodeBundlePayload(bundle): %v (%s)", err, plain)
	}
	if bundle.LeaseTTL != 7200 || len(bundle.Items) != 2 {
		t.Fatalf("bundle = %+v, want 2 items with 7200s lease", bundle)
	}
	if bundle.Items[0].Env != "OPENAI_API_KEY" || bundle.Items[0].Value != "sk-fixture-secret" || bundle.Items[0].Field != protocol.FieldPassword {
		t.Fatalf("bundle item[0] = %+v", bundle.Items[0])
	}
	if bundle.Items[1].Env != "DEPLOY_KEY" || bundle.Items[1].Value != "deploy-note" || bundle.Items[1].Field != protocol.FieldNote {
		t.Fatalf("bundle item[1] = %+v", bundle.Items[1])
	}

	if err := app.ApproveConfirmed("req-bundle-revocable", "", "", 7200, testVaultPassword); err != nil {
		t.Fatalf("ApproveConfirmed(revocable bundle): %v", err)
	}
	rd, ok := decided("req-bundle-revocable")
	if !ok || len(rd.leaseGrants) != 2 {
		t.Fatalf("revocable bundle decision = %+v ok=%v, want 2 lease grants", rd, ok)
	}
	if rd.leaseGrants[0].Item != "openai" || rd.leaseGrants[0].VaultItem != "OPENAI_API_KEY" || rd.leaseGrants[0].TTL != 7200 {
		t.Fatalf("revocable bundle grant[0] = %+v", rd.leaseGrants[0])
	}
	if rd.leaseGrants[1].Item != "DEPLOY_KEY" || rd.leaseGrants[1].RequestedField != protocol.FieldNote || rd.leaseGrants[1].Field != protocol.FieldNote {
		t.Fatalf("revocable bundle grant[1] = %+v", rd.leaseGrants[1])
	}
	plainRev, err := boxpayload.Open(key, "req-bundle-revocable", rd.payload)
	if err != nil {
		t.Fatalf("Open(revocable bundle envelope): %v", err)
	}
	revBundle, err := protocol.DecodeBundlePayload(plainRev, 7200)
	if err != nil {
		t.Fatalf("DecodeBundlePayload(revocable bundle): %v (%s)", err, plainRev)
	}
	if len(revBundle.Items) != 2 || revBundle.Items[0].LeaseID != rd.leaseGrants[0].ID || revBundle.Items[1].LeaseID != rd.leaseGrants[1].ID {
		t.Fatalf("revocable bundle payload = %+v, grants = %+v", revBundle, rd.leaseGrants)
	}

	err = app.ApproveConfirmed("req-bundle-disk", "", "", leaseUnchosen, testVaultPassword)
	if err == nil || !strings.Contains(err.Error(), "落盘标记") {
		t.Fatalf("ApproveConfirmed(disk bundle) = %v, want disk-bundle rejection", err)
	}
	if _, ok := decided("req-bundle-disk"); ok {
		t.Fatal("disk bundle decision sent")
	}
}

func TestDesktopApproveSignEndToEnd(t *testing.T) {
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer key.Clear()

	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caBlock, err := ssh.MarshalPrivateKey(caKey, "")
	if err != nil {
		t.Fatal(err)
	}
	caPEM := string(pem.EncodeToMemory(caBlock))
	_, reqKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	reqSigner, err := ssh.NewSignerFromKey(reqKey)
	if err != nil {
		t.Fatal(err)
	}
	subjectLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(reqSigner.PublicKey())))

	v := testVaultFixture()
	for i := range v.plain.Items {
		if v.plain.Items[i].Name == "my-ca" {
			v.plain.Items[i].Note = string(caPEM)
		}
	}
	srv, decided := newApproveTestBroker(t, []pendingView{
		{RequestID: "req-sign-ok", Item: "my-ca", Mode: protocol.ModeSign, State: "waiting", SealPublicKey: key.PublicBase64(),
			PublicKey: subjectLine, SSHUser: "ubuntu", CertTTL: 300},
		{RequestID: "req-sign-badca", Item: "my-ca", Mode: protocol.ModeSign, State: "waiting", SealPublicKey: key.PublicBase64(),
			PublicKey: subjectLine, SSHUser: "ubuntu", CertTTL: 300},
	})
	app := approverAppWithWrap(srv.URL, v)

	if err := app.Approve("req-sign-ok", "my-ca", ""); err == nil || !strings.Contains(err.Error(), "重新输入库密码") {
		t.Fatalf("Approve(sign) without fresh password = %v, want fresh-password rejection", err)
	}
	if _, ok := decided("req-sign-ok"); ok {
		t.Fatal("sign decision sent before fresh password confirmation")
	}
	if err := app.ApproveConfirmed("req-sign-ok", "my-ca", "", leaseUnchosen, testVaultPassword); err != nil {
		t.Fatalf("ApproveConfirmed(sign): %v", err)
	}
	d, ok := decided("req-sign-ok")
	if !ok || d.decision != "approve" {
		t.Fatalf("sign decision = %+v ok=%v", d, ok)
	}
	certBytes, err := boxpayload.Open(key, "req-sign-ok", d.payload)
	if err != nil {
		t.Fatalf("Open(sign envelope): %v", err)
	}
	identity := &cli.SSHIdentity{Signer: reqSigner}
	if err := cli.VerifyCertificate(certBytes, identity, 300, "ubuntu"); err != nil {
		t.Fatalf("VerifyCertificate(desktop-signed cert): %v", err)
	}

	err = app.ApproveConfirmed("req-sign-badca", "OPENAI_API_KEY", "", leaseUnchosen, testVaultPassword)
	if err == nil || !strings.Contains(err.Error(), "不是 OpenSSH ed25519 私钥") {
		t.Fatalf("ApproveConfirmed(sign, non-CA item) = %v, want CA parse rejection", err)
	}
	if _, ok := decided("req-sign-badca"); ok {
		t.Fatal("sign decision sent with non-CA item")
	}
}

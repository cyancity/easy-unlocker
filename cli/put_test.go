package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/broker"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func doPutTestJSON(t *testing.T, method, url, token string, body any) (int, []byte) {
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

type putTestRig struct {
	server     *httptest.Server
	approver   string
	requester  string
	intakeKey  boxpayload.KeyPair
	intakePub  string
	configPath string
	settings   Settings
}

func newPutTestRig(t *testing.T) *putTestRig {
	t.Helper()
	srv, err := broker.NewServer(broker.ServerConfig{
		PairingToken: "pairing-test-token",
		AdminToken:   "admin-test-token",
		Store:        broker.NewMapStore(map[string][]byte{}),
		MaxTTL:       time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	code, raw := doPutTestJSON(t, http.MethodPost, ts.URL+"/v1/device/pair", "pairing-test-token", map[string]string{"name": "phone", "vault_id": "tenant-put"})
	if code != http.StatusOK {
		t.Fatalf("pair approver: %d %s", code, raw)
	}
	var paired struct {
		DeviceToken string `json:"device_token"`
	}
	if err := json.Unmarshal(raw, &paired); err != nil || paired.DeviceToken == "" {
		t.Fatalf("bad pair body %s", raw)
	}
	approver := paired.DeviceToken

	intakeKey, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(intakeKey.Clear)
	intakePub := intakeKey.PublicBase64()
	code, raw = doPutTestJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", approver, protocol.IntakeKeyPut{IntakePub: intakePub})
	if code != http.StatusOK {
		t.Fatalf("put intake key: %d %s", code, raw)
	}

	code, raw = doPutTestJSON(t, http.MethodPost, ts.URL+"/v1/device/pair-code", approver, map[string]string{"role": "requester"})
	if code != http.StatusOK {
		t.Fatalf("pair-code: %d %s", code, raw)
	}
	var pc struct{ Code string }
	_ = json.Unmarshal(raw, &pc)
	code, raw = doPutTestJSON(t, http.MethodPost, ts.URL+"/v1/pair/claim", "", map[string]string{"code": pc.Code, "name": "put-cli-test"})
	if code != http.StatusOK {
		t.Fatalf("claim: %d %s", code, raw)
	}
	var claim struct {
		DeviceToken string `json:"device_token"`
		IntakePub   string `json:"intake_pub"`
	}
	if err := json.Unmarshal(raw, &claim); err != nil || claim.DeviceToken == "" || claim.IntakePub != intakePub {
		t.Fatalf("bad claim body %s", raw)
	}

	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config")
	return &putTestRig{
		server: ts, approver: approver, requester: claim.DeviceToken,
		intakeKey: intakeKey, intakePub: intakePub, configPath: configPath,
		settings: Settings{BrokerURL: ts.URL, PairingToken: claim.DeviceToken, Requester: "put-test@host", NoProxy: true},
	}
}

func waitPutTestPending(t *testing.T, baseURL string) broker.PendingView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodGet, baseURL+"/v1/admin/pending", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Admin-Token", "Bearer admin-test-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var views []broker.PendingView
			if json.Unmarshal(raw, &views) == nil {
				for _, view := range views {
					if view.Mode == protocol.ModePut && view.State == "waiting" {
						return view
					}
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for put pending request")
	return broker.PendingView{}
}

func approvePutTestPending(t *testing.T, rig *putTestRig, view broker.PendingView, action string, vaultRev int64, leaseTTL int, mutateReceipt ...func(*protocol.PutReceipt)) protocol.PutPayload {
	t.Helper()
	sealed, err := boxpayload.Open(rig.intakeKey, protocol.PutBinding(view.RequestKey), view.PutPayload)
	if err != nil {
		t.Fatalf("open put payload: %v", err)
	}
	defer ClearBytes(sealed)
	payload, err := protocol.DecodePutPayload(sealed)
	if err != nil {
		t.Fatalf("decode put payload: %v", err)
	}
	if err := protocol.ValidatePutPayloadForRequest(protocol.Request{Mode: protocol.ModePut, Item: view.Item}, payload); err != nil {
		t.Fatalf("outer/inner mismatch: %v", err)
	}

	leaseID := ""
	if leaseTTL > 0 && action != protocol.PutActionSkipped {
		leaseID = strings.Repeat("ab", 16)
	}
	receipt := protocol.PutReceipt{
		Item: payload.Item, Field: payload.Field, Action: action, VaultRev: vaultRev, LeaseID: leaseID, LeaseTTL: leaseTTL,
	}
	for _, mutate := range mutateReceipt {
		mutate(&receipt)
	}
	receiptRaw, err := protocol.EncodePutReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	defer ClearBytes(receiptRaw)
	receiptPub, err := boxpayload.ParsePublic(view.SealPublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sealedReceipt, err := boxpayload.Seal(receiptPub, view.RequestID, receiptRaw)
	if err != nil {
		t.Fatal(err)
	}
	decision := protocol.Decision{Decision: "approve", Payload: sealedReceipt}
	if leaseID != "" {
		decision.LeaseGrants = []protocol.LeaseGrant{{ID: leaseID, Item: payload.Item, Field: payload.Field, RequestedField: payload.Field, TTL: leaseTTL}}
	}
	code, raw := doPutTestJSON(t, http.MethodPost, rig.server.URL+"/v1/decision/"+view.RequestID, rig.approver, decision)
	if code != http.StatusOK {
		t.Fatalf("decision: %d %s", code, raw)
	}
	return payload
}

func TestNormalizeIntakeFingerprint(t *testing.T) {
	for _, raw := range []string{"077405", "077 405", " 077 405 "} {
		got, err := NormalizeIntakeFingerprint(raw)
		if err != nil || got != "077 405" {
			t.Fatalf("NormalizeIntakeFingerprint(%q)=%q,%v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "12345", "1234567", "abcdef", "123 45\n6"} {
		if got, err := NormalizeIntakeFingerprint(raw); err == nil {
			t.Fatalf("NormalizeIntakeFingerprint(%q) accepted %q", raw, got)
		}
	}
}

func TestSubmitPutExpectedFingerprintMismatchNeverSubmitsOrPins(t *testing.T) {
	rig := newPutTestRig(t)
	other, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Clear()
	wrongFP, err := protocol.IntakePublicKeyFingerprint(other.PublicBase64())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = SubmitPut(ctx, rig.settings, rig.configPath, PutInput{
		Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: "dummy-test-value",
		Purpose: "fingerprint mismatch test", TTL: 30, ExpectIntakeFingerprint: wrongFP,
	})
	if err == nil || !strings.Contains(err.Error(), "与期望的") {
		t.Fatalf("wrong expected intake fingerprint must fail before submit, got %v", err)
	}
	scope := LeaseScopeID(rig.settings.BrokerURL, rig.settings.PairingToken)
	if _, findErr := FindIntakePin(IntakePinPath(rig.configPath), scope); !errors.Is(findErr, os.ErrNotExist) {
		t.Fatalf("mismatched first-use key was pinned: %v", findErr)
	}
	req, err := http.NewRequest(http.MethodGet, rig.server.URL+"/v1/admin/pending", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Admin-Token", "Bearer admin-test-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin pending status=%d body=%s", resp.StatusCode, raw)
	}
	var views []broker.PendingView
	if err := json.Unmarshal(raw, &views); err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.Mode == protocol.ModePut {
			t.Fatalf("ciphertext request reached broker despite fingerprint mismatch: %+v", view)
		}
	}
}

func TestSubmitPutEndToEndPinsSealsReceiptAndStoresLease(t *testing.T) {
	rig := newPutTestRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type outcome struct {
		result PutResult
		err    error
	}
	done := make(chan outcome, 1)
	correctFP, err := protocol.IntakePublicKeyFingerprint(rig.intakePub)
	if err != nil {
		t.Fatal(err)
	}
	input := PutInput{
		Item: "GOOGLE_SERVICES", Field: protocol.FieldNote,
		Value:    `{"project_id":"dummy-test","api_key":"dummy-not-real"}`,
		Filename: "google-services.json", ContentType: "application/json",
		Purpose: "put protocol test", Requester: "put-test@host", TTL: 30,
		LeaseTTL: 3600, LeaseScopeDir: "/project", ExpectIntakeFingerprint: correctFP,
	}
	go func() {
		result, err := SubmitPut(ctx, rig.settings, rig.configPath, input)
		done <- outcome{result, err}
	}()

	view := waitPutTestPending(t, rig.server.URL)
	payload := approvePutTestPending(t, rig, view, protocol.PutActionAdded, 7, 3600)
	if payload.Value != input.Value || payload.Filename != "google-services.json" || payload.Category != "key" {
		t.Fatal("approval-side payload mismatch")
	}
	out := <-done
	if out.err != nil {
		t.Fatal(out.err)
	}
	if out.result.Action != protocol.PutActionAdded || out.result.VaultRev != 7 || !out.result.LeaseSaved {
		t.Fatalf("unexpected result: %+v", out.result)
	}
	scope := LeaseScopeID(rig.settings.BrokerURL, rig.settings.PairingToken)
	pin, err := FindIntakePin(IntakePinPath(rig.configPath), scope)
	if err != nil || pin.IntakePub != rig.intakePub {
		t.Fatalf("pin mismatch: %+v err=%v", pin, err)
	}
	rec, found, err := NewLeaseStore(rig.configPath).Find(scope, protocol.DeliveryEphemeral, input.Item, protocol.FieldNote, "/project")
	if err != nil || !found || rec.ID != strings.Repeat("ab", 16) {
		t.Fatalf("lease not stored: %+v found=%v err=%v", rec, found, err)
	}
	pinRaw, err := os.ReadFile(IntakePinPath(rig.configPath))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(pinRaw, []byte("dummy-not-real")) {
		t.Fatal("plaintext secret leaked into intake pin file")
	}
}

func TestSubmitPutMissingLeaseGrantIsWarningNotWriteFailure(t *testing.T) {
	rig := newPutTestRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type outcome struct {
		result PutResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := SubmitPut(ctx, rig.settings, rig.configPath, PutInput{
			Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: "dummy-test-value",
			Purpose: "missing lease grant test", TTL: 30, LeaseTTL: 3600, LeaseScopeDir: "/project",
		})
		done <- outcome{result, err}
	}()
	view := waitPutTestPending(t, rig.server.URL)
	approvePutTestPending(t, rig, view, protocol.PutActionAdded, 4, 0)
	out := <-done
	if out.err != nil {
		t.Fatal(out.err)
	}
	if out.result.Action != protocol.PutActionAdded || out.result.LeaseSaved || out.result.LeaseWarning == "" {
		t.Fatalf("missing lease grant must be a warning only: %+v", out.result)
	}
}

func TestSubmitPutRejectsReceiptLeaseBeyondRequest(t *testing.T) {
	rig := newPutTestRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := SubmitPut(ctx, rig.settings, rig.configPath, PutInput{
			Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: "dummy-test-value",
			Purpose: "oversized receipt lease test", TTL: 30, LeaseTTL: 3600, LeaseScopeDir: "/project",
		})
		done <- err
	}()
	view := waitPutTestPending(t, rig.server.URL)
	approvePutTestPending(t, rig, view, protocol.PutActionAdded, 4, 3600, func(r *protocol.PutReceipt) {
		r.LeaseTTL = 7200
	})
	if err := <-done; err == nil || !strings.Contains(err.Error(), "租约超出") {
		t.Fatalf("oversized receipt lease must fail closed, got %v", err)
	}
}

func TestSubmitPutRejectsMismatchedReceiptMetadata(t *testing.T) {
	rig := newPutTestRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := SubmitPut(ctx, rig.settings, rig.configPath, PutInput{
			Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: "dummy-test-value",
			Purpose: "receipt mismatch test", TTL: 30,
		})
		done <- err
	}()
	view := waitPutTestPending(t, rig.server.URL)
	payload := approvePutTestPending(t, rig, view, protocol.PutActionAdded, 3, 0, func(r *protocol.PutReceipt) {
		r.Field = protocol.FieldNote
	})
	if payload.Item != "OPENAI_API_KEY" {
		t.Fatal("test setup payload mismatch")
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "一致") {
		t.Fatalf("mismatched/fieldless receipt should fail, got %v", err)
	}
}

func TestSubmitPutRejectsReceiptActionForbiddenByConflictPolicy(t *testing.T) {
	rig := newPutTestRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := SubmitPut(ctx, rig.settings, rig.configPath, PutInput{
			Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: "dummy-test-value",
			OnConflict: protocol.PutConflictSkip, Purpose: "conflict receipt test", TTL: 30,
		})
		done <- err
	}()
	view := waitPutTestPending(t, rig.server.URL)
	approvePutTestPending(t, rig, view, protocol.PutActionUpdated, 3, 0)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "on_conflict") {
		t.Fatalf("updated receipt under on_conflict=skip should fail closed, got %v", err)
	}
}

func TestSubmitPutFailsClosedWhenBrokerChangesIntakeKey(t *testing.T) {
	rig := newPutTestRig(t)
	scope := LeaseScopeID(rig.settings.BrokerURL, rig.settings.PairingToken)
	other, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Clear()
	if err := SaveIntakePin(IntakePinPath(rig.configPath), scope, other.PublicBase64()); err != nil {
		t.Fatal(err)
	}
	_, err = SubmitPut(context.Background(), rig.settings, rig.configPath, PutInput{
		Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: "dummy-test-value",
		Purpose: "pin mismatch test", TTL: 30,
	})
	if err == nil || !errors.Is(err, ErrIntakePinMismatch) {
		t.Fatalf("broker-side intake key replacement must fail closed, got %v", err)
	}
	if !strings.Contains(err.Error(), "本机 pin 指纹") || !strings.Contains(err.Error(), "Broker 返回") {
		t.Fatalf("mismatch error must show both public fingerprints: %v", err)
	}
}

func TestPutRequestNeverDowngradesRevocableLeaseMode(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(protocol.Response{Status: "invalid_request", Message: "invalid request body"})
	}))
	defer server.Close()
	_, _ = (Client{BrokerURL: server.URL, PairingToken: "token", NoProxy: true}).Request(context.Background(), protocol.Request{
		Item: "OPENAI_API_KEY", Mode: protocol.ModePut, Purpose: "test", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, LeaseTTL: 3600, LeaseMode: protocol.LeaseModeRevocable,
	})
	if calls != 1 {
		t.Fatalf("mode=put lease_mode must fail closed without old-broker downgrade retry, calls=%d", calls)
	}
}

func TestSubmitPutRejectsOversizedEscapedEnvelopeBeforeSubmit(t *testing.T) {
	intake, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/vault/intake-key" || r.Method != http.MethodGet {
			posts++
			http.Error(w, "unexpected submit", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.IntakeKeyResponse{IntakePub: intake.PublicBase64(), UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
	}))
	defer server.Close()
	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = SubmitPut(context.Background(), Settings{BrokerURL: server.URL, PairingToken: "token", NoProxy: true}, filepath.Join(configDir, "config"), PutInput{
		Item: "OPENAI_API_KEY", Field: protocol.FieldPassword, Value: strings.Repeat("\\", protocol.MaxPutPlaintextBytes),
		Purpose: "size test", TTL: 30,
	})
	if err == nil || !strings.Contains(err.Error(), "信封") {
		t.Fatalf("oversized escaped envelope must fail locally, got %v", err)
	}
	if posts != 0 {
		t.Fatalf("oversized envelope reached request submission %d time(s)", posts)
	}
}

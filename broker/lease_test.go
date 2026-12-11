package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func hexLeaseID(n int) string {
	return fmt.Sprintf("%032x", n)
}

func doLeaseJSON(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, r)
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
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func pairTenantApprover(t *testing.T, baseURL, name, vaultID string) string {
	t.Helper()
	code, raw := doLeaseJSON(t, http.MethodPost, baseURL+"/v1/device/pair", "pairing-test-token", map[string]string{
		"name":     name,
		"vault_id": vaultID,
	})
	if code != http.StatusOK {
		t.Fatalf("pair approver failed: %d %s", code, string(raw))
	}
	var out struct {
		DeviceToken string `json:"device_token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.DeviceToken == "" {
		t.Fatalf("bad pair response: %s", string(raw))
	}
	return out.DeviceToken
}

func claimTenantRequester(t *testing.T, baseURL, approverToken, name string) (token string, deviceID string) {
	t.Helper()
	code, raw := doLeaseJSON(t, http.MethodPost, baseURL+"/v1/device/pair-code", approverToken, map[string]string{"role": "requester"})
	if code != http.StatusOK {
		t.Fatalf("pair-code failed: %d %s", code, string(raw))
	}
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &pc)
	code, raw = doLeaseJSON(t, http.MethodPost, baseURL+"/v1/pair/claim", "", map[string]string{"code": pc.Code, "name": name})
	if code != http.StatusOK {
		t.Fatalf("claim failed: %d %s", code, string(raw))
	}
	var cl struct {
		DeviceToken string `json:"device_token"`
	}
	_ = json.Unmarshal(raw, &cl)
	code, raw = doLeaseJSON(t, http.MethodGet, baseURL+"/v1/device/devices", approverToken, nil)
	if code != http.StatusOK {
		t.Fatalf("devices list failed: %d", code)
	}
	var dl struct {
		Devices []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Role string `json:"role"`
		} `json:"devices"`
	}
	_ = json.Unmarshal(raw, &dl)
	for _, d := range dl.Devices {
		if d.Name == name && d.Role == "requester" {
			return cl.DeviceToken, d.ID
		}
	}
	t.Fatalf("claimed device %q not found in device list", name)
	return "", ""
}

func newLeaseTestServer(t *testing.T, leaseFile string) (*Server, *httptest.Server, *chanNotifier, *recordingAudit) {
	t.Helper()
	notifier := &chanNotifier{ch: make(chan Notification, 64)}
	audit := &recordingAudit{}
	srv, err := NewServer(ServerConfig{
		PairingToken: "pairing-test-token",
		AdminToken:   "admin-test-token",
		Store:        NewMapStore(map[string][]byte{"k": []byte("v")}),
		Notifier:     notifier,
		Audit:        audit,
		MaxTTL:       time.Minute,
		LeaseFile:    leaseFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.ClosePending()
		ts.Close()
	})
	return srv, ts, notifier, audit
}

func startAsyncRequest(t *testing.T, baseURL, token string, req protocol.Request) (context.CancelFunc, <-chan protocol.Response) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan protocol.Response, 1)
	body, _ := json.Marshal(req)
	go func() {
		httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/request", bytes.NewReader(body))
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(httpReq)
		if err != nil {
			ch <- protocol.Response{Status: "transport_err", Message: err.Error()}
			return
		}
		defer resp.Body.Close()
		var out protocol.Response
		_ = json.NewDecoder(resp.Body).Decode(&out)
		ch <- out
	}()
	return cancel, ch
}

func waitNote(t *testing.T, notifier *chanNotifier) Notification {
	t.Helper()
	select {
	case n := <-notifier.ch:
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for notification")
		return Notification{}
	}
}

func TestLeaseRequestHardValidations(t *testing.T) {
	_, ts, _, _ := newLeaseTestServer(t, "")
	kp, _ := boxpayload.Generate()
	defer kp.Clear()

	badCases := []string{
		// delivery != ephemeral forbids lease_ttl and lease_mode
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"file","lease_ttl":60}`,
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"","lease_ttl":60}`,
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"file","lease_mode":"revocable"}`,
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"","lease_mode":"revocable"}`,
		// without lease_mode=revocable, max lease_ttl is 28800
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"ephemeral","lease_ttl":28801}`,
		// with lease_mode=revocable, max lease_ttl is 2592000
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"ephemeral","lease_mode":"revocable","lease_ttl":2592001}`,
		// invalid lease_mode
		`{"item":"openai","mode":"write","purpose":"p","ttl":10,"delivery":"ephemeral","lease_mode":"permanent","lease_ttl":60}`,
		// sign mode forbids lease_mode and lease_ttl
		fmt.Sprintf(`{"item":"ca","mode":"sign","purpose":"p","ttl":10,"delivery":"ephemeral","public_key":"ssh-ed25519 AAAA","seal_public_key":%q,"lease_mode":"revocable"}`, kp.PublicBase64()),
		// #items forbids lease_mode and lease_ttl
		`{"item":"#items","mode":"write","purpose":"p","ttl":10,"delivery":"ephemeral","lease_mode":"revocable"}`,
	}
	for _, raw := range badCases {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/request", strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer pairing-test-token")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", raw, resp.StatusCode)
		}
	}
}

func TestLeaseDecisionGrantsEligibilityAndEndToEndPersistence(t *testing.T) {
	leaseFile := filepath.Join(t.TempDir(), "leases.json")
	srv, ts, notifier, audit := newLeaseTestServer(t, leaseFile)
	approverT1 := pairTenantApprover(t, ts.URL, "phone-t1", "tenant-1")
	approverT2 := pairTenantApprover(t, ts.URL, "phone-t2", "tenant-2")
	reqT1Dev1, dev1ID := claimTenantRequester(t, ts.URL, approverT1, "box-1")
	reqT1Dev2, _ := claimTenantRequester(t, ts.URL, approverT1, "box-2")
	reqT2Dev1, _ := claimTenantRequester(t, ts.URL, approverT2, "box-t2")

	kp, _ := boxpayload.Generate()
	defer kp.Clear()
	pub, _ := boxpayload.ParsePublic(kp.PublicBase64())

	// 1. Pairing-token request (device_id == "") must reject lease_grants with 400.
	approverDef := pairTenantApprover(t, ts.URL, "phone-def", "")
	cancelPair, _ := startAsyncRequest(t, ts.URL, "pairing-test-token", protocol.Request{
		Item: "openai", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 2592000,
	})
	notePair := waitNote(t, notifier)
	envPair, _ := boxpayload.Seal(pub, notePair.RequestID, []byte("secret"))
	code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+notePair.RequestID, approverDef, protocol.Decision{
		Decision: "approve", Payload: envPair,
		LeaseGrants: []protocol.LeaseGrant{{ID: hexLeaseID(1), Item: "openai", TTL: 3600}},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("pairing-token lease_grants status=%d, want 400", code)
	}
	cancelPair()

	// 2. Requester device request: check PendingView.lease_mode, reject sig + lease_grants (403), deny + lease_grants (400), non-v2 payload (400), then approve 30d grants!
	cancelReq, respCh := startAsyncRequest(t, ts.URL, reqT1Dev1, protocol.Request{
		Item: protocol.ReservedBundleItem, Mode: protocol.ModeWrite, Purpose: "deploy", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: protocol.MaxRevocableLeaseTTLSeconds,
		Items: []protocol.BundleItem{
			{Env: "OPENAI_API_KEY", Item: "openai", Field: protocol.FieldPassword},
			{Env: "DEPLOY_NOTE", Item: "deploy", Field: protocol.FieldNote},
		},
	})
	defer cancelReq()
	note := waitNote(t, notifier)

	// Verify PendingView exposes lease_mode="revocable".
	code, pendRaw := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/pending", approverT1, nil)
	if code != http.StatusOK {
		t.Fatalf("pending status=%d", code)
	}
	var views []PendingView
	_ = json.Unmarshal(pendRaw, &views)
	if len(views) != 1 || views[0].LeaseMode != protocol.LeaseModeRevocable || views[0].LeaseTTL != protocol.MaxRevocableLeaseTTLSeconds {
		t.Fatalf("unexpected pending view: %+v", views)
	}

	envV2, _ := boxpayload.Seal(pub, note.RequestID, []byte("sealed-bundle"))
	lid1, lid2 := hexLeaseID(101), hexLeaseID(102)
	grants := []protocol.LeaseGrant{
		{ID: lid1, Item: "openai", VaultItem: "OpenAI", VaultItemID: "vid-1", Field: protocol.FieldPassword, RequestedField: "", TTL: protocol.MaxRevocableLeaseTTLSeconds},
		{ID: lid2, Item: "deploy", Field: protocol.FieldNote, RequestedField: protocol.FieldNote, TTL: 3600},
	}

	// Deny with lease_grants -> 400 (pending stays waiting).
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approverT1, protocol.Decision{
		Decision: "deny", LeaseGrants: grants,
	}); c != http.StatusBadRequest {
		t.Fatalf("deny+lease_grants status=%d, want 400", c)
	}
	// Empty lease_grants [] on the wire -> 400 (pending stays waiting).
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approverT1, map[string]any{
		"decision": "approve", "payload": envV2, "lease_grants": []any{},
	}); c != http.StatusBadRequest {
		t.Fatalf("empty lease_grants status=%d, want 400", c)
	}
	// Nested lease_grants keys are security-sensitive too: unknown and case-mismatched
	// keys must never be silently ignored by the Go broker while the worker rejects them.
	for name, grant := range map[string]map[string]any{
		"unknown nested key": {"id": lid1, "item": "openai", "ttl": 60, "evil_unknown": true},
		"uppercase item key": {"id": lid1, "item": "openai", "ttl": 60, "ITEM": "other"},
		"uppercase ttl key":  {"id": lid1, "item": "openai", "ttl": 60, "TTL": 120},
	} {
		if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approverT1, map[string]any{
			"decision": "approve", "payload": envV2, "lease_grants": []any{grant},
		}); c != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", name, c)
		}
	}
	// Duplicate lease_id in lease_grants -> 400 (pending stays waiting).
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approverT1, protocol.Decision{
		Decision: "approve", Payload: envV2, LeaseGrants: []protocol.LeaseGrant{
			{ID: lid1, Item: "openai", TTL: 60},
			{ID: lid1, Item: "deploy", TTL: 60},
		},
	}); c != http.StatusBadRequest {
		t.Fatalf("duplicate lease_id status=%d, want 400", c)
	}
	// Non-v2 payload with lease_grants -> 400.
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approverT1, protocol.Decision{
		Decision: "approve", Payload: "v1.legacy", LeaseGrants: grants,
	}); c != http.StatusBadRequest {
		t.Fatalf("v1 payload+lease_grants status=%d, want 400", c)
	}
	// Approve via approver token + v2 payload + 2 grants -> 200!
	if c, b := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approverT1, protocol.Decision{
		Decision: "approve", Payload: envV2, LeaseGrants: grants,
	}); c != http.StatusOK {
		t.Fatalf("approve with lease_grants failed: %d %s", c, string(b))
	}
	finalResp := <-respCh
	if finalResp.Status != protocol.StatusApproved || len(finalResp.Leases) != 2 {
		t.Fatalf("unexpected approved response: %+v", finalResp)
	}
	share1 := finalResp.Leases[0].BrokerShare
	if len(share1) != 43 {
		t.Fatalf("broker_share len=%d, want 43 (32B rawURL b64)", len(share1))
	}

	// Online direct delivery must NOT stage anything in pendingResults.
	srv.leases.mu.Lock()
	stashedCount := len(srv.leases.pendingResults)
	srv.leases.mu.Unlock()
	if stashedCount != 0 {
		t.Fatalf("online delivery must not stage pendingResults, got %d", stashedCount)
	}

	// Verify leases.json exists with 0600 permissions (Unix).
	info, err := os.Stat(leaseFile)
	if err != nil {
		t.Fatalf("leases.json not created: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("leases.json perm=%o, want 0600", info.Mode().Perm())
	}

	// Verify GET /v1/leases NEVER leaks broker_share and isolates tenants.
	code, listRaw := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/leases", approverT1, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/leases status=%d", code)
	}
	if strings.Contains(string(listRaw), "broker_share") || strings.Contains(string(listRaw), share1) {
		t.Fatalf("GET /v1/leases leaked broker_share: %s", string(listRaw))
	}
	var listResp protocol.LeaseListResponse
	_ = json.Unmarshal(listRaw, &listResp)
	if len(listResp.Leases) != 2 {
		t.Fatalf("expected 2 leases, got %d", len(listResp.Leases))
	}
	// Cross-tenant GET /v1/leases returns 0.
	_, listT2Raw := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/leases", approverT2, nil)
	var listT2 protocol.LeaseListResponse
	_ = json.Unmarshal(listT2Raw, &listT2)
	if len(listT2.Leases) != 0 {
		t.Fatalf("cross-tenant GET /v1/leases should be empty, got %d", len(listT2.Leases))
	}

	// Unlock auth separation & isolation tests.
	if c, _ := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/leases", reqT1Dev1, nil); c != http.StatusUnauthorized {
		t.Fatalf("requester on GET /v1/leases status=%d, want 401", c)
	}
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/unlock", approverT1, protocol.LeaseUnlockRequest{Item: "openai", Delivery: protocol.DeliveryEphemeral}); c != http.StatusUnauthorized {
		t.Fatalf("approver on unlock status=%d, want 401", c)
	}
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/unlock", "pairing-test-token", protocol.LeaseUnlockRequest{Item: "openai", Delivery: protocol.DeliveryEphemeral}); c != http.StatusUnauthorized {
		t.Fatalf("pairing_token on unlock status=%d, want 401", c)
	}
	// Non-ephemeral unlock -> 400.
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/unlock", reqT1Dev1, protocol.LeaseUnlockRequest{Item: "openai", Delivery: protocol.DeliveryFile}); c != http.StatusBadRequest {
		t.Fatalf("non-ephemeral unlock status=%d, want 400", c)
	}
	// Cross-device, cross-tenant, wrong item, wrong field -> 404.
	for _, tc := range []struct {
		name  string
		tok   string
		id    string
		item  string
		field string
	}{
		{"cross-device", reqT1Dev2, lid1, "openai", ""},
		{"cross-tenant", reqT2Dev1, lid1, "openai", ""},
		{"wrong-item", reqT1Dev1, lid1, "other", ""},
		{"wrong-field-1", reqT1Dev1, lid1, "openai", protocol.FieldNote},
		{"wrong-field-2", reqT1Dev1, lid2, "deploy", protocol.FieldPassword},
		{"missing-req-field", reqT1Dev1, lid2, "deploy", ""},
	} {
		c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+tc.id+"/unlock", tc.tok, protocol.LeaseUnlockRequest{
			Item: tc.item, Field: tc.field, Delivery: protocol.DeliveryEphemeral,
		})
		if c != http.StatusNotFound {
			t.Fatalf("%s unlock status=%d, want 404", tc.name, c)
		}
	}

	// Valid unlock succeeds and audit log does NOT contain broker_share.
	code, unlockRaw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/unlock", reqT1Dev1, protocol.LeaseUnlockRequest{
		Item: "openai", Field: protocol.FieldPassword, Delivery: protocol.DeliveryEphemeral, Purpose: "run",
	})
	if code != http.StatusOK {
		t.Fatalf("valid unlock failed: %d %s", code, string(unlockRaw))
	}
	var unlockOut protocol.LeaseUnlockResponse
	_ = json.Unmarshal(unlockRaw, &unlockOut)
	if unlockOut.BrokerShare != share1 || unlockOut.Mode != protocol.LeaseModeNoDisk || unlockOut.LeaseID != lid1 {
		t.Fatalf("unexpected unlock response: %+v", unlockOut)
	}
	auditJSON, _ := json.Marshal(audit.snapshot())
	if strings.Contains(string(auditJSON), share1) {
		t.Fatalf("audit log leaked broker_share")
	}

	// Verify reload from leases.json preserves active leases across restart.
	reloaded := newLeaseState(leaseFile, nil)
	reloaded.loadLeases()
	defer reloaded.close()
	if got := reloaded.listLeases("tenant-1", dev1ID); len(got) != 2 {
		t.Fatalf("reloaded leases=%d, want 2", len(got))
	}

	// FCM sig approval with lease_grants on single ephemeral request must be rejected (403).
	cancelSig, _ := startAsyncRequest(t, ts.URL, reqT1Dev1, protocol.Request{
		Item: "single", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600,
	})
	noteSig := waitNote(t, notifier)
	envSig, _ := boxpayload.Seal(pub, noteSig.RequestID, []byte("val"))
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+noteSig.RequestID, "", protocol.Decision{
		Decision: "approve", Sig: noteSig.ApproveSig, Payload: envSig,
		LeaseGrants: []protocol.LeaseGrant{{ID: hexLeaseID(199), Item: "single", TTL: 3600}},
	}); c != http.StatusForbidden {
		t.Fatalf("sig+lease_grants status=%d, want 403", c)
	}
	cancelSig()

	// Device revocation cascades atomically and deletes dev1's leases & disk share!
	code, revRaw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/device/revoke", approverT1, map[string]string{"id": dev1ID})
	if code != http.StatusOK {
		t.Fatalf("device revoke failed: %d %s", code, string(revRaw))
	}
	_, listAfter := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/leases", approverT1, nil)
	var afterResp protocol.LeaseListResponse
	_ = json.Unmarshal(listAfter, &afterResp)
	if len(afterResp.Leases) != 0 {
		t.Fatalf("device revoke must cascade delete leases, remaining=%d", len(afterResp.Leases))
	}
	diskRaw, _ := os.ReadFile(leaseFile)
	if strings.Contains(string(diskRaw), share1) {
		t.Fatalf("leases.json still contained revoked broker_share after device revoke")
	}
}

func TestLeaseRevokeFailClosedWhitespaceAndSelfRevoke(t *testing.T) {
	leaseFile := filepath.Join(t.TempDir(), "leases.json")
	srv, ts, _, _ := newLeaseTestServer(t, leaseFile)
	approver := pairTenantApprover(t, ts.URL, "phone", "t1")
	reqTok, devID := claimTenantRequester(t, ts.URL, approver, "box-1")
	reqOther, _ := claimTenantRequester(t, ts.URL, approver, "box-2")

	lid1, lid2 := hexLeaseID(901), hexLeaseID(902)
	srv.leases.mu.Lock()
	issued, code, _ := srv.leases.issueGrantsLocked("t1", devID, "box-1", []protocol.LeaseGrant{
		{ID: lid1, Item: "openai", VaultItemID: "vid-a", TTL: 3600},
		{ID: lid2, Item: "stripe", VaultItemID: "vid-b", TTL: 3600},
	})
	srv.leases.mu.Unlock()
	if code != http.StatusOK || len(issued) != 2 {
		t.Fatalf("issueGrants failed: %d", code)
	}

	// Regression P1-1: whitespace-only & empty selectors MUST return 400 and delete 0 leases!
	badBodies := []map[string]any{
		{},
		{"all": false},
		{"id": "   "},
		{"id": "   ", "all": false},
		{"device_id": "\t\n "},
		{"vault_item_id": "  "},
		{"id": " ", "device_id": " ", "vault_item_id": " ", "all": false},
	}
	for _, b := range badBodies {
		c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/revoke", approver, b)
		if c != http.StatusBadRequest {
			t.Fatalf("expected 400 for %v, got %d", b, c)
		}
		if len(srv.leases.listLeases("t1", "")) != 2 {
			t.Fatalf("bad revoke body %v wiped leases!", b)
		}
	}
	// Defense-in-depth on leaseState.revokeLeases directly.
	if _, err := srv.leases.revokeLeases("t1", "  ", "", "", false); err == nil {
		t.Fatal("revokeLeases must reject whitespace selector")
	}

	// Self-revoke: unknown JSON field -> 400; cross-device -> revoked=0; owner empty body -> revoked=1!
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/self-revoke", reqTok, map[string]any{"extra": 1}); c != http.StatusBadRequest {
		t.Fatalf("self-revoke unknown field status=%d, want 400", c)
	}
	c, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/self-revoke", reqOther, nil)
	if c != http.StatusOK || !strings.Contains(string(raw), `"revoked":0`) {
		t.Fatalf("cross-device self-revoke=%d %s", c, string(raw))
	}
	c, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+lid1+"/self-revoke", reqTok, nil)
	if c != http.StatusOK || !strings.Contains(string(raw), `"revoked":1`) {
		t.Fatalf("owner self-revoke=%d %s", c, string(raw))
	}
	// Revoke remaining by vault_item_id.
	c, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/revoke", approver, map[string]any{"vault_item_id": "vid-b"})
	if c != http.StatusOK || !strings.Contains(string(raw), `"revoked":1`) {
		t.Fatalf("vault_item_id revoke=%d %s", c, string(raw))
	}
	if len(srv.leases.listLeases("t1", "")) != 0 {
		t.Fatal("expected 0 leases left")
	}
}

func TestLeaseQuotasCollisionsAndUnlockRateLimit429(t *testing.T) {
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	l := newLeaseState("", nil)
	defer l.close()
	l.nowFn = func() time.Time { return now }

	seq := 1000
	for d := 0; d < 4; d++ {
		for batch := 0; batch < 4; batch++ {
			grants := make([]protocol.LeaseGrant, 16)
			for j := 0; j < 16; j++ {
				seq++
				grants[j] = protocol.LeaseGrant{ID: hexLeaseID(seq), Item: fmt.Sprintf("item-%d-%d", batch, j), TTL: 3600}
			}
			l.mu.Lock()
			_, code, reason := l.issueGrantsLocked("t1", fmt.Sprintf("dev-%d", d), "box", grants)
			l.mu.Unlock()
			if code != http.StatusOK {
				t.Fatalf("issue batch failed: %d %s", code, reason)
			}
		}
	}
	if got := len(l.listLeases("t1", "dev-0")); got != protocol.MaxActiveLeasesPerDevice {
		t.Fatalf("dev-0 leases=%d, want %d", got, protocol.MaxActiveLeasesPerDevice)
	}
	if got := len(l.listLeases("t1", "")); got != protocol.MaxActiveLeasesPerTenant {
		t.Fatalf("t1 leases=%d, want %d", got, protocol.MaxActiveLeasesPerTenant)
	}

	// 65th on dev-0 -> 429; 257th on dev-4 in t1 -> 429; overwrite existing key on dev-0 -> 200!
	seq++
	l.mu.Lock()
	_, c1, _ := l.issueGrantsLocked("t1", "dev-0", "box", []protocol.LeaseGrant{{ID: hexLeaseID(seq), Item: "extra", TTL: 60}})
	seq++
	_, c2, _ := l.issueGrantsLocked("t1", "dev-4", "box", []protocol.LeaseGrant{{ID: hexLeaseID(seq), Item: "extra", TTL: 60}})
	seq++
	overwriteID := hexLeaseID(seq)
	_, c3, _ := l.issueGrantsLocked("t1", "dev-0", "box", []protocol.LeaseGrant{{ID: overwriteID, Item: "item-0-0", TTL: 60}})
	// Cross-tenant collision on overwriteID -> 409!
	_, c4, _ := l.issueGrantsLocked("t2", "dev-x", "box", []protocol.LeaseGrant{{ID: overwriteID, Item: "steal", TTL: 60}})
	l.mu.Unlock()
	if c1 != http.StatusTooManyRequests || c2 != http.StatusTooManyRequests || c3 != http.StatusOK || c4 != http.StatusConflict {
		t.Fatalf("quota/collision codes: devOver=%d tenantOver=%d overwrite=%d collide=%d", c1, c2, c3, c4)
	}

	// Per-device 60/min unlock rate limit -> 61st returns 429, recovers after 61s.
	for i := 0; i < protocol.MaxLeaseUnlockPerDevicePerMinute; i++ {
		code, _, _ := l.unlockLease(overwriteID, "t1", "dev-0", protocol.LeaseUnlockRequest{Item: "item-0-0", Delivery: protocol.DeliveryEphemeral})
		if code != http.StatusOK {
			t.Fatalf("unlock %d status=%d, want 200", i, code)
		}
	}
	if code, _, _ := l.unlockLease(overwriteID, "t1", "dev-0", protocol.LeaseUnlockRequest{Item: "item-0-0", Delivery: protocol.DeliveryEphemeral}); code != http.StatusTooManyRequests {
		t.Fatalf("61st unlock status=%d, want 429", code)
	}
	now = now.Add(61 * time.Second)
	// Expired at 60s -> returns 404 (not 429).
	if code, _, _ := l.unlockLease(overwriteID, "t1", "dev-0", protocol.LeaseUnlockRequest{Item: "item-0-0", Delivery: protocol.DeliveryEphemeral}); code != http.StatusNotFound {
		t.Fatalf("post-expiry unlock status=%d, want 404", code)
	}
}

func TestBrokerShareBurnOnOfflineDeliveryRevokeOverwriteAndDeviceRevoke(t *testing.T) {
	leaseFile := filepath.Join(t.TempDir(), "leases.json")
	srv, ts, notifier, _ := newLeaseTestServer(t, leaseFile)
	approver := pairTenantApprover(t, ts.URL, "phone", "t1")
	reqTok, devID := claimTenantRequester(t, ts.URL, approver, "box-1")
	kp, _ := boxpayload.Generate()
	defer kp.Clear()
	pub, _ := boxpayload.ParsePublic(kp.PublicBase64())

	detachAndApprove := func(reqKey, item, leaseID string) (share string) {
		t.Helper()
		cancel, _ := startAsyncRequest(t, ts.URL, reqTok, protocol.Request{
			Item: item, Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
			Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
			LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: reqKey,
		})
		note := waitNote(t, notifier)
		// Disconnect client -> enters detached state.
		cancel()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			srv.mu.Lock()
			det := srv.pending[note.RequestID] != nil && srv.pending[note.RequestID].detached
			srv.mu.Unlock()
			if det {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		env, _ := boxpayload.Seal(pub, note.RequestID, []byte("secret"))
		c, b := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approver, protocol.Decision{
			Decision: "approve", Payload: env,
			LeaseGrants: []protocol.LeaseGrant{{ID: leaseID, Item: item, TTL: 3600}},
		})
		if c != http.StatusOK {
			t.Fatalf("approve detached failed: %d %s", c, string(b))
		}
		srv.leases.mu.Lock()
		sh := srv.leases.leases[leaseID].BrokerShare
		srv.leases.mu.Unlock()
		return sh
	}

	// Case A: Offline pickup delivers broker_share ONCE and burns it immediately from pendingResults.
	lidA := hexLeaseID(911)
	shareA := detachAndApprove("rk-deliver", "item-a", lidA)
	code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", reqTok, protocol.Request{
		Item: "item-a", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "rk-deliver",
	})
	if code != http.StatusOK {
		t.Fatalf("offline pickup failed: %d %s", code, string(raw))
	}
	var picked protocol.Response
	_ = json.Unmarshal(raw, &picked)
	if len(picked.Leases) != 1 || picked.Leases[0].BrokerShare != shareA {
		t.Fatalf("unexpected picked leases: %+v", picked.Leases)
	}
	srv.leases.mu.Lock()
	_, stillStashed := srv.leases.pendingResults[pendingResultKey("t1", devID, "rk-deliver")]
	srv.leases.mu.Unlock()
	if stillStashed {
		t.Fatal("pendingResult must be burned immediately on offline pickup")
	}

	// Case B: Revoke BEFORE offline pickup wipes broker_share from memory, disk, and pendingResults.
	lidB := hexLeaseID(912)
	shareB := detachAndApprove("rk-revoke", "item-b", lidB)
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/revoke", approver, map[string]any{"id": lidB}); c != http.StatusOK {
		t.Fatalf("revoke failed: %d", c)
	}
	diskRaw, _ := os.ReadFile(leaseFile)
	if strings.Contains(string(diskRaw), shareB) {
		t.Fatal("leases.json leaked shareB after revoke")
	}
	code, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", reqTok, protocol.Request{
		Item: "item-b", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "rk-revoke",
	})
	if code != http.StatusOK || strings.Contains(string(raw), shareB) {
		t.Fatalf("late pickup must not receive revoked shareB: %d %s", code, string(raw))
	}

	// Case C: Same-key overwrite BEFORE offline pickup scrubs old shareC.
	lidC1, lidC2 := hexLeaseID(913), hexLeaseID(914)
	shareC1 := detachAndApprove("rk-overwrite", "item-c", lidC1)
	srv.leases.mu.Lock()
	_, ovCode, _ := srv.leases.issueGrantsLocked("t1", devID, "box-1", []protocol.LeaseGrant{{ID: lidC2, Item: "item-c", TTL: 3600}})
	srv.leases.mu.Unlock()
	if ovCode != http.StatusOK {
		t.Fatalf("overwrite failed: %d", ovCode)
	}
	code, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", reqTok, protocol.Request{
		Item: "item-c", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "rk-overwrite",
	})
	if code != http.StatusOK || strings.Contains(string(raw), shareC1) {
		t.Fatalf("late pickup must not receive overwritten shareC1: %d %s", code, string(raw))
	}

	// Case D: Device revoke BEFORE offline pickup scrubs shareD everywhere.
	lidD := hexLeaseID(915)
	shareD := detachAndApprove("rk-devrev", "item-d", lidD)
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/device/revoke", approver, map[string]string{"id": devID}); c != http.StatusOK {
		t.Fatalf("device revoke failed: %d", c)
	}
	srv.leases.mu.Lock()
	stashedRaw, _ := json.Marshal(srv.leases.pendingResults[pendingResultKey("t1", devID, "rk-devrev")].response)
	srv.leases.mu.Unlock()
	if strings.Contains(string(stashedRaw), shareD) {
		t.Fatalf("device revoke failed to scrub shareD from pendingResults: %s", string(stashedRaw))
	}
}

func TestDiskWriteAuditTicketRFC3339UnconfirmedTimerAndThrottle(t *testing.T) {
	leaseFile := filepath.Join(t.TempDir(), "leases.json")
	srv, ts, notifier, _ := newLeaseTestServer(t, leaseFile)
	// Use short unconfirmed delay so we exercise the real live timer under -race!
	srv.leases.mu.Lock()
	srv.leases.unconfirmedDelay = 60 * time.Millisecond
	srv.leases.mu.Unlock()

	approverT1 := pairTenantApprover(t, ts.URL, "phone-t1", "t1")
	approverT2 := pairTenantApprover(t, ts.URL, "phone-t2", "t2")
	reqT1, _ := claimTenantRequester(t, ts.URL, approverT1, "laptop-1")
	reqT1Other, _ := claimTenantRequester(t, ts.URL, approverT1, "laptop-2")
	reqT2, _ := claimTenantRequester(t, ts.URL, approverT2, "laptop-t2")

	kp, _ := boxpayload.Generate()
	defer kp.Clear()
	pub, _ := boxpayload.ParsePublic(kp.PublicBase64())

	// 1. Approve a disk-write request -> issues one-time dw_ticket.
	cancel1, respCh1 := startAsyncRequest(t, ts.URL, reqT1, protocol.Request{
		Item: "openai", Mode: protocol.ModeWrite, Purpose: "write env", TTL: 30,
		Delivery: protocol.DeliveryFile, Target: "/home/u/.env", SealPublicKey: kp.PublicBase64(),
	})
	defer cancel1()
	note1 := waitNote(t, notifier)
	env1, _ := boxpayload.Seal(pub, note1.RequestID, []byte("secret-val"))
	if c, b := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note1.RequestID, approverT1, protocol.Decision{
		Decision: "approve", Payload: env1,
	}); c != http.StatusOK {
		t.Fatalf("approve disk-write failed: %d %s", c, string(b))
	}
	<-respCh1

	// Auth separation & cross-device/cross-tenant rejected (401/403) without consuming ticket.
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/disk-write", approverT1, protocol.DiskWriteAuditRequest{
		RequestID: note1.RequestID, Path: "/home/u/.env",
	}); c != http.StatusUnauthorized {
		t.Fatalf("approver on audit/disk-write status=%d, want 401", c)
	}
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/disk-write", reqT1Other, protocol.DiskWriteAuditRequest{
		RequestID: note1.RequestID, Path: "/home/u/.env",
	}); c != http.StatusForbidden {
		t.Fatalf("cross-device audit/disk-write status=%d, want 403", c)
	}
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/disk-write", reqT2, protocol.DiskWriteAuditRequest{
		RequestID: note1.RequestID, Path: "/home/u/.env",
	}); c != http.StatusForbidden {
		t.Fatalf("cross-tenant audit/disk-write status=%d, want 403", c)
	}

	// Strict RFC3339 validation on written_at (must reject non-RFC3339 without consuming ticket).
	for _, badTS := range []string{
		"Jan 1 2000",
		"2026-12-11",
		"2026-12-11 07:45:00Z",
		"2026-12-11T07:45:00",
		"2026-02-30T00:00:00Z",
		"2026-12-11T07:45:00+25:00",
	} {
		c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/disk-write", reqT1, protocol.DiskWriteAuditRequest{
			RequestID: note1.RequestID, Path: "/home/u/.env", WrittenAt: badTS,
		})
		if c != http.StatusBadRequest {
			t.Fatalf("expected 400 for bad written_at=%q, got %d", badTS, c)
		}
	}

	// Valid one-time report succeeds, strips control chars, emits kind="disk_write" push, replay returns 403!
	c, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/disk-write", reqT1, protocol.DiskWriteAuditRequest{
		RequestID: note1.RequestID,
		Path:      " /home/u/\x00app/.env\n ",
		EnvKey:    "OPENAI_API_KEY",
		WrittenAt: "2026-12-11T07:45:00.123456+08:00",
	})
	if c != http.StatusOK {
		t.Fatalf("valid audit/disk-write failed: %d %s", c, string(raw))
	}
	var auditRes struct {
		Status  string `json:"status"`
		EventID string `json:"event_id"`
	}
	_ = json.Unmarshal(raw, &auditRes)
	if auditRes.EventID == "" {
		t.Fatalf("missing event_id: %s", string(raw))
	}
	// Replay must fail with 403.
	if c2, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/disk-write", reqT1, protocol.DiskWriteAuditRequest{
		RequestID: note1.RequestID, Path: "/home/u/app/.env",
	}); c2 != http.StatusForbidden {
		t.Fatalf("ticket replay status=%d, want 403", c2)
	}
	// Verify push notification fired with kind="disk_write" and matching EventID.
	dwNote := waitNote(t, notifier)
	if dwNote.Kind != "disk_write" || dwNote.EventID != auditRes.EventID {
		t.Fatalf("unexpected disk_write notification: %+v", dwNote)
	}

	// Approver can fetch list and detail; requester -> 401; other tenant -> 404.
	if c, _ := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/disk-write-events", reqT1, nil); c != http.StatusUnauthorized {
		t.Fatalf("requester on disk-write-events status=%d, want 401", c)
	}
	if c, _ := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/disk-write-events/"+auditRes.EventID, approverT2, nil); c != http.StatusNotFound {
		t.Fatalf("cross-tenant event get status=%d, want 404", c)
	}
	c, evRaw := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/disk-write-events/"+auditRes.EventID, approverT1, nil)
	if c != http.StatusOK {
		t.Fatalf("event get failed: %d %s", c, string(evRaw))
	}
	var ev protocol.DiskWriteEvent
	_ = json.Unmarshal(evRaw, &ev)
	if ev.Path != "/home/u/app/.env" || ev.EnvKey != "OPENAI_API_KEY" || ev.Status != protocol.DiskWriteStatusConfirmed || ev.Item != "openai" || ev.DeviceName != "laptop-1" {
		t.Fatalf("unexpected DiskWriteEvent: %+v", ev)
	}

	// 2. Live 30s (60ms in test) unconfirmed fallback timer fires when CLI never reports back!
	cancel2, respCh2 := startAsyncRequest(t, ts.URL, reqT1, protocol.Request{
		Item: "stripe", Mode: protocol.ModeWrite, Purpose: "write prod", TTL: 30,
		Delivery: protocol.DeliveryFile, Target: "/srv/prod/.env", SealPublicKey: kp.PublicBase64(),
	})
	defer cancel2()
	note2 := waitNote(t, notifier)
	env2, _ := boxpayload.Seal(pub, note2.RequestID, []byte("secret-2"))
	if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note2.RequestID, approverT1, protocol.Decision{
		Decision: "approve", Payload: env2,
	}); c != http.StatusOK {
		t.Fatalf("approve second disk-write failed: %d", c)
	}
	<-respCh2

	// Wait for unconfirmed fallback notification (fires automatically after 60ms).
	unconfNote := waitNote(t, notifier)
	if unconfNote.Kind != "disk_write" || unconfNote.EventID == "" {
		t.Fatalf("expected unconfirmed disk_write notification, got %+v", unconfNote)
	}
	c, uRaw := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/disk-write-events/"+unconfNote.EventID, approverT1, nil)
	if c != http.StatusOK {
		t.Fatalf("fetch unconfirmed event failed: %d %s", c, string(uRaw))
	}
	var uEv protocol.DiskWriteEvent
	_ = json.Unmarshal(uRaw, &uEv)
	if uEv.Status != protocol.DiskWriteStatusUnconfirmed || uEv.Path != "/srv/prod/.env" || uEv.WrittenAt != "" {
		t.Fatalf("unexpected unconfirmed event: %+v", uEv)
	}

	// 3. Push throttle (10/min), 50-event cap, and 7-day retention cleanup.
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ls := newLeaseState("", nil)
	defer ls.close()
	ls.nowFn = func() time.Time { return now }
	ls.unconfirmedDelay = time.Hour // don't fire live timers during unit burst
	pushed := 0
	for i := 0; i < protocol.MaxDiskWriteEventsPerTenant+5; i++ {
		reqID := fmt.Sprintf("req-burst-%d", i)
		ls.mu.Lock()
		_ = ls.createDiskWriteTicketLocked(reqID, "t-burst", "dev-b", "b", "k", "/tmp/a")
		ls.mu.Unlock()
		st, _, _, sp := ls.recordDiskWriteAudit("t-burst", "dev-b", protocol.DiskWriteAuditRequest{
			RequestID: reqID, Path: fmt.Sprintf("/tmp/f-%d", i),
		})
		if st != http.StatusOK {
			t.Fatalf("burst %d status=%d", i, st)
		}
		if sp {
			pushed++
		}
	}
	if pushed != protocol.MaxDiskWritePushPerTenantPerMinute {
		t.Fatalf("pushed=%d, want %d", pushed, protocol.MaxDiskWritePushPerTenantPerMinute)
	}
	if got := len(ls.listDiskWriteEvents("t-burst")); got != protocol.MaxDiskWriteEventsPerTenant {
		t.Fatalf("events=%d, want %d", got, protocol.MaxDiskWriteEventsPerTenant)
	}
	// Advance 7d + 1s -> all events pruned.
	now = now.Add(time.Duration(protocol.DiskWriteEventRetentionSeconds+1) * time.Second)
	ls.pruneExpired(now)
	if got := len(ls.listDiskWriteEvents("t-burst")); got != 0 {
		t.Fatalf("events after 7d=%d, want 0", got)
	}
}

func TestLeaseConcurrentRaceSafety(t *testing.T) {
	leaseFile := filepath.Join(t.TempDir(), "leases-race.json")
	srv, ts, _, _ := newLeaseTestServer(t, leaseFile)
	approver := pairTenantApprover(t, ts.URL, "phone", "t-race")
	reqTok, devID := claimTenantRequester(t, ts.URL, approver, "box-race")

	var ids []string
	grants := make([]protocol.LeaseGrant, 8)
	for i := range grants {
		id := hexLeaseID(2000 + i)
		ids = append(ids, id)
		grants[i] = protocol.LeaseGrant{ID: id, Item: fmt.Sprintf("k-%d", i), TTL: 3600}
	}
	srv.leases.mu.Lock()
	_, code, _ := srv.leases.issueGrantsLocked("t-race", devID, "box-race", grants)
	srv.leases.mu.Unlock()
	if code != http.StatusOK {
		t.Fatalf("seed grants failed: %d", code)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		idx := i
		wg.Add(3)
		go func() {
			defer wg.Done()
			doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+ids[idx]+"/unlock", reqTok, protocol.LeaseUnlockRequest{
				Item: fmt.Sprintf("k-%d", idx), Delivery: protocol.DeliveryEphemeral,
			})
		}()
		go func() {
			defer wg.Done()
			doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/leases", approver, nil)
		}()
		go func() {
			defer wg.Done()
			if idx%2 == 0 {
				doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/revoke", approver, map[string]any{"id": ids[idx]})
			} else {
				doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/leases/"+ids[idx]+"/self-revoke", reqTok, nil)
			}
		}()
	}
	wg.Wait()
}

func TestRegressionP1_1CrossDeviceRequestKeyIsolation(t *testing.T) {
	srv, ts, notifier, _ := newLeaseTestServer(t, filepath.Join(t.TempDir(), "leases.json"))
	approver := pairTenantApprover(t, ts.URL, "phone", "t-iso")
	reqA, devAID := claimTenantRequester(t, ts.URL, approver, "dev-A")
	reqB, devBID := claimTenantRequester(t, ts.URL, approver, "dev-B")
	if devAID == devBID {
		t.Fatal("expected distinct device IDs")
	}
	kp, _ := boxpayload.Generate()
	defer kp.Clear()
	pub, _ := boxpayload.ParsePublic(kp.PublicBase64())

	// Subcase 1: dev-B with same request_key MUST NOT steal dev-A's stashed pendingResult.
	cancelA1, _ := startAsyncRequest(t, ts.URL, reqA, protocol.Request{
		Item: "secret-a", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "shared-rk-stashed",
	})
	noteA1 := waitNote(t, notifier)
	cancelA1()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		det := srv.pending[noteA1.RequestID] != nil && srv.pending[noteA1.RequestID].detached
		srv.mu.Unlock()
		if det {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	envA1, _ := boxpayload.Seal(pub, noteA1.RequestID, []byte("secret-a-val"))
	lidA1 := hexLeaseID(3001)
	if c, b := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+noteA1.RequestID, approver, protocol.Decision{
		Decision: "approve", Payload: envA1,
		LeaseGrants: []protocol.LeaseGrant{{ID: lidA1, Item: "secret-a", TTL: 3600}},
	}); c != http.StatusOK {
		t.Fatalf("approve A1 failed: %d %s", c, string(b))
	}
	srv.leases.mu.Lock()
	shareA1 := srv.leases.leases[lidA1].BrokerShare
	srv.leases.mu.Unlock()

	// dev-B attempts to steal dev-A's stashed result using the same request_key.
	ctxB, cancelB := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelB()
	bBody, _ := json.Marshal(protocol.Request{
		Item: "secret-a", Mode: protocol.ModeWrite, Purpose: "hijack", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "shared-rk-stashed",
	})
	bReq, _ := http.NewRequestWithContext(ctxB, http.MethodPost, ts.URL+"/v1/request", bytes.NewReader(bBody))
	bReq.Header.Set("Authorization", "Bearer "+reqB)
	bReq.Header.Set("Content-Type", "application/json")
	if bResp, err := http.DefaultClient.Do(bReq); err == nil {
		raw, _ := io.ReadAll(bResp.Body)
		bResp.Body.Close()
		t.Fatalf("dev-B hijacked dev-A stashed result: status=%d body=%s", bResp.StatusCode, string(raw))
	}
	// Drain dev-B's newly created pending notification.
	_ = waitNote(t, notifier)

	// dev-A must still be able to pick up its own stashed result intact.
	c, rawA := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", reqA, protocol.Request{
		Item: "secret-a", Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "shared-rk-stashed",
	})
	if c != http.StatusOK || !strings.Contains(string(rawA), shareA1) || !strings.Contains(string(rawA), envA1) {
		t.Fatalf("dev-A failed to retrieve its own stashed result: %d %s", c, string(rawA))
	}

	// Subcase 2: dev-B with same request_key MUST NOT hijack dev-A's in-flight pendingByKey.
	cancelA2, _ := startAsyncRequest(t, ts.URL, reqA, protocol.Request{
		Item: "secret-a2", Mode: protocol.ModeWrite, Purpose: "p2", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "shared-rk-inflight",
	})
	noteA2 := waitNote(t, notifier)
	cancelA2()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		det := srv.pending[noteA2.RequestID] != nil && srv.pending[noteA2.RequestID].detached
		srv.mu.Unlock()
		if det {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancelB2, chB2 := startAsyncRequest(t, ts.URL, reqB, protocol.Request{
		Item: "secret-a2", Mode: protocol.ModeWrite, Purpose: "hijack-inflight", TTL: 30,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
		LeaseMode: protocol.LeaseModeRevocable, LeaseTTL: 3600, RequestKey: "shared-rk-inflight",
	})
	defer cancelB2()
	// If dev-B did NOT hijack dev-A's pending, a new notification for dev-B's own request must arrive.
	select {
	case noteB2 := <-notifier.ch:
		if noteB2.RequestID == noteA2.RequestID {
			t.Fatalf("dev-B reused dev-A request_id %s", noteA2.RequestID)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("dev-B hijacked dev-A's in-flight pendingByKey instead of creating its own pending request")
	}

	// Approve dev-A's request: dev-B must NOT receive dev-A's response.
	envA2, _ := boxpayload.Seal(pub, noteA2.RequestID, []byte("secret-a2-val"))
	lidA2 := hexLeaseID(3002)
	if c, b := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+noteA2.RequestID, approver, protocol.Decision{
		Decision: "approve", Payload: envA2,
		LeaseGrants: []protocol.LeaseGrant{{ID: lidA2, Item: "secret-a2", TTL: 3600}},
	}); c != http.StatusOK {
		t.Fatalf("approve A2 failed: %d %s", c, string(b))
	}
	select {
	case leaked := <-chB2:
		t.Fatalf("dev-B received dev-A's approved response: %+v", leaked)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestRegressionP2DeviceRevokeCascadesEvenWhenDeviceSaveFails(t *testing.T) {
	dir := t.TempDir()
	devFile := filepath.Join(dir, "devices.json")
	leaseFile := filepath.Join(dir, "leases.json")
	srv, err := NewServer(ServerConfig{
		PairingToken: "pairing-test-token",
		Store:        NewMapStore(map[string][]byte{}),
		MaxTTL:       time.Minute,
		DeviceFile:   devFile,
		LeaseFile:    leaseFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		srv.ClosePending()
		ts.Close()
	}()

	approver := pairTenantApprover(t, ts.URL, "phone", "t-err")
	_, devID := claimTenantRequester(t, ts.URL, approver, "box-err")
	lid := hexLeaseID(4001)
	srv.leases.mu.Lock()
	issued, code, _ := srv.leases.issueGrantsLocked("t-err", devID, "box-err", []protocol.LeaseGrant{
		{ID: lid, Item: "openai", TTL: 3600},
	})
	srv.leases.mu.Unlock()
	if code != http.StatusOK || len(issued) != 1 {
		t.Fatalf("seed lease failed: %d", code)
	}

	// Make saveDevicesLocked fail by pointing deviceFile under an existing regular file.
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	srv.deviceFile = filepath.Join(blocker, "devices.json")
	srv.mu.Unlock()

	c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/device/revoke", approver, map[string]string{"id": devID})
	if c != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when device persist fails, got %d", c)
	}
	if got := len(srv.leases.listLeases("t-err", devID)); got != 0 {
		t.Fatalf("device leases must still be cascade-revoked on saveDevicesLocked error, remaining=%d", got)
	}
	rawDisk, _ := os.ReadFile(leaseFile)
	if strings.Contains(string(rawDisk), issued[0].BrokerShare) {
		t.Fatal("leases.json still contained revoked broker_share after device persist error")
	}
}

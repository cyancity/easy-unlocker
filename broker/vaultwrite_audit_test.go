package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func doRawLeaseJSON(t *testing.T, method, url, token, raw string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewBufferString(raw))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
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

func validVaultWriteAuditBody() protocol.VaultWriteAuditRequest {
	return protocol.VaultWriteAuditRequest{
		RequestID:   "req-vault-write-1",
		Item:        "android-google-services",
		Field:       protocol.FieldNote,
		Action:      protocol.VaultWriteActionAdded,
		VaultItemID: "vault-item-1",
		VaultRev:    1,
		WrittenAt:   "2026-12-11T16:00:00Z",
	}
}

func validVaultWriteFacts() vaultWriteAuditFacts {
	return vaultWriteAuditFacts{VaultExists: true, CurrentVaultRev: 1, RequesterDeviceKnown: true, RequesterDeviceName: "build box"}
}

func TestVaultWriteAuditAuthValidationPushAndIdempotency(t *testing.T) {
	leaseFile := t.TempDir() + "/leases.json"
	_, ts, notifier, _ := newLeaseTestServer(t, leaseFile)
	writer := pairTenantApprover(t, ts.URL, "desktop-writer", "tenant-vw")
	requester, requesterID := claimTenantRequester(t, ts.URL, writer, "build-box")
	if code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/vault", writer, map[string]string{"blob": "encrypted-vault"}); code != http.StatusOK {
		t.Fatalf("seed vault status=%d body=%s", code, string(raw))
	}
	otherTenant := pairTenantApprover(t, ts.URL, "other-phone", "tenant-other")

	body := validVaultWriteAuditBody()
	body.RequesterDeviceID = requesterID
	body.RequesterDeviceName = "forged display name"

	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", "", body); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated audit status=%d, want 401", code)
	}
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", requester, body); code != http.StatusUnauthorized {
		t.Fatalf("requester audit status=%d, want 401", code)
	}
	bad := body
	bad.Action = "updated"
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, bad); code != http.StatusBadRequest {
		t.Fatalf("updated audit status=%d, want 400", code)
	}

	code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, body)
	if code != http.StatusOK {
		t.Fatalf("valid audit status=%d body=%s", code, string(raw))
	}
	var ack struct {
		EventID string `json:"event_id"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil || ack.EventID == "" {
		t.Fatalf("bad audit ack: %s", string(raw))
	}
	var note Notification
	select {
	case note = <-notifier.ch:
	case <-time.After(time.Second):
		t.Fatal("vault-write audit did not push")
	}
	if note.Kind != "vault_write" || note.EventID != ack.EventID || note.RequestID != "" || note.ApproveSig != "" || note.DenySig != "" {
		t.Fatalf("unexpected vault-write notification: %+v", note)
	}

	// Retry is idempotent: same event, no duplicate push.
	code, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, body)
	if code != http.StatusOK {
		t.Fatalf("retry audit status=%d body=%s", code, string(raw))
	}
	var retryAck struct {
		EventID string `json:"event_id"`
	}
	_ = json.Unmarshal(raw, &retryAck)
	if retryAck.EventID != ack.EventID {
		t.Fatalf("retry event_id=%q, want %q", retryAck.EventID, ack.EventID)
	}
	select {
	case dup := <-notifier.ch:
		t.Fatalf("idempotent retry pushed duplicate notification: %+v", dup)
	case <-time.After(80 * time.Millisecond):
	}

	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/vault-write-events", writer, nil)
	if code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", code, string(raw))
	}
	var list protocol.VaultWriteEventListResponse
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Events) != 1 {
		t.Fatalf("bad list: %s", string(raw))
	}
	ev := list.Events[0]
	if ev.ID != ack.EventID || ev.Item != body.Item || ev.Field != protocol.FieldNote || ev.Action != protocol.VaultWriteActionAdded || ev.VaultRev != 1 || ev.WriterDeviceName != "desktop-writer" || ev.RequesterDeviceID != requesterID || ev.RequesterDeviceName != "build-box" {
		t.Fatalf("unexpected event view: %+v", ev)
	}
	if strings.Contains(string(raw), `"value"`) {
		t.Fatalf("event response unexpectedly contains a value field: %s", string(raw))
	}

	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/vault-write-events/"+ack.EventID, writer, nil)
	if code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", code, string(raw))
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/vault-write-events/"+ack.EventID, otherTenant, nil)
	if code != http.StatusNotFound {
		t.Fatalf("cross-tenant get status=%d, want 404 body=%s", code, string(raw))
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/vault-write-events", otherTenant, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"events":[]`) {
		t.Fatalf("cross-tenant list status=%d body=%s", code, string(raw))
	}

	// The metadata event is persisted in the same private lease/audit snapshot.
	srv2, err := NewServer(ServerConfig{
		PairingToken: "pairing-test-token",
		Store:        NewMapStore(map[string][]byte{}),
		LeaseFile:    leaseFile,
		MaxTTL:       time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if persisted, ok := srv2.leases.getVaultWriteEvent("tenant-vw", ack.EventID); !ok || persisted.Item != body.Item {
		t.Fatalf("persisted event missing: %+v ok=%v", persisted, ok)
	}
	retryStatus, _, retryEventID, retryPush := srv2.leases.recordVaultWriteAudit("tenant-vw", deviceRecord{ID: "writer-restart", Name: "desktop-writer", Role: deviceRoleApprover, Tenant: "tenant-vw"}, body, validVaultWriteFacts())
	if retryStatus != http.StatusOK || retryEventID != ack.EventID || retryPush {
		t.Fatalf("request id index did not persist across restart: status=%d event=%q push=%v", retryStatus, retryEventID, retryPush)
	}
}

func TestVaultWriteAuditRejectsUnknownFieldsAndLongMetadata(t *testing.T) {
	_, ts, _, _ := newLeaseTestServer(t, "")
	writer := pairTenantApprover(t, ts.URL, "desktop-writer", "tenant-vw")
	body := validVaultWriteAuditBody()
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, map[string]any{
		"request_id": body.RequestID,
		"item":       body.Item,
		"action":     body.Action,
		"vault_rev":  body.VaultRev,
		"value":      "must-never-be-accepted",
	}); code != http.StatusBadRequest {
		t.Fatalf("value field status=%d, want 400", code)
	}
	body.Item = strings.Repeat("x", 257)
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, body); code != http.StatusBadRequest {
		t.Fatalf("oversized item status=%d, want 400", code)
	}
}

func TestVaultWriteAuditRateLimitPushQuotaAndRetention(t *testing.T) {
	now := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	ls := newLeaseState("", nil)
	ls.nowFn = func() time.Time { return now }
	writer := deviceRecord{ID: "writer-1", Name: "desktop", Role: deviceRoleApprover, Tenant: "t-burst"}

	for i := 0; i < protocol.MaxVaultWriteAuditPerDevicePerMinute; i++ {
		body := validVaultWriteAuditBody()
		body.RequestID = fmt.Sprintf("req-burst-%d", i)
		status, _, eventID, shouldPush := ls.recordVaultWriteAudit("t-burst", writer, body, validVaultWriteFacts())
		if status != http.StatusOK || eventID == "" {
			t.Fatalf("record %d status=%d event=%q", i, status, eventID)
		}
		if want := i < protocol.MaxVaultWritePushPerTenantPerMinute; shouldPush != want {
			t.Fatalf("record %d shouldPush=%v, want %v", i, shouldPush, want)
		}
	}
	body := validVaultWriteAuditBody()
	body.RequestID = "req-burst-over-limit"
	status, _, _, _ := ls.recordVaultWriteAudit("t-burst", writer, body, validVaultWriteFacts())
	if status != http.StatusTooManyRequests {
		t.Fatalf("31st audit status=%d, want 429", status)
	}

	// Retention cap is high enough that a bounded burst cannot immediately erase
	// the first user-visible alert; advancing time in rate-limit windows lets this
	// test exercise the 200-event cap without waiting for real time.
	for minute := 0; len(ls.listVaultWriteEvents("t-burst")) < protocol.MaxVaultWriteEventsPerTenant && minute < 20; minute++ {
		now = now.Add(time.Minute)
		for i := 0; i < protocol.MaxVaultWriteAuditPerDevicePerMinute; i++ {
			body := validVaultWriteAuditBody()
			body.RequestID = fmt.Sprintf("req-fill-%d-%d", minute, i)
			status, _, _, _ := ls.recordVaultWriteAudit("t-burst", writer, body, validVaultWriteFacts())
			if status != http.StatusOK {
				t.Fatalf("fill minute=%d i=%d status=%d", minute, i, status)
			}
		}
	}
	if got := len(ls.listVaultWriteEvents("t-burst")); got != protocol.MaxVaultWriteEventsPerTenant {
		t.Fatalf("events=%d, want retention cap %d", got, protocol.MaxVaultWriteEventsPerTenant)
	}
	now = now.Add(time.Duration(protocol.VaultWriteEventRetentionSeconds)*time.Second + time.Second)
	ls.pruneExpired(now)
	if got := len(ls.listVaultWriteEvents("t-burst")); got != 0 {
		t.Fatalf("events after retention=%d, want 0", got)
	}
}

func TestVaultWriteAuditRejectsForgedMetadataAndConflictingRequestID(t *testing.T) {
	_, ts, _, _ := newLeaseTestServer(t, "")
	writer := pairTenantApprover(t, ts.URL, "desktop-writer", "tenant-vw")
	requester, requesterID := claimTenantRequester(t, ts.URL, writer, "build-box")
	_ = requester
	if code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/vault", writer, map[string]string{"blob": "encrypted-vault"}); code != http.StatusOK {
		t.Fatalf("seed vault status=%d body=%s", code, string(raw))
	}
	valid := validVaultWriteAuditBody()
	valid.RequesterDeviceID = requesterID

	// 没有 vault 的租户不能凭空上报 rev；超过当前 rev 也不行。
	otherWriter := pairTenantApprover(t, ts.URL, "other-writer", "tenant-no-vault")
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", otherWriter, valid); code != http.StatusBadRequest {
		t.Fatalf("audit without vault status=%d, want 400", code)
	}
	badRev := valid
	badRev.VaultRev = 2
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, badRev); code != http.StatusBadRequest {
		t.Fatalf("future vault_rev status=%d, want 400", code)
	}
	fakeRequester := valid
	fakeRequester.RequesterDeviceID = "nonexistent-device"
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, fakeRequester); code != http.StatusBadRequest {
		t.Fatalf("fake requester device status=%d, want 400", code)
	}
	nameWithoutID := valid
	nameWithoutID.RequesterDeviceID = ""
	nameWithoutID.RequesterDeviceName = "unverifiable name"
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, nameWithoutID); code != http.StatusBadRequest {
		t.Fatalf("unverifiable requester name status=%d, want 400", code)
	}
	future := valid
	future.WrittenAt = time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, future); code != http.StatusBadRequest {
		t.Fatalf("future written_at status=%d, want 400", code)
	}
	spaced := valid
	spaced.RequestID = " " + valid.RequestID + " "
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, spaced); code != http.StatusBadRequest {
		t.Fatalf("whitespace request_id status=%d, want 400", code)
	}

	code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, valid)
	if code != http.StatusOK {
		t.Fatalf("valid audit status=%d body=%s", code, string(raw))
	}
	conflict := valid
	conflict.Item = "different-item"
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, conflict); code != http.StatusConflict {
		t.Fatalf("conflicting request_id status=%d, want 409", code)
	}
}

func TestVaultWriteAuditRejectsControlWhitespaceAndStrictJSON(t *testing.T) {
	_, ts, _, _ := newLeaseTestServer(t, "")
	writer := pairTenantApprover(t, ts.URL, "desktop-writer", "tenant-vw")
	if code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/vault", writer, map[string]string{"blob": "encrypted-vault"}); code != http.StatusOK {
		t.Fatalf("seed vault status=%d body=%s", code, string(raw))
	}
	valid := validVaultWriteAuditBody()
	for name, mutate := range map[string]func(*protocol.VaultWriteAuditRequest){
		"whitespace-only optional": func(r *protocol.VaultWriteAuditRequest) { r.VaultItemID = " \u200b\t" },
		"control optional":         func(r *protocol.VaultWriteAuditRequest) { r.RequesterDeviceID = "dev\x00x" },
		"bidi optional": func(r *protocol.VaultWriteAuditRequest) {
			r.RequesterDeviceName = "dev\u202ename"
			r.RequesterDeviceID = "dev-1"
		},
		"oversized blank optional": func(r *protocol.VaultWriteAuditRequest) { r.VaultItemID = strings.Repeat(" ", 20000) },
	} {
		body := valid
		mutate(&body)
		if code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, body); code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s, want 400", name, code, string(raw))
		}
	}

	validJSON := `{"request_id":"req-strict","item":"strict-item","field":"password","action":"added","vault_rev":1}`
	upper := strings.Replace(validJSON, `"request_id"`, `"REQUEST_ID"`, 1)
	if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, json.RawMessage(upper)); code != http.StatusBadRequest {
		t.Fatalf("uppercase key status=%d, want 400", code)
	}
	for _, rev := range []string{"1.0", "1e2"} {
		raw := strings.Replace(validJSON, `"vault_rev":1`, `"vault_rev":`+rev, 1)
		if code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, json.RawMessage(raw)); code != http.StatusBadRequest {
			t.Fatalf("vault_rev %s status=%d, want 400", rev, code)
		}
	}
	padded := validJSON + strings.Repeat(" ", 64<<10)
	if code, _ := doRawLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, padded); code != http.StatusBadRequest {
		t.Fatalf("oversized padded body status=%d, want 400", code)
	}
	multibyte := `{"request_id":"` + strings.Repeat("雪", 22000) + `",` + strings.TrimPrefix(validJSON, "{")
	if code, _ := doRawLeaseJSON(t, http.MethodPost, ts.URL+"/v1/audit/vault-write", writer, multibyte); code != http.StatusBadRequest {
		t.Fatalf("oversized multibyte body status=%d, want 400", code)
	}
}

func TestVaultWriteRequestIDIdempotencySurvivesEventEviction(t *testing.T) {
	now := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	ls := newLeaseState("", nil)
	ls.nowFn = func() time.Time { return now }
	writer := deviceRecord{ID: "writer-1", Name: "desktop", Role: deviceRoleApprover, Tenant: "t-evict"}
	facts := validVaultWriteFacts()

	orig := validVaultWriteAuditBody()
	orig.RequestID = "req-original"
	status, _, origEventID, _ := ls.recordVaultWriteAudit("t-evict", writer, orig, facts)
	if status != http.StatusOK || origEventID == "" {
		t.Fatalf("original status=%d event=%q", status, origEventID)
	}
	now = now.Add(time.Minute)
	for i := 0; i < protocol.MaxVaultWriteEventsPerTenant; i++ {
		if i > 0 && i%protocol.MaxVaultWriteAuditPerDevicePerMinute == 0 {
			now = now.Add(time.Minute)
		}
		fill := validVaultWriteAuditBody()
		fill.RequestID = fmt.Sprintf("req-fill-%d", i)
		status, _, _, _ = ls.recordVaultWriteAudit("t-evict", writer, fill, facts)
		if status != http.StatusOK {
			t.Fatalf("fill %d status=%d", i, status)
		}
	}
	if _, found := ls.getVaultWriteEvent("t-evict", origEventID); found {
		t.Fatal("test setup expected original event to be evicted from the visible list")
	}
	status, _, retryEventID, retryPush := ls.recordVaultWriteAudit("t-evict", writer, orig, facts)
	if status != http.StatusOK || retryEventID != origEventID || retryPush {
		t.Fatalf("retry after eviction status=%d event=%q push=%v, want original id and no push", status, retryEventID, retryPush)
	}
	conflict := orig
	conflict.VaultRev = 1
	conflict.Item = "different-item"
	status, _, _, _ = ls.recordVaultWriteAudit("t-evict", writer, conflict, facts)
	if status != http.StatusConflict {
		t.Fatalf("conflicting reused request_id status=%d, want 409", status)
	}
}

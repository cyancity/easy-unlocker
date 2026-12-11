package broker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func validVaultWriteAuditBody() protocol.VaultWriteAuditRequest {
	return protocol.VaultWriteAuditRequest{
		RequestID:           "req-vault-write-1",
		Item:                "android-google-services",
		Field:               protocol.FieldNote,
		Action:              protocol.VaultWriteActionAdded,
		VaultItemID:         "vault-item-1",
		VaultRev:            9,
		RequesterDeviceName: "build box",
		WrittenAt:           "2026-12-11T16:00:00Z",
	}
}

func TestVaultWriteAuditAuthValidationPushAndIdempotency(t *testing.T) {
	leaseFile := t.TempDir() + "/leases.json"
	_, ts, notifier, _ := newLeaseTestServer(t, leaseFile)
	writer := pairTenantApprover(t, ts.URL, "desktop-writer", "tenant-vw")
	requester, requesterID := claimTenantRequester(t, ts.URL, writer, "build-box")
	otherTenant := pairTenantApprover(t, ts.URL, "other-phone", "tenant-other")

	body := validVaultWriteAuditBody()
	body.RequesterDeviceID = requesterID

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
	if ev.ID != ack.EventID || ev.Item != body.Item || ev.Field != protocol.FieldNote || ev.Action != protocol.VaultWriteActionAdded || ev.VaultRev != 9 || ev.WriterDeviceName != "desktop-writer" || ev.RequesterDeviceID != requesterID || ev.RequesterDeviceName != "build box" {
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

func TestVaultWriteAuditCapRetentionAndNoPushQuota(t *testing.T) {
	now := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	ls := newLeaseState("", nil)
	ls.nowFn = func() time.Time { return now }
	writer := deviceRecord{ID: "writer-1", Name: "desktop", Role: deviceRoleApprover, Tenant: "t-burst"}
	for i := 0; i < protocol.MaxVaultWriteEventsPerTenant+5; i++ {
		body := validVaultWriteAuditBody()
		body.RequestID = fmt.Sprintf("req-burst-%d", i)
		status, _, eventID, shouldPush := ls.recordVaultWriteAudit("t-burst", writer, body)
		if status != http.StatusOK || eventID == "" {
			t.Fatalf("record %d status=%d event=%q", i, status, eventID)
		}
		if !shouldPush {
			t.Fatalf("record %d did not push; vault-write alerts deliberately have no push quota", i)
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

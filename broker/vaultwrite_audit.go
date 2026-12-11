package broker

import (
	"net/http"
	"sort"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type vaultWriteEventRecord struct {
	ID                  string    `json:"id"`
	Tenant              string    `json:"tenant"`
	RequestID           string    `json:"request_id"`
	WriterDeviceID      string    `json:"writer_device_id,omitempty"`
	WriterDeviceName    string    `json:"writer_device_name,omitempty"`
	RequesterDeviceID   string    `json:"requester_device_id,omitempty"`
	RequesterDeviceName string    `json:"requester_device_name,omitempty"`
	Item                string    `json:"item"`
	Field               string    `json:"field,omitempty"`
	Action              string    `json:"action"`
	VaultItemID         string    `json:"vault_item_id,omitempty"`
	VaultRev            int64     `json:"vault_rev"`
	WrittenAt           time.Time `json:"written_at"`
	CreatedAt           time.Time `json:"created_at"`
	ExpiresAt           time.Time `json:"expires_at"`
}

func toVaultWriteEventView(r vaultWriteEventRecord) protocol.VaultWriteEvent {
	return protocol.VaultWriteEvent{
		ID: r.ID, RequestID: r.RequestID,
		WriterDeviceID: r.WriterDeviceID, WriterDeviceName: r.WriterDeviceName,
		RequesterDeviceID: r.RequesterDeviceID, RequesterDeviceName: r.RequesterDeviceName,
		Item: r.Item, Field: r.Field, Action: r.Action, VaultItemID: r.VaultItemID, VaultRev: r.VaultRev,
		WrittenAt: r.WrittenAt.UTC().Format(time.RFC3339),
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (l *leaseState) capTenantVaultWriteEventsLocked(tenant string, now time.Time) {
	live := make([]vaultWriteEventRecord, 0)
	for id, ev := range l.vaultWriteEvents {
		if !ev.ExpiresAt.After(now) {
			delete(l.vaultWriteEvents, id)
			continue
		}
		if ev.Tenant == tenant {
			live = append(live, ev)
		}
	}
	if len(live) <= protocol.MaxVaultWriteEventsPerTenant {
		return
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].CreatedAt.Equal(live[j].CreatedAt) {
			return live[i].CreatedAt.After(live[j].CreatedAt)
		}
		return live[i].ID < live[j].ID
	})
	for _, drop := range live[protocol.MaxVaultWriteEventsPerTenant:] {
		delete(l.vaultWriteEvents, drop.ID)
	}
}

// recordVaultWriteAudit stores one metadata-only audit event reported by an
// authenticated approver/writer device. request_id is idempotent: retrying the
// same report returns the original event and does not push a duplicate alert.
func (l *leaseState) recordVaultWriteAudit(tenant string, writer deviceRecord, req protocol.VaultWriteAuditRequest) (int, any, string, bool) {
	if err := req.Validate(); err != nil {
		return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid vault-write audit body"}, "", false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for id, ev := range l.vaultWriteEvents {
		if !ev.ExpiresAt.After(now) {
			delete(l.vaultWriteEvents, id)
			continue
		}
		if ev.Tenant == tenant && ev.RequestID == req.RequestID {
			return http.StatusOK, map[string]string{"status": "ok", "event_id": id}, id, false
		}
	}
	writtenAt := now
	if req.WrittenAt != "" {
		parsed, ok := protocol.ParseStrictRFC3339(req.WrittenAt)
		if !ok {
			return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid vault-write audit body"}, "", false
		}
		writtenAt = parsed
	}
	eventID, err := randomHex128()
	if err != nil {
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot allocate vault-write event"}, "", false
	}
	l.vaultWriteEvents[eventID] = vaultWriteEventRecord{
		ID: eventID, Tenant: tenant, RequestID: req.RequestID,
		WriterDeviceID: writer.ID, WriterDeviceName: writer.Name,
		RequesterDeviceID: req.RequesterDeviceID, RequesterDeviceName: req.RequesterDeviceName,
		Item: req.Item, Field: req.Field, Action: req.Action, VaultItemID: req.VaultItemID, VaultRev: req.VaultRev,
		WrittenAt: writtenAt, CreatedAt: now, ExpiresAt: now.Add(time.Duration(protocol.VaultWriteEventRetentionSeconds) * time.Second),
	}
	l.capTenantVaultWriteEventsLocked(tenant, now)
	if err := l.saveLeasesLocked(); err != nil {
		delete(l.vaultWriteEvents, eventID)
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist vault-write event"}, "", false
	}
	return http.StatusOK, map[string]string{"status": "ok", "event_id": eventID}, eventID, true
}

func (l *leaseState) listVaultWriteEvents(tenant string) []protocol.VaultWriteEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	live := make([]vaultWriteEventRecord, 0)
	dirty := false
	for id, ev := range l.vaultWriteEvents {
		if !ev.ExpiresAt.After(now) {
			delete(l.vaultWriteEvents, id)
			dirty = true
			continue
		}
		if ev.Tenant == tenant {
			live = append(live, ev)
		}
	}
	if dirty {
		_ = l.saveLeasesLocked()
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].CreatedAt.Equal(live[j].CreatedAt) {
			return live[i].CreatedAt.After(live[j].CreatedAt)
		}
		return live[i].ID < live[j].ID
	})
	if len(live) > protocol.MaxVaultWriteEventsPerTenant {
		live = live[:protocol.MaxVaultWriteEventsPerTenant]
	}
	out := make([]protocol.VaultWriteEvent, 0, len(live))
	for _, ev := range live {
		out = append(out, toVaultWriteEventView(ev))
	}
	return out
}

func (l *leaseState) getVaultWriteEvent(tenant, id string) (protocol.VaultWriteEvent, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ev, ok := l.vaultWriteEvents[id]
	if !ok || ev.Tenant != tenant || !ev.ExpiresAt.After(l.now()) {
		return protocol.VaultWriteEvent{}, false
	}
	return toVaultWriteEventView(ev), true
}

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

// vaultWriteRequestRecord is the idempotency index for writer retries. It is
// intentionally independent of the smaller user-visible event list cap.
type vaultWriteRequestRecord struct {
	Tenant      string    `json:"tenant"`
	RequestID   string    `json:"request_id"`
	EventID     string    `json:"event_id"`
	Item        string    `json:"item"`
	Field       string    `json:"field,omitempty"`
	VaultItemID string    `json:"vault_item_id,omitempty"`
	VaultRev    int64     `json:"vault_rev"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// vaultWriteAuditFacts are server-observed facts used to cross-check the writer's
// metadata. The writer can report metadata, but cannot invent vault/device state.
type vaultWriteAuditFacts struct {
	VaultExists          bool
	CurrentVaultRev      int64
	RequesterDeviceKnown bool
	RequesterDeviceName  string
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

func vaultWriteRequestKey(tenant, requestID string) string {
	return tenant + "\x00" + requestID
}

func invalidVaultWriteAudit() (int, any, string, bool) {
	return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid vault-write audit body"}, "", false
}

func (l *leaseState) consumeVaultWriteAuditRateLocked(tenant, writerDeviceID string, now time.Time) bool {
	key := tenant + "\x00" + writerDeviceID
	hits := pruneWindow(l.vwAuditRate[key], now.Add(-l.rateWindow))
	if len(hits) >= protocol.MaxVaultWriteAuditPerDevicePerMinute {
		saveRateHits(l.vwAuditRate, key, hits)
		return false
	}
	l.vwAuditRate[key] = append(hits, now)
	return true
}

func (l *leaseState) consumeVaultWritePushQuotaLocked(tenant string, now time.Time) bool {
	hits := pruneWindow(l.vwPushRate[tenant], now.Add(-l.rateWindow))
	if len(hits) >= protocol.MaxVaultWritePushPerTenantPerMinute {
		saveRateHits(l.vwPushRate, tenant, hits)
		return false
	}
	l.vwPushRate[tenant] = append(hits, now)
	return true
}

func (l *leaseState) capTenantVaultWriteEventsLocked(tenant string, now time.Time) map[string]vaultWriteEventRecord {
	dropped := make(map[string]vaultWriteEventRecord)
	live := make([]vaultWriteEventRecord, 0)
	for id, ev := range l.vaultWriteEvents {
		if !ev.ExpiresAt.After(now) {
			dropped[id] = ev
			delete(l.vaultWriteEvents, id)
			continue
		}
		if ev.Tenant == tenant {
			live = append(live, ev)
		}
	}
	if len(live) <= protocol.MaxVaultWriteEventsPerTenant {
		return dropped
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].CreatedAt.Equal(live[j].CreatedAt) {
			return live[i].CreatedAt.After(live[j].CreatedAt)
		}
		return live[i].ID < live[j].ID
	})
	for _, drop := range live[protocol.MaxVaultWriteEventsPerTenant:] {
		dropped[drop.ID] = drop
		delete(l.vaultWriteEvents, drop.ID)
	}
	return dropped
}

func (l *leaseState) capTenantVaultWriteRequestsLocked(tenant string, now time.Time) map[string]vaultWriteRequestRecord {
	dropped := make(map[string]vaultWriteRequestRecord)
	live := make([]vaultWriteRequestRecord, 0)
	for key, rec := range l.vaultWriteRequests {
		if !rec.ExpiresAt.After(now) {
			dropped[key] = rec
			delete(l.vaultWriteRequests, key)
			continue
		}
		if rec.Tenant == tenant {
			live = append(live, rec)
		}
	}
	if len(live) <= protocol.MaxVaultWriteRequestIDsPerTenant {
		return dropped
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].CreatedAt.Equal(live[j].CreatedAt) {
			return live[i].CreatedAt.After(live[j].CreatedAt)
		}
		return live[i].EventID < live[j].EventID
	})
	for _, drop := range live[protocol.MaxVaultWriteRequestIDsPerTenant:] {
		key := vaultWriteRequestKey(drop.Tenant, drop.RequestID)
		dropped[key] = drop
		delete(l.vaultWriteRequests, key)
	}
	return dropped
}

// recordVaultWriteAudit stores one metadata-only audit event reported by an
// authenticated approver/writer device. request_id is idempotent and survives
// event-list eviction; a conflicting reuse of the same request_id fails closed.
func (l *leaseState) recordVaultWriteAudit(tenant string, writer deviceRecord, req protocol.VaultWriteAuditRequest, facts vaultWriteAuditFacts) (int, any, string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !l.consumeVaultWriteAuditRateLocked(tenant, writer.ID, now) {
		return http.StatusTooManyRequests, protocol.Response{Status: "rate_limited", Message: "too many vault-write audit reports"}, "", false
	}
	if err := req.Validate(); err != nil {
		return invalidVaultWriteAudit()
	}
	if !facts.VaultExists || req.VaultRev > facts.CurrentVaultRev {
		return invalidVaultWriteAudit()
	}
	if req.RequesterDeviceID != "" {
		if !facts.RequesterDeviceKnown {
			return invalidVaultWriteAudit()
		}
		// 设备名以 Broker 设备表为准，writer 只能提供 id，不能伪造显示名。
		req.RequesterDeviceName = facts.RequesterDeviceName
	} else if req.RequesterDeviceName != "" {
		return invalidVaultWriteAudit()
	}
	writtenAt := now
	if req.WrittenAt != "" {
		parsed, ok := protocol.ParseStrictRFC3339(req.WrittenAt)
		if !ok {
			return invalidVaultWriteAudit()
		}
		if parsed.After(now.Add(time.Duration(protocol.VaultWriteMaxFutureSkewSeconds) * time.Second)) {
			return invalidVaultWriteAudit()
		}
		writtenAt = parsed
	}

	requestKey := vaultWriteRequestKey(tenant, req.RequestID)
	for key, rec := range l.vaultWriteRequests {
		if !rec.ExpiresAt.After(now) {
			delete(l.vaultWriteRequests, key)
		}
	}
	if previous, ok := l.vaultWriteRequests[requestKey]; ok {
		if previous.Item != req.Item || previous.Field != req.Field || previous.VaultItemID != req.VaultItemID || previous.VaultRev != req.VaultRev {
			return http.StatusConflict, protocol.Response{Status: "conflict", Message: "request_id already used for different vault-write metadata"}, "", false
		}
		return http.StatusOK, map[string]string{"status": "ok", "event_id": previous.EventID}, previous.EventID, false
	}

	eventID, err := randomHex128()
	if err != nil {
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot allocate vault-write event"}, "", false
	}
	event := vaultWriteEventRecord{
		ID: eventID, Tenant: tenant, RequestID: req.RequestID,
		WriterDeviceID: writer.ID, WriterDeviceName: writer.Name,
		RequesterDeviceID: req.RequesterDeviceID, RequesterDeviceName: req.RequesterDeviceName,
		Item: req.Item, Field: req.Field, Action: req.Action, VaultItemID: req.VaultItemID, VaultRev: req.VaultRev,
		WrittenAt: writtenAt, CreatedAt: now, ExpiresAt: now.Add(time.Duration(protocol.VaultWriteEventRetentionSeconds) * time.Second),
	}
	requestRecord := vaultWriteRequestRecord{
		Tenant: tenant, RequestID: req.RequestID, EventID: eventID,
		Item: req.Item, Field: req.Field, VaultItemID: req.VaultItemID, VaultRev: req.VaultRev,
		CreatedAt: now, ExpiresAt: now.Add(time.Duration(protocol.VaultWriteRequestIDRetentionSeconds) * time.Second),
	}
	l.vaultWriteEvents[eventID] = event
	l.vaultWriteRequests[requestKey] = requestRecord
	droppedEvents := l.capTenantVaultWriteEventsLocked(tenant, now)
	droppedRequests := l.capTenantVaultWriteRequestsLocked(tenant, now)
	if err := l.saveLeasesLocked(); err != nil {
		delete(l.vaultWriteEvents, eventID)
		delete(l.vaultWriteRequests, requestKey)
		for id, ev := range droppedEvents {
			l.vaultWriteEvents[id] = ev
		}
		for key, rec := range droppedRequests {
			l.vaultWriteRequests[key] = rec
		}
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist vault-write event"}, "", false
	}
	shouldPush := l.consumeVaultWritePushQuotaLocked(tenant, now)
	return http.StatusOK, map[string]string{"status": "ok", "event_id": eventID}, eventID, shouldPush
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

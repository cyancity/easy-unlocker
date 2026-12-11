package broker

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type diskWriteTicketRecord struct {
	RequestID       string    `json:"request_id"`
	Tenant          string    `json:"tenant"`
	DeviceID        string    `json:"device_id"`
	DeviceName      string    `json:"device_name,omitempty"`
	Item            string    `json:"item"`
	Target          string    `json:"target,omitempty"`
	ApprovedAt      time.Time `json:"approved_at"`
	UnconfirmedAt   time.Time `json:"unconfirmed_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	UnconfirmedSent bool      `json:"unconfirmed_sent,omitempty"`
	timer           *time.Timer
}

type diskWriteEventRecord struct {
	ID         string    `json:"id"`
	Tenant     string    `json:"tenant"`
	RequestID  string    `json:"request_id"`
	DeviceID   string    `json:"device_id,omitempty"`
	DeviceName string    `json:"device_name,omitempty"`
	Item       string    `json:"item"`
	Path       string    `json:"path"`
	EnvKey     string    `json:"env_key,omitempty"`
	Status     string    `json:"status"`
	ApprovedAt time.Time `json:"approved_at"`
	WrittenAt  time.Time `json:"written_at,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type diskWriteAlert struct {
	tenant  string
	eventID string
}

var strictRFC3339Re = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(?:Z|([+-])(\d{2}):(\d{2}))$`)

func randomHex128() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func parseStrictRFC3339(raw string) (time.Time, bool) {
	m := strictRFC3339Re.FindStringSubmatch(raw)
	if m == nil {
		return time.Time{}, false
	}
	if m[7] != "" {
		oh, _ := strconv.Atoi(m[8])
		om, _ := strconv.Atoi(m[9])
		if oh > 23 || om > 59 {
			return time.Time{}, false
		}
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return ts.UTC(), true
}

func shouldIssueDiskWriteTicket(mode, delivery, item string) bool {
	return mode == protocol.ModeWrite && delivery != protocol.DeliveryEphemeral && item != protocol.ReservedListItem
}

func toDiskWriteEventView(r diskWriteEventRecord) protocol.DiskWriteEvent {
	v := protocol.DiskWriteEvent{
		ID: r.ID, RequestID: r.RequestID, DeviceID: r.DeviceID, DeviceName: r.DeviceName,
		Item: r.Item, Path: r.Path, EnvKey: r.EnvKey, Status: r.Status,
		ApprovedAt: r.ApprovedAt.UTC().Format(time.RFC3339),
		CreatedAt:  r.CreatedAt.UTC().Format(time.RFC3339),
	}
	if !r.WrittenAt.IsZero() {
		v.WrittenAt = r.WrittenAt.UTC().Format(time.RFC3339)
	}
	return v
}

func (l *leaseState) armUnconfirmedTimerLocked(tk *diskWriteTicketRecord, delay time.Duration) {
	if l.closed {
		return
	}
	reqID := tk.RequestID
	tk.timer = time.AfterFunc(delay, func() {
		l.triggerUnconfirmedTicket(reqID)
	})
}

func (l *leaseState) createDiskWriteTicketLocked(requestID, tenant, deviceID, deviceName, item, target string) error {
	now := l.now()
	tk := &diskWriteTicketRecord{
		RequestID:     requestID,
		Tenant:        tenant,
		DeviceID:      deviceID,
		DeviceName:    deviceName,
		Item:          item,
		Target:        target,
		ApprovedAt:    now,
		UnconfirmedAt: now.Add(l.unconfirmedDelay),
		ExpiresAt:     now.Add(l.ticketTTL),
	}
	prev, existed := l.tickets[requestID]
	l.tickets[requestID] = tk
	if err := l.saveLeasesLocked(); err != nil {
		if existed {
			l.tickets[requestID] = prev
		} else {
			delete(l.tickets, requestID)
		}
		return err
	}
	if existed && prev.timer != nil {
		prev.timer.Stop()
	}
	l.armUnconfirmedTimerLocked(tk, l.unconfirmedDelay)
	return nil
}

func (l *leaseState) consumeDiskWritePushQuotaLocked(tenant string, now time.Time) bool {
	cutoff := now.Add(-l.rateWindow)
	hits := pruneWindow(l.dwPushRate[tenant], cutoff)
	if len(hits) >= protocol.MaxDiskWritePushPerTenantPerMinute {
		saveRateHits(l.dwPushRate, tenant, hits)
		return false
	}
	l.dwPushRate[tenant] = append(hits, now)
	return true
}

func (l *leaseState) capTenantDiskWriteEventsLocked(tenant string, now time.Time) {
	live := make([]diskWriteEventRecord, 0)
	for id, ev := range l.events {
		if !ev.ExpiresAt.After(now) {
			delete(l.events, id)
			continue
		}
		if ev.Tenant == tenant {
			live = append(live, ev)
		}
	}
	if len(live) <= protocol.MaxDiskWriteEventsPerTenant {
		return
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].CreatedAt.Equal(live[j].CreatedAt) {
			return live[i].CreatedAt.After(live[j].CreatedAt)
		}
		return live[i].ID < live[j].ID
	})
	for _, drop := range live[protocol.MaxDiskWriteEventsPerTenant:] {
		delete(l.events, drop.ID)
	}
}

func (l *leaseState) emitUnconfirmedEventLocked(tk *diskWriteTicketRecord, now time.Time) (diskWriteAlert, bool) {
	eventID, err := randomHex128()
	if err != nil {
		return diskWriteAlert{}, false
	}
	cleanedPath, err := protocol.SanitizeDiskWritePath(tk.Target)
	if err != nil || cleanedPath == "" {
		cleanedPath = "(unknown)"
	}
	l.events[eventID] = diskWriteEventRecord{
		ID: eventID, Tenant: tk.Tenant, RequestID: tk.RequestID,
		DeviceID: tk.DeviceID, DeviceName: tk.DeviceName, Item: tk.Item,
		Path: cleanedPath, Status: protocol.DiskWriteStatusUnconfirmed,
		ApprovedAt: tk.ApprovedAt, CreatedAt: now, ExpiresAt: now.Add(l.eventRetention),
	}
	l.capTenantDiskWriteEventsLocked(tk.Tenant, now)
	shouldPush := l.consumeDiskWritePushQuotaLocked(tk.Tenant, now)
	if !tk.ExpiresAt.After(now) {
		delete(l.tickets, tk.RequestID)
	} else {
		tk.UnconfirmedSent = true
		tk.timer = nil
	}
	return diskWriteAlert{tenant: tk.Tenant, eventID: eventID}, shouldPush
}

func (l *leaseState) triggerUnconfirmedTicket(requestID string) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	tk, ok := l.tickets[requestID]
	if !ok || tk.UnconfirmedSent {
		l.mu.Unlock()
		return
	}
	now := l.now()
	alert, shouldPush := l.emitUnconfirmedEventLocked(tk, now)
	_ = l.saveLeasesLocked()
	cb := l.onUnconfirmed
	l.mu.Unlock()
	if shouldPush && cb != nil {
		cb(alert.tenant, alert.eventID)
	}
}

func (l *leaseState) recordDiskWriteAudit(tenant, deviceID string, req protocol.DiskWriteAuditRequest) (int, any, string, bool) {
	requestID := protocol.TrimSpaceOrFormat(req.RequestID)
	cleanedPath, pathErr := protocol.SanitizeDiskWritePath(req.Path)
	if requestID == "" || len(requestID) > 128 || pathErr != nil {
		return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid disk-write audit body"}, "", false
	}
	if req.EnvKey != "" {
		if err := protocol.ValidateEnvName(req.EnvKey); err != nil {
			return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid env_key"}, "", false
		}
	}
	now := l.now()
	writtenAt := now
	if req.WrittenAt != "" {
		parsed, ok := parseStrictRFC3339(req.WrittenAt)
		if !ok {
			return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid written_at"}, "", false
		}
		writtenAt = parsed
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	tk, ok := l.tickets[requestID]
	invalidTicket := protocol.Response{Status: "invalid_ticket", Message: "invalid or expired disk-write ticket"}
	if !ok || !tk.ExpiresAt.After(now) {
		if ok {
			if tk.timer != nil {
				tk.timer.Stop()
				tk.timer = nil
			}
			delete(l.tickets, requestID)
			_ = l.saveLeasesLocked()
		}
		return http.StatusForbidden, invalidTicket, "", false
	}
	if tk.Tenant != tenant || tk.DeviceID == "" || tk.DeviceID != deviceID {
		return http.StatusForbidden, invalidTicket, "", false
	}
	eventID, err := randomHex128()
	if err != nil {
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot create event id"}, "", false
	}
	if tk.timer != nil {
		tk.timer.Stop()
		tk.timer = nil
	}
	delete(l.tickets, requestID)
	l.events[eventID] = diskWriteEventRecord{
		ID: eventID, Tenant: tk.Tenant, RequestID: tk.RequestID,
		DeviceID: tk.DeviceID, DeviceName: tk.DeviceName, Item: tk.Item,
		Path: cleanedPath, EnvKey: req.EnvKey, Status: protocol.DiskWriteStatusConfirmed,
		ApprovedAt: tk.ApprovedAt, WrittenAt: writtenAt, CreatedAt: now,
		ExpiresAt: now.Add(l.eventRetention),
	}
	l.capTenantDiskWriteEventsLocked(tk.Tenant, now)
	if err := l.saveLeasesLocked(); err != nil {
		delete(l.events, eventID)
		l.tickets[requestID] = tk
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist disk-write event"}, "", false
	}
	shouldPush := l.consumeDiskWritePushQuotaLocked(tk.Tenant, now)
	return http.StatusOK, map[string]string{"status": "ok", "event_id": eventID}, eventID, shouldPush
}

func (l *leaseState) listDiskWriteEvents(tenant string) []protocol.DiskWriteEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	live := make([]diskWriteEventRecord, 0)
	dirty := false
	for id, ev := range l.events {
		if !ev.ExpiresAt.After(now) {
			delete(l.events, id)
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
	if len(live) > protocol.MaxDiskWriteEventsPerTenant {
		live = live[:protocol.MaxDiskWriteEventsPerTenant]
	}
	out := make([]protocol.DiskWriteEvent, 0, len(live))
	for _, ev := range live {
		out = append(out, toDiskWriteEventView(ev))
	}
	return out
}

func (l *leaseState) getDiskWriteEvent(tenant, id string) (protocol.DiskWriteEvent, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ev, ok := l.events[id]
	if !ok || ev.Tenant != tenant || !ev.ExpiresAt.After(l.now()) {
		return protocol.DiskWriteEvent{}, false
	}
	return toDiskWriteEventView(ev), true
}

func (l *leaseState) pruneExpired(now time.Time) []diskWriteAlert {
	l.mu.Lock()
	cutoff := now.Add(-l.rateWindow)
	dirty := false
	scrubbed := make(map[string]struct{})
	for id, rec := range l.leases {
		if !rec.ExpiresAt.After(now) {
			delete(l.leases, id)
			scrubbed[id] = struct{}{}
			dirty = true
		}
	}
	if len(scrubbed) > 0 {
		l.scrubPendingResultsLocked(scrubbed)
	}
	for k, hits := range l.unlockRate {
		saveRateHits(l.unlockRate, k, pruneWindow(hits, cutoff))
	}
	for k, hits := range l.dwPushRate {
		saveRateHits(l.dwPushRate, k, pruneWindow(hits, cutoff))
	}
	for id, ev := range l.events {
		if !ev.ExpiresAt.After(now) {
			delete(l.events, id)
			dirty = true
		}
	}
	var alerts []diskWriteAlert
	for reqID, tk := range l.tickets {
		if !tk.UnconfirmedSent && !tk.UnconfirmedAt.After(now) {
			if tk.timer != nil {
				tk.timer.Stop()
				tk.timer = nil
			}
			alert, shouldPush := l.emitUnconfirmedEventLocked(tk, now)
			if shouldPush {
				alerts = append(alerts, alert)
			}
			dirty = true
		} else if !tk.ExpiresAt.After(now) {
			if tk.timer != nil {
				tk.timer.Stop()
				tk.timer = nil
			}
			delete(l.tickets, reqID)
			dirty = true
		}
	}
	if dirty {
		_ = l.saveLeasesLocked()
	}
	l.mu.Unlock()
	return alerts
}

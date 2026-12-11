package broker

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type leaseRecord struct {
	ID             string    `json:"id"`
	Tenant         string    `json:"tenant"`
	DeviceID       string    `json:"device_id"`
	DeviceName     string    `json:"device_name,omitempty"`
	Item           string    `json:"item"`
	VaultItem      string    `json:"vault_item,omitempty"`
	VaultItemID    string    `json:"vault_item_id,omitempty"`
	Field          string    `json:"field,omitempty"`
	RequestedField string    `json:"requested_field,omitempty"`
	Mode           string    `json:"mode"`
	BrokerShare    string    `json:"broker_share"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	LastUsedAt     time.Time `json:"last_used_at,omitempty"`
	UseCount       int       `json:"use_count"`
}

type pendingResultRecord struct {
	response  protocol.Response
	expiresAt time.Time
	timer     *time.Timer
}

type leasePersistedSnapshot struct {
	Leases             map[string]leaseRecord             `json:"leases,omitempty"`
	Tickets            map[string]diskWriteTicketRecord   `json:"tickets,omitempty"`
	Events             map[string]diskWriteEventRecord    `json:"events,omitempty"`
	VaultWriteEvents   map[string]vaultWriteEventRecord   `json:"vault_write_events,omitempty"`
	VaultWriteRequests map[string]vaultWriteRequestRecord `json:"vault_write_requests,omitempty"`
}

type leaseState struct {
	mu                 sync.Mutex
	file               string
	leases             map[string]leaseRecord
	tickets            map[string]*diskWriteTicketRecord
	events             map[string]diskWriteEventRecord
	vaultWriteEvents   map[string]vaultWriteEventRecord
	vaultWriteRequests map[string]vaultWriteRequestRecord
	unlockRate         map[string][]time.Time
	dwPushRate         map[string][]time.Time
	vwAuditRate        map[string][]time.Time
	vwPushRate         map[string][]time.Time
	pendingResults     map[string]*pendingResultRecord
	closed             bool
	nowFn              func() time.Time
	unconfirmedDelay   time.Duration
	ticketTTL          time.Duration
	eventRetention     time.Duration
	rateWindow         time.Duration
	onUnconfirmed      func(tenant, eventID string)
}

func newLeaseState(file string, onUnconfirmed func(tenant, eventID string)) *leaseState {
	return &leaseState{
		file:               strings.TrimSpace(file),
		leases:             make(map[string]leaseRecord),
		tickets:            make(map[string]*diskWriteTicketRecord),
		events:             make(map[string]diskWriteEventRecord),
		vaultWriteEvents:   make(map[string]vaultWriteEventRecord),
		vaultWriteRequests: make(map[string]vaultWriteRequestRecord),
		unlockRate:         make(map[string][]time.Time),
		dwPushRate:         make(map[string][]time.Time),
		vwAuditRate:        make(map[string][]time.Time),
		vwPushRate:         make(map[string][]time.Time),
		pendingResults:     make(map[string]*pendingResultRecord),
		nowFn:              func() time.Time { return time.Now().UTC() },
		unconfirmedDelay:   time.Duration(protocol.DiskWriteUnconfirmedDelaySeconds) * time.Second,
		ticketTTL:          time.Duration(protocol.DiskWriteTicketTTLSeconds) * time.Second,
		eventRetention:     time.Duration(protocol.DiskWriteEventRetentionSeconds) * time.Second,
		rateWindow:         time.Minute,
		onUnconfirmed:      onUnconfirmed,
	}
}

func (l *leaseState) now() time.Time {
	if l.nowFn != nil {
		return l.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (l *leaseState) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	for _, t := range l.tickets {
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
		}
	}
	for k, r := range l.pendingResults {
		if r.timer != nil {
			r.timer.Stop()
		}
		r.response.Leases = nil
		r.response.Payload = ""
		delete(l.pendingResults, k)
	}
}

func randomBrokerShare() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// toLeaseView 显式白名单构造批准端租约视图，永不返回 broker_share。
func toLeaseView(r leaseRecord) protocol.LeaseView {
	v := protocol.LeaseView{
		ID: r.ID, DeviceID: r.DeviceID, DeviceName: r.DeviceName, Item: r.Item,
		VaultItem: r.VaultItem, VaultItemID: r.VaultItemID,
		Field: r.Field, RequestedField: r.RequestedField, Mode: r.Mode,
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt: r.ExpiresAt.UTC().Format(time.RFC3339),
		UseCount:  r.UseCount,
	}
	if !r.LastUsedAt.IsZero() {
		v.LastUsedAt = r.LastUsedAt.UTC().Format(time.RFC3339)
	}
	return v
}

func checkDecisionLeaseGrantsEligibility(decision string, deviceOK bool, req protocol.Request, deviceID, payload string) (int, string) {
	if decision != "approve" {
		return http.StatusBadRequest, "lease_grants only allowed on approve"
	}
	if !deviceOK {
		return http.StatusForbidden, "approver device token required for lease_grants"
	}
	if (req.Mode != protocol.ModeWrite && req.Mode != protocol.ModePut) || req.Delivery != protocol.DeliveryEphemeral || req.Item == protocol.ReservedListItem || deviceID == "" {
		return http.StatusBadRequest, "request not eligible for lease_grants"
	}
	if strings.TrimSpace(req.SealPublicKey) == "" || !strings.HasPrefix(payload, "v2.") {
		return http.StatusBadRequest, "sealed v2 payload required for lease_grants"
	}
	return http.StatusOK, ""
}

func (l *leaseState) loadLeases() {
	if l.file == "" {
		return
	}
	raw, err := readRegularFileSafe(l.file, maxLeaseFileBytes)
	if err != nil {
		return
	}
	defer clearBytes(raw)
	var snap leasePersistedSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	dirty := false
	for id, rec := range snap.Leases {
		if !rec.ExpiresAt.After(now) || !protocol.IsValidLeaseID(id) {
			dirty = true
			continue
		}
		rec.ID = id
		l.leases[id] = rec
	}
	for id, ev := range snap.Events {
		if !ev.ExpiresAt.After(now) || id == "" {
			dirty = true
			continue
		}
		ev.ID = id
		l.events[id] = ev
	}
	for id, ev := range snap.VaultWriteEvents {
		if !ev.ExpiresAt.After(now) || id == "" {
			dirty = true
			continue
		}
		ev.ID = id
		l.vaultWriteEvents[id] = ev
	}
	for key, rec := range snap.VaultWriteRequests {
		if !rec.ExpiresAt.After(now) || key == "" {
			dirty = true
			continue
		}
		l.vaultWriteRequests[key] = rec
	}
	for reqID, tk := range snap.Tickets {
		if !tk.ExpiresAt.After(now) || reqID == "" {
			dirty = true
			continue
		}
		copyTk := tk
		copyTk.RequestID = reqID
		l.tickets[reqID] = &copyTk
		if !copyTk.UnconfirmedSent {
			delay := copyTk.UnconfirmedAt.Sub(now)
			if delay < 0 {
				delay = 0
			}
			l.armUnconfirmedTimerLocked(&copyTk, delay)
		}
	}
	if dirty {
		_ = l.saveLeasesLocked()
	}
}

func (l *leaseState) saveLeasesLocked() error {
	if l.file == "" {
		return nil
	}
	if fi, err := os.Lstat(l.file); err == nil && !fi.Mode().IsRegular() {
		return errors.New("lease file is not a regular file")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	snap := leasePersistedSnapshot{
		Leases:             l.leases,
		Tickets:            make(map[string]diskWriteTicketRecord, len(l.tickets)),
		Events:             l.events,
		VaultWriteEvents:   l.vaultWriteEvents,
		VaultWriteRequests: l.vaultWriteRequests,
	}
	for k, v := range l.tickets {
		copyTk := *v
		copyTk.timer = nil
		snap.Tickets[k] = copyTk
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	defer clearBytes(raw)
	dir := filepath.Dir(l.file)
	if dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".leases-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if fi, err := os.Lstat(l.file); err == nil && !fi.Mode().IsRegular() {
		return errors.New("lease file is not a regular file")
	}
	if err := os.Rename(tmpPath, l.file); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (l *leaseState) issueGrantsLocked(tenant, deviceID, deviceName string, grants []protocol.LeaseGrant) ([]protocol.LeaseIssued, int, string) {
	now := l.now()
	grantIDs := make(map[string]struct{}, len(grants))
	grantTuples := make(map[string]struct{}, len(grants))
	for _, g := range grants {
		grantIDs[g.ID] = struct{}{}
		grantTuples[g.Item+"\x00"+g.RequestedField] = struct{}{}
	}
	toDelete := make(map[string]leaseRecord)
	scrubbedIDs := make(map[string]struct{})
	tenantActive, deviceActive := 0, 0
	for id, rec := range l.leases {
		if !rec.ExpiresAt.After(now) {
			toDelete[id] = rec
			scrubbedIDs[id] = struct{}{}
			continue
		}
		sameOwner := rec.Tenant == tenant && rec.DeviceID == deviceID
		if _, hit := grantIDs[id]; hit && !sameOwner {
			return nil, http.StatusConflict, "lease_id collision"
		}
		if sameOwner {
			_, hitID := grantIDs[id]
			_, hitTuple := grantTuples[rec.Item+"\x00"+rec.RequestedField]
			if hitID || hitTuple {
				toDelete[id] = rec
				scrubbedIDs[id] = struct{}{}
				continue
			}
		}
		if rec.Tenant == tenant {
			tenantActive++
			if rec.DeviceID == deviceID {
				deviceActive++
			}
		}
	}
	if tenantActive+len(grants) > protocol.MaxActiveLeasesPerTenant || deviceActive+len(grants) > protocol.MaxActiveLeasesPerDevice {
		return nil, http.StatusTooManyRequests, "lease quota exceeded"
	}
	newRecs := make([]leaseRecord, 0, len(grants))
	issued := make([]protocol.LeaseIssued, 0, len(grants))
	for _, g := range grants {
		share, err := randomBrokerShare()
		if err != nil {
			return nil, http.StatusServiceUnavailable, "cannot create lease share"
		}
		exp := now.Add(time.Duration(g.TTL) * time.Second)
		rec := leaseRecord{
			ID: g.ID, Tenant: tenant, DeviceID: deviceID, DeviceName: deviceName,
			Item: g.Item, VaultItem: g.VaultItem, VaultItemID: g.VaultItemID,
			Field: g.Field, RequestedField: g.RequestedField,
			Mode: protocol.LeaseModeNoDisk, BrokerShare: share,
			CreatedAt: now, ExpiresAt: exp, UseCount: 0,
		}
		newRecs = append(newRecs, rec)
		issued = append(issued, protocol.LeaseIssued{
			ID: rec.ID, Item: rec.Item, Field: rec.Field,
			BrokerShare: share, ExpiresAt: exp.UTC().Format(time.RFC3339),
		})
	}
	for id := range toDelete {
		delete(l.leases, id)
	}
	for _, rec := range newRecs {
		l.leases[rec.ID] = rec
	}
	if err := l.saveLeasesLocked(); err != nil {
		for _, rec := range newRecs {
			delete(l.leases, rec.ID)
		}
		for id, old := range toDelete {
			l.leases[id] = old
		}
		return nil, http.StatusServiceUnavailable, "cannot persist leases"
	}
	l.scrubPendingResultsLocked(scrubbedIDs)
	return issued, http.StatusOK, ""
}

func (l *leaseState) unlockLease(id, tenant, deviceID string, req protocol.LeaseUnlockRequest) (int, any, int) {
	if req.Delivery != protocol.DeliveryEphemeral {
		return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "delivery must be ephemeral"}, 0
	}
	if err := req.Validate(); err != nil {
		return http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid unlock body"}, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	hits := pruneWindow(l.unlockRate[deviceID], now.Add(-l.rateWindow))
	if len(hits) >= protocol.MaxLeaseUnlockPerDevicePerMinute {
		saveRateHits(l.unlockRate, deviceID, hits)
		return http.StatusTooManyRequests, protocol.Response{Status: "rate_limited", Message: "too many lease unlock requests"}, 0
	}
	l.unlockRate[deviceID] = append(hits, now)
	invalid := protocol.Response{Status: "lease_invalid", Message: "lease invalid"}
	if !protocol.IsValidLeaseID(id) {
		return http.StatusNotFound, invalid, 0
	}
	rec, ok := l.leases[id]
	if !ok {
		return http.StatusNotFound, invalid, 0
	}
	if !rec.ExpiresAt.After(now) {
		delete(l.leases, id)
		l.scrubPendingResultsLocked(map[string]struct{}{id: {}})
		_ = l.saveLeasesLocked()
		return http.StatusNotFound, invalid, 0
	}
	fieldOK := false
	if rec.RequestedField != "" {
		fieldOK = req.Field == rec.RequestedField
	} else {
		fieldOK = req.Field == "" || (rec.Field != "" && req.Field == rec.Field)
	}
	if rec.Tenant != tenant || rec.DeviceID != deviceID || rec.Mode != protocol.LeaseModeNoDisk || rec.Item != req.Item || !fieldOK {
		return http.StatusNotFound, invalid, 0
	}
	prev := rec
	rec.UseCount++
	rec.LastUsedAt = now
	l.leases[id] = rec
	if err := l.saveLeasesLocked(); err != nil {
		l.leases[id] = prev
		return http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist leases"}, 0
	}
	return http.StatusOK, protocol.LeaseUnlockResponse{
		LeaseID:     rec.ID,
		BrokerShare: rec.BrokerShare,
		ExpiresAt:   rec.ExpiresAt.UTC().Format(time.RFC3339),
		Mode:        rec.Mode,
	}, rec.UseCount
}

func (l *leaseState) listLeases(tenant, deviceIDFilter string) []protocol.LeaseView {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	stale := make(map[string]struct{})
	live := make([]leaseRecord, 0)
	for id, rec := range l.leases {
		if !rec.ExpiresAt.After(now) {
			delete(l.leases, id)
			stale[id] = struct{}{}
			continue
		}
		if rec.Tenant == tenant && (deviceIDFilter == "" || rec.DeviceID == deviceIDFilter) {
			live = append(live, rec)
		}
	}
	if len(stale) > 0 {
		l.scrubPendingResultsLocked(stale)
		_ = l.saveLeasesLocked()
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].CreatedAt.Equal(live[j].CreatedAt) {
			return live[i].CreatedAt.After(live[j].CreatedAt)
		}
		return live[i].ID < live[j].ID
	})
	views := make([]protocol.LeaseView, 0, len(live))
	for _, rec := range live {
		views = append(views, toLeaseView(rec))
	}
	return views
}

func (l *leaseState) revokeLeases(tenant, rawID, rawDeviceID, rawVaultItemID string, all bool) (int, error) {
	id := strings.TrimSpace(rawID)
	deviceID := strings.TrimSpace(rawDeviceID)
	vaultItemID := strings.TrimSpace(rawVaultItemID)
	// 纵深 fail-closed 防御：all=false 且全部选择器为空时严禁回退匹配全租户。
	if !all && id == "" && deviceID == "" && vaultItemID == "" {
		return 0, errors.New("invalid revoke selector")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	scrubbed := make(map[string]struct{})
	if !all && id != "" && deviceID == "" && vaultItemID == "" {
		if rec, ok := l.leases[id]; ok && rec.Tenant == tenant {
			delete(l.leases, id)
			scrubbed[id] = struct{}{}
		}
	} else {
		for k, rec := range l.leases {
			if rec.Tenant != tenant {
				continue
			}
			if all || ((id == "" || rec.ID == id) && (deviceID == "" || rec.DeviceID == deviceID) && (vaultItemID == "" || rec.VaultItemID == vaultItemID)) {
				delete(l.leases, k)
				scrubbed[k] = struct{}{}
			}
		}
	}
	l.scrubPendingResultsLocked(scrubbed)
	if len(scrubbed) > 0 {
		if err := l.saveLeasesLocked(); err != nil {
			return len(scrubbed), err
		}
	}
	return len(scrubbed), nil
}

func (l *leaseState) revokeDeviceLeasesLocked(tenant, deviceID string) (int, error) {
	scrubbed := make(map[string]struct{})
	for id, rec := range l.leases {
		if rec.Tenant == tenant && rec.DeviceID == deviceID {
			delete(l.leases, id)
			scrubbed[id] = struct{}{}
		}
	}
	delete(l.unlockRate, deviceID)
	l.scrubPendingResultsLocked(scrubbed)
	if len(scrubbed) > 0 {
		if err := l.saveLeasesLocked(); err != nil {
			return len(scrubbed), err
		}
	}
	return len(scrubbed), nil
}

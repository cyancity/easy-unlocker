package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// authorizeRequester 仅接受有效且未过期的 requester 设备令牌（拒绝全局 pairing token 与 approver）。
func (s *Server) authorizeRequester(authHeader string) (deviceRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	caller, ok := s.authorizedDeviceLocked(authHeader)
	if !ok || caller.role() != deviceRoleRequester || caller.ID == "" {
		return deviceRecord{}, false
	}
	return caller, true
}

func (s *Server) sendDiskWritePush(tenant, eventID string) {
	if s.fcm == nil && s.notifier == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.notifyTimeout)
	defer cancel()
	_ = s.push(ctx, tenant, Notification{Kind: "disk_write", EventID: eventID})
}

func decodeEmptyJSON(r *http.Request) error {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		return errors.New("body too large")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var empty struct{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&empty); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("multiple JSON values")
	}
	return nil
}

func (s *Server) handleLeases(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))
	views := s.leases.listLeases(caller.tenant(), deviceID)
	writeJSON(w, http.StatusOK, protocol.LeaseListResponse{Leases: views})
}

func (s *Server) handleLeasesRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	var req protocol.LeaseRevokeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid revoke body"})
		return
	}
	id := strings.TrimSpace(req.ID)
	deviceID := strings.TrimSpace(req.DeviceID)
	vaultItemID := strings.TrimSpace(req.VaultItemID)
	if !req.All && id == "" && deviceID == "" && vaultItemID == "" {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid revoke selector"})
		return
	}
	revoked, err := s.leases.revokeLeases(caller.tenant(), id, deviceID, vaultItemID, req.All)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist leases"})
		return
	}
	_ = s.audit.Record(AuditEvent{
		Event:  "leases_revoked",
		Tenant: caller.tenant(),
		Device: caller.ID,
		Result: "ok",
	})
	writeJSON(w, http.StatusOK, protocol.LeaseRevokeResponse{Status: "ok", Revoked: revoked})
}

func (s *Server) handleLeaseAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/leases/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || (parts[1] != "unlock" && parts[1] != "self-revoke") {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "not found"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	requester, ok := s.authorizeRequester(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "requester device required"})
		return
	}
	leaseID := parts[0]
	if parts[1] == "self-revoke" {
		if err := decodeEmptyJSON(r); err != nil {
			writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid body"})
			return
		}
		revoked, err := s.leases.selfRevokeLease(requester.tenant(), requester.ID, leaseID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist leases"})
			return
		}
		_ = s.audit.Record(AuditEvent{
			Event:  "lease_self_revoked",
			Tenant: requester.tenant(),
			Device: requester.ID,
			Result: "ok",
		})
		writeJSON(w, http.StatusOK, protocol.LeaseRevokeResponse{Status: "ok", Revoked: revoked})
		return
	}

	var req protocol.LeaseUnlockRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid unlock body"})
		return
	}
	status, body, _ := s.leases.unlockLease(leaseID, requester.tenant(), requester.ID, req)
	if status == http.StatusOK {
		_ = s.audit.Record(AuditEvent{
			Event:  "lease_unlocked",
			Tenant: requester.tenant(),
			Device: requester.ID,
			Item:   req.Item,
			Result: "ok",
		})
	}
	writeJSON(w, status, body)
}

func (s *Server) handleDiskWriteAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	requester, ok := s.authorizeRequester(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "requester device required"})
		return
	}
	var req protocol.DiskWriteAuditRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid disk-write audit body"})
		return
	}
	status, body, eventID, shouldPush := s.leases.recordDiskWriteAudit(requester.tenant(), requester.ID, req)
	if status == http.StatusOK && eventID != "" {
		_ = s.audit.Record(AuditEvent{
			Event:     "disk_write_recorded",
			RequestID: req.RequestID,
			Tenant:    requester.tenant(),
			Device:    requester.ID,
			Result:    "ok",
		})
		if shouldPush {
			s.sendDiskWritePush(requester.tenant(), eventID)
		}
	}
	writeJSON(w, status, body)
}

func (s *Server) handleDiskWriteEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	events := s.leases.listDiskWriteEvents(caller.tenant())
	writeJSON(w, http.StatusOK, protocol.DiskWriteEventListResponse{Events: events})
}

func (s *Server) handleDiskWriteEventGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/device/disk-write-events/")
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "disk-write event not found"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	ev, found := s.leases.getDiskWriteEvent(caller.tenant(), id)
	if !found {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "disk-write event not found"})
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (l *leaseState) selfRevokeLease(tenant, deviceID, id string) (int, error) {
	if !protocol.IsValidLeaseID(id) {
		return 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, ok := l.leases[id]
	if !ok || rec.Tenant != tenant || rec.DeviceID != deviceID {
		return 0, nil
	}
	delete(l.leases, id)
	l.scrubPendingResultsLocked(map[string]struct{}{id: {}})
	if err := l.saveLeasesLocked(); err != nil {
		return 1, err
	}
	return 1, nil
}

func (l *leaseState) revokeLeaseIDs(ids []string) {
	if len(ids) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	scrubbed := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := l.leases[id]; ok {
			delete(l.leases, id)
			scrubbed[id] = struct{}{}
		}
	}
	if len(scrubbed) > 0 {
		l.scrubPendingResultsLocked(scrubbed)
		_ = l.saveLeasesLocked()
	}
}

func pendingResultKey(tenant, deviceID, reqKey string) string {
	return tenant + "\x00" + deviceID + "\x00" + reqKey
}

func (l *leaseState) filterLiveIssuedLeases(issued []protocol.LeaseIssued) []protocol.LeaseIssued {
	if len(issued) == 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.filterLiveIssuedLeasesLocked(issued)
}

func (l *leaseState) filterLiveIssuedLeasesLocked(issued []protocol.LeaseIssued) []protocol.LeaseIssued {
	if len(issued) == 0 {
		return nil
	}
	now := l.now()
	kept := make([]protocol.LeaseIssued, 0, len(issued))
	for _, item := range issued {
		if rec, ok := l.leases[item.ID]; ok && rec.ExpiresAt.After(now) {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func (l *leaseState) stashPendingResult(tenant, deviceID, reqKey string, resp protocol.Response, ttl time.Duration) {
	if reqKey == "" || ttl <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	resp.Leases = l.filterLiveIssuedLeasesLocked(resp.Leases)
	key := pendingResultKey(tenant, deviceID, reqKey)
	if old, ok := l.pendingResults[key]; ok {
		if old.timer != nil {
			old.timer.Stop()
		}
		old.response.Leases = nil
	}
	rec := &pendingResultRecord{response: resp, expiresAt: l.now().Add(ttl)}
	rec.timer = time.AfterFunc(ttl, func() {
		l.mu.Lock()
		if cur, ok := l.pendingResults[key]; ok && cur == rec {
			cur.response.Leases = nil
			cur.response.Payload = ""
			delete(l.pendingResults, key)
		}
		l.mu.Unlock()
	})
	l.pendingResults[key] = rec
}

func (l *leaseState) popPendingResult(tenant, deviceID, reqKey string) (protocol.Response, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := pendingResultKey(tenant, deviceID, reqKey)
	rec, ok := l.pendingResults[key]
	if !ok {
		return protocol.Response{}, false
	}
	if rec.timer != nil {
		rec.timer.Stop()
	}
	delete(l.pendingResults, key)
	if !rec.expiresAt.After(l.now()) {
		rec.response.Leases = nil
		rec.response.Payload = ""
		return protocol.Response{}, false
	}
	resp := rec.response
	rec.response.Leases = nil
	rec.response.Payload = ""
	resp.Leases = l.filterLiveIssuedLeasesLocked(resp.Leases)
	return resp, true
}

func (l *leaseState) scrubPendingResultsLocked(revokedIDs map[string]struct{}) {
	if len(revokedIDs) == 0 {
		return
	}
	for _, rec := range l.pendingResults {
		if len(rec.response.Leases) == 0 {
			continue
		}
		kept := make([]protocol.LeaseIssued, 0, len(rec.response.Leases))
		for _, item := range rec.response.Leases {
			if _, drop := revokedIDs[item.ID]; !drop {
				kept = append(kept, item)
			}
		}
		if len(kept) == 0 {
			rec.response.Leases = nil
		} else {
			rec.response.Leases = kept
		}
	}
}

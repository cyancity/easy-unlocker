package broker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func (s *Server) handleDeviceJoinLink(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	tenant := caller.tenant()
	now := s.joinNow()

	switch r.Method {
	case http.MethodPost:
		rotateReq, err := decodeJoinLinkBody(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid body"})
			return
		}
		s.join.mu.Lock()
		rotated := false
		oldHash, exists := s.join.hashByTenant[tenant]
		if exists && !rotateReq {
			created := s.join.linksByHash[oldHash].CreatedAt
			s.join.mu.Unlock()
			writeJSON(w, http.StatusConflict, map[string]string{
				"status":     "exists",
				"created_at": created.Format(time.RFC3339),
				"message":    "join link already exists; set rotate=true to replace",
			})
			return
		}
		joinID, err := generateJoinID()
		if err != nil {
			s.join.mu.Unlock()
			writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot generate join link"})
			return
		}
		h := hashJoinID(joinID)
		var prevRec joinLinkRecord
		if exists {
			rotated = true
			prevRec = s.join.linksByHash[oldHash]
			delete(s.join.linksByHash, oldHash)
			delete(s.join.hashByTenant, tenant)
		}
		s.join.linksByHash[h] = joinLinkRecord{Hash: h, Tenant: tenant, CreatedAt: now}
		s.join.hashByTenant[tenant] = h
		if err := s.saveJoinLinksLocked(); err != nil {
			delete(s.join.linksByHash, h)
			delete(s.join.hashByTenant, tenant)
			if exists {
				s.join.linksByHash[oldHash] = prevRec
				s.join.hashByTenant[tenant] = oldHash
			}
			s.join.mu.Unlock()
			writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist join link"})
			return
		}
		if exists {
			s.expirePendingForLinkLocked(tenant, oldHash, now)
		}
		s.join.mu.Unlock()
		ev := "join_link_created"
		if rotated {
			ev = "join_link_rotated"
		}
		_ = s.audit.Record(AuditEvent{Event: ev, Tenant: tenant, Device: caller.ID})
		writeJSON(w, http.StatusOK, map[string]string{
			"join_id":    joinID,
			"created_at": now.Format(time.RFC3339),
		})
	case http.MethodDelete:
		s.join.mu.Lock()
		removed := 0
		if oldHash, exists := s.join.hashByTenant[tenant]; exists {
			prevRec := s.join.linksByHash[oldHash]
			delete(s.join.linksByHash, oldHash)
			delete(s.join.hashByTenant, tenant)
			if err := s.saveJoinLinksLocked(); err != nil {
				s.join.linksByHash[oldHash] = prevRec
				s.join.hashByTenant[tenant] = oldHash
				s.join.mu.Unlock()
				writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist join link"})
				return
			}
			s.expirePendingForLinkLocked(tenant, oldHash, now)
			removed = 1
		}
		s.join.mu.Unlock()
		if removed > 0 {
			_ = s.audit.Record(AuditEvent{Event: "join_link_deleted", Tenant: tenant, Device: caller.ID})
		}
		writeJSON(w, http.StatusOK, struct {
			Status  string `json:"status"`
			Removed int    `json:"removed"`
		}{Status: "ok", Removed: removed})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
	}
}

func (s *Server) handlePairJoin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	body, err := decodePairJoinBody(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid join body"})
		return
	}
	joinID := body.JoinID
	session := body.Session
	pubStr := body.Pub
	if joinID == "" || hasSpaceOrFormatRune(joinID) || !isValidJoinSession(session) || pubStr == "" || hasSpaceOrFormatRune(pubStr) {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid join parameters"})
		return
	}
	if _, err := boxpayload.ParsePublic(pubStr); err != nil || !protocol.IsValidX25519PublicKey(pubStr) {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid public key"})
		return
	}
	name := protocol.TrimSpaceOrFormat(body.Name)
	if name == "" {
		name = "device"
	} else {
		name = protocol.TruncateCodePoints(name, 64)
	}

	now := s.joinNow()
	remoteIP := s.clientIP(r)
	h := hashJoinID(joinID)
	cutoff := now.Add(-joinRateWindow)

	s.join.mu.Lock()
	s.pruneJoinStateLocked(now, false)

	// Per-IP quota and table capacity check runs BEFORE join_id lookup.
	ipHits, allowed, limitReason := s.checkIPQuotaLocked(remoteIP, now)
	if !allowed {
		s.join.mu.Unlock()
		_ = s.audit.Record(AuditEvent{Event: "join_rate_limited", Reason: limitReason + ":" + remoteIP})
		writeJSON(w, http.StatusTooManyRequests, protocol.Response{Status: "rate_limited", Message: "too many join requests"})
		return
	}

	link, ok := s.join.linksByHash[h]
	if !ok {
		s.recordIPHitLocked(remoteIP, ipHits, now)
		s.join.mu.Unlock()
		writeJSON(w, http.StatusForbidden, protocol.Response{Status: "invalid_join", Message: "invalid join link"})
		return
	}
	if _, dup := s.join.reqBySession[session]; dup {
		s.recordIPHitLocked(remoteIP, ipHits, now)
		s.join.mu.Unlock()
		writeJSON(w, http.StatusConflict, protocol.Response{Status: "invalid_request", Message: "duplicate session"})
		return
	}

	linkHits := pruneWindow(s.join.linkRateHits[h], cutoff)
	activePending := 0
	for _, existing := range s.join.reqByID {
		if existing.Status == joinStatusPending && existing.ExpiresAt.After(now) && existing.JoinHash == h {
			activePending++
		}
	}
	if activePending >= joinMaxPendingPerLink || len(linkHits) >= joinMaxPerLinkPerHour {
		saveRateHits(s.join.linkRateHits, h, linkHits)
		saveRateHits(s.join.ipRateHits, remoteIP, ipHits)
		s.join.mu.Unlock()
		_ = s.audit.Record(AuditEvent{Event: "join_rate_limited", Tenant: link.Tenant, Reason: "link:" + remoteIP})
		writeJSON(w, http.StatusTooManyRequests, protocol.Response{Status: "rate_limited", Message: "too many join requests"})
		return
	}

	randBytes := make([]byte, 32)
	if _, err := rand.Read(randBytes); err != nil {
		s.join.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot create join request"})
		return
	}
	id := hex.EncodeToString(randBytes[:16])
	brokerNonce := hex.EncodeToString(randBytes[16:])
	expires := now.Add(joinRequestTTL)
	rec := &joinRequestRecord{
		ID:          id,
		Session:     session,
		Pub:         pubStr,
		BrokerNonce: brokerNonce,
		Name:        name,
		RemoteIP:    remoteIP,
		Tenant:      link.Tenant,
		JoinHash:    h,
		ReceivedAt:  now,
		ExpiresAt:   expires,
		Status:      joinStatusPending,
	}
	s.join.reqByID[id] = rec
	s.join.reqBySession[session] = rec
	s.join.linkRateHits[h] = append(linkHits, now)
	s.recordIPHitLocked(remoteIP, ipHits, now)
	s.join.mu.Unlock()

	_ = s.audit.Record(AuditEvent{
		Event:     "join_request_created",
		RequestID: id,
		Requester: name,
		Tenant:    link.Tenant,
		Reason:    remoteIP,
	})
	if s.fcm != nil || s.notifier != nil {
		notifyCtx, cancel := context.WithTimeout(context.Background(), s.notifyTimeout)
		_ = s.push(notifyCtx, link.Tenant, Notification{
			Kind:          "join",
			JoinRequestID: id,
		})
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":       joinStatusPending,
		"expires_at":   expires.Format(time.RFC3339),
		"broker_nonce": brokerNonce,
	})
}

func (s *Server) handlePairJoinPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	session := strings.TrimPrefix(r.URL.Path, "/v1/pair/join/")
	if !isValidJoinSession(session) {
		writeJSON(w, http.StatusNotFound, map[string]string{"status": joinStatusExpired})
		return
	}
	now := s.joinNow()
	s.join.mu.Lock()
	s.pruneJoinStateLocked(now, false)
	rec, ok := s.join.reqBySession[session]
	if !ok {
		s.join.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"status": joinStatusExpired})
		return
	}
	if rec.Status == joinStatusPending && !rec.ExpiresAt.After(now) {
		rec.Status = joinStatusExpired
		rec.TerminalAt = rec.ExpiresAt
	}
	if rec.Status == joinStatusApproved && !rec.GrantExpiresAt.After(now) {
		rec.Envelope = ""
		delete(s.join.reqBySession, session)
		delete(s.join.reqByID, rec.ID)
		s.join.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"status": joinStatusExpired})
		return
	}
	status := rec.Status
	if status == joinStatusApproving {
		status = joinStatusPending
	}
	envelope := rec.Envelope
	if status == joinStatusApproved {
		// Read-once grant: burn envelope and record immediately on first fetch.
		rec.Envelope = ""
		delete(s.join.reqBySession, session)
		delete(s.join.reqByID, rec.ID)
	}
	s.join.mu.Unlock()

	resp := map[string]string{"status": status}
	if status == joinStatusApproved && envelope != "" {
		resp["envelope"] = envelope
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeviceJoinRequests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	now := s.joinNow()
	tenant := caller.tenant()
	s.join.mu.Lock()
	s.pruneJoinStateLocked(now, false)
	activeHash := s.join.hashByTenant[tenant]
	var list []*joinRequestRecord
	for _, rec := range s.join.reqByID {
		if rec.Tenant != tenant || rec.Status != joinStatusPending {
			continue
		}
		if rec.JoinHash != activeHash || !rec.ExpiresAt.After(now) {
			rec.Status = joinStatusExpired
			rec.TerminalAt = now
			continue
		}
		list = append(list, rec)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].ReceivedAt.Equal(list[j].ReceivedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].ReceivedAt.Before(list[j].ReceivedAt)
	})
	out := make([]map[string]string, 0, len(list))
	for _, rec := range list {
		out = append(out, map[string]string{
			"id":           rec.ID,
			"session":      rec.Session,
			"pub":          rec.Pub,
			"broker_nonce": rec.BrokerNonce,
			"name":         rec.Name,
			"remote_ip":    rec.RemoteIP,
			"received_at":  rec.ReceivedAt.Format(time.RFC3339),
			"expires_at":   rec.ExpiresAt.Format(time.RFC3339),
		})
	}
	s.join.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeviceJoinDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/device/join-requests/")
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "join request not found"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	body, err := decodeJoinDecisionBody(r)
	if err != nil || (body.Decision != "approve" && body.Decision != "deny") {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid join decision"})
		return
	}

	now := s.joinNow()
	tenant := caller.tenant()
	s.join.mu.Lock()
	s.pruneJoinStateLocked(now, false)
	rec, exists := s.join.reqByID[id]
	if !exists || rec.Tenant != tenant || rec.Status != joinStatusPending {
		s.join.mu.Unlock()
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "join request not found"})
		return
	}
	if s.join.hashByTenant[tenant] != rec.JoinHash || !rec.ExpiresAt.After(now) {
		rec.Status = joinStatusExpired
		rec.TerminalAt = now
		s.join.mu.Unlock()
		writeJSON(w, http.StatusGone, protocol.Response{Status: joinStatusExpired, Message: "join request expired"})
		return
	}
	if body.Decision == "deny" {
		rec.Status = joinStatusDenied
		rec.TerminalAt = now
		name := rec.Name
		s.join.mu.Unlock()
		_ = s.audit.Record(AuditEvent{Event: "join_request_denied", RequestID: id, Requester: name, Tenant: tenant, Decision: "deny"})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if body.Pub != rec.Pub {
		s.join.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "pub_mismatch", Message: "public key mismatch"})
		return
	}
	if !protocol.IsValidX25519PublicKey(rec.Pub) {
		s.join.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid public key"})
		return
	}
	// Reserve record atomically under join.mu before releasing lock to avoid lock nesting with s.mu.
	rec.Status = joinStatusApproving
	recPub, recSession, recName := rec.Pub, rec.Session, rec.Name
	s.join.mu.Unlock()

	revertPending := func() {
		s.join.mu.Lock()
		if cur, ok := s.join.reqByID[id]; ok && cur.Status == joinStatusApproving {
			cur.Status = joinStatusPending
		}
		s.join.mu.Unlock()
	}

	pub, err := boxpayload.ParsePublic(recPub)
	if err != nil {
		revertPending()
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid public key"})
		return
	}
	tokenRaw := make([]byte, 24)
	if _, err := rand.Read(tokenRaw); err != nil {
		revertPending()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot allocate device token"})
		return
	}
	token := hex.EncodeToString(tokenRaw)

	s.mu.Lock()
	dev := s.newDeviceLocked(recName, deviceRoleRequester)
	dev.Tenant = tenant
	grantFields := map[string]string{
		"device_token": token,
		"role":         deviceRoleRequester,
		"name":         dev.Name,
	}
	if intake, ok := s.intakeKeys[tenant]; ok {
		grantFields["intake_pub"] = intake.IntakePub
	}
	grant, err := json.Marshal(grantFields)
	if err != nil {
		s.mu.Unlock()
		revertPending()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot encode grant"})
		return
	}
	envelope, err := boxpayload.Seal(pub, recSession, grant)
	clearBytes(grant)
	if err != nil {
		s.mu.Unlock()
		revertPending()
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "cannot seal grant"})
		return
	}
	s.devices[token] = dev
	if err := s.saveDevicesLocked(); err != nil {
		delete(s.devices, token)
		s.mu.Unlock()
		revertPending()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist device"})
		return
	}
	s.mu.Unlock()

	s.join.mu.Lock()
	rec.Status = joinStatusApproved
	rec.Envelope = envelope
	rec.GrantExpiresAt = s.joinNow().Add(joinGrantTTL)
	s.join.mu.Unlock()

	_ = s.audit.Record(AuditEvent{
		Event:     "join_request_approved",
		RequestID: id,
		Requester: recName,
		Device:    dev.ID,
		Tenant:    tenant,
		Decision:  "approve",
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

package broker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const (
	joinIDLength            = 26
	joinRequestTTL          = 10 * time.Minute
	joinMaxPendingPerLink   = 3
	joinMaxPerLinkPerHour   = 10
	joinMaxPerIPPerHour     = 10
	joinRateWindow          = time.Hour
	joinStatusPending       = "pending"
	joinStatusApproved      = "approved"
	joinStatusDenied        = "denied"
	joinStatusExpired       = "expired"
)

type joinLinkRecord struct {
	Hash      string
	Tenant    string
	CreatedAt time.Time
}

type joinRequestRecord struct {
	ID         string
	Session    string
	Pub        string
	Name       string
	RemoteIP   string
	Tenant     string
	JoinHash   string
	ReceivedAt time.Time
	ExpiresAt  time.Time
	Status     string
	Envelope   string
}

type joinState struct {
	linksByHash   map[string]joinLinkRecord
	hashByTenant  map[string]string
	reqByID       map[string]*joinRequestRecord
	reqBySession  map[string]*joinRequestRecord
	linkRateHits  map[string][]time.Time
	ipRateHits    map[string][]time.Time
	nowFn         func() time.Time
}

func newJoinState() *joinState {
	return &joinState{
		linksByHash:  make(map[string]joinLinkRecord),
		hashByTenant: make(map[string]string),
		reqByID:      make(map[string]*joinRequestRecord),
		reqBySession: make(map[string]*joinRequestRecord),
		linkRateHits: make(map[string][]time.Time),
		ipRateHits:   make(map[string][]time.Time),
		nowFn:        func() time.Time { return time.Now().UTC() },
	}
}

func (s *Server) joinNow() time.Time {
	if s.join != nil && s.join.nowFn != nil {
		return s.join.nowFn()
	}
	return time.Now().UTC()
}

func hashJoinID(joinID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(joinID)))
	return hex.EncodeToString(sum[:])
}

func generateJoinID() (string, error) {
	raw := make([]byte, joinIDLength)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, joinIDLength)
	for i, b := range raw {
		out[i] = pairCodeAlphabet[int(b)%len(pairCodeAlphabet)]
	}
	return string(out), nil
}

func pruneWindow(hits []time.Time, cutoff time.Time) []time.Time {
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	return kept
}

func (s *Server) clientIP(r *http.Request) string {
	if hdr := strings.TrimSpace(s.trustProxyHeader); hdr != "" {
		if val := strings.TrimSpace(r.Header.Get(hdr)); val != "" {
			if idx := strings.IndexByte(val, ','); idx >= 0 {
				val = strings.TrimSpace(val[:idx])
			}
			if val != "" {
				return val
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if ip := strings.TrimSpace(r.RemoteAddr); ip != "" {
		return ip
	}
	return "unknown"
}

func (s *Server) handleDeviceJoinLink(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	caller, ok := s.authorizedDeviceLocked(r.Header.Get("Authorization"))
	if !ok || caller.role() != deviceRoleApprover {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	tenant := caller.tenant()

	switch r.Method {
	case http.MethodPost:
		s.mu.Unlock()
		var body struct {
			Rotate bool `json:"rotate"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			if err := decodeJSON(r, &body); err != nil {
				writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid body"})
				return
			}
		}
		s.mu.Lock()
		if oldHash, exists := s.join.hashByTenant[tenant]; exists {
			if !body.Rotate {
				created := s.join.linksByHash[oldHash].CreatedAt
				s.mu.Unlock()
				writeJSON(w, http.StatusConflict, map[string]any{
					"status":     "exists",
					"created_at": created.Format(time.RFC3339),
					"message":    "join link already exists; set rotate=true to replace",
				})
				return
			}
			delete(s.join.linksByHash, oldHash)
			delete(s.join.hashByTenant, tenant)
		}
		joinID, err := generateJoinID()
		if err != nil {
			s.mu.Unlock()
			writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot generate join link"})
			return
		}
		now := s.joinNow()
		h := hashJoinID(joinID)
		s.join.linksByHash[h] = joinLinkRecord{Hash: h, Tenant: tenant, CreatedAt: now}
		s.join.hashByTenant[tenant] = h
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"join_id":    joinID,
			"created_at": now.Format(time.RFC3339),
		})
	case http.MethodDelete:
		removed := 0
		if oldHash, exists := s.join.hashByTenant[tenant]; exists {
			delete(s.join.linksByHash, oldHash)
			delete(s.join.hashByTenant, tenant)
			removed = 1
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
	default:
		s.mu.Unlock()
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
	}
}

func (s *Server) handlePairJoin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	var body struct {
		JoinID  string `json:"join_id"`
		Session string `json:"session"`
		Pub     string `json:"pub"`
		Name    string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid join body"})
		return
	}
	joinID := strings.TrimSpace(body.JoinID)
	session := strings.TrimSpace(body.Session)
	pubStr := strings.TrimSpace(body.Pub)
	if joinID == "" || len(session) < 16 || len(session) > 128 || pubStr == "" {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid join parameters"})
		return
	}
	if _, err := boxpayload.ParsePublic(pubStr); err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid public key"})
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "device"
	} else if len(name) > 64 {
		name = name[:64]
	}

	now := s.joinNow()
	remoteIP := s.clientIP(r)
	h := hashJoinID(joinID)

	s.mu.Lock()
	link, ok := s.join.linksByHash[h]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusForbidden, protocol.Response{Status: "invalid_join", Message: "invalid join link"})
		return
	}
	// Rate limits: max 3 active pending per join_id, max 10/hr per join_id, max 10/hr per IP.
	cutoff := now.Add(-joinRateWindow)
	linkHits := pruneWindow(s.join.linkRateHits[h], cutoff)
	ipHits := pruneWindow(s.join.ipRateHits[remoteIP], cutoff)
	activePending := 0
	for _, existing := range s.join.reqByID {
		if existing.Status == joinStatusPending && existing.ExpiresAt.After(now) && existing.JoinHash == h {
			activePending++
		}
	}
	if activePending >= joinMaxPendingPerLink || len(linkHits) >= joinMaxPerLinkPerHour || len(ipHits) >= joinMaxPerIPPerHour {
		s.join.linkRateHits[h] = linkHits
		s.join.ipRateHits[remoteIP] = ipHits
		s.mu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, protocol.Response{Status: "rate_limited", Message: "too many join requests"})
		return
	}
	if _, dup := s.join.reqBySession[session]; dup {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, protocol.Response{Status: "invalid_request", Message: "duplicate session"})
		return
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot create join request"})
		return
	}
	id := hex.EncodeToString(idBytes)
	expires := now.Add(joinRequestTTL)
	rec := &joinRequestRecord{
		ID:         id,
		Session:    session,
		Pub:        pubStr,
		Name:       name,
		RemoteIP:   remoteIP,
		Tenant:     link.Tenant,
		JoinHash:   h,
		ReceivedAt: now,
		ExpiresAt:  expires,
		Status:     joinStatusPending,
	}
	s.join.reqByID[id] = rec
	s.join.reqBySession[session] = rec
	s.join.linkRateHits[h] = append(linkHits, now)
	s.join.ipRateHits[remoteIP] = append(ipHits, now)
	s.mu.Unlock()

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
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     joinStatusPending,
		"expires_at": expires.Format(time.RFC3339),
	})
}

func (s *Server) handlePairJoinPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	session := strings.TrimPrefix(r.URL.Path, "/v1/pair/join/")
	if session == "" || strings.Contains(session, "/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"status": joinStatusExpired})
		return
	}
	now := s.joinNow()
	s.mu.Lock()
	rec, ok := s.join.reqBySession[session]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"status": joinStatusExpired})
		return
	}
	if rec.Status == joinStatusPending && !rec.ExpiresAt.After(now) {
		rec.Status = joinStatusExpired
	}
	status := rec.Status
	envelope := rec.Envelope
	if status == joinStatusApproved {
		// Read-once grant: burn envelope and record immediately on first fetch.
		rec.Envelope = ""
		delete(s.join.reqBySession, session)
		delete(s.join.reqByID, rec.ID)
	}
	s.mu.Unlock()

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
	now := s.joinNow()
	s.mu.Lock()
	caller, ok := s.authorizedDeviceLocked(r.Header.Get("Authorization"))
	if !ok || caller.role() != deviceRoleApprover {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	tenant := caller.tenant()
	var list []*joinRequestRecord
	for _, rec := range s.join.reqByID {
		if rec.Tenant != tenant || rec.Status != joinStatusPending {
			continue
		}
		if !rec.ExpiresAt.After(now) {
			rec.Status = joinStatusExpired
			continue
		}
		list = append(list, rec)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ReceivedAt.Before(list[j].ReceivedAt) })
	out := make([]map[string]any, 0, len(list))
	for _, rec := range list {
		out = append(out, map[string]any{
			"id":          rec.ID,
			"session":     rec.Session,
			"pub":         rec.Pub,
			"name":        rec.Name,
			"remote_ip":   rec.RemoteIP,
			"received_at": rec.ReceivedAt.Format(time.RFC3339),
			"expires_at":  rec.ExpiresAt.Format(time.RFC3339),
		})
	}
	s.mu.Unlock()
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
	var body struct {
		Decision string `json:"decision"`
		Pub      string `json:"pub"`
	}
	if err := decodeJSON(r, &body); err != nil || (body.Decision != "approve" && body.Decision != "deny") {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid join decision"})
		return
	}

	now := s.joinNow()
	s.mu.Lock()
	caller, ok := s.authorizedDeviceLocked(r.Header.Get("Authorization"))
	if !ok || caller.role() != deviceRoleApprover {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	rec, exists := s.join.reqByID[id]
	if !exists || rec.Tenant != caller.tenant() || rec.Status != joinStatusPending {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "join request not found"})
		return
	}
	if !rec.ExpiresAt.After(now) {
		rec.Status = joinStatusExpired
		s.mu.Unlock()
		writeJSON(w, http.StatusGone, protocol.Response{Status: joinStatusExpired, Message: "join request expired"})
		return
	}
	if body.Decision == "deny" {
		rec.Status = joinStatusDenied
		tenant, name := rec.Tenant, rec.Name
		s.mu.Unlock()
		_ = s.audit.Record(AuditEvent{
			Event:     "join_request_denied",
			RequestID: id,
			Requester: name,
			Tenant:    tenant,
			Decision:  "deny",
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	// Pin the approver's verified pub key against the original join request.
	if strings.TrimSpace(body.Pub) != rec.Pub {
		s.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "pub_mismatch", Message: "public key mismatch"})
		return
	}
	pub, err := boxpayload.ParsePublic(rec.Pub)
	if err != nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid public key"})
		return
	}
	tokenRaw := make([]byte, 24)
	if _, err := rand.Read(tokenRaw); err != nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot allocate device token"})
		return
	}
	token := hex.EncodeToString(tokenRaw)
	dev := s.newDeviceLocked(rec.Name, deviceRoleRequester)
	dev.Tenant = caller.tenant()
	grant, err := json.Marshal(map[string]string{
		"device_token": token,
		"role":         deviceRoleRequester,
		"name":         dev.Name,
	})
	if err != nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot encode grant"})
		return
	}
	envelope, err := boxpayload.Seal(pub, rec.Session, grant)
	clearBytes(grant)
	if err != nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot seal grant"})
		return
	}
	s.devices[token] = dev
	if err := s.saveDevicesLocked(); err != nil {
		delete(s.devices, token)
		s.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist device"})
		return
	}
	rec.Status = joinStatusApproved
	rec.Envelope = envelope
	tenant, name := rec.Tenant, rec.Name
	s.mu.Unlock()

	_ = s.audit.Record(AuditEvent{
		Event:     "join_request_approved",
		RequestID: id,
		Requester: name,
		Device:    dev.ID,
		Tenant:    tenant,
		Decision:  "approve",
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

package broker

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func (s *Server) sendVaultWritePush(tenant, eventID string) {
	if s.fcm == nil && s.notifier == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.notifyTimeout)
	defer cancel()
	_ = s.push(ctx, tenant, Notification{Kind: "vault_write", EventID: eventID})
}

func (s *Server) vaultWriteAuditFacts(tenant, requesterDeviceID string) vaultWriteAuditFacts {
	facts := vaultWriteAuditFacts{}
	s.mu.Lock()
	defer s.mu.Unlock()
	if vault, ok := s.vaults[tenant]; ok {
		facts.VaultExists = true
		facts.CurrentVaultRev = vault.Rev
	}
	if requesterDeviceID == "" {
		return facts
	}
	now := time.Now().UTC()
	for _, device := range s.devices {
		if device.ID == requesterDeviceID && device.tenant() == tenant && device.role() == deviceRoleRequester && device.ExpiresAt.After(now) {
			facts.RequesterDeviceKnown = true
			facts.RequesterDeviceName = device.Name
			break
		}
	}
	return facts
}

func (s *Server) handleVaultWriteAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	writer, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	defer r.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if readErr != nil || len(raw) > maxRequestBody {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid vault-write audit body"})
		return
	}
	req, decodeErr := protocol.DecodeVaultWriteAuditJSON(raw)
	if decodeErr != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid vault-write audit body"})
		return
	}
	facts := s.vaultWriteAuditFacts(writer.tenant(), req.RequesterDeviceID)
	status, body, eventID, shouldPush := s.leases.recordVaultWriteAudit(writer.tenant(), writer, req, facts)
	if status == http.StatusOK && eventID != "" {
		_ = s.audit.Record(AuditEvent{
			Event:     "vault_write_recorded",
			RequestID: req.RequestID,
			Tenant:    writer.tenant(),
			Device:    writer.ID,
			Result:    "ok",
		})
		if shouldPush {
			s.sendVaultWritePush(writer.tenant(), eventID)
		}
	}
	writeJSON(w, status, body)
}

func (s *Server) handleVaultWriteEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	events := s.leases.listVaultWriteEvents(caller.tenant())
	writeJSON(w, http.StatusOK, protocol.VaultWriteEventListResponse{Events: events})
}

func (s *Server) handleVaultWriteEventGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/device/vault-write-events/")
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "vault-write event not found"})
		return
	}
	caller, ok := s.authorizeApprover(r.Header.Get("Authorization"))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	ev, found := s.leases.getVaultWriteEvent(caller.tenant(), id)
	if !found {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "vault-write event not found"})
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

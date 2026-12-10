package broker

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// vaultBlob 是租户级 vault 同步载体：blob 是 vault.eu1 密文原文（opaque JSON），
// wrap 是可选的 password.wrap（密码包裹的 vault key），broker 只存不解读。
// Rev 每次成功写入加一；老数据没有 rev，加载时补成 1。
type vaultBlob struct {
	Blob      string    `json:"blob"`
	Wrap      string    `json:"wrap,omitempty"`
	Rev       int64     `json:"rev"`
	UpdatedAt time.Time `json:"updated_at"`
}

// vaultPut 是 POST /v1/vault 的请求体。ExpectedRev 为 nil 是老客户端：
// 不做版本校验，照旧整份覆盖；带上时必须等于当前 rev（没有库时为 0）。
type vaultPut struct {
	Blob        string `json:"blob"`
	Wrap        string `json:"wrap"`
	ExpectedRev *int64 `json:"expected_rev"`
}

type vaultGetResponse struct {
	Blob      string `json:"blob"`
	Wrap      string `json:"wrap"`
	Rev       int64  `json:"rev"`
	UpdatedAt string `json:"updated_at"`
}

// vaultRevResponse answers POST /v1/vault: status "ok" with the new rev, or
// status "conflict" with the rev the caller must merge against.
type vaultRevResponse struct {
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	Rev       int64  `json:"rev"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// maxSafeRev 是 JS Number.MAX_SAFE_INTEGER，对齐 worker 的 Number.isSafeInteger 校验。
const maxSafeRev = 1<<53 - 1

func (s *Server) handleVault(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	caller, callerOK := s.authorizedDeviceLocked(r.Header.Get("Authorization"))
	if !callerOK || caller.role() != deviceRoleApprover {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	tenant := caller.tenant()
	switch r.Method {
	case http.MethodGet:
		blob, found := s.vaults[tenant]
		s.mu.Unlock()
		s.getVault(w, r, blob, found)
	case http.MethodPost:
		s.mu.Unlock()
		s.putVault(w, r, tenant)
	default:
		s.mu.Unlock()
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
	}
}

func (s *Server) getVault(w http.ResponseWriter, r *http.Request, blob vaultBlob, found bool) {
	sinceRev, hasSince, ok := parseRev(r.URL.Query().Get("since_rev"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "since_rev must be a non-negative integer"})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "no vault synced"})
		return
	}
	if hasSince && sinceRev == blob.Rev {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, vaultGetResponse{Blob: blob.Blob, Wrap: blob.Wrap, Rev: blob.Rev, UpdatedAt: blob.UpdatedAt.Format(time.RFC3339)})
}

func (s *Server) putVault(w http.ResponseWriter, r *http.Request, tenant string) {
	var body vaultPut
	if err := decodeJSONLimit(r, &body, maxVaultBody); err != nil || strings.TrimSpace(body.Blob) == "" {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "blob required"})
		return
	}
	if body.ExpectedRev != nil && (*body.ExpectedRev < 0 || *body.ExpectedRev > maxSafeRev) {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "expected_rev must be a non-negative integer"})
		return
	}
	s.mu.Lock()
	previous, existed := s.vaults[tenant]
	if body.ExpectedRev != nil && *body.ExpectedRev != previous.Rev {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, vaultRevResponse{Status: "conflict", Message: "vault changed since expected_rev", Rev: previous.Rev})
		return
	}
	next := vaultBlob{Blob: body.Blob, Wrap: body.Wrap, Rev: previous.Rev + 1, UpdatedAt: time.Now().UTC()}
	s.vaults[tenant] = next
	err := s.saveVaultsLocked()
	if err != nil {
		if existed {
			s.vaults[tenant] = previous
		} else {
			delete(s.vaults, tenant)
		}
	}
	s.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist vault"})
		return
	}
	writeJSON(w, http.StatusOK, vaultRevResponse{Status: "ok", Rev: next.Rev, UpdatedAt: next.UpdatedAt.Format(time.RFC3339)})
}

// parseRev 解析可选的非负整数查询参数：空串表示没带。
func parseRev(raw string) (value int64, present bool, ok bool) {
	if raw == "" {
		return 0, false, true
	}
	if len(raw) > 15 || strings.Trim(raw, "0123456789") != "" {
		return 0, true, false
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, true, false
	}
	return parsed, true, true
}

func (s *Server) loadVaults() {
	if s.vaultFile == "" {
		return
	}
	raw, err := os.ReadFile(s.vaultFile)
	if err != nil {
		return
	}
	var dump map[string]vaultBlob
	if json.Unmarshal(raw, &dump) != nil || dump == nil {
		return
	}
	for tenant, blob := range dump {
		if blob.Rev <= 0 {
			blob.Rev = 1
			dump[tenant] = blob
		}
	}
	s.vaults = dump
}

func (s *Server) saveVaultsLocked() error {
	if s.vaultFile == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.vaultFile), 0o700); err != nil && !os.IsExist(err) {
		if filepath.Dir(s.vaultFile) != "." {
			return err
		}
	}
	raw, err := json.Marshal(s.vaults)
	if err != nil {
		return err
	}
	tmp := s.vaultFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.vaultFile)
}

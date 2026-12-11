package broker

import (
	"encoding/json"
	"io"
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

// intakeKeyRecord 只是租户级 X25519 公钥与登记时间；它不是秘密，但写入权限仍限制在
// approver，防止 requester 或匿名调用者替换写入入口公钥。
type intakeKeyRecord struct {
	IntakePub string    `json:"intake_pub"`
	UpdatedAt time.Time `json:"updated_at"`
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

// GET/PUT /v1/vault/intake-key：租户级写入口公钥。公钥本身不是秘密，同租户
// requester 必须能 GET 才能密封 put；但只有 approver 能 PUT/POST 替换，Broker
// 不提供匿名替换入口，也不能把它当成授权依据（授权仍在 approve/decision）。
func (s *Server) handleVaultIntakeKey(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	caller, callerOK := s.authorizedDeviceLocked(r.Header.Get("Authorization"))
	if !callerOK {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "paired device required"})
		return
	}
	tenant := caller.tenant()
	if r.Method == http.MethodGet {
		record, found := s.intakeKeys[tenant]
		s.mu.Unlock()
		if !found {
			writeJSON(w, http.StatusNotFound, protocol.Response{Status: protocol.StatusFailed, Message: "no intake key registered"})
			return
		}
		writeJSON(w, http.StatusOK, protocol.IntakeKeyResponse{IntakePub: record.IntakePub, UpdatedAt: record.UpdatedAt.Format(time.RFC3339)})
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		s.mu.Unlock()
		writeJSON(w, http.StatusMethodNotAllowed, protocol.Response{Status: protocol.StatusFailed, Message: "method not allowed"})
		return
	}
	if caller.role() != deviceRoleApprover {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, protocol.Response{Status: "unauthorized", Message: "approver device required"})
		return
	}
	s.mu.Unlock()
	defer r.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, (4<<10)+1))
	if readErr != nil || len(raw) > 4<<10 {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid body"})
		return
	}
	body, decodeErr := protocol.DecodeIntakeKeyPutJSON(raw)
	if decodeErr != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid body"})
		return
	}
	if err := protocol.ValidateIntakePublicKey(body.IntakePub); err != nil {
		writeJSON(w, http.StatusBadRequest, protocol.Response{Status: "invalid_request", Message: "invalid intake_pub"})
		return
	}
	record := intakeKeyRecord{IntakePub: body.IntakePub, UpdatedAt: time.Now().UTC()}
	s.mu.Lock()
	previous, existed := s.intakeKeys[tenant]
	if existed && previous.IntakePub != body.IntakePub && !body.Replace {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, protocol.Response{Status: "conflict", Message: "intake key replacement requires replace=true"})
		return
	}
	s.intakeKeys[tenant] = record
	err := s.saveIntakeKeysLocked()
	if err != nil {
		if existed {
			s.intakeKeys[tenant] = previous
		} else {
			delete(s.intakeKeys, tenant)
		}
	}
	s.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, protocol.Response{Status: protocol.StatusFailed, Message: "cannot persist intake key"})
		return
	}
	if !existed || previous.IntakePub != body.IntakePub {
		event := "vault_intake_key_registered"
		if existed {
			event = "vault_intake_key_replaced"
		}
		fingerprint, fpErr := protocol.IntakePublicKeyFingerprint(body.IntakePub)
		if fpErr != nil {
			fingerprint = "unavailable"
		}
		_ = s.audit.Record(AuditEvent{Event: event, Device: caller.ID, Tenant: tenant, Result: "ok", Reason: "fingerprint " + fingerprint})
	}
	writeJSON(w, http.StatusOK, protocol.IntakeKeyResponse{IntakePub: record.IntakePub, UpdatedAt: record.UpdatedAt.Format(time.RFC3339)})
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

func (s *Server) intakeKeysFile() string {
	if s.vaultFile == "" {
		return ""
	}
	return s.vaultFile + ".intake-keys.json"
}

func (s *Server) loadIntakeKeys() {
	path := s.intakeKeysFile()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var dump map[string]intakeKeyRecord
	if json.Unmarshal(raw, &dump) != nil || dump == nil {
		return
	}
	for tenant, record := range dump {
		if protocol.ValidateIntakePublicKey(record.IntakePub) == nil {
			s.intakeKeys[tenant] = record
		}
	}
}

func (s *Server) saveIntakeKeysLocked() error {
	path := s.intakeKeysFile()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil && !os.IsExist(err) {
		if filepath.Dir(path) != "." {
			return err
		}
	}
	raw, err := json.Marshal(s.intakeKeys)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

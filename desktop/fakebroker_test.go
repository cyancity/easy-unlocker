package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	fbApproverToken  = "approver-token-fixture"
	fbRequesterToken = "requester-token-fixture"
	fbApproverID     = "dev-approver"
	fbRequesterID    = "dev-requester"
)

// fakeBroker mimics the broker endpoints the desktop calls. revMode picks the vault
// contract: "" = legacy broker (no rev, strict JSON body), "json" or "header" = rev aware.
type recordedDecision struct {
	ID   string
	Body map[string]any
}

type fakeBroker struct {
	t   *testing.T
	srv *httptest.Server

	mu            sync.Mutex
	revMode       string
	vault         *vaultPayload
	rev           int64
	conflictsLeft int
	onConflict    func(f *fakeBroker)
	failPut       bool
	failAudits    int
	failDecisions int
	// omitPutUpdatedAt mimics PR #31's POST reply {status, rev} without updated_at.
	omitPutUpdatedAt bool
	puts             []map[string]any
	gets             []string
	pairCodeRoles    []string
	devices          []deviceMeta
	revoked          []string
	requestAuth      []string
	// hooks run before the handler takes f.mu, so they may call back into the App.
	beforeClaim    func()
	beforeVaultGet func()
	pendingList    []pendingView
	decisions      []recordedDecision
	vaultAudits    []map[string]any
	intakePub      string
	intakePuts     []map[string]any
	leaseRevokes   []map[string]any
}

func newFakeBroker(t *testing.T) *fakeBroker {
	f := &fakeBroker{t: t, devices: []deviceMeta{{ID: fbApproverID, Name: "workstation (desktop)", Role: "approver"}}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBroker) URL() string { return f.srv.URL }

func (f *fakeBroker) setVault(blob, wrap string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vault = &vaultPayload{Blob: blob, Wrap: wrap, UpdatedAt: "2026-12-10T00:00:00Z"}
	f.rev++
}

func (f *fakeBroker) currentVault() vaultPayload {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vault == nil {
		return vaultPayload{}
	}
	return *f.vault
}

func (f *fakeBroker) bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func (f *fakeBroker) writeVault(w http.ResponseWriter, status int) {
	body := map[string]any{"blob": f.vault.Blob, "wrap": f.vault.Wrap, "updated_at": f.vault.UpdatedAt}
	switch f.revMode {
	case "json":
		body["rev"] = f.rev
	case "header":
		w.Header().Set("X-Vault-Rev", strconv.FormatInt(f.rev, 10))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeBroker) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/pair/claim" && f.beforeClaim != nil {
		f.beforeClaim()
	}
	if r.URL.Path == "/v1/vault" && r.Method == http.MethodGet && f.beforeVaultGet != nil {
		f.beforeVaultGet()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	tok := f.bearer(r)
	switch {
	case r.URL.Path == "/v1/pair/claim":
		var body struct{ Code, Name string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.Code {
		case "APPROVER-CODE":
			_ = json.NewEncoder(w).Encode(map[string]string{"device_token": fbApproverToken, "name": body.Name, "role": "approver"})
		case "REQUESTER-CODE":
			_ = json.NewEncoder(w).Encode(map[string]string{"device_token": fbRequesterToken, "name": body.Name, "role": "requester"})
		case "MINTED-CODE":
			f.devices = append(f.devices, deviceMeta{ID: fbRequesterID, Name: body.Name, Role: "requester"})
			_ = json.NewEncoder(w).Encode(map[string]string{"device_token": fbRequesterToken, "name": body.Name, "role": "requester"})
		default:
			http.Error(w, `{"message":"bad code"}`, http.StatusBadRequest)
		}
	case r.URL.Path == "/v1/device/pair-code":
		if tok != fbApproverToken {
			http.Error(w, `{"message":"approver required"}`, http.StatusUnauthorized)
			return
		}
		var body struct{ Role string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.pairCodeRoles = append(f.pairCodeRoles, body.Role)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "MINTED-CODE", "expires_at": "2026-12-10T00:10:00Z"})
	case r.URL.Path == "/v1/device/devices":
		if tok != fbApproverToken {
			http.Error(w, `{"message":"approver required"}`, http.StatusUnauthorized)
			return
		}
		out := make([]deviceMeta, len(f.devices))
		copy(out, f.devices)
		for i := range out {
			out[i].Current = out[i].ID == fbApproverID
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": out})
	case r.URL.Path == "/v1/device/revoke":
		var body struct{ ID string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.revoked = append(f.revoked, body.ID)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	case r.URL.Path == "/v1/device/pending":
		out := append([]pendingView(nil), f.pendingList...)
		if out == nil {
			out = []pendingView{}
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(r.URL.Path, "/v1/decision/"):
		if f.failDecisions > 0 {
			f.failDecisions--
			http.Error(w, `{"message":"decision temporarily unavailable"}`, http.StatusInternalServerError)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.decisions = append(f.decisions, recordedDecision{ID: strings.TrimPrefix(r.URL.Path, "/v1/decision/"), Body: body})
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "accepted"})
	case r.URL.Path == "/v1/audit/vault-write":
		if f.failAudits > 0 {
			f.failAudits--
			http.Error(w, `{"message":"audit temporarily unavailable"}`, http.StatusInternalServerError)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.vaultAudits = append(f.vaultAudits, body)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "event_id": "ev-vault-write-test"})
	case r.URL.Path == "/v1/leases/revoke":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.leaseRevokes = append(f.leaseRevokes, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"revoked": 1})
	case r.URL.Path == "/v1/vault/intake-key":
		f.serveIntakeKey(w, r, tok)
	case r.URL.Path == "/v1/request":
		f.requestAuth = append(f.requestAuth, tok)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "denied"})
	case r.URL.Path == "/v1/vault":
		f.serveVault(w, r, tok)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeBroker) serveIntakeKey(w http.ResponseWriter, r *http.Request, tok string) {
	if r.Method == http.MethodGet {
		if tok == "" {
			http.Error(w, `{"message":"paired device required"}`, http.StatusUnauthorized)
			return
		}
		if f.intakePub == "" {
			http.Error(w, `{"message":"no intake key registered"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"intake_pub": f.intakePub, "updated_at": "2026-12-10T00:00:00Z"})
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	if tok != fbApproverToken {
		http.Error(w, `{"message":"approver required"}`, http.StatusUnauthorized)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.intakePuts = append(f.intakePuts, body)
	pub, _ := body["intake_pub"].(string)
	replace, _ := body["replace"].(bool)
	if f.intakePub != "" && f.intakePub != pub && !replace {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "conflict"})
		return
	}
	f.intakePub = pub
	_ = json.NewEncoder(w).Encode(map[string]string{"intake_pub": pub, "updated_at": "2026-12-11T00:00:00Z"})
}

func (f *fakeBroker) writeConflict(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "conflict", "message": "vault rev mismatch", "rev": f.rev})
}

func (f *fakeBroker) serveVault(w http.ResponseWriter, r *http.Request, tok string) {
	if tok != fbApproverToken {
		http.Error(w, `{"message":"approver device required"}`, http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet {
		f.gets = append(f.gets, r.URL.RawQuery)
		if f.vault == nil {
			http.Error(w, `{"message":"no vault synced"}`, http.StatusNotFound)
			return
		}
		if since := r.URL.Query().Get("since_rev"); f.revMode != "" && since == strconv.FormatInt(f.rev, 10) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		f.writeVault(w, http.StatusOK)
		return
	}
	dec := json.NewDecoder(r.Body)
	var put map[string]any
	if f.revMode == "" {
		var legacy struct {
			Blob string `json:"blob"`
			Wrap string `json:"wrap"`
		}
		dec.DisallowUnknownFields()
		if err := dec.Decode(&legacy); err != nil {
			http.Error(w, `{"message":"blob required"}`, http.StatusBadRequest)
			return
		}
		put = map[string]any{"blob": legacy.Blob, "wrap": legacy.Wrap}
	} else {
		var strict struct {
			Blob        string `json:"blob"`
			Wrap        string `json:"wrap"`
			ExpectedRev *int64 `json:"expected_rev"`
		}
		dec.DisallowUnknownFields()
		if err := dec.Decode(&strict); err != nil {
			http.Error(w, `{"message":"invalid vault body"}`, http.StatusBadRequest)
			return
		}
		put = map[string]any{"blob": strict.Blob, "wrap": strict.Wrap}
		if strict.ExpectedRev != nil {
			put["expected_rev"] = float64(*strict.ExpectedRev)
		}
	}
	f.puts = append(f.puts, put)
	if f.failPut {
		http.Error(w, `{"message":"storage down"}`, http.StatusInternalServerError)
		return
	}
	if f.revMode != "" {
		if f.conflictsLeft > 0 {
			f.conflictsLeft--
			if f.onConflict != nil {
				f.onConflict(f)
			}
			f.writeConflict(w)
			return
		}
		if expected, ok := put["expected_rev"].(float64); ok && int64(expected) != f.rev {
			f.writeConflict(w)
			return
		}
	}
	blob, _ := put["blob"].(string)
	wrap, _ := put["wrap"].(string)
	f.vault = &vaultPayload{Blob: blob, Wrap: wrap, UpdatedAt: "2026-12-11T00:00:00Z"}
	f.rev++
	resp := map[string]any{"status": "ok"}
	if !f.omitPutUpdatedAt {
		resp["updated_at"] = f.vault.UpdatedAt
	}
	switch f.revMode {
	case "json":
		resp["rev"] = f.rev
	case "header":
		w.Header().Set("X-Vault-Rev", strconv.FormatInt(f.rev, 10))
	}
	_ = json.NewEncoder(w).Encode(resp)
}

var testVaultKey = []byte("0123456789abcdef0123456789abcdef")

// sealTestBlob builds a vault.eu1 blob the same way Android's VaultCrypto does,
// independent of the desktop encrypt path under test.
func sealTestBlob(t *testing.T, key []byte, plainJSON string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	salt := make([]byte, 16)
	_, _ = rand.Read(nonce)
	_, _ = rand.Read(salt)
	ct := gcm.Seal(nil, nonce, []byte(plainJSON), vaultAAD)
	raw, err := json.Marshal(map[string]any{
		"v": 1, "kdf": "argon2id", "ops": 3, "memKiB": 65536,
		"salt":       base64.StdEncoding.EncodeToString(salt),
		"nonce":      base64.StdEncoding.EncodeToString(nonce),
		"ciphertext": base64.StdEncoding.EncodeToString(ct),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func openTestBlob(t *testing.T, key []byte, blob string) map[string]any {
	t.Helper()
	plain, err := decryptVault(blob, key)
	if err != nil {
		t.Fatalf("decrypt blob: %v", err)
	}
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const testPlainJSON = `{"vault_id":"vault-test-1","items":[` +
	`{"id":"1","name":"my-ca","aliases":[],"secret":"CA_PRIVATE_KEY_MUST_NOT_LEAVE","note":"CA_NOTE_MUST_NOT_LEAVE"},` +
	`{"id":"2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-fixture-secret","note":"note-fixture","purpose":"from-phone"}` +
	`],"schema":"future"}`

// unlockedTestApp returns an approver App whose unlocked vault mirrors blob.
func unlockedTestApp(t *testing.T, brokerURL, blob string) *App {
	t.Helper()
	plain, err := decryptVault(blob, testVaultKey)
	if err != nil {
		t.Fatal(err)
	}
	key := append([]byte(nil), testVaultKey...)
	return &App{
		cfg:          config{BrokerURL: brokerURL, Token: fbApproverToken, Role: "approver"},
		cached:       vaultCache{Blob: blob, Wrap: "wrap-fixture", UpdatedAt: "2026-12-10T00:00:00Z"},
		vault:        &vault{key: key, plain: plain, blob: blob},
		emit:         func(string) {},
		clipboardSet: nil,
	}
}

func (f *fakeBroker) roles() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pairCodeRoles...)
}

func (f *fakeBroker) revokedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.revoked...)
}

func (f *fakeBroker) auths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requestAuth...)
}

func (f *fakeBroker) putBodies() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.puts...)
}

func (f *fakeBroker) getQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.gets...)
}

func (f *fakeBroker) decisionBodies() []recordedDecision {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedDecision(nil), f.decisions...)
}

func (f *fakeBroker) vaultAuditBodies() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.vaultAudits...)
}

func (f *fakeBroker) intakePutBodies() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.intakePuts...)
}

func (f *fakeBroker) leaseRevokeBodies() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.leaseRevokes...)
}

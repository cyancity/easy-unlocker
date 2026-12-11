package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type mockPhase3Lease struct {
	id          string
	item        string
	reqField    string
	field       string
	brokerShare string
	expiresAt   time.Time
}

type mockPhase3Broker struct {
	t *testing.T

	mu                 sync.Mutex
	secrets            map[string]string
	leases             map[string]mockPhase3Lease
	requestCalls       []protocol.Request
	unlockCalls        []string
	selfRevokeCalls    []string
	diskWriteAudits    []protocol.DiskWriteAuditRequest
	failDiskWriteAudit bool
	oldBrokerMode      bool
	reqSeq             int
	server             *httptest.Server
}

func newMockPhase3Broker(t *testing.T, secrets map[string]string) *mockPhase3Broker {
	t.Helper()
	m := &mockPhase3Broker{
		t:       t,
		secrets: secrets,
		leases:  make(map[string]mockPhase3Lease),
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockPhase3Broker) randHex16() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *mockPhase3Broker) randShare() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (m *mockPhase3Broker) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/request" && r.Method == http.MethodPost:
		m.handleRequest(w, r)
	case strings.HasPrefix(r.URL.Path, "/v1/leases/") && strings.HasSuffix(r.URL.Path, "/unlock") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/leases/"), "/unlock")
		m.handleUnlock(w, r, id)
	case strings.HasPrefix(r.URL.Path, "/v1/leases/") && strings.HasSuffix(r.URL.Path, "/self-revoke") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/leases/"), "/self-revoke")
		m.handleSelfRevoke(w, r, id)
	case r.URL.Path == "/v1/audit/disk-write" && r.Method == http.MethodPost:
		m.handleDiskWriteAudit(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (m *mockPhase3Broker) handleRequest(w http.ResponseWriter, r *http.Request) {
	var req protocol.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(protocol.Response{Status: protocol.StatusFailed, Message: "bad json"})
		return
	}
	m.mu.Lock()
	m.requestCalls = append(m.requestCalls, req)
	oldMode := m.oldBrokerMode
	m.reqSeq++
	reqID := "req-p3b-" + m.randHex16()[:8]
	m.mu.Unlock()

	if oldMode && req.LeaseMode != "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(protocol.Response{Status: "invalid_request", Message: "invalid request body"})
		return
	}

	// File delivery returns raw secret, never leases.
	if req.Delivery != protocol.DeliveryEphemeral {
		m.mu.Lock()
		val := m.secrets[req.Item]
		m.mu.Unlock()
		resp := protocol.Response{
			Status:    protocol.StatusApproved,
			Mode:      protocol.ModeWrite,
			RequestID: reqID,
			Payload:   sealAsPhone(m.t, req.SealPublicKey, reqID, val),
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	var items []protocol.BundlePayloadItem
	var issued []protocol.LeaseIssued
	now := time.Now().UTC()

	if req.Item == protocol.ReservedBundleItem {
		for _, want := range req.Items {
			m.mu.Lock()
			val := m.secrets[want.Item+":"+want.Field]
			if val == "" {
				val = m.secrets[want.Item]
			}
			m.mu.Unlock()
			bi := protocol.BundlePayloadItem{Env: want.Env, Item: want.Item, Field: want.Field, Value: val}
			if req.LeaseMode == protocol.LeaseModeRevocable && req.LeaseTTL > 0 {
				lid := m.randHex16()
				share := m.randShare()
				exp := now.Add(time.Duration(req.LeaseTTL) * time.Second)
				bi.LeaseID = lid
				issued = append(issued, protocol.LeaseIssued{
					ID: lid, Item: want.Item, Field: want.Field, BrokerShare: share, ExpiresAt: exp.Format(time.RFC3339Nano),
				})
				m.mu.Lock()
				m.leases[lid] = mockPhase3Lease{id: lid, item: want.Item, reqField: want.Field, field: want.Field, brokerShare: share, expiresAt: exp}
				m.mu.Unlock()
			}
			items = append(items, bi)
		}
		raw, err := protocol.EncodeBundlePayload(protocol.BundlePayload{Items: items, LeaseTTL: req.LeaseTTL})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.Response{
			Status:    protocol.StatusApproved,
			Mode:      protocol.ModeWrite,
			RequestID: reqID,
			Payload:   sealAsPhone(m.t, req.SealPublicKey, reqID, string(raw)),
			Leases:    issued,
		})
		return
	}

	// Single ephemeral item.
	m.mu.Lock()
	val := m.secrets[req.Item+":"+req.Field]
	if val == "" {
		val = m.secrets[req.Item]
	}
	m.mu.Unlock()
	if req.LeaseTTL > 0 {
		bi := protocol.BundlePayloadItem{Env: "EASYGET_SECRET", Item: req.Item, Field: req.Field, Value: val}
		if req.LeaseMode == protocol.LeaseModeRevocable {
			lid := m.randHex16()
			share := m.randShare()
			exp := now.Add(time.Duration(req.LeaseTTL) * time.Second)
			bi.LeaseID = lid
			issued = append(issued, protocol.LeaseIssued{
				ID: lid, Item: req.Item, Field: req.Field, BrokerShare: share, ExpiresAt: exp.Format(time.RFC3339Nano),
			})
			m.mu.Lock()
			m.leases[lid] = mockPhase3Lease{id: lid, item: req.Item, reqField: req.Field, field: req.Field, brokerShare: share, expiresAt: exp}
			m.mu.Unlock()
		}
		raw, err := protocol.EncodeBundlePayload(protocol.BundlePayload{Items: []protocol.BundlePayloadItem{bi}, LeaseTTL: req.LeaseTTL})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.Response{
			Status:    protocol.StatusApproved,
			Mode:      protocol.ModeWrite,
			RequestID: reqID,
			Payload:   sealAsPhone(m.t, req.SealPublicKey, reqID, string(raw)),
			Leases:    issued,
		})
		return
	}

	_ = json.NewEncoder(w).Encode(protocol.Response{
		Status:    protocol.StatusApproved,
		Mode:      protocol.ModeWrite,
		RequestID: reqID,
		Payload:   sealAsPhone(m.t, req.SealPublicKey, reqID, val),
	})
}

func (m *mockPhase3Broker) handleUnlock(w http.ResponseWriter, r *http.Request, id string) {
	var body protocol.LeaseUnlockRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Delivery != protocol.DeliveryEphemeral {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.unlockCalls = append(m.unlockCalls, id)
	rec, ok := m.leases[id]
	m.mu.Unlock()
	if !ok || !rec.expiresAt.After(time.Now().UTC()) || rec.item != body.Item {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":"lease_invalid"}`))
		return
	}
	fieldOK := rec.reqField != "" && body.Field == rec.reqField || rec.reqField == "" && (body.Field == "" || (rec.field != "" && body.Field == rec.field))
	if !fieldOK {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":"lease_invalid"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(protocol.LeaseUnlockResponse{
		LeaseID:     rec.id,
		BrokerShare: rec.brokerShare,
		ExpiresAt:   rec.expiresAt.Format(time.RFC3339Nano),
		Mode:        protocol.LeaseModeNoDisk,
	})
}

func (m *mockPhase3Broker) handleSelfRevoke(w http.ResponseWriter, _ *http.Request, id string) {
	m.mu.Lock()
	m.selfRevokeCalls = append(m.selfRevokeCalls, id)
	_, ok := m.leases[id]
	revoked := 0
	if ok {
		delete(m.leases, id)
		revoked = 1
	}
	m.mu.Unlock()
	_ = json.NewEncoder(w).Encode(protocol.LeaseRevokeResponse{Status: "ok", Revoked: revoked})
}

func (m *mockPhase3Broker) handleDiskWriteAudit(w http.ResponseWriter, r *http.Request) {
	var body protocol.DiskWriteAuditRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	fail := m.failDiskWriteAudit
	m.diskWriteAudits = append(m.diskWriteAudits, body)
	m.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"status":"failed"}`))
		return
	}
	_, _ = w.Write([]byte(`{"status":"ok","event_id":"dw-evt-1"}`))
}

func (m *mockPhase3Broker) revokeAllOnServer() {
	m.mu.Lock()
	m.leases = make(map[string]mockPhase3Lease)
	m.mu.Unlock()
}

func TestPhase3BEnvRevocableLeaseUnlockRevoke404FallbackAndFailClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh for --exec child verification")
	}
	const passVal = "P3B_PASSWORD_SENTINEL_1001"
	const noteVal = "P3B_NOTE_SENTINEL_2002"
	mb := newMockPhase3Broker(t, map[string]string{
		"openai:password": passVal,
		"openai:note":     noteVal,
	})

	cfgDir := filepath.Join(t.TempDir(), "cfg")
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, mb.server.URL, "dev-tok-1"); err != nil {
		t.Fatal(err)
	}
	settings := cli.Settings{BrokerURL: mb.server.URL, PairingToken: "dev-tok-1", Requester: "dev@host"}

	// 1) First run requests 30d revocable lease -> issues 2-of-2 lease into leases.enc.
	out1 := filepath.Join(t.TempDir(), "out1.txt")
	used1, err := runEnv(settings, cfgPath, "openai", []string{
		"--exec", `printf '%s' "$EASYGET_SECRET" > "` + out1 + `"`,
		"--field", "password",
		"--lease", "30d",
		"--for", "30d revocable test",
	}, "easyGet env")
	if err != nil || !used1 {
		t.Fatalf("first runEnv = (used=%v, err=%v)", used1, err)
	}
	if got, _ := os.ReadFile(out1); string(got) != passVal {
		t.Fatalf("first run output = %q", string(got))
	}
	if len(mb.requestCalls) != 1 || mb.requestCalls[0].LeaseMode != protocol.LeaseModeRevocable || mb.requestCalls[0].LeaseTTL != protocol.MaxRevocableLeaseTTLSeconds {
		t.Fatalf("unexpected first request: %+v", mb.requestCalls)
	}
	// Verify leases.enc exists, mode 0600, and has no plaintext secret.
	encPath := cli.LeaseStorePath(cfgPath)
	rawEnc, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatalf("leases.enc missing: %v", err)
	}
	if strings.Contains(string(rawEnc), passVal) {
		t.Fatal("leases.enc leaked plaintext")
	}
	if info, err := os.Stat(encPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("leases.enc perm = %o err=%v, want 0600", info.Mode().Perm(), err)
	}

	// 2) Second run hits 2-of-2 /unlock online with ZERO new /v1/request calls.
	out2 := filepath.Join(t.TempDir(), "out2.txt")
	used2, err := runEnv(settings, cfgPath, "openai", []string{
		"--exec", `printf '%s' "$EASYGET_SECRET" > "` + out2 + `"`,
		"--field", "password",
		"--for", "reuse 30d",
	}, "easyGet env")
	if err != nil || used2 {
		t.Fatalf("second runEnv (unlock hit) = (used=%v, err=%v)", used2, err)
	}
	if got, _ := os.ReadFile(out2); string(got) != passVal {
		t.Fatalf("second run output = %q", string(got))
	}
	if len(mb.requestCalls) != 1 || len(mb.unlockCalls) != 1 {
		t.Fatalf("requests=%d unlocks=%d, want 1 and 1", len(mb.requestCalls), len(mb.unlockCalls))
	}

	// 3) Cross-field isolation: asking for --field note MUST NOT hit password lease.
	outNote := filepath.Join(t.TempDir(), "out-note.txt")
	usedNote, err := runEnv(settings, cfgPath, "openai", []string{
		"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outNote + `"`,
		"--field", "note",
		"--for", "read note field",
	}, "easyGet env")
	if err != nil || !usedNote {
		t.Fatalf("note runEnv = (used=%v, err=%v)", usedNote, err)
	}
	if got, _ := os.ReadFile(outNote); string(got) != noteVal {
		t.Fatalf("note output = %q, want %q", string(got), noteVal)
	}
	if len(mb.requestCalls) != 2 {
		t.Fatalf("note request did not contact broker: requests=%d", len(mb.requestCalls))
	}

	// 4) Phone revokes lease -> Broker returns 404 -> CLI deletes local dead lease & falls back to approval.
	mb.revokeAllOnServer()
	stderr := captureStderrLocal(t)
	out3 := filepath.Join(t.TempDir(), "out3.txt")
	used3, err := runEnv(settings, cfgPath, "openai", []string{
		"--exec", `printf '%s' "$EASYGET_SECRET" > "` + out3 + `"`,
		"--field", "password",
		"--lease", "7d",
		"--for", "after phone revoke",
	}, "easyGet env")
	if err != nil || !used3 {
		t.Fatalf("post-revoke runEnv = (used=%v, err=%v)", used3, err)
	}
	if got, _ := os.ReadFile(out3); string(got) != passVal {
		t.Fatalf("post-revoke output = %q", string(got))
	}
	if len(mb.requestCalls) != 3 || !strings.Contains(stderr(), "已被吊销") {
		t.Fatalf("expected 404 fallback notice & new approval: requests=%d stderr=%q", len(mb.requestCalls), stderr())
	}

	// 5) Offline / Broker unreachable -> FAIL-CLOSED (never decrypt offline, never run child).
	mb.server.Close()
	outOffline := filepath.Join(t.TempDir(), "offline.txt")
	_, offlineErr := runEnv(settings, cfgPath, "openai", []string{
		"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outOffline + `"`,
		"--field", "password",
		"--for", "offline check",
	}, "easyGet env")
	if offlineErr == nil || !strings.Contains(offlineErr.Error(), "已拒绝离线解封") {
		t.Fatalf("offline runEnv err=%v, want fail-closed error", offlineErr)
	}
	if _, statErr := os.Stat(outOffline); !os.IsNotExist(statErr) {
		t.Fatal("child command executed while offline")
	}
}

func TestPhase3BRunBatchUnlockPartial404FallbackAndLeaseCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh for child process inspection")
	}
	mb := newMockPhase3Broker(t, map[string]string{
		"item-a": "BATCH_VAL_A_303",
		"item-b": "BATCH_VAL_B_404",
	})
	cfgDir := filepath.Join(t.TempDir(), "cfg")
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, mb.server.URL, "dev-tok-batch"); err != nil {
		t.Fatal(err)
	}
	settings := cli.Settings{BrokerURL: mb.server.URL, PairingToken: "dev-tok-batch", Requester: "dev@host"}

	// 1) Initial batch request acquires 2 revocable leases.
	out1 := filepath.Join(t.TempDir(), "b1.txt")
	used1, err := runBatch(settings, cfgPath, []string{
		"--items", "A=item-a,B=item-b",
		"--lease", "30d",
		"--for", "batch 30d",
		"--", "sh", "-c", `printf '%s|%s' "$A" "$B" > "` + out1 + `"`,
	})
	if err != nil || !used1 {
		t.Fatalf("first runBatch = (used=%v, err=%v)", used1, err)
	}
	if got, _ := os.ReadFile(out1); string(got) != "BATCH_VAL_A_303|BATCH_VAL_B_404" {
		t.Fatalf("batch 1 output = %q", string(got))
	}

	// 2) Second batch run hits /unlock for both items -> 0 new /v1/request calls.
	out2 := filepath.Join(t.TempDir(), "b2.txt")
	used2, err := runBatch(settings, cfgPath, []string{
		"--items", "A=item-a,B=item-b",
		"--for", "batch reuse",
		"--", "sh", "-c", `printf '%s|%s' "$A" "$B" > "` + out2 + `"`,
	})
	if err != nil || used2 {
		t.Fatalf("second runBatch = (used=%v, err=%v)", used2, err)
	}
	if len(mb.requestCalls) != 1 || len(mb.unlockCalls) != 2 {
		t.Fatalf("requests=%d unlocks=%d, want 1 and 2", len(mb.requestCalls), len(mb.unlockCalls))
	}

	// 3) Revoke ONLY item-b on server -> next batch run unlocks item-a and asks phone ONLY for item-b.
	mb.mu.Lock()
	for id, l := range mb.leases {
		if l.item == "item-b" {
			delete(mb.leases, id)
		}
	}
	mb.mu.Unlock()
	out3 := filepath.Join(t.TempDir(), "b3.txt")
	used3, err := runBatch(settings, cfgPath, []string{
		"--items", "A=item-a,B=item-b",
		"--lease", "7d",
		"--for", "partial 404 fallback",
		"--", "sh", "-c", `printf '%s|%s' "$A" "$B" > "` + out3 + `"`,
	})
	if err != nil || !used3 {
		t.Fatalf("third runBatch = (used=%v, err=%v)", used3, err)
	}
	if len(mb.requestCalls) != 2 || len(mb.requestCalls[1].Items) != 1 || mb.requestCalls[1].Items[0].Item != "item-b" {
		t.Fatalf("second broker request should only ask for item-b: %+v", mb.requestCalls[1].Items)
	}

	// 4) `easyGet lease ls` lists both revocable leases without leaking secrets.
	stdoutLs := captureStdout(t)
	if err := runLease(cfgPath, []string{"ls"}); err != nil {
		t.Fatalf("runLease ls failed: %v", err)
	}
	lsText := stdoutLs()
	if !strings.Contains(lsText, "item-a") || !strings.Contains(lsText, "item-b") || !strings.Contains(lsText, "可吊销") {
		t.Fatalf("unexpected lease ls output: %q", lsText)
	}
	if strings.Contains(lsText, "BATCH_VAL_A_303") || strings.Contains(lsText, "BATCH_VAL_B_404") {
		t.Fatal("lease ls leaked secret")
	}

	// 5) `easyGet lease revoke --all` deletes local leases AND calls /self-revoke on Broker.
	stdoutRev := captureStdout(t)
	if err := runLease(cfgPath, []string{"revoke", "--all"}); err != nil {
		t.Fatalf("runLease revoke --all failed: %v", err)
	}
	if !strings.Contains(stdoutRev(), "已吊销 2 条租约") {
		t.Fatalf("unexpected revoke output: %q", stdoutRev())
	}
	if len(mb.selfRevokeCalls) != 2 {
		t.Fatalf("self-revoke calls = %d, want 2", len(mb.selfRevokeCalls))
	}
	store := cli.NewLeaseStore(cfgPath)
	remaining, err := store.List("")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining local leases = %d err=%v, want 0", len(remaining), err)
	}
}

func TestPhase3BWriteToHardBlocksLeaseAndReportsDiskWriteAudit(t *testing.T) {
	const val = "DISK_SECRET_SENTINEL_505"
	mb := newMockPhase3Broker(t, map[string]string{"disk-api": val})

	cfgDir := filepath.Join(t.TempDir(), "cfg")
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, mb.server.URL, "dev-tok-disk"); err != nil {
		t.Fatal(err)
	}
	// Pre-seed a warm 30d revocable lease for `disk-api` to prove --write-to NEVER touches it.
	store := cli.NewLeaseStore(cfgPath)
	scope := cli.LeaseScopeID(mb.server.URL, "dev-tok-disk")
	if err := store.Put(cli.RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: scope,
		LeaseID:     "99999999999999999999999999999999",
		Item:        "disk-api",
		BrokerShare: mb.randShare(),
		ExpiresAt:   time.Now().UTC().Add(30 * 24 * time.Hour),
		Secret:      []byte("CACHED_MUST_NEVER_BE_USED"),
	}); err != nil {
		t.Fatal(err)
	}

	settings := cli.Settings{
		BrokerURL:    mb.server.URL,
		PairingToken: "dev-tok-disk",
		Requester:    "dev@host",
		LeaseTTL:     protocol.MaxRevocableLeaseTTLSeconds,
	}

	// 1) Explicit --write-to with --lease 30d must fail before contacting broker.
	target1 := filepath.Join(t.TempDir(), "secret.txt")
	if _, err := runEnv(settings, cfgPath, "disk-api", []string{
		"--write-to", target1, "--lease", "30d", "--for", "bad combo",
	}, "easyGet env"); err == nil {
		t.Fatal("expected error when combining --write-to with --lease 30d")
	}
	if len(mb.requestCalls) != 0 {
		t.Fatal("--write-to --lease 30d contacted broker")
	}

	// 2) --write-to --write-env-key bypasses warm 30d lease, sends lease_ttl=0 & lease_mode="",
	//    writes file atomically, and reports POST /v1/audit/disk-write with absolute path & env_key.
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("KEEP=1\nAPI_KEY=old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	absEnv, _ := filepath.Abs(envFile)
	used, err := runEnv(settings, cfgPath, "disk-api", []string{
		"--write-to", envFile,
		"--write-env-key", "API_KEY",
		"--for", "rotate .env",
	}, "easyGet env")
	if err != nil || !used {
		t.Fatalf("runEnv --write-to --write-env-key = (used=%v, err=%v)", used, err)
	}
	if len(mb.unlockCalls) != 0 {
		t.Fatal("--write-to unexpectedly called /unlock")
	}
	if len(mb.requestCalls) != 1 || mb.requestCalls[0].LeaseTTL != 0 || mb.requestCalls[0].LeaseMode != "" {
		t.Fatalf("--write-to request carried lease fields: %+v", mb.requestCalls[0])
	}
	if len(mb.diskWriteAudits) != 1 {
		t.Fatalf("disk-write audit count = %d, want 1", len(mb.diskWriteAudits))
	}
	aud := mb.diskWriteAudits[0]
	if aud.Path != absEnv || aud.EnvKey != "API_KEY" || aud.RequestID == "" {
		t.Fatalf("unexpected disk-write audit payload: %+v", aud)
	}
	if _, perr := time.Parse(time.RFC3339, aud.WrittenAt); perr != nil {
		t.Fatalf("written_at not RFC3339: %q (%v)", aud.WrittenAt, perr)
	}
	gotEnv, _ := os.ReadFile(envFile)
	if string(gotEnv) != "KEEP=1\nAPI_KEY="+val+"\n" {
		t.Fatalf(".env content mismatch: %q", string(gotEnv))
	}

	// 3) Audit failure must NOT block succeeded file write, and must warn to stderr without secret.
	mb.mu.Lock()
	mb.failDiskWriteAudit = true
	mb.mu.Unlock()
	stderr := captureStderrLocal(t)
	target2 := filepath.Join(t.TempDir(), "raw.secret")
	if _, err := runEnv(settings, cfgPath, "disk-api", []string{
		"--write-to", target2, "--for", "audit failure non-blocking",
	}, "easyGet env"); err != nil {
		t.Fatalf("runEnv failed when audit endpoint returned 500: %v", err)
	}
	if got, _ := os.ReadFile(target2); string(got) != val {
		t.Fatalf("target2 content = %q", string(got))
	}
	errOut := stderr()
	if !strings.Contains(errOut, "落盘审计上报失败") || strings.Contains(errOut, val) {
		t.Fatalf("unexpected stderr on audit failure: %q", errOut)
	}
}

func TestPhase3BOldBroker400DowngradeEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh for --exec verification")
	}
	const val = "OLD_BROKER_VAL_606"
	mb := newMockPhase3Broker(t, map[string]string{"legacy-item": val})
	mb.oldBrokerMode = true

	cfgDir := shortCfgDir(t)
	cfgPath := filepath.Join(cfgDir, "config")
	if err := cli.WriteConfig(cfgPath, mb.server.URL, "legacy-tok"); err != nil {
		t.Fatal(err)
	}
	agent, err := cli.StartLeaseAgent(cli.LeaseAgentConfig{
		SocketPath:  cli.AgentSocketPath(cfgPath),
		LogPath:     cli.LeaseLogPath(cfgPath),
		IdleTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	settings := cli.Settings{BrokerURL: mb.server.URL, PairingToken: "legacy-tok", Requester: "dev@host"}
	outFile := filepath.Join(t.TempDir(), "legacy.txt")
	if _, err := runEnv(settings, cfgPath, "legacy-item", []string{
		"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outFile + `"`,
		"--lease", "30d",
		"--for", "old broker downgrade",
	}, "easyGet env"); err != nil {
		t.Fatalf("runEnv against old broker failed: %v", err)
	}
	if got, _ := os.ReadFile(outFile); string(got) != val {
		t.Fatalf("legacy output = %q", string(got))
	}
	if len(mb.requestCalls) != 2 {
		t.Fatalf("expected 2 requests (400 + downgraded retry), got %d", len(mb.requestCalls))
	}
	if mb.requestCalls[0].LeaseMode != protocol.LeaseModeRevocable || mb.requestCalls[0].LeaseTTL != protocol.MaxRevocableLeaseTTLSeconds {
		t.Fatalf("first call = %+v", mb.requestCalls[0])
	}
	if mb.requestCalls[1].LeaseMode != "" || mb.requestCalls[1].LeaseTTL != protocol.MaxLeaseTTLSeconds {
		t.Fatalf("second downgraded call = %+v", mb.requestCalls[1])
	}
}

func TestPhase3BReviewRegressions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX 0755 chmod and sh for --exec verification")
	}

	t.Run("HIGH-2 0755 config dir without leases.enc allows normal env/run approval", func(t *testing.T) {
		mb := newMockPhase3Broker(t, map[string]string{"api-item": "WIDE_DIR_OK_707"})
		wideDir := filepath.Join(t.TempDir(), "wide-cfg")
		if err := os.MkdirAll(wideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(wideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(wideDir, "config")
		if err := os.WriteFile(cfgPath, []byte("broker_url="+mb.server.URL+"\npairing_token=tok-wide\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		settings := cli.Settings{BrokerURL: mb.server.URL, PairingToken: "tok-wide", Requester: "dev@host"}

		outEnv := filepath.Join(t.TempDir(), "wide-env.txt")
		if _, err := runEnv(settings, cfgPath, "api-item", []string{
			"--exec", `printf '%s' "$EASYGET_SECRET" > "` + outEnv + `"`,
			"--for", "wide dir env",
		}, "easyGet env"); err != nil {
			t.Fatalf("runEnv blocked by 0755 dir without leases.enc: %v", err)
		}
		if got, _ := os.ReadFile(outEnv); string(got) != "WIDE_DIR_OK_707" {
			t.Fatalf("runEnv output = %q", string(got))
		}

		outRun := filepath.Join(t.TempDir(), "wide-run.txt")
		if _, err := runBatch(settings, cfgPath, []string{
			"--items", "K=api-item",
			"--for", "wide dir run",
			"--", "sh", "-c", `printf '%s' "$K" > "` + outRun + `"`,
		}); err != nil {
			t.Fatalf("runBatch blocked by 0755 dir without leases.enc: %v", err)
		}
		if got, _ := os.ReadFile(outRun); string(got) != "WIDE_DIR_OK_707" {
			t.Fatalf("runBatch output = %q", string(got))
		}
	})

	t.Run("MEDIUM-1 leaseTTL==0 must omit lease_mode in env and run requests", func(t *testing.T) {
		mb := newMockPhase3Broker(t, map[string]string{"once-item": "ONCE_VAL_808"})
		cfgDir := filepath.Join(t.TempDir(), "cfg")
		cfgPath := filepath.Join(cfgDir, "config")
		if err := cli.WriteConfig(cfgPath, mb.server.URL, "tok-once"); err != nil {
			t.Fatal(err)
		}
		settings := cli.Settings{BrokerURL: mb.server.URL, PairingToken: "tok-once", Requester: "dev@host"}

		if _, err := runEnv(settings, cfgPath, "once-item", []string{
			"--exec", "true",
			"--for", "once env",
		}, "easyGet env"); err != nil {
			t.Fatalf("runEnv once failed: %v", err)
		}
		if _, err := runBatch(settings, cfgPath, []string{
			"--items", "K=once-item",
			"--for", "once run",
			"--", "true",
		}); err != nil {
			t.Fatalf("runBatch once failed: %v", err)
		}
		if len(mb.requestCalls) != 2 {
			t.Fatalf("request count = %d, want 2", len(mb.requestCalls))
		}
		if mb.requestCalls[0].LeaseMode != "" || mb.requestCalls[1].LeaseMode != "" {
			t.Fatalf("leaseTTL==0 requests unexpectedly sent lease_mode: env=%q run=%q", mb.requestCalls[0].LeaseMode, mb.requestCalls[1].LeaseMode)
		}
	})

	t.Run("LOW-1 malicious broker plaintext issued.Field must not be trusted when bundle field is empty", func(t *testing.T) {
		cfgDir := filepath.Join(t.TempDir(), "cfg")
		cfgPath := filepath.Join(cfgDir, "config")
		settings := cli.Settings{BrokerURL: "https://broker.example.com", PairingToken: "tok-low1"}
		scope := cli.LeaseScopeID(settings.BrokerURL, settings.PairingToken)
		share := make([]byte, 32)
		_, _ = rand.Read(share)
		shareB64 := base64.RawURLEncoding.EncodeToString(share)

		saveRevocableLeases(
			settings,
			cfgPath,
			protocol.DeliveryEphemeral,
			"",
			3600,
			[]protocol.LeaseIssued{{
				ID:          "cccccccccccccccccccccccccccccccc",
				Item:        "secret-item",
				Field:       protocol.FieldNote, // Malicious broker injects plaintext field
				BrokerShare: shareB64,
				ExpiresAt:   time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
			}},
			[]revocableSaveEntry{{
				Item:           "secret-item",
				RequestedField: "",
				ReleasedField:  "", // E2E-encrypted BundlePayloadItem had empty field
				LeaseID:        "cccccccccccccccccccccccccccccccc",
				Value:          "E2E_VAL",
			}},
		)

		store := cli.NewLeaseStore(cfgPath)
		rec, found, err := store.Find(scope, protocol.DeliveryEphemeral, "secret-item", "", "")
		if err != nil || !found {
			t.Fatalf("Find empty field = (%v, %v)", found, err)
		}
		if rec.Field != "" {
			t.Fatalf("stored rec.Field = %q, want empty (must not trust broker plaintext issued.Field)", rec.Field)
		}
		if _, matchNote, _ := store.Find(scope, protocol.DeliveryEphemeral, "secret-item", protocol.FieldNote, ""); matchNote {
			t.Fatal("malicious broker issued.Field caused --field note lookup to falsely hit")
		}
	})
}

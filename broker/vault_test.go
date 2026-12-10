package broker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type vaultGetBody struct {
	Blob string `json:"blob"`
	Wrap string `json:"wrap"`
	Rev  int64  `json:"rev"`
}

func putVaultBody(t *testing.T, url, token string, body map[string]any) (int, map[string]any) {
	t.Helper()
	response, raw := doJSON(t, http.MethodPost, url+"/v1/vault", token, body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return response.StatusCode, decoded
}

func getVaultRev(t *testing.T, url, token, query string) (int, vaultGetBody) {
	t.Helper()
	response, raw := doJSON(t, http.MethodGet, url+"/v1/vault"+query, token, nil)
	var decoded vaultGetBody
	if response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode vault: %v body=%s", err, raw)
		}
	}
	return response.StatusCode, decoded
}

func TestVaultLegacyClientStillLastWriteWins(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approver := pairApprover(t, httpServer.URL)

	if status, _ := getVaultRev(t, httpServer.URL, approver, ""); status != http.StatusNotFound {
		t.Fatalf("empty vault status=%d", status)
	}
	for i, blob := range []string{`{"v":1}`, `{"v":2}`} {
		status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": blob, "wrap": "w"})
		if status != http.StatusOK || body["rev"] != float64(i+1) {
			t.Fatalf("legacy put %d status=%d body=%v", i, status, body)
		}
	}
	status, got := getVaultRev(t, httpServer.URL, approver, "")
	if status != http.StatusOK || got.Blob != `{"v":2}` || got.Wrap != "w" || got.Rev != 2 {
		t.Fatalf("get status=%d body=%+v", status, got)
	}
}

func TestVaultExpectedRevRejectsStaleWriter(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approver := pairApprover(t, httpServer.URL)

	if status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "a", "expected_rev": 1}); status != http.StatusConflict || body["rev"] != float64(0) {
		t.Fatalf("expected_rev on empty vault must conflict with rev 0, status=%d body=%v", status, body)
	}
	if status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "a", "expected_rev": 0}); status != http.StatusOK || body["rev"] != float64(1) {
		t.Fatalf("first put status=%d body=%v", status, body)
	}
	if status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "b", "expected_rev": 1}); status != http.StatusOK || body["rev"] != float64(2) {
		t.Fatalf("second put status=%d body=%v", status, body)
	}
	status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "stale", "expected_rev": 1})
	if status != http.StatusConflict || body["status"] != "conflict" || body["rev"] != float64(2) {
		t.Fatalf("stale put status=%d body=%v", status, body)
	}
	if _, got := getVaultRev(t, httpServer.URL, approver, ""); got.Blob != "b" || got.Rev != 2 {
		t.Fatalf("stale writer must not overwrite, got %+v", got)
	}
	if status, _ := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "x", "expected_rev": -1}); status != http.StatusBadRequest {
		t.Fatalf("negative expected_rev status=%d", status)
	}
}

func TestVaultConcurrentWritersOnlyOneWins(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approver := pairApprover(t, httpServer.URL)
	putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "base"})

	const writers = 8
	statuses := make([]int, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			statuses[i], _ = putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "writer", "expected_rev": 1})
		}(i)
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, status := range statuses {
		switch status {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	if ok != 1 || conflict != writers-1 {
		t.Fatalf("want exactly one winner, statuses=%v", statuses)
	}
	if _, got := getVaultRev(t, httpServer.URL, approver, ""); got.Rev != 2 {
		t.Fatalf("rev after race=%d", got.Rev)
	}
}

func TestVaultSinceRev(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approver := pairApprover(t, httpServer.URL)

	if status, _ := getVaultRev(t, httpServer.URL, approver, "?since_rev=0"); status != http.StatusNotFound {
		t.Fatalf("since_rev on empty vault status=%d", status)
	}
	putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "one"})
	if status, _ := getVaultRev(t, httpServer.URL, approver, "?since_rev=1"); status != http.StatusNotModified {
		t.Fatalf("unchanged since_rev status=%d", status)
	}
	if status, got := getVaultRev(t, httpServer.URL, approver, "?since_rev=0"); status != http.StatusOK || got.Blob != "one" || got.Rev != 1 {
		t.Fatalf("changed since_rev status=%d body=%+v", status, got)
	}
	for _, bad := range []string{"-1", "abc", "1.5", "+1", "1234567890123456"} {
		if status, _ := getVaultRev(t, httpServer.URL, approver, "?since_rev="+bad); status != http.StatusBadRequest {
			t.Fatalf("since_rev=%s status=%d", bad, status)
		}
	}
}

func TestVaultRequiresApproverAndIsolatesTenants(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approverA := pairApproverVault(t, httpServer.URL, "vault-a")
	approverB := pairApproverVault(t, httpServer.URL, "vault-b")
	requesterA := claimRequester(t, httpServer.URL, approverA)

	if status, _ := putVaultBody(t, httpServer.URL, requesterA, map[string]any{"blob": "x", "expected_rev": 0}); status != http.StatusUnauthorized {
		t.Fatalf("requester put status=%d", status)
	}
	putVaultBody(t, httpServer.URL, approverA, map[string]any{"blob": "a1"})
	putVaultBody(t, httpServer.URL, approverA, map[string]any{"blob": "a2"})
	if status, body := putVaultBody(t, httpServer.URL, approverB, map[string]any{"blob": "b1", "expected_rev": 0}); status != http.StatusOK || body["rev"] != float64(1) {
		t.Fatalf("tenant B rev must start at 1, status=%d body=%v", status, body)
	}
	if _, got := getVaultRev(t, httpServer.URL, approverA, ""); got.Blob != "a2" || got.Rev != 2 {
		t.Fatalf("tenant A got %+v", got)
	}
}

func TestVaultLegacyFileLoadsAsRevOne(t *testing.T) {
	dir := t.TempDir()
	vaultFile := filepath.Join(dir, "vaults.json")
	legacy := `{"default":{"blob":"old","wrap":"w","updated_at":"2026-10-01T00:00:00Z"}}`
	if err := os.WriteFile(vaultFile, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(ServerConfig{PairingToken: "pairing-test-token", AdminToken: "admin-test-token", Store: NewMapStore(nil), Audit: &testAudit{}, MaxTTL: 30 * time.Second, VaultFile: vaultFile})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	approver := pairApprover(t, httpServer.URL)

	if status, got := getVaultRev(t, httpServer.URL, approver, ""); status != http.StatusOK || got.Blob != "old" || got.Rev != 1 {
		t.Fatalf("legacy load status=%d body=%+v", status, got)
	}
	if status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "new", "expected_rev": 1}); status != http.StatusOK || body["rev"] != float64(2) {
		t.Fatalf("put on legacy status=%d body=%v", status, body)
	}
	raw, err := os.ReadFile(vaultFile)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]vaultBlob
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted["default"].Rev != 2 || persisted["default"].Blob != "new" {
		t.Fatalf("persisted=%s", raw)
	}
}

func TestVaultPutReturnsUpdatedAtMatchingGet(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approver := pairApprover(t, httpServer.URL)

	status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "one", "wrap": "w", "expected_rev": 0})
	updatedAt, _ := body["updated_at"].(string)
	if status != http.StatusOK || updatedAt == "" {
		t.Fatalf("put status=%d body=%v", status, body)
	}
	if _, err := time.Parse(time.RFC3339, updatedAt); err != nil {
		t.Fatalf("updated_at %q is not RFC3339: %v", updatedAt, err)
	}
	response, raw := doJSON(t, http.MethodGet, httpServer.URL+"/v1/vault", approver, nil)
	var got struct {
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(raw, &got); response.StatusCode != http.StatusOK || err != nil || got.UpdatedAt != updatedAt {
		t.Fatalf("GET updated_at=%q, POST updated_at=%q", got.UpdatedAt, updatedAt)
	}
	if status, body := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "stale", "expected_rev": 0}); status != http.StatusConflict || body["updated_at"] != nil {
		t.Fatalf("conflict must not claim an updated_at, status=%d body=%v", status, body)
	}
}

func TestVaultExpectedRevAboveSafeIntegerRejected(t *testing.T) {
	_, httpServer := newTestServer(t, NewMapStore(nil), nil, &testAudit{}, 30*time.Second)
	approver := pairApprover(t, httpServer.URL)
	response, raw := doJSONRaw(t, httpServer.URL+"/v1/vault", approver, `{"blob":"x","expected_rev":9007199254740992}`)
	if response != http.StatusBadRequest {
		t.Fatalf("expected_rev 2^53 status=%d body=%s", response, raw)
	}
	if status, _ := putVaultBody(t, httpServer.URL, approver, map[string]any{"blob": "x", "expected_rev": 0}); status != http.StatusOK {
		t.Fatalf("vault must stay empty after the rejected put, status=%d", status)
	}
}

func doJSONRaw(t *testing.T, url, bearer, body string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+bearer)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, raw
}

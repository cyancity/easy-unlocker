package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
)

func pairApproverForTenant(t *testing.T, baseURL, name, vaultID string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"name": name, "vault_id": vaultID})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/device/pair", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer pairing-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var paired struct {
		DeviceToken string `json:"device_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&paired)
	if paired.DeviceToken == "" {
		t.Fatalf("failed to pair approver for vault %q", vaultID)
	}
	return paired.DeviceToken
}

func newJoinTestServerWithConfig(t *testing.T, trustHeader, joinLinksFile string) (*Server, *httptest.Server, *chanNotifier, *recordingAudit, string) {
	t.Helper()
	var trustCIDRs []string
	if trustHeader != "" {
		trustCIDRs = []string{"127.0.0.1/32", "::1/128"}
	}
	notifier := &chanNotifier{ch: make(chan Notification, 64)}
	audit := &recordingAudit{}
	srv, err := NewServer(ServerConfig{
		PairingToken:     "pairing-token",
		AdminToken:       "admin-token",
		Store:            NewMapStore(map[string][]byte{}),
		Notifier:         notifier,
		Audit:            audit,
		MaxTTL:           time.Minute,
		TrustProxyHeader: trustHeader,
		TrustProxyCIDRs:  trustCIDRs,
		JoinLinksFile:    joinLinksFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	approver := pairApproverForTenant(t, ts.URL, "phone", "tenant-a")
	return srv, ts, notifier, audit, approver
}

func newJoinTestServer(t *testing.T) (*Server, *httptest.Server, *chanNotifier, *recordingAudit, string) {
	return newJoinTestServerWithConfig(t, "X-Forwarded-For", "")
}

func createJoinLink(t *testing.T, baseURL, approverToken string, rotate bool) (int, string) {
	t.Helper()
	body := `{}`
	if rotate {
		body = `{"rotate":true}`
	}
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/device/join-link", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+approverToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		JoinID string `json:"join_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.JoinID
}

func deleteJoinLink(t *testing.T, baseURL, approverToken string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodDelete, baseURL+"/v1/device/join-link", nil)
	req.Header.Set("Authorization", "Bearer "+approverToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func submitJoinReq(t *testing.T, baseURL, joinID, session, pub, name, xff string) *http.Response {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{
		"join_id": joinID,
		"session": session,
		"pub":     pub,
		"name":    name,
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/pair/join", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func listJoinRequests(t *testing.T, baseURL, approverToken string) (int, []map[string]string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/device/join-requests", nil)
	req.Header.Set("Authorization", "Bearer "+approverToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&list)
	return resp.StatusCode, list
}

func decideJoinReq(t *testing.T, baseURL, approverToken, id, decision, pub string) int {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"decision": decision, "pub": pub})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/device/join-requests/"+id, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+approverToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func pollJoinReq(t *testing.T, baseURL, session string) (int, string, string) {
	t.Helper()
	resp, err := http.Get(baseURL + "/v1/pair/join/" + session)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Status   string `json:"status"`
		Envelope string `json:"envelope"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.Status, out.Envelope
}

func TestBrokerJoinFlowParityCases(t *testing.T) {
	t.Run("approve flow, read-once burn, requester RBAC, cross-tenant isolation, audit redaction", func(t *testing.T) {
		srv, ts, notifier, audit, approverA := newJoinTestServer(t)
		approverB := pairApproverForTenant(t, ts.URL, "phone-b", "tenant-b")

		// Empty chunked body (ContentLength == -1) on POST /v1/device/join-link succeeds.
		emptyReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/join-link", io.NopCloser(strings.NewReader("")))
		emptyReq.ContentLength = -1
		emptyReq.Header.Set("Authorization", "Bearer "+approverA)
		emptyResp, err := http.DefaultClient.Do(emptyReq)
		if err != nil {
			t.Fatal(err)
		}
		var linkOut struct {
			JoinID string `json:"join_id"`
		}
		_ = json.NewDecoder(emptyResp.Body).Decode(&linkOut)
		emptyResp.Body.Close()
		if emptyResp.StatusCode != http.StatusOK || len(linkOut.JoinID) != joinIDLength {
			t.Fatalf("empty chunked join-link status=%d id=%q", emptyResp.StatusCode, linkOut.JoinID)
		}
		joinID := linkOut.JoinID

		// Boundary checks: empty poll path -> 404, session with slash -> 400, role injection -> 400, all-zero pub -> 400.
		if code, _, _ := pollJoinReq(t, ts.URL, ""); code != http.StatusNotFound {
			t.Fatalf("empty poll path status=%d, want 404", code)
		}
		kp, err := boxpayload.Generate()
		if err != nil {
			t.Fatal(err)
		}
		defer kp.Clear()
		if r := submitJoinReq(t, ts.URL, joinID, "bad/session/000000001", kp.PublicBase64(), "dev", "203.0.113.1"); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("slash session status=%d, want 400", r.StatusCode)
		}
		if r := submitJoinReq(t, ts.URL, joinID, "zero-pub-session-00001", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "dev", "203.0.113.1"); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("all-zero low-order pub status=%d, want 400", r.StatusCode)
		}
		roleReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/pair/join", bytes.NewBufferString(fmt.Sprintf(`{"join_id":%q,"session":"role-inject-sess-0001","pub":%q,"name":"dev","role":"approver"}`, joinID, kp.PublicBase64())))
		roleReq.Header.Set("Content-Type", "application/json")
		roleResp, err := http.DefaultClient.Do(roleReq)
		if err != nil {
			t.Fatal(err)
		}
		roleResp.Body.Close()
		if roleResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("role injection status=%d, want 400", roleResp.StatusCode)
		}

		// Happy path submit + FCM check.
		session := "session-approve-0000000001"
		resp := submitJoinReq(t, ts.URL, joinID, session, kp.PublicBase64(), "dev@example-vps", "10.0.0.99, 203.0.113.10")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("submit join status=%d", resp.StatusCode)
		}

		select {
		case note := <-notifier.ch:
			if note.Kind != "join" || note.JoinRequestID == "" || note.ApproveSig != "" || note.DenySig != "" {
				t.Fatalf("unexpected join notification: %+v", note)
			}
			fcm := fcmPayloadForNotification("fcm-tok", note, "https://broker.example.com")
			msg := fcm["message"].(map[string]any)
			data := msg["data"].(map[string]string)
			if data["kind"] != "join" || data["join_request_id"] != note.JoinRequestID || data["gateway"] != "https://broker.example.com" {
				t.Fatalf("unexpected FCM join data: %+v", data)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("expected join push notification")
		}

		// Cross-tenant isolation: tenant B cannot see or decide tenant A's request.
		_, listB := listJoinRequests(t, ts.URL, approverB)
		if len(listB) != 0 {
			t.Fatalf("tenant B saw tenant A join requests: %+v", listB)
		}
		_, listA := listJoinRequests(t, ts.URL, approverA)
		if len(listA) != 1 || listA[0]["remote_ip"] != "203.0.113.10" {
			t.Fatalf("expected rightmost XFF IP 203.0.113.10 in listA, got %+v", listA)
		}
		reqID := listA[0]["id"]
		if st := decideJoinReq(t, ts.URL, approverB, reqID, "approve", kp.PublicBase64()); st != http.StatusNotFound {
			t.Fatalf("tenant B approve status=%d, want 404", st)
		}

		// Pub mismatch rejected.
		kpOther, _ := boxpayload.Generate()
		defer kpOther.Clear()
		if st := decideJoinReq(t, ts.URL, approverA, reqID, "approve", kpOther.PublicBase64()); st != http.StatusBadRequest {
			t.Fatalf("mismatched pub status=%d, want 400", st)
		}

		// Approve with matching pub; tenant already has a registered write-intake key.
		srv.mu.Lock()
		srv.intakeKeys["tenant-a"] = intakeKeyRecord{IntakePub: "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4", UpdatedAt: time.Now().UTC()}
		srv.mu.Unlock()
		if st := decideJoinReq(t, ts.URL, approverA, reqID, "approve", kp.PublicBase64()); st != http.StatusOK {
			t.Fatalf("approve status=%d, want 200", st)
		}

		// Poll once -> approved + sealed requester grant; second poll -> expired.
		_, st1, env1 := pollJoinReq(t, ts.URL, session)
		if st1 != "approved" || env1 == "" {
			t.Fatalf("first poll status=%q envLen=%d", st1, len(env1))
		}
		plain, err := boxpayload.Open(kp, session, env1)
		if err != nil {
			t.Fatalf("boxpayload.Open: %v", err)
		}
		var grant struct {
			DeviceToken string `json:"device_token"`
			Role        string `json:"role"`
			Name        string `json:"name"`
			IntakePub   string `json:"intake_pub"`
		}
		if err := json.Unmarshal(plain, &grant); err != nil || grant.DeviceToken == "" || grant.Role != "requester" {
			t.Fatalf("unexpected grant: %+v err=%v", grant, err)
		}
		if grant.IntakePub != "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4" {
			t.Fatalf("grant intake_pub=%q", grant.IntakePub)
		}
		_, st2, env2 := pollJoinReq(t, ts.URL, session)
		if st2 != "expired" || env2 != "" {
			t.Fatalf("second poll must burn grant: status=%q envLen=%d", st2, len(env2))
		}

		// Requester role must be rejected on approver join endpoints.
		if st, _ := createJoinLink(t, ts.URL, grant.DeviceToken, false); st != http.StatusUnauthorized {
			t.Fatalf("requester create join-link status=%d, want 401", st)
		}
		if st, _ := listJoinRequests(t, ts.URL, grant.DeviceToken); st != http.StatusUnauthorized {
			t.Fatalf("requester list join-requests status=%d, want 401", st)
		}

		// Audit redaction check: events present and zero secret material leaked.
		rawAudit, _ := json.Marshal(audit.snapshot())
		auditText := string(rawAudit)
		for _, wantEv := range []string{"join_link_created", "join_request_created", "join_request_approved"} {
			if !strings.Contains(auditText, wantEv) {
				t.Fatalf("missing audit event %q in %s", wantEv, auditText)
			}
		}
		for _, secret := range []string{joinID, grant.DeviceToken, env1, kp.PublicBase64(), session} {
			if strings.Contains(auditText, secret) {
				t.Fatalf("audit log leaked sensitive value %q", secret)
			}
		}
	})

	t.Run("approved unpolled grant expires after 5m, rotate and delete invalidate pending", func(t *testing.T) {
		srv, ts, _, _, approver := newJoinTestServer(t)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		srv.join.nowFn = func() time.Time { return now }

		_, joinID := createJoinLink(t, ts.URL, approver, false)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()

		// 1) Approve then let grant expire (>5m) without polling -> expired, no envelope.
		sGrant := "session-grant-exp-000001"
		r := submitJoinReq(t, ts.URL, joinID, sGrant, kp.PublicBase64(), "grant-exp", "198.51.100.1")
		r.Body.Close()
		_, list := listJoinRequests(t, ts.URL, approver)
		if st := decideJoinReq(t, ts.URL, approver, list[0]["id"], "approve", kp.PublicBase64()); st != http.StatusOK {
			t.Fatalf("approve status=%d", st)
		}
		now = now.Add(joinGrantTTL + time.Second)
		_, pollSt, pollEnv := pollJoinReq(t, ts.URL, sGrant)
		if pollSt != "expired" || pollEnv != "" {
			t.Fatalf("unpolled approved grant should expire after 5m, got status=%q envLen=%d", pollSt, len(pollEnv))
		}

		// 2) Rotate invalidates existing pending requests from old link.
		sRot := "session-rotate-inv-00001"
		r = submitJoinReq(t, ts.URL, joinID, sRot, kp.PublicBase64(), "rot-dev", "198.51.100.2")
		r.Body.Close()
		_, list = listJoinRequests(t, ts.URL, approver)
		oldReqID := list[0]["id"]
		stRot, joinID2 := createJoinLink(t, ts.URL, approver, true)
		if stRot != http.StatusOK || joinID2 == joinID {
			t.Fatalf("rotate failed: status=%d", stRot)
		}
		if _, afterRot := listJoinRequests(t, ts.URL, approver); len(afterRot) != 0 {
			t.Fatalf("rotated link must clear old pending requests, got %+v", afterRot)
		}
		if st := decideJoinReq(t, ts.URL, approver, oldReqID, "approve", kp.PublicBase64()); st == http.StatusOK {
			t.Fatal("approving pending request from rotated link must fail")
		}
		if _, st, _ := pollJoinReq(t, ts.URL, sRot); st != "expired" {
			t.Fatalf("poll after rotate status=%q, want expired", st)
		}

		// 3) Delete invalidates pending requests and rejects subsequent submits.
		sDel := "session-delete-inv-00001"
		r = submitJoinReq(t, ts.URL, joinID2, sDel, kp.PublicBase64(), "del-dev", "198.51.100.3")
		r.Body.Close()
		if st := deleteJoinLink(t, ts.URL, approver); st != http.StatusOK {
			t.Fatalf("delete link status=%d", st)
		}
		if _, afterDel := listJoinRequests(t, ts.URL, approver); len(afterDel) != 0 {
			t.Fatalf("deleted link must clear pending requests, got %+v", afterDel)
		}
		rAfter := submitJoinReq(t, ts.URL, joinID2, "session-after-del-000001", kp.PublicBase64(), "del-dev2", "198.51.100.4")
		rAfter.Body.Close()
		if rAfter.StatusCode != http.StatusForbidden {
			t.Fatalf("submit after delete status=%d, want 403", rAfter.StatusCode)
		}
	})
}

func TestBrokerJoinConcurrencyAndRaceSafety(t *testing.T) {
	srv, ts, _, _, approver := newJoinTestServer(t)
	_, joinID := createJoinLink(t, ts.URL, approver, false)
	kp, _ := boxpayload.Generate()
	defer kp.Clear()

	// 1) Concurrent submitJoin: 10 goroutines against max 3 pending per link.
	var submitOK, submit429 atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := submitJoinReq(t, ts.URL, joinID, fmt.Sprintf("session-conc-sub-%08d", idx), kp.PublicBase64(), "conc", fmt.Sprintf("198.51.100.%d", idx+10))
			r.Body.Close()
			if r.StatusCode == http.StatusOK {
				submitOK.Add(1)
			} else if r.StatusCode == http.StatusTooManyRequests {
				submit429.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if submitOK.Load() != joinMaxPendingPerLink || submit429.Load() != 7 {
		t.Fatalf("concurrent submit: ok=%d 429=%d, want 3 / 7", submitOK.Load(), submit429.Load())
	}

	// 2) Concurrent decideJoin approve on the same request: exactly 1 succeeds and exactly 1 device is added.
	_, list := listJoinRequests(t, ts.URL, approver)
	reqID := list[0]["id"]
	session := list[0]["session"]
	srv.mu.Lock()
	devsBefore := len(srv.devices)
	srv.mu.Unlock()

	var decOK atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if decideJoinReq(t, ts.URL, approver, reqID, "approve", kp.PublicBase64()) == http.StatusOK {
				decOK.Add(1)
			}
		}()
	}
	wg.Wait()
	srv.mu.Lock()
	devsAfter := len(srv.devices)
	srv.mu.Unlock()
	if decOK.Load() != 1 || devsAfter-devsBefore != 1 {
		t.Fatalf("concurrent decide: ok=%d newDevices=%d, want 1 / 1", decOK.Load(), devsAfter-devsBefore)
	}

	// 3) Concurrent pollJoin on approved session: exactly 1 receives approved+envelope, others expired.
	var pollApproved, pollExpired atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, st, env := pollJoinReq(t, ts.URL, session)
			if st == "approved" && env != "" {
				pollApproved.Add(1)
			} else if st == "expired" && env == "" {
				pollExpired.Add(1)
			}
		}()
	}
	wg.Wait()
	if pollApproved.Load() != 1 || pollExpired.Load() != 15 {
		t.Fatalf("concurrent poll: approved=%d expired=%d, want 1 / 15", pollApproved.Load(), pollExpired.Load())
	}
}

func TestBrokerJoinRateLimitsProxyAndPersistence(t *testing.T) {
	t.Run("default TrustProxyHeader ignores spoofed XFF and invalid join_id hits per-IP 429", func(t *testing.T) {
		srv, ts, _, _, approver := newJoinTestServerWithConfig(t, "", "")
		_, joinID := createJoinLink(t, ts.URL, approver, false)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()

		// Send 10 invalid join_id probes with rotating spoofed XFF headers: since TrustProxyHeader=="",
		// all 10 count against loopback RemoteAddr and the 11th must return 429!
		for i := 0; i < joinMaxPerIPPerHour; i++ {
			r := submitJoinReq(t, ts.URL, "INVALIDJOINID0000000000000", fmt.Sprintf("session-probe-%010d", i), kp.PublicBase64(), "probe", fmt.Sprintf("10.0.0.%d", i+1))
			r.Body.Close()
			if r.StatusCode != http.StatusForbidden {
				t.Fatalf("probe %d status=%d, want 403", i, r.StatusCode)
			}
		}
		r11 := submitJoinReq(t, ts.URL, joinID, "session-probe-blocked-001", kp.PublicBase64(), "probe", "10.0.0.99")
		r11.Body.Close()
		if r11.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("11th request from same IP status=%d, want 429", r11.StatusCode)
		}
		srv.join.mu.Lock()
		ipKeyCount := len(srv.join.ipRateHits)
		srv.join.mu.Unlock()
		if ipKeyCount != 1 {
			t.Fatalf("spoofed XFF should not create extra ipRateHits keys, got %d", ipKeyCount)
		}
	})

	t.Run("per-link hourly 10 limit and 429 never writes empty ipRateHits keys", func(t *testing.T) {
		srv, ts, _, _, approver := newJoinTestServer(t)
		_, joinID := createJoinLink(t, ts.URL, approver, false)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()

		// Submit and deny 10 requests from distinct IPs to hit per-link 10/hr while keeping pending < 3.
		for i := 0; i < joinMaxPerLinkPerHour; i++ {
			r := submitJoinReq(t, ts.URL, joinID, fmt.Sprintf("session-link-hr-%08d", i), kp.PublicBase64(), "n", fmt.Sprintf("198.51.100.%d", i+1))
			r.Body.Close()
			if r.StatusCode != http.StatusOK {
				t.Fatalf("link req %d status=%d, want 200", i, r.StatusCode)
			}
			_, list := listJoinRequests(t, ts.URL, approver)
			if len(list) > 0 {
				decideJoinReq(t, ts.URL, approver, list[0]["id"], "deny", "")
			}
		}
		// 5 more requests from brand-new IPs must get 429 AND must NOT insert empty keys in ipRateHits.
		for i := 0; i < 5; i++ {
			r := submitJoinReq(t, ts.URL, joinID, fmt.Sprintf("session-link-429-%07d", i), kp.PublicBase64(), "n", fmt.Sprintf("203.0.113.%d", i+50))
			r.Body.Close()
			if r.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("over-limit link req %d status=%d, want 429", i, r.StatusCode)
			}
		}
		srv.join.mu.Lock()
		for ip, hits := range srv.join.ipRateHits {
			if len(hits) == 0 {
				t.Fatalf("429 leaked empty ipRateHits key for %q", ip)
			}
		}
		if len(srv.join.ipRateHits) != joinMaxPerLinkPerHour {
			t.Fatalf("ipRateHits size = %d, want %d (no empty keys from 429)", len(srv.join.ipRateHits), joinMaxPerLinkPerHour)
		}
		srv.join.mu.Unlock()
	})

	t.Run("JoinLinksFile persists hashed join links across server restart without plaintext", func(t *testing.T) {
		dir := t.TempDir()
		linksFile := filepath.Join(dir, "join-links.json")
		_, ts1, _, _, approver := newJoinTestServerWithConfig(t, "X-Forwarded-For", linksFile)
		st, joinID := createJoinLink(t, ts1.URL, approver, false)
		if st != http.StatusOK {
			t.Fatalf("create link status=%d", st)
		}
		raw, err := os.ReadFile(linksFile)
		if err != nil {
			t.Fatalf("read join-links file: %v", err)
		}
		if strings.Contains(string(raw), joinID) {
			t.Fatal("join-links.json leaked plaintext join_id")
		}
		if !strings.Contains(string(raw), hashJoinID(joinID)) {
			t.Fatal("join-links.json missing hashed join_id")
		}

		// Restart a fresh Server pointing at the same JoinLinksFile.
		_, ts2, _, _, _ := newJoinTestServerWithConfig(t, "X-Forwarded-For", linksFile)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()
		r := submitJoinReq(t, ts2.URL, joinID, "session-after-restart-01", kp.PublicBase64(), "restarted", "198.51.100.77")
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("join after server restart status=%d, want 200", r.StatusCode)
		}
	})
}

func TestBrokerJoinRateTableFullProtectsBlockedIPAndMultiLineXFF(t *testing.T) {
	t.Run("full IP table fails closed for new IPs and never unblocks a blocked IP", func(t *testing.T) {
		srv, ts, _, _, approver := newJoinTestServer(t)
		_, joinID := createJoinLink(t, ts.URL, approver, false)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()

		const blockedIP = "203.0.113.1"
		var nowMu sync.Mutex
		curNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		srv.join.nowFn = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return curNow
		}

		// 1) Exhaust hourly quota for blockedIP.
		for i := 0; i < joinMaxPerIPPerHour; i++ {
			r := submitJoinReq(t, ts.URL, "INVALIDJOINID0000000000000", fmt.Sprintf("sess-block-%08d", i), kp.PublicBase64(), "b", blockedIP)
			r.Body.Close()
			if r.StatusCode != http.StatusForbidden {
				t.Fatalf("probe %d status=%d, want 403", i, r.StatusCode)
			}
		}
		rBlocked := submitJoinReq(t, ts.URL, joinID, "sess-blocked-check-01", kp.PublicBase64(), "b", blockedIP)
		rBlocked.Body.Close()
		if rBlocked.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("blockedIP before flood status=%d, want 429", rBlocked.StatusCode)
		}

		// 2) Pre-fill table to maxTrackedJoinIPs with active entries, then flood with brand-new IPs.
		srv.join.mu.Lock()
		for i := 1; len(srv.join.ipRateHits) < maxTrackedJoinIPs; i++ {
			srv.join.ipRateHits[fmt.Sprintf("2001:db8::%x", i)] = []time.Time{curNow}
		}
		srv.join.mu.Unlock()

		for i := 0; i < 5; i++ {
			rFlood := submitJoinReq(t, ts.URL, "INVALIDJOINID0000000000000", fmt.Sprintf("sess-flood-%08d", i), kp.PublicBase64(), "f", fmt.Sprintf("2001:db8:ffff::%x", i+1))
			rFlood.Body.Close()
			if rFlood.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("flood new IP %d when table full status=%d, want 429 fail-closed", i, rFlood.StatusCode)
			}
		}

		// 3) Blocked IP MUST remain blocked (never evicted by flood).
		rStillBlocked := submitJoinReq(t, ts.URL, joinID, "sess-blocked-after-01", kp.PublicBase64(), "b", blockedIP)
		rStillBlocked.Body.Close()
		if rStillBlocked.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("blockedIP after flood status=%d, want 429", rStillBlocked.StatusCode)
		}

		// 4) After 1-hour window passes, expired entries sweep cleanly and new IP succeeds.
		nowMu.Lock()
		curNow = curNow.Add(joinRateWindow + time.Minute)
		nowMu.Unlock()
		rRecovered := submitJoinReq(t, ts.URL, joinID, "sess-after-window-01", kp.PublicBase64(), "ok", "2001:db8:abcd::1")
		rRecovered.Body.Close()
		if rRecovered.StatusCode != http.StatusOK {
			t.Fatalf("new IP after window expiry status=%d, want 200", rRecovered.StatusCode)
		}
	})

	t.Run("multi-line XFF takes rightmost hop and untrusted RemoteAddr/empty CIDRs ignore XFF", func(t *testing.T) {
		// 1) Empty TrustProxyCIDRs ignores XFF even if TrustProxyHeader is set.
		srvNoCIDR, err := NewServer(ServerConfig{
			PairingToken:     "pairing-token",
			Store:            NewMapStore(map[string][]byte{}),
			TrustProxyHeader: "X-Forwarded-For",
		})
		if err != nil {
			t.Fatal(err)
		}
		req1 := httptest.NewRequest(http.MethodPost, "/v1/pair/join", nil)
		req1.RemoteAddr = "127.0.0.1:12345"
		req1.Header.Add("X-Forwarded-For", "10.0.0.1")
		req1.Header.Add("X-Forwarded-For", "203.0.113.10")
		if got := srvNoCIDR.clientIP(req1); got != "127.0.0.1" {
			t.Fatalf("empty TrustProxyCIDRs clientIP = %q, want 127.0.0.1", got)
		}

		// 2) Configured TrustProxyCIDRs trusts multi-line XFF ONLY from trusted proxy CIDR.
		srvTrusted, err := NewServer(ServerConfig{
			PairingToken:     "pairing-token",
			Store:            NewMapStore(map[string][]byte{}),
			TrustProxyHeader: "X-Forwarded-For",
			TrustProxyCIDRs:  []string{"127.0.0.1/32", "10.10.0.0/16"},
		})
		if err != nil {
			t.Fatal(err)
		}
		reqMulti := httptest.NewRequest(http.MethodPost, "/v1/pair/join", nil)
		reqMulti.RemoteAddr = "127.0.0.1:12345"
		reqMulti.Header.Add("X-Forwarded-For", "10.0.0.1")
		reqMulti.Header.Add("X-Forwarded-For", "192.0.2.5, 203.0.113.10")
		if got := srvTrusted.clientIP(reqMulti); got != "203.0.113.10" {
			t.Fatalf("multi-line XFF from trusted proxy = %q, want 203.0.113.10", got)
		}

		// 3) Request directly from untrusted RemoteAddr ignores forged multi-line XFF.
		reqUntrusted := httptest.NewRequest(http.MethodPost, "/v1/pair/join", nil)
		reqUntrusted.RemoteAddr = "198.51.100.77:54321"
		reqUntrusted.Header.Add("X-Forwarded-For", "10.0.0.1")
		reqUntrusted.Header.Add("X-Forwarded-For", "203.0.113.10")
		if got := srvTrusted.clientIP(reqUntrusted); got != "198.51.100.77" {
			t.Fatalf("XFF from untrusted RemoteAddr = %q, want 198.51.100.77", got)
		}

		// 4) Invalid CIDR rejected at NewServer.
		if _, err := NewServer(ServerConfig{
			PairingToken:    "pairing-token",
			Store:           NewMapStore(map[string][]byte{}),
			TrustProxyCIDRs: []string{"not-a-cidr"},
		}); err == nil {
			t.Fatal("expected NewServer to reject invalid TrustProxyCIDRs")
		}
	})
}

func TestBrokerG2AndG6HTTPJoinParityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "internal", "protocol", "testdata", "http_join_parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name              string `json:"name"`
			Method            string `json:"method"`
			Path              string `json:"path"`
			Auth              string `json:"auth"`
			Body              string `json:"body"`
			ExpectStatus      int    `json:"expect_status"`
			ExpectBrokerNonce bool   `json:"expect_broker_nonce"`
			ExpectListedName  string `json:"expect_listed_name"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}

	_, ts, _, _, approver := newJoinTestServer(t)
	code, joinID := createJoinLink(t, ts.URL, approver, false)
	if code != http.StatusOK || joinID == "" {
		t.Fatalf("createJoinLink status=%d id=%q", code, joinID)
	}
	kp, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer kp.Clear()
	pub := kp.PublicBase64()

	// Seed one pending join request for decision cases.
	seedResp := submitJoinReq(t, ts.URL, joinID, "sess-parity-seed-000", pub, "seed-host", "203.0.113.50")
	var seedOut struct {
		BrokerNonce string `json:"broker_nonce"`
	}
	_ = json.NewDecoder(seedResp.Body).Decode(&seedOut)
	seedResp.Body.Close()
	if seedResp.StatusCode != http.StatusOK || len(seedOut.BrokerNonce) != 32 {
		t.Fatalf("seed join status=%d broker_nonce=%q", seedResp.StatusCode, seedOut.BrokerNonce)
	}
	_, seededList := listJoinRequests(t, ts.URL, approver)
	if len(seededList) != 1 || seededList[0]["broker_nonce"] != seedOut.BrokerNonce {
		t.Fatalf("seeded list mismatch: %+v vs nonce %q", seededList, seedOut.BrokerNonce)
	}
	reqID := seededList[0]["id"]
	seenNonces := map[string]bool{seedOut.BrokerNonce: true}

	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			path := strings.ReplaceAll(tc.Path, "__REQ_ID__", reqID)
			bodyStr := strings.ReplaceAll(tc.Body, "__JOIN_ID__", joinID)
			bodyStr = strings.ReplaceAll(bodyStr, "__PUB__", pub)
			req, _ := http.NewRequest(tc.Method, ts.URL+path, strings.NewReader(bodyStr))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Forwarded-For", "203.0.113.55")
			if tc.Auth == "approver" {
				req.Header.Set("Authorization", "Bearer "+approver)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			respBytes, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.ExpectStatus {
				t.Fatalf("%s status=%d, want %d (body=%s)", tc.Name, resp.StatusCode, tc.ExpectStatus, string(respBytes))
			}
			if tc.ExpectBrokerNonce {
				var out struct {
					BrokerNonce string `json:"broker_nonce"`
				}
				if err := json.Unmarshal(respBytes, &out); err != nil {
					t.Fatal(err)
				}
				if len(out.BrokerNonce) != 32 {
					t.Fatalf("expected 32-char hex broker_nonce, got %q", out.BrokerNonce)
				}
				if seenNonces[out.BrokerNonce] {
					t.Fatalf("duplicate broker_nonce %q", out.BrokerNonce)
				}
				seenNonces[out.BrokerNonce] = true
				_, curList := listJoinRequests(t, ts.URL, approver)
				found := false
				for _, item := range curList {
					if item["broker_nonce"] == out.BrokerNonce {
						found = true
						if !utf8.ValidString(item["name"]) {
							t.Fatalf("listed name invalid UTF-8: %q", item["name"])
						}
						if tc.ExpectListedName != "" && item["name"] != tc.ExpectListedName {
							t.Fatalf("listed name = %q, want %q", item["name"], tc.ExpectListedName)
						}
					}
				}
				if !found {
					t.Fatalf("listed join requests missing broker_nonce %q: %+v", out.BrokerNonce, curList)
				}
			}
		})
	}
}

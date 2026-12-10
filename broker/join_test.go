package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
)

func newJoinTestServer(t *testing.T) (*Server, *httptest.Server, *chanNotifier, string) {
	t.Helper()
	notifier := &chanNotifier{ch: make(chan Notification, 32)}
	srv, err := NewServer(ServerConfig{
		PairingToken:     "pairing-token",
		AdminToken:       "admin-token",
		Store:            NewMapStore(map[string][]byte{}),
		Notifier:         notifier,
		MaxTTL:           time.Minute,
		TrustProxyHeader: "X-Forwarded-For",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	pairReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/pair", bytes.NewBufferString(`{"name":"phone"}`))
	pairReq.Header.Set("Authorization", "Bearer pairing-token")
	resp, err := http.DefaultClient.Do(pairReq)
	if err != nil {
		t.Fatal(err)
	}
	var paired struct {
		DeviceToken string `json:"device_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&paired)
	resp.Body.Close()
	if paired.DeviceToken == "" {
		t.Fatal("failed to pair approver")
	}
	return srv, ts, notifier, paired.DeviceToken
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

func submitJoinReq(t *testing.T, baseURL, joinID, session, pub, name, ip string) *http.Response {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{
		"join_id": joinID,
		"session": session,
		"pub":     pub,
		"name":    name,
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/pair/join", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestBrokerJoinFlowParityCases(t *testing.T) {
	t.Run("approve flow and read-once grant burn", func(t *testing.T) {
		_, ts, notifier, approver := newJoinTestServer(t)
		status, joinID := createJoinLink(t, ts.URL, approver, false)
		if status != http.StatusOK || len(joinID) != joinIDLength {
			t.Fatalf("create join-link status=%d id=%q", status, joinID)
		}

		kp, err := boxpayload.Generate()
		if err != nil {
			t.Fatal(err)
		}
		defer kp.Clear()
		session := "session-approve-0000000001"

		resp := submitJoinReq(t, ts.URL, joinID, session, kp.PublicBase64(), "dev@example-vps", "203.0.113.10")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("submit join status=%d", resp.StatusCode)
		}

		// Verify join push notification carries kind=join and no sig.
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
			t.Fatal("missing join notification")
		}

		// Approver lists join requests.
		listReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/device/join-requests", nil)
		listReq.Header.Set("Authorization", "Bearer "+approver)
		listResp, err := http.DefaultClient.Do(listReq)
		if err != nil {
			t.Fatal(err)
		}
		var reqs []struct {
			ID       string `json:"id"`
			Session  string `json:"session"`
			Pub      string `json:"pub"`
			Name     string `json:"name"`
			RemoteIP string `json:"remote_ip"`
		}
		_ = json.NewDecoder(listResp.Body).Decode(&reqs)
		listResp.Body.Close()
		if len(reqs) != 1 || reqs[0].Session != session || reqs[0].RemoteIP != "203.0.113.10" {
			t.Fatalf("unexpected join requests: %+v", reqs)
		}

		// Approver approves with wrong pub -> rejected.
		wrongBody, _ := json.Marshal(map[string]string{"decision": "approve", "pub": "wrong-pub"})
		wrongReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/join-requests/"+reqs[0].ID, bytes.NewReader(wrongBody))
		wrongReq.Header.Set("Authorization", "Bearer "+approver)
		wrongResp, _ := http.DefaultClient.Do(wrongReq)
		wrongResp.Body.Close()
		if wrongResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("mismatched pub status=%d, want 400", wrongResp.StatusCode)
		}

		// Approver approves with matching pub -> 200.
		okBody, _ := json.Marshal(map[string]string{"decision": "approve", "pub": kp.PublicBase64()})
		okReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/join-requests/"+reqs[0].ID, bytes.NewReader(okBody))
		okReq.Header.Set("Authorization", "Bearer "+approver)
		okResp, _ := http.DefaultClient.Do(okReq)
		okResp.Body.Close()
		if okResp.StatusCode != http.StatusOK {
			t.Fatalf("approve status=%d, want 200", okResp.StatusCode)
		}

		// First poll returns sealed grant; second poll sees expired (read-once burn).
		poll1, err := http.Get(ts.URL + "/v1/pair/join/" + session)
		if err != nil {
			t.Fatal(err)
		}
		var out1 struct {
			Status   string `json:"status"`
			Envelope string `json:"envelope"`
		}
		_ = json.NewDecoder(poll1.Body).Decode(&out1)
		poll1.Body.Close()
		if out1.Status != "approved" || out1.Envelope == "" {
			t.Fatalf("poll1 = %+v", out1)
		}
		plain, err := boxpayload.Open(kp, session, out1.Envelope)
		if err != nil {
			t.Fatalf("boxpayload.Open: %v", err)
		}
		var grant struct {
			DeviceToken string `json:"device_token"`
			Role        string `json:"role"`
			Name        string `json:"name"`
		}
		if err := json.Unmarshal(plain, &grant); err != nil || grant.DeviceToken == "" || grant.Role != "requester" {
			t.Fatalf("invalid grant: %+v err=%v", grant, err)
		}

		poll2, err := http.Get(ts.URL + "/v1/pair/join/" + session)
		if err != nil {
			t.Fatal(err)
		}
		var out2 struct {
			Status   string `json:"status"`
			Envelope string `json:"envelope"`
		}
		_ = json.NewDecoder(poll2.Body).Decode(&out2)
		poll2.Body.Close()
		if out2.Status != "expired" || out2.Envelope != "" {
			t.Fatalf("second poll should burn grant, got %+v", out2)
		}
	})

	t.Run("deny and expire", func(t *testing.T) {
		srv, ts, _, approver := newJoinTestServer(t)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		srv.join.nowFn = func() time.Time { return now }

		_, joinID := createJoinLink(t, ts.URL, approver, false)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()

		// Deny path
		sDeny := "session-deny-000000000001"
		r1 := submitJoinReq(t, ts.URL, joinID, sDeny, kp.PublicBase64(), "node-a", "198.51.100.1")
		r1.Body.Close()
		listReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/device/join-requests", nil)
		listReq.Header.Set("Authorization", "Bearer "+approver)
		listResp, _ := http.DefaultClient.Do(listReq)
		var reqs []struct{ ID string `json:"id"` }
		_ = json.NewDecoder(listResp.Body).Decode(&reqs)
		listResp.Body.Close()

		denyReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/join-requests/"+reqs[0].ID, bytes.NewBufferString(`{"decision":"deny"}`))
		denyReq.Header.Set("Authorization", "Bearer "+approver)
		denyResp, _ := http.DefaultClient.Do(denyReq)
		denyResp.Body.Close()
		if denyResp.StatusCode != http.StatusOK {
			t.Fatalf("deny status=%d", denyResp.StatusCode)
		}
		pDeny, _ := http.Get(ts.URL + "/v1/pair/join/" + sDeny)
		var dOut struct{ Status string `json:"status"` }
		_ = json.NewDecoder(pDeny.Body).Decode(&dOut)
		pDeny.Body.Close()
		if dOut.Status != "denied" {
			t.Fatalf("denied poll status=%q", dOut.Status)
		}

		// Expire path
		sExp := "session-exp-0000000000002"
		r2 := submitJoinReq(t, ts.URL, joinID, sExp, kp.PublicBase64(), "node-b", "198.51.100.2")
		r2.Body.Close()
		now = now.Add(joinRequestTTL + time.Second)
		pExp, _ := http.Get(ts.URL + "/v1/pair/join/" + sExp)
		var eOut struct{ Status string `json:"status"` }
		_ = json.NewDecoder(pExp.Body).Decode(&eOut)
		pExp.Body.Close()
		if eOut.Status != "expired" {
			t.Fatalf("expired poll status=%q", eOut.Status)
		}
	})

	t.Run("rate limit 429 and rotation invalidates old link", func(t *testing.T) {
		_, ts, notifier, approver := newJoinTestServer(t)
		_, oldID := createJoinLink(t, ts.URL, approver, false)
		kp, _ := boxpayload.Generate()
		defer kp.Clear()

		// 3 active pending succeed; 4th returns 429 and does NOT push.
		for i := range joinMaxPendingPerLink {
			r := submitJoinReq(t, ts.URL, oldID, fmt.Sprintf("session-rate-pending-%02d", i), kp.PublicBase64(), "host", fmt.Sprintf("198.51.100.%d", i+10))
			r.Body.Close()
			if r.StatusCode != http.StatusOK {
				t.Fatalf("pending #%d status=%d", i, r.StatusCode)
			}
			<-notifier.ch
		}
		r4 := submitJoinReq(t, ts.URL, oldID, "session-rate-pending-04", kp.PublicBase64(), "host", "198.51.100.99")
		r4.Body.Close()
		if r4.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("4th pending status=%d, want 429", r4.StatusCode)
		}
		select {
		case n := <-notifier.ch:
			t.Fatalf("rate-limited request must not push: %+v", n)
		case <-time.After(100 * time.Millisecond):
		}

		// Rotate invalidates oldID; newID works.
		st, newID := createJoinLink(t, ts.URL, approver, true)
		if st != http.StatusOK || newID == "" || newID == oldID {
			t.Fatalf("rotate failed: status=%d newID=%q", st, newID)
		}
		rOld := submitJoinReq(t, ts.URL, oldID, "session-after-rotate-old", kp.PublicBase64(), "host", "203.0.113.50")
		rOld.Body.Close()
		if rOld.StatusCode != http.StatusForbidden {
			t.Fatalf("old join link status=%d, want 403", rOld.StatusCode)
		}
		rNew := submitJoinReq(t, ts.URL, newID, "session-after-rotate-new", kp.PublicBase64(), "host", "203.0.113.51")
		rNew.Body.Close()
		if rNew.StatusCode != http.StatusOK {
			t.Fatalf("new join link status=%d, want 200", rNew.StatusCode)
		}
	})
}

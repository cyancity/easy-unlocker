package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type recordingAudit struct {
	mu     sync.Mutex
	events []AuditEvent
}

func (a *recordingAudit) Record(e AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
	return nil
}

func (a *recordingAudit) snapshot() []AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AuditEvent(nil), a.events...)
}

type chanNotifier struct {
	ch chan Notification
}

func (n *chanNotifier) Notify(_ context.Context, note Notification) error {
	n.ch <- note
	return nil
}

func TestBrokerBundlePendingViewNoDirectSigAndAudit(t *testing.T) {
	notifier := &chanNotifier{ch: make(chan Notification, 4)}
	audit := &recordingAudit{}
	srv, err := NewServer(ServerConfig{
		PairingToken: "pairing-token",
		AdminToken:   "admin-token",
		Store:        NewMapStore(map[string][]byte{}),
		Notifier:     notifier,
		Audit:        audit,
		MaxTTL:       time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Register an approver device so we can poll /v1/device/pending and approve via device token.
	pairReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/pair", bytes.NewBufferString(`{"name":"phone"}`))
	pairReq.Header.Set("Authorization", "Bearer pairing-token")
	pairResp, err := http.DefaultClient.Do(pairReq)
	if err != nil {
		t.Fatal(err)
	}
	var paired struct {
		DeviceToken string `json:"device_token"`
	}
	_ = json.NewDecoder(pairResp.Body).Decode(&paired)
	pairResp.Body.Close()
	if paired.DeviceToken == "" {
		t.Fatal("failed to pair approver")
	}

	keyPair, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer keyPair.Clear()

	reqBody, _ := json.Marshal(protocol.Request{
		Item:          protocol.ReservedBundleItem,
		Mode:          protocol.ModeWrite,
		Purpose:       "deploy batch",
		TTL:           30,
		Delivery:      protocol.DeliveryEphemeral,
		Requester:     "agent@example-host",
		SealPublicKey: keyPair.PublicBase64(),
		LeaseTTL:      7200,
		Items: []protocol.BundleItem{
			{Env: "OPENAI_API_KEY", Item: "openai", Field: protocol.FieldPassword},
			{Env: "CF_TOKEN", Item: "cf-token", Field: protocol.FieldNote},
		},
	})

	respCh := make(chan protocol.Response, 1)
	go func() {
		httpReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/request", bytes.NewReader(reqBody))
		httpReq.Header.Set("Authorization", "Bearer pairing-token")
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(httpReq)
		if err != nil {
			respCh <- protocol.Response{Status: "err", Message: err.Error()}
			return
		}
		defer resp.Body.Close()
		var out protocol.Response
		_ = json.NewDecoder(resp.Body).Decode(&out)
		respCh <- out
	}()

	var note Notification
	select {
	case note = <-notifier.ch:
	case <-time.After(5 * time.Second):
		t.Fatal("expected notification for #bundle request")
	}
	if note.ApproveSig != "" {
		t.Fatalf("bundle notification must not carry approve_sig, got %q", note.ApproveSig)
	}

	// Verify /v1/device/pending includes items and lease_ttl.
	pendReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/device/pending", nil)
	pendReq.Header.Set("Authorization", "Bearer "+paired.DeviceToken)
	pendResp, err := http.DefaultClient.Do(pendReq)
	if err != nil {
		t.Fatal(err)
	}
	var views []PendingView
	_ = json.NewDecoder(pendResp.Body).Decode(&views)
	pendResp.Body.Close()
	if len(views) != 1 || views[0].RequestID != note.RequestID {
		t.Fatalf("unexpected pending views: %+v", views)
	}
	if views[0].LeaseTTL != 7200 || len(views[0].Items) != 2 || views[0].Items[0].Env != "OPENAI_API_KEY" || views[0].Items[1].Field != protocol.FieldNote {
		t.Fatalf("pending view missing bundle fields: %+v", views[0])
	}

	// Direct notification approval via forged or computed sig must be rejected.
	forgedSig := srv.decisionSignature(note.RequestID, "approve")
	pub, _ := boxpayload.ParsePublic(keyPair.PublicBase64())
	bundleBytes, _ := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items:    []protocol.BundlePayloadItem{{Env: "OPENAI_API_KEY", Item: "openai", Value: "val-1"}},
		LeaseTTL: 7200,
	})
	envelope, _ := boxpayload.Seal(pub, note.RequestID, bundleBytes)

	sigDecBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Sig: forgedSig, Payload: envelope})
	sigResp, err := http.Post(ts.URL+"/v1/decision/"+note.RequestID, "application/json", bytes.NewReader(sigDecBody))
	if err != nil {
		t.Fatal(err)
	}
	sigResp.Body.Close()
	if sigResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bundle approve via sig status = %d, want 403", sigResp.StatusCode)
	}

	// Approving via approver device token + v2 payload succeeds.
	devDecBody, _ := json.Marshal(protocol.Decision{Decision: "approve", Payload: envelope})
	devDecReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, bytes.NewReader(devDecBody))
	devDecReq.Header.Set("Authorization", "Bearer "+paired.DeviceToken)
	devDecReq.Header.Set("Content-Type", "application/json")
	devDecResp, err := http.DefaultClient.Do(devDecReq)
	if err != nil {
		t.Fatal(err)
	}
	devDecResp.Body.Close()
	if devDecResp.StatusCode != http.StatusOK {
		t.Fatalf("bundle approve via approver device status = %d, want 200", devDecResp.StatusCode)
	}

	finalResp := <-respCh
	if finalResp.Status != protocol.StatusApproved || finalResp.Payload != envelope {
		t.Fatalf("unexpected final response: %+v", finalResp)
	}

	// Verify audit trail recorded item_count=2 and lease_ttl=7200.
	foundCreated := false
	for _, ev := range audit.snapshot() {
		if ev.Event == "request_created" && ev.RequestID == note.RequestID {
			if ev.ItemCount != 2 || ev.LeaseTTL != 7200 {
				t.Fatalf("audit event missing bundle metadata: %+v", ev)
			}
			foundCreated = true
		}
	}
	if !foundCreated {
		t.Fatal("missing request_created audit event")
	}
}

func TestBrokerRejectsInvalidBundleAndLeaseRequests(t *testing.T) {
	srv, err := NewServer(ServerConfig{
		PairingToken: "pairing-token",
		Store:        NewMapStore(map[string][]byte{}),
		MaxTTL:       time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	badPayloads := []string{
		`{"item":"#bundle","mode":"write","purpose":"x","ttl":10,"delivery":"ephemeral","seal_public_key":"abc"}`,
		`{"item":" #bundle ","mode":"write","purpose":"x","ttl":10}`,
		`{"item":" #bundle ","mode":"write","purpose":"x","ttl":10,"delivery":"ephemeral","seal_public_key":"abc","items":[{"env":"A","item":"a"}]}`,
		`{"item":"#BUNDLE","mode":"write","purpose":"x","ttl":10,"delivery":"ephemeral","seal_public_key":"abc","items":[{"env":"A","item":"a"}]}`,
		`{"item":" #items ","mode":"write","purpose":"x","ttl":10}`,
		`{"item":"normal","mode":"write","purpose":"x","ttl":10,"items":[{"env":"A","item":"a"}]}`,
		`{"item":"normal","mode":"write","purpose":"x","ttl":10,"lease_ttl":28801}`,
		`{"item":"#bundle","mode":"write","purpose":"x","ttl":10,"delivery":"file","seal_public_key":"abc","items":[{"env":"A","item":"a"}]}`,
	}
	for _, payload := range badPayloads {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/request", bytes.NewBufferString(payload))
		req.Header.Set("Authorization", "Bearer pairing-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("payload %s status=%d, want 400", payload, resp.StatusCode)
		}
	}
}

func TestBrokerG1PendingOrderStable(t *testing.T) {
	notifier := &chanNotifier{ch: make(chan Notification, 8)}
	srv, err := NewServer(ServerConfig{
		PairingToken: "pairing-token",
		Store:        NewMapStore(map[string][]byte{}),
		Notifier:     notifier,
		MaxTTL:       time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer srv.ClosePending()

	pairReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/device/pair", bytes.NewBufferString(`{"name":"phone"}`))
	pairReq.Header.Set("Authorization", "Bearer pairing-token")
	pairResp, err := http.DefaultClient.Do(pairReq)
	if err != nil {
		t.Fatal(err)
	}
	var paired struct {
		DeviceToken string `json:"device_token"`
	}
	_ = json.NewDecoder(pairResp.Body).Decode(&paired)
	pairResp.Body.Close()

	kp, _ := boxpayload.Generate()
	defer kp.Clear()
	send := func(envName string) {
		body, _ := json.Marshal(protocol.Request{
			Item: protocol.ReservedBundleItem, Mode: protocol.ModeWrite, Purpose: "p", TTL: 30,
			Delivery: protocol.DeliveryEphemeral, Requester: "agent", SealPublicKey: kp.PublicBase64(),
			Items: []protocol.BundleItem{{Env: envName, Item: strings.ToLower(envName)}},
		})
		go func() {
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/request", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer pairing-token")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}
	send("A_FIRST")
	<-notifier.ch
	time.Sleep(15 * time.Millisecond)
	send("B_SECOND")
	<-notifier.ch

	for i := 0; i < 40; i++ {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/device/pending", nil)
		req.Header.Set("Authorization", "Bearer "+paired.DeviceToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var views []PendingView
		_ = json.NewDecoder(resp.Body).Decode(&views)
		resp.Body.Close()
		if len(views) != 2 || views[0].Items[0].Env != "A_FIRST" || views[1].Items[0].Env != "B_SECOND" {
			t.Fatalf("poll %d unstable order: %+v", i, views)
		}
	}
}

func TestBrokerG6HTTPRequestParityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "internal", "protocol", "testdata", "request_parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		MaxTTL int `json:"max_ttl"`
		Cases  []struct {
			Name     string          `json:"name"`
			Body     json.RawMessage `json:"body"`
			ExpectOK bool            `json:"expect_ok"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	notifier := &chanNotifier{ch: make(chan Notification, 64)}
	srv, err := NewServer(ServerConfig{
		PairingToken: "pairing-token",
		Store:        NewMapStore(map[string][]byte{}),
		Notifier:     notifier,
		MaxTTL:       time.Duration(fixture.MaxTTL) * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer srv.ClosePending()

	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/request", bytes.NewReader(tc.Body))
			req.Header.Set("Authorization", "Bearer pairing-token")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if tc.ExpectOK {
				// Accepted requests block waiting for decision until context cancels or notifier fires.
				if err == nil {
					resp.Body.Close()
					t.Fatalf("expected request %s to be accepted (waiting), got immediate HTTP %d", tc.Name, resp.StatusCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected HTTP 400 for rejected case %s, got transport err %v", tc.Name, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("rejected case %s status = %d, want 400", tc.Name, resp.StatusCode)
			}
		})
	}
}

package broker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func testPutRequest(sealPublicKey string) protocol.Request {
	return protocol.Request{
		Item:          "android-google-services",
		Mode:          protocol.ModePut,
		Purpose:       "store Firebase config",
		TTL:           30,
		Delivery:      protocol.DeliveryEphemeral,
		SealPublicKey: sealPublicKey,
		RequestKey:    "0123456789abcdef",
		PutPayload:    "v2.opaque-intake-ciphertext",
	}
}

func TestPutPendingDisablesDirectSigAndReturnsSealedReceipt(t *testing.T) {
	_, ts, notifier, _ := newLeaseTestServer(t, "")
	approver := pairTenantApprover(t, ts.URL, "phone-put", "tenant-put")
	requester, deviceID := claimTenantRequester(t, ts.URL, approver, "put-requester")
	if deviceID == "" {
		t.Fatal("requester device id is required")
	}
	kp, _ := boxpayload.Generate()
	defer kp.Clear()

	cancel, responses := startAsyncRequest(t, ts.URL, requester, testPutRequest(kp.PublicBase64()))
	defer cancel()
	note := waitNote(t, notifier)
	if note.ApproveSig != "" {
		t.Fatalf("put notification must not carry approve sig, got %q", note.ApproveSig)
	}
	if note.DenySig == "" {
		t.Fatal("put notification must still carry deny sig")
	}

	code, raw := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/device/pending", approver, nil)
	if code != http.StatusOK {
		t.Fatalf("pending status=%d body=%s", code, raw)
	}
	var views []PendingView
	if err := json.Unmarshal(raw, &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 {
		t.Fatalf("pending views=%+v", views)
	}
	view := views[0]
	if view.Mode != protocol.ModePut || view.PutPayload != "v2.opaque-intake-ciphertext" || view.RequestKey != "0123456789abcdef" {
		t.Fatalf("put pending view missing opaque payload/binding key: %+v", view)
	}

	// 覆盖/新增的区别只在密封 payload 里，Broker 无法判断；即伪造 sig 也绝不能直达批准。
	code, _ = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, "", map[string]string{
		"decision": "approve", "sig": "forged-direct-approval", "payload": "v2.receipt",
	})
	if code != http.StatusForbidden {
		t.Fatalf("put direct sig approve status=%d, want 403", code)
	}

	code, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approver, map[string]string{
		"decision": "approve", "payload": "v2.sealed-put-receipt",
	})
	if code != http.StatusOK {
		t.Fatalf("put approve status=%d body=%s", code, raw)
	}
	final := <-responses
	if final.Status != protocol.StatusApproved || final.Mode != protocol.ModePut || final.Payload != "v2.sealed-put-receipt" {
		t.Fatalf("unexpected put response: %+v", final)
	}
	if strings.Contains(final.Payload, "google-services") || strings.Contains(final.Payload, "value") {
		t.Fatalf("put receipt must stay opaque and metadata-only: %+v", final)
	}
}

func TestPutRejectsLeaseRequestAndDecisionGrants(t *testing.T) {
	leaseFile := t.TempDir() + "/leases.json"
	srv, ts, notifier, _ := newLeaseTestServer(t, leaseFile)
	approver := pairTenantApprover(t, ts.URL, "phone-put-lease", "tenant-put-lease")
	requester, _ := claimTenantRequester(t, ts.URL, approver, "put-lease-requester")
	kp, _ := boxpayload.Generate()
	defer kp.Clear()

	// 请求侧 fail-closed：put 不允许携带任何租约字段。用短超时 HTTP client，
	// 若回归成“接受并长轮询”会立刻失败而不是挂住测试。
	withLease := testPutRequest(kp.PublicBase64())
	withLease.LeaseMode = protocol.LeaseModeRevocable
	withLease.LeaseTTL = protocol.MaxRevocableLeaseTTLSeconds
	rawBody, err := json.Marshal(withLease)
	if err != nil {
		t.Fatal(err)
	}
	httpReq, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/request", strings.NewReader(string(rawBody)))
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+requester)
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		t.Fatalf("put request with lease was not rejected promptly: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("put request with lease status=%d, want 400", resp.StatusCode)
	}

	// 批准侧 fail-closed：即便请求本身有效，也不能在 mode=put 决定里附带 lease_grants。
	cancel, responses := startAsyncRequest(t, ts.URL, requester, testPutRequest(kp.PublicBase64()))
	defer cancel()
	note := waitNote(t, notifier)
	leaseID := hexLeaseID(77)
	code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approver, protocol.Decision{
		Decision: "approve",
		Payload:  "v2.put-receipt-with-lease",
		LeaseGrants: []protocol.LeaseGrant{{
			ID: leaseID, Item: "android-google-services", VaultItemID: "vault-item-1", Field: protocol.FieldNote, TTL: protocol.MaxRevocableLeaseTTLSeconds,
		}},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("put lease grant decision status=%d body=%s, want 400", code, raw)
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/leases", approver, nil)
	if code != http.StatusOK {
		t.Fatalf("lease list status=%d body=%s", code, raw)
	}
	var listed protocol.LeaseListResponse
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Leases) != 0 {
		t.Fatalf("put lease grant was issued despite rejection: %+v", listed.Leases)
	}
	cancel()
	<-responses
	srv.ClosePending()
}

func TestPutRequestSizeLimits(t *testing.T) {
	_, ts, _, _ := newLeaseTestServer(t, "")
	kp, _ := boxpayload.Generate()
	defer kp.Clear()

	// put_payload 信封本身超过 192KiB：协议校验拒绝。
	tooLargeEnvelope := testPutRequest(kp.PublicBase64())
	tooLargeEnvelope.PutPayload = "v2." + strings.Repeat("A", protocol.MaxPutPayloadEnvelopeBytes)
	raw, _ := json.Marshal(tooLargeEnvelope)
	code, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", "pairing-test-token", json.RawMessage(raw))
	if code != http.StatusBadRequest {
		t.Fatalf("oversized put envelope status=%d, want 400", code)
	}

	// 整个 HTTP body 超过 256KiB：broker 在解码前就拒绝。
	huge := testPutRequest(kp.PublicBase64())
	huge.Purpose = strings.Repeat("p", protocol.MaxPutRequestBodyBytes)
	raw, _ = json.Marshal(huge)
	if len(raw) <= protocol.MaxPutRequestBodyBytes {
		t.Fatalf("test body did not exceed limit: %d", len(raw))
	}
	code, _ = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", "pairing-test-token", json.RawMessage(raw))
	if code != http.StatusBadRequest {
		t.Fatalf("oversized put body status=%d, want 400", code)
	}

	// 非 put 即使 JSON 字段合法，也不能借 256KiB 新上限绕过旧的 64KiB 请求体上限。
	largeWrite := protocol.Request{
		Item: "openai", Mode: protocol.ModeWrite, Purpose: strings.Repeat("p", 70<<10), TTL: 10,
		Delivery: protocol.DeliveryEphemeral, SealPublicKey: kp.PublicBase64(),
	}
	raw, _ = json.Marshal(largeWrite)
	if len(raw) <= maxRequestBody || len(raw) > protocol.MaxPutRequestBodyBytes {
		t.Fatalf("test write body size %d outside intended range", len(raw))
	}
	code, _ = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/request", "pairing-test-token", json.RawMessage(raw))
	if code != http.StatusBadRequest {
		t.Fatalf("large non-put body status=%d, want 400", code)
	}
}

func TestPairClaimCarriesRegisteredIntakeKey(t *testing.T) {
	srv, ts, _, _ := newLeaseTestServer(t, "")
	approver := pairTenantApprover(t, ts.URL, "phone-pair-claim", "tenant-pair-claim")
	pub := "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"
	srv.mu.Lock()
	srv.intakeKeys["tenant-pair-claim"] = intakeKeyRecord{IntakePub: pub, UpdatedAt: time.Now().UTC()}
	srv.mu.Unlock()

	code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/device/pair-code", approver, map[string]string{"role": "requester"})
	if code != http.StatusOK {
		t.Fatalf("pair-code status=%d body=%s", code, raw)
	}
	var pc struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &pc); err != nil || pc.Code == "" {
		t.Fatalf("bad pair-code body=%s err=%v", raw, err)
	}
	code, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/pair/claim", "", map[string]string{"code": pc.Code, "name": "claim-requester"})
	if code != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", code, raw)
	}
	var grant struct {
		DeviceToken string `json:"device_token"`
		Role        string `json:"role"`
		IntakePub   string `json:"intake_pub"`
	}
	if err := json.Unmarshal(raw, &grant); err != nil {
		t.Fatal(err)
	}
	if grant.DeviceToken == "" || grant.Role != "requester" || grant.IntakePub != pub {
		t.Fatalf("unexpected claim grant: %+v", grant)
	}
}

func TestPairOfferGrantCarriesRegisteredIntakeKey(t *testing.T) {
	srv, ts, _, _ := newLeaseTestServer(t, "")
	approver := pairTenantApprover(t, ts.URL, "phone-pair-offer", "tenant-pair-offer")
	pub := "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"
	srv.mu.Lock()
	srv.intakeKeys["tenant-pair-offer"] = intakeKeyRecord{IntakePub: pub, UpdatedAt: time.Now().UTC()}
	srv.mu.Unlock()

	kp, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer kp.Clear()
	session := "pair-offer-session-0001"
	code, raw := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/pair/offer", approver, map[string]string{
		"session": session, "pub": kp.PublicBase64(), "name": "linux-workstation", "role": "requester",
	})
	if code != http.StatusOK {
		t.Fatalf("pair offer status=%d body=%s", code, raw)
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/pair/offer/"+session, "", nil)
	if code != http.StatusOK {
		t.Fatalf("pair offer poll status=%d body=%s", code, raw)
	}
	var polled struct {
		Envelope string `json:"envelope"`
	}
	if err := json.Unmarshal(raw, &polled); err != nil || polled.Envelope == "" {
		t.Fatalf("bad pair offer poll body=%s err=%v", raw, err)
	}
	plain, err := boxpayload.Open(kp, session, polled.Envelope)
	if err != nil {
		t.Fatalf("open pair grant: %v", err)
	}
	var grant struct {
		DeviceToken string `json:"device_token"`
		Role        string `json:"role"`
		IntakePub   string `json:"intake_pub"`
	}
	if err := json.Unmarshal(plain, &grant); err != nil {
		t.Fatal(err)
	}
	if grant.DeviceToken == "" || grant.Role != "requester" || grant.IntakePub != pub {
		t.Fatalf("unexpected pair grant: %+v", grant)
	}
}

func TestVaultIntakeKeyEndpointAndPersistence(t *testing.T) {
	vaultFile := t.TempDir() + "/vaults.json"
	newServer := func(t *testing.T) (*Server, *httptest.Server) {
		t.Helper()
		srv, err := NewServer(ServerConfig{
			PairingToken: "pairing-test-token",
			Store:        NewMapStore(nil),
			Audit:        &testAudit{},
			MaxTTL:       30 * time.Second,
			VaultFile:    vaultFile,
		})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(func() {
			srv.ClosePending()
			ts.Close()
		})
		return srv, ts
	}
	_, ts := newServer(t)
	approverA := pairTenantApprover(t, ts.URL, "phone-a", "tenant-a")
	approverB := pairTenantApprover(t, ts.URL, "phone-b", "tenant-b")
	requester, _ := claimTenantRequester(t, ts.URL, approverA, "intake-requester")
	pub := "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"

	code, _ := doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/vault/intake-key", approverA, nil)
	if code != http.StatusNotFound {
		t.Fatalf("missing intake key status=%d, want 404", code)
	}
	code, raw := doLeaseJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", approverA, protocol.IntakeKeyPut{IntakePub: pub})
	if code != http.StatusOK {
		t.Fatalf("put intake key status=%d body=%s", code, raw)
	}
	var stored protocol.IntakeKeyResponse
	if err := json.Unmarshal(raw, &stored); err != nil || stored.IntakePub != pub || stored.UpdatedAt == "" {
		t.Fatalf("bad intake put response=%s err=%v", raw, err)
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/vault/intake-key", approverA, nil)
	if code != http.StatusOK {
		t.Fatalf("get intake key status=%d body=%s", code, raw)
	}
	var fetched protocol.IntakeKeyResponse
	_ = json.Unmarshal(raw, &fetched)
	if fetched != stored {
		t.Fatalf("intake get=%+v, want %+v", fetched, stored)
	}
	code, _ = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/vault/intake-key", approverB, nil)
	if code != http.StatusNotFound {
		t.Fatalf("cross-tenant intake key status=%d, want 404", code)
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/vault/intake-key", requester, nil)
	if code != http.StatusOK {
		t.Fatalf("requester intake key get status=%d body=%s, want 200", code, raw)
	}
	code, _ = doLeaseJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", requester, protocol.IntakeKeyPut{IntakePub: pub})
	if code != http.StatusUnauthorized {
		t.Fatalf("requester intake key put status=%d, want 401", code)
	}
	for _, bad := range []string{"", "AAAA", pub + "=", " " + pub, pub + "x"} {
		code, _ = doLeaseJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", approverA, protocol.IntakeKeyPut{IntakePub: bad})
		if code != http.StatusBadRequest {
			t.Fatalf("bad intake key %q status=%d, want 400", bad, code)
		}
	}

	// 重启同一个 vaultFile：派生的 .intake-keys.json 应保留租户公钥。
	_, ts2 := newServer(t)
	approverA2 := pairTenantApprover(t, ts2.URL, "phone-a2", "tenant-a")
	code, raw = doLeaseJSON(t, http.MethodGet, ts2.URL+"/v1/vault/intake-key", approverA2, nil)
	if code != http.StatusOK {
		t.Fatalf("restarted intake key status=%d body=%s", code, raw)
	}
	var restarted protocol.IntakeKeyResponse
	_ = json.Unmarshal(raw, &restarted)
	if restarted.IntakePub != pub {
		t.Fatalf("restarted intake_pub=%q, want %q", restarted.IntakePub, pub)
	}
}

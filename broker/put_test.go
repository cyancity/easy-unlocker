package broker

import (
	"bytes"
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

	putReq := testPutRequest(kp.PublicBase64())
	cancel, responses := startAsyncRequest(t, ts.URL, requester, putReq)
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

	// 旧 Android/iOS 不知道 put_receipt capability，绝不能把读取密文误交回 put 请求。
	code, _ = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approver, map[string]string{
		"decision": "approve", "payload": "v2.legacy-client-read-secret",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("legacy put approve without decision_kind status=%d, want 400", code)
	}

	// 显式空 decision_kind 与缺失不同：空串/null/非字符串都不是合法 capability 证明，
	// Go 与 worker 都必须 fail-closed，不能把它当成老客户端缺省。
	for name, body := range map[string]map[string]any{
		"empty string": {"decision": "approve", "decision_kind": "", "payload": "v2.receipt"},
		"null":         {"decision": "approve", "decision_kind": nil, "payload": "v2.receipt"},
		"non string":   {"decision": "approve", "decision_kind": 1, "payload": "v2.receipt"},
	} {
		if c, _ := doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approver, body); c != http.StatusBadRequest {
			t.Fatalf("decision_kind %s status=%d, want 400", name, c)
		}
	}

	code, raw = doLeaseJSON(t, http.MethodPost, ts.URL+"/v1/decision/"+note.RequestID, approver, map[string]string{
		"decision": "approve", "decision_kind": protocol.DecisionKindPutReceipt, "payload": "v2.sealed-put-receipt",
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

	// 已终态的 put request_key 至少 15 分钟内不能连原信封一起重放成新 pending。
	replayResp, replayBody := postRequest(t, ts.URL, requester, putReq)
	if replayResp.StatusCode != http.StatusConflict || replayBody.Status != "conflict" {
		t.Fatalf("replayed put request_key status=%d body=%+v, want 409 conflict", replayResp.StatusCode, replayBody)
	}

	// 终态防重放按 (tenant, request_key) 记账：同租户另一台 requester 也不能把
	// 捕获到的同一密封信封在 ±300s 内重放成新的 pending。活跃 pending 续等仍按设备隔离。
	otherRequester, otherDeviceID := claimTenantRequester(t, ts.URL, approver, "put-requester-cross-device")
	if otherDeviceID == "" || otherDeviceID == deviceID {
		t.Fatalf("cross-device requester pairing got unexpected device id %q", otherDeviceID)
	}
	cancelReplay, crossReplay := startAsyncRequest(t, ts.URL, otherRequester, putReq)
	defer cancelReplay()
	select {
	case replayed := <-crossReplay:
		if replayed.Status != "conflict" {
			t.Fatalf("cross-device replay response=%+v, want conflict", replayed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cross-device replay was accepted as a new pending instead of conflict")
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
		Decision:     "approve",
		DecisionKind: protocol.DecisionKindPutReceipt,
		Payload:      "v2.put-receipt-with-lease",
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
	newServer := func(t *testing.T) (*Server, *httptest.Server, *testAudit) {
		t.Helper()
		audit := &testAudit{}
		srv, err := NewServer(ServerConfig{
			PairingToken: "pairing-test-token",
			Store:        NewMapStore(nil),
			Audit:        audit,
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
		return srv, ts, audit
	}
	_, ts, audit := newServer(t)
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

	// JSON 键名严格区分大小写；limit+1 之外的尾随垃圾也不能被静默截断。
	code, _ = doLeaseJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", approverA, json.RawMessage(`{"INTAKE_PUB":"`+pub+`"}`))
	if code != http.StatusBadRequest {
		t.Fatalf("uppercase intake key status=%d, want 400", code)
	}
	padded := append([]byte(`{"intake_pub":"`+pub+`"}`), []byte(strings.Repeat(" ", 4<<10))...)
	paddedReq, err := http.NewRequest(http.MethodPut, ts.URL+"/v1/vault/intake-key", bytes.NewReader(padded))
	if err != nil {
		t.Fatal(err)
	}
	paddedReq.Header.Set("Authorization", "Bearer "+approverA)
	paddedReq.Header.Set("Content-Type", "application/json")
	paddedResp, err := http.DefaultClient.Do(paddedReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = paddedResp.Body.Close()
	if paddedResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized padded intake key status=%d, want 400", paddedResp.StatusCode)
	}

	// 覆盖已有不同公钥必须显式 replace=true，并留下审计事件；同键重写保持幂等。
	altKP, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer altKP.Clear()
	alt := altKP.PublicBase64()
	code, _ = doLeaseJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", approverA, protocol.IntakeKeyPut{IntakePub: alt})
	if code != http.StatusConflict {
		t.Fatalf("silent intake overwrite status=%d, want 409", code)
	}
	code, raw = doLeaseJSON(t, http.MethodGet, ts.URL+"/v1/vault/intake-key", approverA, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), pub) {
		t.Fatalf("conflicted overwrite changed key: status=%d body=%s", code, raw)
	}
	code, raw = doLeaseJSON(t, http.MethodPut, ts.URL+"/v1/vault/intake-key", approverA, protocol.IntakeKeyPut{IntakePub: alt, Replace: true})
	if code != http.StatusOK {
		t.Fatalf("explicit intake replace status=%d body=%s", code, raw)
	}
	audit.mu.Lock()
	events := append([]AuditEvent(nil), audit.events...)
	audit.mu.Unlock()
	var sawRegistered, sawReplaced bool
	for _, event := range events {
		if event.Event == "vault_intake_key_registered" && event.Tenant == "tenant-a" {
			sawRegistered = true
		}
		if event.Event == "vault_intake_key_replaced" && event.Tenant == "tenant-a" {
			sawReplaced = true
		}
	}
	if !sawRegistered || !sawReplaced {
		t.Fatalf("missing intake audit events: %+v", events)
	}

	// 重启同一个 vaultFile：派生的 .intake-keys.json 应保留租户公钥。
	_, ts2, _ := newServer(t)
	approverA2 := pairTenantApprover(t, ts2.URL, "phone-a2", "tenant-a")
	code, raw = doLeaseJSON(t, http.MethodGet, ts2.URL+"/v1/vault/intake-key", approverA2, nil)
	if code != http.StatusOK {
		t.Fatalf("restarted intake key status=%d body=%s", code, raw)
	}
	var restarted protocol.IntakeKeyResponse
	_ = json.Unmarshal(raw, &restarted)
	if restarted.IntakePub != alt {
		t.Fatalf("restarted intake_pub=%q, want %q", restarted.IntakePub, alt)
	}
}

package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const thirtyDays = protocol.MaxRevocableLeaseTTLSeconds

func optionTTLs(opts []leaseOption) []int {
	out := make([]int, 0, len(opts))
	for _, o := range opts {
		out = append(out, o.TTL)
	}
	return out
}

func TestClassifyRevocableLeaseOptions(t *testing.T) {
	eph := func(item string, ttl int, mode string) pendingView {
		return pendingView{Item: item, Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, LeaseTTL: ttl, LeaseMode: mode, DeviceID: "dev-r"}
	}
	noDevice := eph("OPENAI_API_KEY", thirtyDays, "revocable")
	noDevice.DeviceID = " \t "
	emptyMode := eph("OPENAI_API_KEY", thirtyDays, "revocable")
	emptyMode.Mode = ""
	cases := []struct {
		name      string
		in        pendingView
		revocable bool
		lease     int
		options   []int
		labels    []string
	}{
		{"30 天请求给全部四档", eph("OPENAI_API_KEY", thirtyDays, "revocable"), true, thirtyDays, []int{0, 7200, 28800, thirtyDays}, []string{"仅这次", "2 小时", "8 小时", "30 天"}},
		{"超上限的请求钳到 30 天", eph("OPENAI_API_KEY", thirtyDays*4, "revocable"), true, thirtyDays, []int{0, 7200, 28800, thirtyDays}, nil},
		{"不在档位里的上限补一档", eph("OPENAI_API_KEY", 3600, "revocable"), true, 3600, []int{0, 3600}, []string{"仅这次", "1 小时"}},
		{"7 天请求只给不超过它的档位", eph("OPENAI_API_KEY", 7*86400, "revocable"), true, 7 * 86400, []int{0, 7200, 28800, 7 * 86400}, []string{"仅这次", "2 小时", "8 小时", "7 天"}},
		{"lease_mode 大小写和空白归一", eph("OPENAI_API_KEY", 7200, " REVOCABLE "), true, 7200, []int{0, 7200}, nil},
		{"没有 lease_mode 保持老式 8 小时上限、不给选择", eph("OPENAI_API_KEY", thirtyDays, ""), false, protocol.MaxLeaseTTLSeconds, nil, nil},
		{"可吊销但 lease_ttl 为 0 不给选择", eph("OPENAI_API_KEY", 0, "revocable"), false, 0, nil, nil},
		{"落盘请求带可吊销字段也不给租约", pendingView{Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/srv/.env", LeaseTTL: thirtyDays, LeaseMode: "revocable"}, false, 0, nil, nil},
		{"缺 delivery 视为落盘，不给租约", pendingView{Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, LeaseTTL: thirtyDays, LeaseMode: "revocable"}, false, 0, nil, nil},
		{"SSH 签名不给租约", pendingView{Item: "my-ca", Mode: protocol.ModeSign, Delivery: protocol.DeliveryEphemeral, LeaseTTL: thirtyDays, LeaseMode: "revocable"}, false, 0, nil, nil},
		{"#items 不给租约", eph(protocol.ReservedListItem, thirtyDays, "revocable"), false, 0, nil, nil},
		{"批量请求带可吊销字段：给选择，逐项签发可吊销租约", eph(protocol.ReservedBundleItem, thirtyDays, "revocable"), true, thirtyDays, []int{0, 7200, 28800, thirtyDays}, []string{"仅这次", "2 小时", "8 小时", "30 天"}},
		{"缺 device_id 的可吊销请求不给选择，也不降级成老式 8 小时", noDevice, false, 0, nil, nil},
		{"空 mode 的可吊销请求不给选择，也不降级成老式 8 小时", emptyMode, false, 0, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := classifyPending(tc.in)
			if card.Revocable != tc.revocable || card.LeaseTTL != tc.lease {
				t.Fatalf("revocable/lease = %v/%d, want %v/%d", card.Revocable, card.LeaseTTL, tc.revocable, tc.lease)
			}
			if got := optionTTLs(card.LeaseOptions); !(len(got) == 0 && len(tc.options) == 0) && !reflect.DeepEqual(got, tc.options) {
				t.Fatalf("options = %v, want %v", got, tc.options)
			}
			for i, want := range tc.labels {
				if card.LeaseOptions[i].Label != want {
					t.Fatalf("label[%d] = %q, want %q", i, card.LeaseOptions[i].Label, want)
				}
			}
			if tc.revocable {
				joined := strings.Join(card.Highlights, " | ")
				if !strings.Contains(joined, "随时可吊销") || !strings.Contains(joined, "仅不写磁盘") {
					t.Fatalf("revocable highlights = %q", joined)
				}
			}
		})
	}
	raw, _ := json.Marshal(classifyPending(eph("OPENAI_API_KEY", thirtyDays, "revocable")))
	if !strings.Contains(string(raw), `"lease_options":[{"ttl":0,"label":"仅这次"}`) || !strings.Contains(string(raw), `"revocable":true`) {
		t.Fatalf("card JSON for frontend = %s", raw)
	}
}

// leaseBroker 是只服务待批、决定、租约与落盘记录的假网关，记下每个请求的原始 body。
type leaseBroker struct {
	srv     *httptest.Server
	mu      sync.Mutex
	pending []pendingView
	calls   []string
	bodies  map[string][]byte
	auth    []string
	status  int
}

func newLeaseBroker(t *testing.T, pending []pendingView) *leaseBroker {
	b := &leaseBroker{pending: pending, bodies: map[string][]byte{}}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		key := r.Method + " " + r.URL.RequestURI()
		b.calls = append(b.calls, key)
		b.bodies[key] = raw
		b.auth = append(b.auth, r.Header.Get("Authorization"))
		status := b.status
		b.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"nope"}`))
			return
		}
		switch {
		case r.URL.Path == "/v1/device/pending":
			_ = json.NewEncoder(w).Encode(b.pending)
		case strings.HasPrefix(r.URL.Path, "/v1/decision/"):
			_, _ = w.Write([]byte(`{"status":"accepted"}`))
		case r.URL.Path == "/v1/leases":
			_, _ = w.Write([]byte(`{"leases":[{"id":"0123456789abcdef0123456789abcdef","device_id":"dev-r","device_name":"<img src=x>","item":"openai","field":"password","mode":"no_disk","created_at":"2026-12-10T00:00:00Z","expires_at":"2027-01-09T00:00:00Z","use_count":3}]}`))
		case r.URL.Path == "/v1/leases/revoke":
			_, _ = w.Write([]byte(`{"status":"ok","revoked":2}`))
		case r.URL.Path == "/v1/device/disk-write-events":
			_, _ = w.Write([]byte(`{"events":[{"id":"e1","request_id":"r1","device_name":"box","item":"openai","path":"/srv/app/.env","status":"confirmed","approved_at":"2026-12-10T00:00:00Z","created_at":"2026-12-10T00:00:01Z"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *leaseBroker) decisionBody(rid string) map[string]json.RawMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, ok := b.bodies["POST /v1/decision/"+rid]
	if !ok {
		return nil
	}
	var out map[string]json.RawMessage
	_ = json.Unmarshal(raw, &out)
	return out
}

func (b *leaseBroker) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

func revocablePending(t *testing.T) (boxpayload.KeyPair, []pendingView) {
	t.Helper()
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	mk := func(rid, delivery string, ttl int, mode string) pendingView {
		return pendingView{RequestID: rid, Item: "openai", Mode: protocol.ModeWrite, Delivery: delivery, Target: map[bool]string{true: "/srv/.env"}[delivery == protocol.DeliveryFile],
			LeaseTTL: ttl, LeaseMode: mode, State: "waiting", SealPublicKey: key.PublicBase64(), DeviceID: "dev-r"}
	}
	return key, []pendingView{
		mk("rv-30d", protocol.DeliveryEphemeral, thirtyDays, "revocable"),
		mk("rv-file", protocol.DeliveryFile, 0, ""),
		mk("legacy-2h", protocol.DeliveryEphemeral, 7200, ""),
		{RequestID: "rv-items", Item: protocol.ReservedListItem, Mode: protocol.ModeWrite, State: "waiting", SealPublicKey: key.PublicBase64()},
	}
}

func approverApp(url string) *App {
	v := testVaultFixture()
	return &App{
		cfg:    config{BrokerURL: url, Token: "approver-tok", Role: "approver"},
		vault:  v,
		cached: vaultCache{Wrap: mustTestWrapJSON(v.key, testVaultPassword)},
	}
}

func openBundle(t *testing.T, key boxpayload.KeyPair, rid string, body map[string]json.RawMessage, requested int) protocol.BundlePayload {
	t.Helper()
	var envelope string
	if err := json.Unmarshal(body["payload"], &envelope); err != nil {
		t.Fatalf("payload: %v", err)
	}
	plain, err := boxpayload.Open(key, rid, envelope)
	if err != nil {
		t.Fatalf("open envelope: %v", err)
	}
	bundle, err := protocol.DecodeBundlePayload(plain, requested)
	if err != nil {
		t.Fatalf("decode bundle: %v (%s)", err, plain)
	}
	return bundle
}

func TestApproveWithLeaseIssuesMatchingLeaseIDAndGrant(t *testing.T) {
	key, pending := revocablePending(t)
	b := newLeaseBroker(t, pending)
	app := approverApp(b.srv.URL)
	if err := app.ApproveConfirmed("rv-30d", "", "", thirtyDays, testVaultPassword); err != nil {
		t.Fatalf("ApproveWithLease: %v", err)
	}
	body := b.decisionBody("rv-30d")
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	if len(body) != 3 || body["lease_grants"] == nil || body["sig"] != nil {
		t.Fatalf("decision keys = %v", keys)
	}
	var grants []map[string]any
	if err := json.Unmarshal(body["lease_grants"], &grants); err != nil || len(grants) != 1 {
		t.Fatalf("lease_grants = %s", body["lease_grants"])
	}
	g := grants[0]
	want := map[string]any{"item": "openai", "vault_item": "OPENAI_API_KEY", "vault_item_id": "2", "field": "password", "ttl": float64(thirtyDays)}
	for k, v := range want {
		if g[k] != v {
			t.Fatalf("grant[%s] = %v, want %v (grant %v)", k, g[k], v, g)
		}
	}
	if _, has := g["requested_field"]; has {
		t.Fatalf("empty requested_field must be omitted: %v", g)
	}
	id, _ := g["id"].(string)
	if !protocol.IsValidLeaseID(id) {
		t.Fatalf("lease id %q is not 32 lower hex", id)
	}
	bundle := openBundle(t, key, "rv-30d", body, thirtyDays)
	if bundle.LeaseTTL != thirtyDays || len(bundle.Items) != 1 || bundle.Items[0].LeaseID != id || bundle.Items[0].Value != "sk-fixture-secret" {
		t.Fatalf("sealed bundle = %+v, grant id %s", bundle, id)
	}
	// 每次批准都是新的随机编号。
	if err := app.ApproveConfirmed("rv-30d", "", "note", 7200, testVaultPassword); err != nil {
		t.Fatal(err)
	}
	body2 := b.decisionBody("rv-30d")
	var grants2 []protocol.LeaseGrant
	_ = json.Unmarshal(body2["lease_grants"], &grants2)
	if len(grants2) != 1 || grants2[0].ID == id || grants2[0].TTL != 7200 || grants2[0].Field != protocol.FieldNote {
		t.Fatalf("second grant = %+v", grants2)
	}
}

func TestApproveWithLeaseOnlyThisTimeAndLegacyApproveSkipGrants(t *testing.T) {
	key, pending := revocablePending(t)
	b := newLeaseBroker(t, pending)
	app := approverApp(b.srv.URL)
	for _, approve := range []func() error{
		func() error { return app.ApproveWithLease("rv-30d", "", "", 0) },
		func() error { return app.Approve("rv-30d", "", "") },
	} {
		if err := approve(); err != nil {
			t.Fatal(err)
		}
		body := b.decisionBody("rv-30d")
		if body["lease_grants"] != nil {
			t.Fatalf("only-this-time approval must not send lease_grants: %v", body)
		}
		bundle := openBundle(t, key, "rv-30d", body, thirtyDays)
		if bundle.LeaseTTL != 0 || bundle.Items[0].LeaseID != "" {
			t.Fatalf("bundle = %+v", bundle)
		}
	}
	// 老式（不可吊销）租约照旧：按请求给，只能缩短；会签出租约都要新鲜密码确认。
	if err := app.ApproveConfirmed("legacy-2h", "", "", leaseUnchosen, testVaultPassword); err != nil {
		t.Fatal(err)
	}
	if bundle := openBundle(t, key, "legacy-2h", b.decisionBody("legacy-2h"), 7200); bundle.LeaseTTL != 7200 || bundle.Items[0].LeaseID != "" {
		t.Fatalf("legacy bundle = %+v", bundle)
	}
	if err := app.ApproveConfirmed("legacy-2h", "", "", thirtyDays, testVaultPassword); err != nil {
		t.Fatal(err)
	}
	body := b.decisionBody("legacy-2h")
	if bundle := openBundle(t, key, "legacy-2h", body, 7200); bundle.LeaseTTL != 7200 || body["lease_grants"] != nil {
		t.Fatalf("legacy lease must not be extended or made revocable: %+v", bundle)
	}
}

func TestApproveWithLeaseRejectsBeforeDeciding(t *testing.T) {
	_, pending := revocablePending(t)
	b := newLeaseBroker(t, pending)
	app := approverApp(b.srv.URL)
	cases := []struct {
		rid  string
		ttl  int
		want string
	}{
		{"rv-30d", 3600, "不在可选范围"},
		{"rv-30d", thirtyDays + 1, "不在可选范围"},
		{"rv-30d", -5, "无效"},
		{"rv-file", thirtyDays, "落盘"},
		{"rv-file", 0, "重新输入库密码"},
		{"rv-items", 7200, "不能授予租约"},
	}
	for _, tc := range cases {
		err := app.ApproveWithLease(tc.rid, "", "", tc.ttl)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("ApproveWithLease(%s, %d) = %v, want %q", tc.rid, tc.ttl, err, tc.want)
		}
		if body := b.decisionBody(tc.rid); body != nil {
			t.Fatalf("decision sent for rejected %s/%d: %v", tc.rid, tc.ttl, body)
		}
	}
}

func TestApproveWithLeaseFailsClosedWhenLockedOrRequester(t *testing.T) {
	_, pending := revocablePending(t)
	b := newLeaseBroker(t, pending)
	locked := &App{cfg: config{BrokerURL: b.srv.URL, Token: "approver-tok", Role: "approver"}}
	if err := locked.ApproveWithLease("rv-30d", "", "", thirtyDays); err == nil || !strings.Contains(err.Error(), "锁") {
		t.Fatalf("locked vault = %v", err)
	}
	requester := &App{cfg: config{BrokerURL: b.srv.URL, Token: "req-tok", Role: "requester"}, vault: testVaultFixture()}
	if err := requester.ApproveWithLease("rv-30d", "", "", thirtyDays); err == nil {
		t.Fatal("requester role must not approve")
	}
	for _, call := range []func() error{
		func() error { _, err := requester.Leases(); return err },
		func() error { _, err := requester.RevokeLease("0123456789abcdef0123456789abcdef"); return err },
		func() error { _, err := requester.RevokeDeviceLeases("dev-r"); return err },
		func() error { _, err := requester.DiskWriteEvents(); return err },
	} {
		if err := call(); err == nil {
			t.Fatal("requester role must not manage leases")
		}
	}
	if n := b.callCount(); n != 0 {
		t.Fatalf("fail-closed paths still hit the network %d times", n)
	}
}

func TestLeaseManagementBindings(t *testing.T) {
	b := newLeaseBroker(t, nil)
	app := approverApp(b.srv.URL)
	leases, err := app.Leases()
	if err != nil || len(leases) != 1 || leases[0].DeviceName != "<img src=x>" || leases[0].UseCount != 3 {
		t.Fatalf("Leases = %+v, %v", leases, err)
	}
	events, err := app.DiskWriteEvents()
	if err != nil || len(events) != 1 || events[0].Path != "/srv/app/.env" {
		t.Fatalf("DiskWriteEvents = %+v, %v", events, err)
	}
	if n, err := app.RevokeLease("  0123456789abcdef0123456789abcdef \n"); err != nil || n != 2 {
		t.Fatalf("RevokeLease = %d, %v", n, err)
	}
	if n, err := app.RevokeDeviceLeases(" dev-r "); err != nil || n != 2 {
		t.Fatalf("RevokeDeviceLeases = %d, %v", n, err)
	}
	b.mu.Lock()
	bodies := []string{string(b.bodies["POST /v1/leases/revoke"])}
	calls := append([]string(nil), b.calls...)
	auth := append([]string(nil), b.auth...)
	b.mu.Unlock()
	if bodies[0] != `{"device_id":"dev-r"}` {
		t.Fatalf("last revoke body = %s", bodies[0])
	}
	wantCalls := []string{"GET /v1/leases", "GET /v1/device/disk-write-events", "POST /v1/leases/revoke", "POST /v1/leases/revoke"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("calls = %v", calls)
	}
	for _, a := range auth {
		if a != "Bearer approver-tok" {
			t.Fatalf("auth = %q", a)
		}
	}
	before := b.callCount()
	for _, bad := range []string{"", "   ", "ABCDEF0123456789abcdef0123456789", "0123", "0123456789abcdef0123456789abcdeg"} {
		if _, err := app.RevokeLease(bad); err == nil {
			t.Fatalf("RevokeLease(%q) accepted", bad)
		}
	}
	for _, bad := range []string{"", " \t ", strings.Repeat("d", 129)} {
		if _, err := app.RevokeDeviceLeases(bad); err == nil {
			t.Fatalf("RevokeDeviceLeases(%q) accepted", bad)
		}
	}
	if _, err := newBrokerClient(b.srv.URL, "approver-tok").revokeLease(protocol.LeaseRevokeRequest{ID: " ", DeviceID: "\t", VaultItemID: " "}); err == nil {
		t.Fatal("empty revoke selector accepted")
	}
	if n := b.callCount(); n != before {
		t.Fatalf("invalid selectors hit the network (%d -> %d)", before, n)
	}
}

func TestLeaseAPIOnOldBrokerReportsUnsupported(t *testing.T) {
	b := newLeaseBroker(t, nil)
	b.status = http.StatusNotFound
	app := approverApp(b.srv.URL)
	if _, err := app.Leases(); !errors.Is(err, errLeaseAPIUnsupported) {
		t.Fatalf("Leases on old broker = %v", err)
	}
	if _, err := app.DiskWriteEvents(); !errors.Is(err, errLeaseAPIUnsupported) {
		t.Fatalf("DiskWriteEvents on old broker = %v", err)
	}
	if _, err := app.RevokeDeviceLeases("dev-r"); !errors.Is(err, errLeaseAPIUnsupported) {
		t.Fatalf("RevokeDeviceLeases on old broker = %v", err)
	}
}

func TestLeaseIDAndGrantHelpers(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		id, err := newLeaseID()
		if err != nil || !protocol.IsValidLeaseID(id) || seen[id] {
			t.Fatalf("newLeaseID = %q, %v", id, err)
		}
		seen[id] = true
	}
	long := strings.Repeat("密", 100) // 300 字节
	got := truncateUTF8(long, 256)
	if len(got) > 256 || !strings.HasPrefix(long, got) || len(got)%3 != 0 {
		t.Fatalf("truncateUTF8 cut a rune: %d bytes", len(got))
	}
	target := &pendingView{Item: "openai", Field: "bogus"}
	g := leaseGrantFor("0123456789abcdef0123456789abcdef", target, &vaultItem{ID: strings.Repeat("i", 200), Name: long}, protocol.FieldPassword, 7200)
	if g.VaultItemID != "" || g.RequestedField != "" || len(g.VaultItem) > 256 {
		t.Fatalf("grant = %+v", g)
	}
	if err := protocol.ValidateLeaseGrants([]protocol.LeaseGrant{g}); err != nil {
		t.Fatalf("grant fails protocol validation: %v", err)
	}
}

// P1-1：缺 device_id 或空 mode 的可吊销请求，卡片不给档位，ApproveWithLease 带正数时长直接拒绝且零发包。
func TestApproveWithLeaseRejectsRevocableWithoutDeviceOrMode(t *testing.T) {
	key, pending := revocablePending(t)
	noDevice := pending[0]
	noDevice.RequestID, noDevice.DeviceID = "rv-nodev", ""
	emptyMode := pending[0]
	emptyMode.RequestID, emptyMode.Mode = "rv-nomode", ""
	b := newLeaseBroker(t, []pendingView{noDevice, emptyMode})
	app := approverApp(b.srv.URL)
	for _, rid := range []string{"rv-nodev", "rv-nomode"} {
		for _, ttl := range []int{thirtyDays, 28800, 7200} {
			err := app.ApproveWithLease(rid, "", "", ttl)
			if err == nil || !strings.Contains(err.Error(), "不能授予租约") {
				t.Fatalf("ApproveWithLease(%s, %d) = %v, want rejection", rid, ttl, err)
			}
			if body := b.decisionBody(rid); body != nil {
				t.Fatalf("decision sent for %s/%d: %v", rid, ttl, body)
			}
		}
	}
	// 仅这次仍可批，且不带任何租约。
	if err := app.ApproveWithLease("rv-nodev", "", "", 0); err != nil {
		t.Fatal(err)
	}
	body := b.decisionBody("rv-nodev")
	if body["lease_grants"] != nil {
		t.Fatalf("lease_grants sent without device_id: %v", body)
	}
	var envelope string
	_ = json.Unmarshal(body["payload"], &envelope)
	plain, err := boxpayload.Open(key, "rv-nodev", envelope)
	if err != nil || string(plain) != "sk-fixture-secret" {
		t.Fatalf("only-this-time payload = %q, %v", plain, err)
	}
}

// P1-2：锁库后租约管理的四个入口全部 fail-closed，不碰网关。
func TestLeaseManagementFailsClosedWhenLocked(t *testing.T) {
	b := newLeaseBroker(t, nil)
	app := &App{cfg: config{BrokerURL: b.srv.URL, Token: "approver-tok", Role: "approver"}}
	calls := map[string]func() error{
		"Leases":             func() error { _, err := app.Leases(); return err },
		"RevokeLease":        func() error { _, err := app.RevokeLease("0123456789abcdef0123456789abcdef"); return err },
		"RevokeDeviceLeases": func() error { _, err := app.RevokeDeviceLeases("dev-r"); return err },
		"DiskWriteEvents":    func() error { _, err := app.DiskWriteEvents(); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, errVaultLocked) {
			t.Fatalf("%s on locked vault = %v, want errVaultLocked", name, err)
		}
	}
	if n := b.callCount(); n != 0 {
		t.Fatalf("locked vault still hit the gateway %d times", n)
	}
}

// P2-2：决定接口拒绝空的或带路径分隔符的 requestID，其余一律 PathEscape。
func TestDecideRejectsBadRequestIDAndEscapesPath(t *testing.T) {
	b := newLeaseBroker(t, nil)
	c := newBrokerClient(b.srv.URL, "approver-tok")
	grant := []protocol.LeaseGrant{{ID: "0123456789abcdef0123456789abcdef", Item: "openai", TTL: 7200}}
	for _, bad := range []string{"", "   ", "../v1/leases/revoke", "a/b", `a\b`} {
		if err := c.decide(bad, "approve", "v2.x"); err == nil {
			t.Fatalf("decide(%q) accepted", bad)
		}
		if err := c.decideWithLeases(bad, "v2.x", grant); err == nil {
			t.Fatalf("decideWithLeases(%q) accepted", bad)
		}
	}
	if n := b.callCount(); n != 0 {
		t.Fatalf("bad request ids hit the gateway %d times", n)
	}
	if err := c.decide("req 1?x#y", "deny", ""); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	got := b.calls[len(b.calls)-1]
	b.mu.Unlock()
	if got != "POST /v1/decision/req%201%3Fx%23y" {
		t.Fatalf("decide path = %q", got)
	}
}

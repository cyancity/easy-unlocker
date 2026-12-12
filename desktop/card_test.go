package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestClassifyPendingCard(t *testing.T) {
	bundleItems := []protocol.BundleItem{
		{Env: "OPENAI_API_KEY", Item: "openai"},
		{Env: "DB_URL", Item: "db", Field: "note"},
	}
	cases := []struct {
		name         string
		in           pendingView
		kind         approvalKind
		delivery     deliveryKind
		approvable   bool
		reason       string
		target       string
		lease        int
		bundle       int
		fresh        bool
		highlightHas []string
	}{
		{
			name:       "memory single",
			in:         pendingView{Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral},
			kind:       kindSingle,
			delivery:   deliveryMemory,
			approvable: true,
		},
		{
			name:         "disk single with target",
			in:           pendingView{Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: " /srv/app/.env "},
			kind:         kindSingle,
			delivery:     deliveryDisk,
			approvable:   true,
			fresh:        true,
			target:       "/srv/app/.env",
			highlightHas: []string{"落盘", "/srv/app/.env"},
		},
		{
			name:         "missing delivery counts as disk without target",
			in:           pendingView{Item: "OPENAI_API_KEY"},
			kind:         kindSingle,
			delivery:     deliveryDisk,
			approvable:   true,
			fresh:        true,
			highlightHas: []string{"落盘", "未指定"},
		},
		{
			name:       "sign mode approvable with fresh password",
			in:         pendingView{Item: "my-ca", Mode: protocol.ModeSign, Delivery: protocol.DeliveryEphemeral},
			kind:       kindSign,
			delivery:   deliveryNone,
			approvable: true,
			fresh:      true,
		},
		{
			name:       "public key smuggled in write mode is still sign",
			in:         pendingView{Item: "my-ca", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, PublicKey: "ssh-ed25519 AAAA"},
			kind:       kindSign,
			delivery:   deliveryNone,
			approvable: true,
			fresh:      true,
		},
		{
			name:       "upper case sign with zero width padding is still sign",
			in:         pendingView{Item: "my-ca", Mode: "\u200bSIGN ", Delivery: protocol.DeliveryEphemeral},
			kind:       kindSign,
			delivery:   deliveryNone,
			approvable: true,
			fresh:      true,
		},
		{
			name:     "unknown mode blocked",
			in:       pendingView{Item: "x", Mode: "exec", Delivery: protocol.DeliveryEphemeral},
			kind:     kindUnknownMode,
			delivery: deliveryNone,
			reason:   "桌面端不支持该请求模式，请在手机上批准",
		},
		{
			name:         "bundle shows items and lease and is approvable with fresh password",
			in:           pendingView{Item: "#bundle", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, Items: bundleItems, LeaseTTL: 7200},
			kind:         kindBundle,
			delivery:     deliveryMemory,
			approvable:   true,
			fresh:        true,
			lease:        7200,
			bundle:       2,
			highlightHas: []string{"2 条", "2 小时"},
		},
		{
			name:     "bundle with disk delivery stays blocked",
			in:       pendingView{Item: "#bundle", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/tmp/x", Items: bundleItems},
			kind:     kindBundle,
			delivery: deliveryDisk,
			reason:   "包含落盘标记的批量请求不允许批准",
			target:   "/tmp/x",
			bundle:   2,
		},
		{
			name:         "lease on memory single is shown and clamped",
			in:           pendingView{Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, LeaseTTL: protocol.MaxLeaseTTLSeconds + 999},
			kind:         kindSingle,
			delivery:     deliveryMemory,
			approvable:   true,
			fresh:        true,
			lease:        protocol.MaxLeaseTTLSeconds,
			highlightHas: []string{"8 小时"},
		},
		{
			name:       "lease on disk delivery is ignored",
			in:         pendingView{Item: "OPENAI_API_KEY", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/tmp/x", LeaseTTL: 600},
			kind:       kindSingle,
			delivery:   deliveryDisk,
			approvable: true,
			fresh:      true,
			target:     "/tmp/x",
		},
		{
			name:       "item list is names only and approvable",
			in:         pendingView{Item: protocol.ReservedListItem, Mode: protocol.ModeWrite},
			kind:       kindItemList,
			delivery:   deliveryDisk,
			approvable: true,
		},
		{
			name:     "non canonical reserved name blocked",
			in:       pendingView{Item: "#ITEMS", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral},
			kind:     kindMalformed,
			delivery: deliveryMemory,
			reason:   "保留条目名格式不规范，已拒绝批准",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := classifyPending(tc.in)
			if card.Kind != tc.kind || card.Delivery != tc.delivery {
				t.Fatalf("kind/delivery = %q/%q, want %q/%q", card.Kind, card.Delivery, tc.kind, tc.delivery)
			}
			if card.RequiresFreshPassword != tc.fresh {
				t.Fatalf("requires_fresh_password = %v, want %v", card.RequiresFreshPassword, tc.fresh)
			}
			if card.Approvable != tc.approvable || card.BlockReason != tc.reason {
				t.Fatalf("approvable/reason = %v/%q, want %v/%q", card.Approvable, card.BlockReason, tc.approvable, tc.reason)
			}
			if card.Target != tc.target || card.LeaseTTL != tc.lease || len(card.BundleItems) != tc.bundle {
				t.Fatalf("target/lease/bundle = %q/%d/%d, want %q/%d/%d", card.Target, card.LeaseTTL, len(card.BundleItems), tc.target, tc.lease, tc.bundle)
			}
			joined := strings.Join(card.Highlights, " | ")
			for _, want := range tc.highlightHas {
				if !strings.Contains(joined, want) {
					t.Fatalf("highlights %q missing %q", joined, want)
				}
			}
			err := validateApproveTarget(&tc.in)
			if tc.approvable != (err == nil) {
				t.Fatalf("validateApproveTarget = %v, card approvable = %v", err, tc.approvable)
			}
			if err != nil && err.Error() != tc.reason {
				t.Fatalf("validateApproveTarget = %q, want card reason %q", err, tc.reason)
			}
		})
	}
}

func TestPendingCarriesCardForFrontend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]pendingView{
			{RequestID: "sign", Item: "my-ca", Mode: protocol.ModeSign, State: "waiting"},
			{RequestID: "disk", Item: "API", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/srv/.env", State: "waiting"},
			{RequestID: "done", Item: "API", Mode: protocol.ModeWrite, State: "approved"},
		})
	}))
	defer srv.Close()
	app := &App{cfg: config{BrokerURL: srv.URL, Token: "approver-tok", Role: "approver"}}
	list, err := app.Pending()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 2 {
		t.Fatalf("want 2 waiting requests, got %d: %s", len(decoded), raw)
	}
	for _, row := range decoded {
		if row["request_id"] == nil || row["item"] == nil {
			t.Fatalf("flat request fields missing: %v", row)
		}
		card, ok := row["card"].(map[string]any)
		if !ok {
			t.Fatalf("card missing: %v", row)
		}
		if card["approvable"] != true || card["requires_fresh_password"] != true {
			t.Fatalf("sign/disk request card must be approvable with fresh password: %v", card)
		}
	}
	disk := decoded[1]["card"].(map[string]any)
	if disk["delivery_kind"] != "disk" || disk["target"] != "/srv/.env" {
		t.Fatalf("disk card = %v", disk)
	}
}

func TestToastSummaryFlagsDiskTargetBundleAndLease(t *testing.T) {
	cases := []struct {
		in   pendingView
		want []string
	}{
		{pendingView{Item: "API", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryFile, Target: "/srv/.env"}, []string{"API", "落盘", "/srv/.env"}},
		{pendingView{Item: "API", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, LeaseTTL: 3600}, []string{"API", "1 小时"}},
		{pendingView{Item: "#bundle", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral, Items: []protocol.BundleItem{{Env: "A", Item: "a"}}}, []string{"批量", "1 条"}},
		{pendingView{Item: "my-ca", Mode: protocol.ModeSign}, []string{"my-ca", "SSH"}},
	}
	for _, tc := range cases {
		got := classifyPending(tc.in).summary()
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Fatalf("summary(%+v) = %q, missing %q", tc.in, got, want)
			}
		}
	}
	if got := classifyPending(pendingView{Item: "API", Mode: protocol.ModeWrite, Delivery: protocol.DeliveryEphemeral}).summary(); strings.Contains(got, "落盘") {
		t.Fatalf("memory request summary %q must not claim disk", got)
	}
}

// validateApproveTarget is the approve guard as Approve applies it.
func validateApproveTarget(target *pendingView) error {
	if target == nil {
		return errors.New("请求已不在（过期或被其它设备处理）")
	}
	if card := classifyPending(*target); !card.Approvable {
		return errors.New(card.BlockReason)
	}
	return nil
}

package protocol

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func baseBundleRequest() Request {
	return Request{
		Item:          ReservedBundleItem,
		Mode:          ModeWrite,
		Purpose:       "batch run",
		TTL:           300,
		Delivery:      DeliveryEphemeral,
		SealPublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		LeaseTTL:      7200,
		Items: []BundleItem{
			{Env: "OPENAI_API_KEY", Item: "openai", Field: FieldPassword},
			{Env: "DEPLOY_KEY", Item: "deploy-ssh", Field: FieldNote},
		},
	}
}

func TestValidateBundleRequestRules(t *testing.T) {
	t.Run("valid bundle request", func(t *testing.T) {
		req := baseBundleRequest()
		if err := req.Validate(3600); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("#bundle requires non-empty items", func(t *testing.T) {
		req := baseBundleRequest()
		req.Items = nil
		if err := req.Validate(3600); err == nil {
			t.Fatal("expected error for #bundle without items")
		}
	})

	t.Run("non-#bundle forbids items", func(t *testing.T) {
		req := baseRequest()
		req.Items = []BundleItem{{Env: "API_KEY", Item: "api"}}
		if err := req.Validate(3600); err == nil {
			t.Fatal("expected error for non-#bundle with items")
		}
	})

	t.Run("#bundle requires mode=write, ephemeral delivery, seal_public_key", func(t *testing.T) {
		r1 := baseBundleRequest()
		r1.Mode = ModeSign
		r1.PublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA test"
		if err := r1.Validate(3600); err == nil {
			t.Fatal("expected error for #bundle with sign mode")
		}

		r2 := baseBundleRequest()
		r2.Delivery = DeliveryFile
		if err := r2.Validate(3600); err == nil {
			t.Fatal("expected error for #bundle with file delivery")
		}

		r3 := baseBundleRequest()
		r3.SealPublicKey = ""
		if err := r3.Validate(3600); err == nil {
			t.Fatal("expected error for #bundle without seal_public_key")
		}
	})

	t.Run("16 items allowed, 17 rejected", func(t *testing.T) {
		req := baseBundleRequest()
		req.Items = make([]BundleItem, MaxBundleItems)
		for i := range MaxBundleItems {
			req.Items[i] = BundleItem{Env: fmt.Sprintf("VAR_%d", i), Item: fmt.Sprintf("item-%d", i)}
		}
		if err := req.Validate(3600); err != nil {
			t.Fatalf("16 items should pass: %v", err)
		}
		req.Items = append(req.Items, BundleItem{Env: "VAR_16", Item: "item-16"})
		if err := req.Validate(3600); err == nil {
			t.Fatal("17 items should fail")
		}
	})

	t.Run("duplicate env rejected", func(t *testing.T) {
		req := baseBundleRequest()
		req.Items = []BundleItem{
			{Env: "API_KEY", Item: "a"},
			{Env: "API_KEY", Item: "b"},
		}
		if err := req.Validate(3600); err == nil {
			t.Fatal("expected error for duplicate env")
		}
	})

	t.Run("invalid env names rejected", func(t *testing.T) {
		badEnvs := []string{"", "1ABC", "FOO-BAR", "FOO BAR", strings.Repeat("A", MaxEnvNameLen+1)}
		for _, env := range badEnvs {
			req := baseBundleRequest()
			req.Items = []BundleItem{{Env: env, Item: "ok"}}
			if err := req.Validate(3600); err == nil {
				t.Fatalf("expected error for env %q", env)
			}
		}
	})

	t.Run("reserved item names rejected inside bundle", func(t *testing.T) {
		for _, reserved := range []string{ReservedListItem, ReservedBundleItem} {
			req := baseBundleRequest()
			req.Items = []BundleItem{{Env: "API_KEY", Item: reserved}}
			if err := req.Validate(3600); err == nil {
				t.Fatalf("expected error for reserved item %q", reserved)
			}
		}
	})

	t.Run("lease_ttl bounds and sign mode guard", func(t *testing.T) {
		req := baseRequest()
		req.Delivery = DeliveryEphemeral
		req.LeaseTTL = MaxLeaseTTLSeconds
		if err := req.Validate(3600); err != nil {
			t.Fatalf("max lease_ttl should pass on ephemeral write request: %v", err)
		}
		req.LeaseTTL = -1
		if err := req.Validate(3600); err == nil {
			t.Fatal("negative lease_ttl should fail")
		}
		req.LeaseTTL = MaxLeaseTTLSeconds + 1
		if err := req.Validate(3600); err == nil {
			t.Fatal("lease_ttl above 28800 without lease_mode=revocable should fail")
		}
		req.LeaseMode = LeaseModeRevocable
		req.LeaseTTL = MaxRevocableLeaseTTLSeconds
		if err := req.Validate(3600); err != nil {
			t.Fatalf("30d revocable lease should pass: %v", err)
		}
		req.LeaseTTL = MaxRevocableLeaseTTLSeconds + 1
		if err := req.Validate(3600); err == nil {
			t.Fatal("lease_ttl above 30d should fail")
		}

		// D1: non-ephemeral delivery forbids lease_ttl and lease_mode.
		diskReq := baseRequest()
		diskReq.Delivery = DeliveryFile
		diskReq.LeaseTTL = 60
		if err := diskReq.Validate(3600); err == nil {
			t.Fatal("file delivery must reject lease_ttl > 0")
		}
		diskReq.LeaseTTL = 0
		diskReq.LeaseMode = LeaseModeRevocable
		if err := diskReq.Validate(3600); err == nil {
			t.Fatal("file delivery must reject lease_mode")
		}

		signReq := Request{
			Item:          "ssh-ca",
			Mode:          ModeSign,
			Purpose:       "deploy",
			TTL:           60,
			PublicKey:     "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA test",
			SealPublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			LeaseTTL:      900,
		}
		if err := signReq.Validate(3600); err == nil {
			t.Fatal("sign mode must reject lease_ttl > 0")
		}
	})
}

func TestBundlePayloadRoundTripAndValidation(t *testing.T) {
	in := BundlePayload{
		Items: []BundlePayloadItem{
			{Env: "OPENAI_API_KEY", Item: "openai", Field: FieldPassword, Value: "fixture-val-1"},
			{Env: "CF_TOKEN", Item: "cf", Value: "fixture-val-2"},
		},
		LeaseTTL: 7200,
	}
	raw, err := EncodeBundlePayload(in)
	if err != nil {
		t.Fatalf("EncodeBundlePayload: %v", err)
	}
	got, err := DecodeBundlePayload(raw, 7200)
	if err != nil {
		t.Fatalf("DecodeBundlePayload: %v", err)
	}
	if got.Version != BundlePayloadVersion || got.Kind != BundlePayloadKind || len(got.Items) != 2 || got.LeaseTTL != 7200 {
		t.Fatalf("unexpected decoded payload: %+v", got)
	}

	// Reject lease_ttl longer than requested.
	if _, err := DecodeBundlePayload(raw, 900); err == nil {
		t.Fatal("expected error when approved lease_ttl exceeds requested")
	}

	// Reject bare plaintext secret from legacy approver app.
	if _, err := DecodeBundlePayload([]byte("sk-live-raw-plaintext"), 7200); err == nil {
		t.Fatal("expected error for raw plaintext string")
	}

	// Reject wrong kind, unknown fields, trailing data, or missing items field.
	if _, err := DecodeBundlePayload([]byte(`{"v":1,"kind":"other","items":[],"lease_ttl":0}`), 0); err == nil {
		t.Fatal("expected error for wrong kind")
	}
	if _, err := DecodeBundlePayload([]byte(`{"v":1,"kind":"bundle","lease_ttl":0}`), 0); err == nil {
		t.Fatal("expected error for missing items")
	}
	if _, err := DecodeBundlePayload([]byte(`{"v":1,"kind":"bundle","items":[],"lease_ttl":0,"extra":1}`), 0); err == nil {
		t.Fatal("expected error for unknown JSON field")
	}
	if _, err := DecodeBundlePayload([]byte(`{"v":1,"kind":"bundle","items":[],"lease_ttl":0}{}`), 0); err == nil {
		t.Fatal("expected error for trailing JSON data")
	}

	// G8: approved bundle payload with >256-byte vault display item name must NOT discard the payload.
	longDisplay := strings.Repeat("库", 90) // 270 UTF-8 bytes
	longRaw, err := json.Marshal(map[string]interface{}{
		"v": 1, "kind": "bundle", "lease_ttl": 7200,
		"items": []map[string]string{{"env": "OPENAI_API_KEY", "item": longDisplay, "field": "password", "value": "sk-long-ok"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	decodedLong, err := DecodeBundlePayload(longRaw, 7200)
	if err != nil {
		t.Fatalf("G8: DecodeBundlePayload rejected >256-byte vault display name: %v", err)
	}
	if len(decodedLong.Items) != 1 || decodedLong.Items[0].Value != "sk-long-ok" {
		t.Fatalf("unexpected decoded long-name payload: %+v", decodedLong)
	}
}

func TestProtocolRequestParityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "request_parity.json"))
	if err != nil {
		t.Fatalf("read parity fixture: %v", err)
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
		t.Fatalf("parse parity fixture: %v", err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("empty parity fixture")
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			req, err := DecodeRequestJSON(tc.Body)
			if err == nil {
				err = req.Validate(fixture.MaxTTL)
			}
			gotOK := err == nil
			if gotOK != tc.ExpectOK {
				t.Fatalf("case %s: got ok=%v (err=%v), want ok=%v", tc.Name, gotOK, err, tc.ExpectOK)
			}
		})
	}
}

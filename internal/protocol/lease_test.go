package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleLeaseID = "0123456789abcdef0123456789abcdef"
const sampleLeaseID2 = "fedcba9876543210fedcba9876543210"

func TestIsValidLeaseID(t *testing.T) {
	if !IsValidLeaseID(sampleLeaseID) {
		t.Fatal("valid 32-hex lowercase lease_id should pass")
	}
	for _, bad := range []string{
		"",
		"0123456789abcdef",
		strings.ToUpper(sampleLeaseID),
		"0123456789abcdef0123456789abcdeg",
		sampleLeaseID + "0",
	} {
		if IsValidLeaseID(bad) {
			t.Fatalf("expected invalid lease_id %q", bad)
		}
	}
}

func TestValidateLeaseGrants(t *testing.T) {
	valid := []LeaseGrant{
		{
			ID:             sampleLeaseID,
			Item:           "openai",
			VaultItem:      "OpenAI Prod",
			VaultItemID:    "uuid-1",
			Field:          FieldPassword,
			RequestedField: "",
			TTL:            MaxRevocableLeaseTTLSeconds,
		},
	}
	if err := ValidateLeaseGrants(valid); err != nil {
		t.Fatalf("valid lease grants failed: %v", err)
	}
	if err := ValidateLeaseGrants(nil); err == nil {
		t.Fatal("empty lease_grants must fail")
	}
	tooMany := make([]LeaseGrant, MaxLeaseGrantsPerDecision+1)
	for i := range tooMany {
		tooMany[i] = LeaseGrant{
			ID:   sampleLeaseID[:30] + string([]byte{'a' + byte(i/10), '0' + byte(i%10)}),
			Item: "item",
			TTL:  60,
		}
	}
	if err := ValidateLeaseGrants(tooMany); err == nil {
		t.Fatal(">16 lease_grants must fail")
	}
	dup := []LeaseGrant{
		{ID: sampleLeaseID, Item: "a", TTL: 60},
		{ID: sampleLeaseID, Item: "b", TTL: 60},
	}
	if err := ValidateLeaseGrants(dup); err == nil {
		t.Fatal("duplicate lease_id must fail")
	}
	for _, bad := range []LeaseGrant{
		{ID: "bad", Item: "a", TTL: 60},
		{ID: sampleLeaseID, Item: "", TTL: 60},
		{ID: sampleLeaseID, Item: "#bundle", TTL: 60},
		{ID: sampleLeaseID, Item: "#items", TTL: 60},
		{ID: sampleLeaseID, Item: "a", Field: "secret", TTL: 60},
		{ID: sampleLeaseID, Item: "a", RequestedField: "secret", TTL: 60},
		{ID: sampleLeaseID, Item: "a", TTL: 0},
		{ID: sampleLeaseID, Item: "a", TTL: MaxRevocableLeaseTTLSeconds + 1},
	} {
		if err := ValidateLeaseGrants([]LeaseGrant{bad}); err == nil {
			t.Fatalf("expected error for grant %+v", bad)
		}
	}
}

func TestBundlePayloadRevocableLeaseID(t *testing.T) {
	// 30d allowed when items carry valid lease_id.
	raw, err := EncodeBundlePayload(BundlePayload{
		Items: []BundlePayloadItem{
			{Env: "OPENAI_API_KEY", Item: "openai", Field: FieldPassword, Value: "val", LeaseID: sampleLeaseID},
		},
		LeaseTTL: MaxRevocableLeaseTTLSeconds,
	})
	if err != nil {
		t.Fatalf("EncodeBundlePayload 30d revocable failed: %v", err)
	}
	got, err := DecodeBundlePayload(raw, MaxRevocableLeaseTTLSeconds)
	if err != nil {
		t.Fatalf("DecodeBundlePayload 30d revocable failed: %v", err)
	}
	if got.Items[0].LeaseID != sampleLeaseID || got.LeaseTTL != MaxRevocableLeaseTTLSeconds {
		t.Fatalf("unexpected decoded revocable payload: %+v", got)
	}

	// Without lease_id, >8h must still fail (legacy cap preserved).
	if _, err := EncodeBundlePayload(BundlePayload{
		Items:    []BundlePayloadItem{{Env: "A", Item: "a", Value: "v"}},
		LeaseTTL: MaxLeaseTTLSeconds + 1,
	}); err == nil {
		t.Fatal("non-revocable BundlePayload must reject lease_ttl > 28800")
	}

	// With lease_id, lease_ttl == 0 must fail.
	if _, err := EncodeBundlePayload(BundlePayload{
		Items:    []BundlePayloadItem{{Env: "A", Item: "a", Value: "v", LeaseID: sampleLeaseID}},
		LeaseTTL: 0,
	}); err == nil {
		t.Fatal("lease_id with lease_ttl == 0 must fail")
	}

	// Duplicate or malformed lease_id must fail.
	if _, err := EncodeBundlePayload(BundlePayload{
		Items: []BundlePayloadItem{
			{Env: "A", Item: "a", Value: "v", LeaseID: sampleLeaseID},
			{Env: "B", Item: "b", Value: "v2", LeaseID: sampleLeaseID},
		},
		LeaseTTL: 3600,
	}); err == nil {
		t.Fatal("duplicate lease_id in BundlePayload must fail")
	}
	if _, err := EncodeBundlePayload(BundlePayload{
		Items:    []BundlePayloadItem{{Env: "A", Item: "a", Value: "v", LeaseID: "not-hex"}},
		LeaseTTL: 3600,
	}); err == nil {
		t.Fatal("invalid lease_id in BundlePayload must fail")
	}
}

func TestLeaseUnlockAndDiskWriteAuditValidation(t *testing.T) {
	if err := (LeaseUnlockRequest{Item: "openai", Field: FieldPassword, Delivery: DeliveryEphemeral}).Validate(); err != nil {
		t.Fatalf("valid unlock failed: %v", err)
	}
	for _, bad := range []LeaseUnlockRequest{
		{Item: "openai", Delivery: DeliveryFile},
		{Item: "openai", Delivery: ""},
		{Item: "", Delivery: DeliveryEphemeral},
		{Item: "#bundle", Delivery: DeliveryEphemeral},
		{Item: "openai", Field: "bad", Delivery: DeliveryEphemeral},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("expected unlock error for %+v", bad)
		}
	}

	cleaned, err := SanitizeDiskWritePath("  /home/ubuntu/\x00app/\n.env\r\t ")
	if err != nil || cleaned != "/home/ubuntu/app/.env" {
		t.Fatalf("SanitizeDiskWritePath = (%q, %v)", cleaned, err)
	}
	if _, err := SanitizeDiskWritePath("\x00\n\t"); err == nil {
		t.Fatal("control-only path must fail")
	}
	if _, err := SanitizeDiskWritePath(strings.Repeat("a", MaxDiskWritePathBytes+1)); err == nil {
		t.Fatal("overlong path must fail")
	}

	okAudit := DiskWriteAuditRequest{
		RequestID: "req-1",
		Path:      "/home/ubuntu/app/.env",
		EnvKey:    "OPENAI_API_KEY",
		WrittenAt: "2026-12-11T07:45:00Z",
	}
	if err := okAudit.Validate(); err != nil {
		t.Fatalf("valid disk write audit failed: %v", err)
	}
	for _, bad := range []DiskWriteAuditRequest{
		{RequestID: "", Path: "/tmp/.env"},
		{RequestID: "req-1", Path: ""},
		{RequestID: "req-1", Path: "/tmp/.env", EnvKey: "BAD-KEY"},
		{RequestID: "req-1", Path: "/tmp/.env", WrittenAt: "not-a-time"},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("expected audit error for %+v", bad)
		}
	}

	// Ensure LeaseView JSON never has a broker_share field.
	rawView, err := json.Marshal(LeaseView{
		ID:       sampleLeaseID2,
		DeviceID: "dev1",
		Item:     "openai",
		Mode:     LeaseModeNoDisk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawView), "broker_share") {
		t.Fatalf("LeaseView must never serialize broker_share: %s", string(rawView))
	}
}

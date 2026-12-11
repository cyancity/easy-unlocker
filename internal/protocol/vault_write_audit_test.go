package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func validVaultWriteAuditRequest() VaultWriteAuditRequest {
	return VaultWriteAuditRequest{
		RequestID:           "req-123",
		Item:                "android-google-services",
		Field:               FieldNote,
		Action:              VaultWriteActionAdded,
		VaultItemID:         "item-id-1",
		VaultRev:            7,
		RequesterDeviceID:   "dev-requester",
		RequesterDeviceName: "build box",
		WrittenAt:           "2026-12-11T16:00:00Z",
	}
}

func TestVaultWriteAuditRequestValidation(t *testing.T) {
	if err := validVaultWriteAuditRequest().Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*VaultWriteAuditRequest)
	}{
		{"missing request", func(r *VaultWriteAuditRequest) { r.RequestID = "" }},
		{"missing item", func(r *VaultWriteAuditRequest) { r.Item = "" }},
		{"reserved item", func(r *VaultWriteAuditRequest) { r.Item = "#bundle" }},
		{"bad field", func(r *VaultWriteAuditRequest) { r.Field = "secret" }},
		{"bad action", func(r *VaultWriteAuditRequest) { r.Action = "updated" }},
		{"missing rev", func(r *VaultWriteAuditRequest) { r.VaultRev = 0 }},
		{"huge rev", func(r *VaultWriteAuditRequest) { r.VaultRev = 1 << 53 }},
		{"control in item", func(r *VaultWriteAuditRequest) { r.Item = "bad\nitem" }},
		{"format in device", func(r *VaultWriteAuditRequest) { r.RequesterDeviceName = "bad\u200bname" }},
		{"bad time", func(r *VaultWriteAuditRequest) { r.WrittenAt = "yesterday" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validVaultWriteAuditRequest()
			tc.mutate(&req)
			if err := req.Validate(); err == nil {
				t.Fatal("invalid request accepted")
			}
		})
	}
}

func TestVaultWriteAuditSharedParityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "vault_write_audit_parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name     string         `json:"name"`
			Body     map[string]any `json:"body"`
			ExpectOK bool           `json:"expect_ok"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			encoded, err := json.Marshal(tc.Body)
			if err != nil {
				t.Fatal(err)
			}
			var req VaultWriteAuditRequest
			if err := json.Unmarshal(encoded, &req); err != nil {
				if tc.ExpectOK {
					t.Fatalf("valid fixture failed decode: %v", err)
				}
				return
			}
			if got := req.Validate() == nil; got != tc.ExpectOK {
				t.Fatalf("Validate ok=%v, want %v (err=%v)", got, tc.ExpectOK, req.Validate())
			}
		})
	}
}

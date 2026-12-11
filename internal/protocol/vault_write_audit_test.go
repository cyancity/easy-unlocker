package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
		{"nul in optional id", func(r *VaultWriteAuditRequest) { r.RequesterDeviceID = "dev\x00x" }},
		{"bidi in optional name", func(r *VaultWriteAuditRequest) { r.RequesterDeviceName = "dev\u202ename" }},
		{"whitespace-only optional id", func(r *VaultWriteAuditRequest) { r.VaultItemID = " \u200b\t" }},
		{"oversized whitespace optional id", func(r *VaultWriteAuditRequest) { r.VaultItemID = strings.Repeat(" ", 20000) }},
		{"request id edge whitespace", func(r *VaultWriteAuditRequest) { r.RequestID = " " + r.RequestID }},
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

func TestDecodeVaultWriteAuditJSONRejectsCaseAndNonIntegerRepresentations(t *testing.T) {
	valid := `{"request_id":"req-strict","item":"strict-item","field":"password","action":"added","vault_rev":1}`
	if _, err := DecodeVaultWriteAuditJSON([]byte(valid)); err != nil {
		t.Fatalf("valid strict body rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"uppercase key": strings.Replace(valid, `"request_id"`, `"REQUEST_ID"`, 1),
		"decimal rev":   strings.Replace(valid, `"vault_rev":1`, `"vault_rev":1.0`, 1),
		"exponent rev":  strings.Replace(valid, `"vault_rev":1`, `"vault_rev":1e2`, 1),
		"trailing data": valid + ` garbage`,
	} {
		if _, err := DecodeVaultWriteAuditJSON([]byte(raw)); err == nil {
			t.Fatalf("%s accepted", name)
		}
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
			var decodeErr error
			req, decodeErr = DecodeVaultWriteAuditJSON(encoded)
			if decodeErr != nil {
				if tc.ExpectOK {
					t.Fatalf("valid fixture failed decode: %v", decodeErr)
				}
				return
			}
			if got := req.Validate() == nil; got != tc.ExpectOK {
				t.Fatalf("Validate ok=%v, want %v (err=%v)", got, tc.ExpectOK, req.Validate())
			}
		})
	}
}

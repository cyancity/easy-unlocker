package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

const (
	// VaultWriteActionAdded is the only action this audit endpoint accepts today:
	// overwrite remains phone-approved and does not need an after-the-fact alert.
	VaultWriteActionAdded = "added"

	// Vault-write audit uses the same time retention as disk-write audit, but
	// keeps more metadata events and a separate request_id index so a burst cannot
	// immediately erase either the user-visible alert or idempotency state.
	VaultWriteEventRetentionSeconds      = DiskWriteEventRetentionSeconds
	MaxVaultWriteEventsPerTenant         = 200
	VaultWriteRequestIDRetentionSeconds  = DiskWriteEventRetentionSeconds
	MaxVaultWriteRequestIDsPerTenant     = 1000
	MaxVaultWriteAuditPerDevicePerMinute = 30
	MaxVaultWritePushPerTenantPerMinute  = 10
	VaultWriteMaxFutureSkewSeconds       = 300

	maxVaultWriteAuditRev = 1<<53 - 1
)

// VaultWriteAuditRequest is POSTed by the approval device after it has written
// a newly added item to the vault. It carries metadata only; there is deliberately
// no value, note, filename, or content field.
type VaultWriteAuditRequest struct {
	RequestID           string `json:"request_id"`
	Item                string `json:"item"`
	Field               string `json:"field,omitempty"`
	Action              string `json:"action"`
	VaultItemID         string `json:"vault_item_id,omitempty"`
	VaultRev            int64  `json:"vault_rev"`
	RequesterDeviceID   string `json:"requester_device_id,omitempty"`
	RequesterDeviceName string `json:"requester_device_name,omitempty"`
	WrittenAt           string `json:"written_at,omitempty"`
}

// VaultWriteEvent is the approver-visible audit record. The writer device is
// attached by Broker from its authenticated device token, not trusted from the body.
type VaultWriteEvent struct {
	ID                  string `json:"id"`
	RequestID           string `json:"request_id"`
	WriterDeviceID      string `json:"writer_device_id,omitempty"`
	WriterDeviceName    string `json:"writer_device_name,omitempty"`
	RequesterDeviceID   string `json:"requester_device_id,omitempty"`
	RequesterDeviceName string `json:"requester_device_name,omitempty"`
	Item                string `json:"item"`
	Field               string `json:"field,omitempty"`
	Action              string `json:"action"`
	VaultItemID         string `json:"vault_item_id,omitempty"`
	VaultRev            int64  `json:"vault_rev"`
	WrittenAt           string `json:"written_at"`
	CreatedAt           string `json:"created_at"`
}

// VaultWriteEventListResponse is GET /v1/device/vault-write-events.
type VaultWriteEventListResponse struct {
	Events []VaultWriteEvent `json:"events"`
}

func validateVaultWriteAuditText(name, value string, maxBytes int, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", name)
		}
		return nil
	}
	if len(value) > maxBytes {
		return fmt.Errorf("%s is too long", name)
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%s contains control or format characters", name)
		}
	}
	if TrimSpaceOrFormat(value) == "" {
		return fmt.Errorf("%s must not be whitespace-only", name)
	}
	return nil
}

var allowedVaultWriteAuditKeys = map[string]bool{
	"request_id": true, "item": true, "field": true, "action": true,
	"vault_item_id": true, "vault_rev": true,
	"requester_device_id": true, "requester_device_name": true, "written_at": true,
}

// DecodeVaultWriteAuditJSON strictly decodes the audit endpoint body. Key case is
// significant and vault_rev keeps encoding/json's integer-only representation rules
// (1.0 and 1e2 are rejected), matching the Worker lexical check.
func DecodeVaultWriteAuditJSON(raw []byte) (VaultWriteAuditRequest, error) {
	if _, err := ParseStrictJSONObject(raw, allowedVaultWriteAuditKeys); err != nil {
		return VaultWriteAuditRequest{}, err
	}
	var req VaultWriteAuditRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return VaultWriteAuditRequest{}, err
	}
	return req, nil
}

// Validate checks POST /v1/audit/vault-write. Audit events are broker-visible
// UI metadata, not a data transport, so oversized or control-bearing fields are rejected.
func (r VaultWriteAuditRequest) Validate() error {
	if err := validateVaultWriteAuditText("request_id", r.RequestID, 128, true); err != nil {
		return err
	}
	if TrimSpaceOrFormat(r.RequestID) != r.RequestID {
		return errors.New("request_id must not have leading or trailing whitespace")
	}
	if err := validateVaultWriteAuditText("item", r.Item, 200, true); err != nil {
		return err
	}
	if TrimSpaceOrFormat(r.Item) != r.Item {
		return errors.New("item must not have leading or trailing whitespace")
	}
	if strings.HasPrefix(r.Item, "#") || IsReservedItemName(r.Item) {
		return errors.New("item cannot be a reserved name")
	}
	if r.Field != FieldPassword && r.Field != FieldNote {
		return errors.New("field must be password or note")
	}
	if r.Action != VaultWriteActionAdded {
		return errors.New("action must be added")
	}
	if err := validateVaultWriteAuditText("vault_item_id", r.VaultItemID, 128, false); err != nil {
		return err
	}
	if r.VaultRev < 1 || r.VaultRev > maxVaultWriteAuditRev {
		return errors.New("vault_rev is invalid")
	}
	if err := validateVaultWriteAuditText("requester_device_id", r.RequesterDeviceID, 128, false); err != nil {
		return err
	}
	if err := validateVaultWriteAuditText("requester_device_name", r.RequesterDeviceName, 128, false); err != nil {
		return err
	}
	if r.RequesterDeviceName != "" && r.RequesterDeviceID == "" {
		return errors.New("requester_device_name requires requester_device_id")
	}
	if r.WrittenAt != "" {
		if _, ok := ParseStrictRFC3339(r.WrittenAt); !ok {
			return errors.New("written_at must be RFC3339")
		}
	}
	return nil
}

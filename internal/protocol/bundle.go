package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	BundlePayloadVersion = 1
	BundlePayloadKind    = "bundle"
)

// BundleItem describes one requested variable-to-vault-item mapping in a #bundle request.
type BundleItem struct {
	Env   string `json:"env"`
	Item  string `json:"item"`
	Field string `json:"field,omitempty"`

	// Mount is requester-local delivery metadata, deliberately never serialized:
	// Broker and the approval UI do not need the temporary filename to release a value.
	Mount string `json:"-"`
}

// BundlePayloadItem is one approved entry inside the sealed bundle payload returned by the approver.
type BundlePayloadItem struct {
	Env     string `json:"env"`
	Item    string `json:"item"`
	Field   string `json:"field,omitempty"`
	Value   string `json:"value"`
	LeaseID string `json:"lease_id,omitempty"`
}

// BundlePayload is the JSON envelope sealed with v2 boxpayload for #bundle or leased single-item responses.
type BundlePayload struct {
	Version  int                 `json:"v"`
	Kind     string              `json:"kind"`
	Items    []BundlePayloadItem `json:"items"`
	LeaseTTL int                 `json:"lease_ttl"`
}

// IsReservedItemName reports whether name (stripped of any Unicode space/control/format chars,
// case-insensitive) is a protocol-reserved item identifier.
func IsReservedItemName(name string) bool {
	trimmed := TrimSpaceOrFormat(name)
	return strings.EqualFold(trimmed, ReservedListItem) || strings.EqualFold(trimmed, ReservedBundleItem)
}

// IsBundleItemName reports whether name (stripped of any Unicode space/control/format chars,
// case-insensitive) refers to the reserved #bundle item.
func IsBundleItemName(name string) bool {
	return strings.EqualFold(TrimSpaceOrFormat(name), ReservedBundleItem)
}

// ValidateEnvName checks ^[A-Za-z_][A-Za-z0-9_]*$ with length <= MaxEnvNameLen.
func ValidateEnvName(name string) error {
	if name == "" || len(name) > MaxEnvNameLen {
		return fmt.Errorf("env name must be 1..%d ASCII characters", MaxEnvNameLen)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter && c != '_' {
				return fmt.Errorf("invalid env name %q", name)
			}
		} else if !isLetter && !isDigit && c != '_' {
			return fmt.Errorf("invalid env name %q", name)
		}
	}
	return nil
}

func validateBundleFields(r Request) error {
	if IsReservedItemName(r.Item) && r.Item != ReservedListItem && r.Item != ReservedBundleItem {
		return errors.New("reserved item name must match exact canonical form")
	}
	isBundle := r.Item == ReservedBundleItem
	hasItems := len(r.Items) > 0
	if isBundle && !hasItems {
		return errors.New("items is required when item is #bundle")
	}
	if !isBundle && hasItems {
		return errors.New("items is only allowed when item is #bundle")
	}
	if !isBundle {
		return nil
	}
	if r.Mode != ModeWrite {
		return errors.New("#bundle requires mode=write")
	}
	if strings.TrimSpace(r.SealPublicKey) == "" {
		return errors.New("seal_public_key is required for #bundle")
	}
	if r.Delivery != DeliveryEphemeral {
		return errors.New("delivery must be ephemeral for #bundle")
	}
	if len(r.Items) > MaxBundleItems {
		return fmt.Errorf("items must have at most %d entries", MaxBundleItems)
	}
	seen := make(map[string]struct{}, len(r.Items))
	for i, it := range r.Items {
		if err := ValidateEnvName(it.Env); err != nil {
			return fmt.Errorf("items[%d]: %w", i, err)
		}
		if _, dup := seen[it.Env]; dup {
			return fmt.Errorf("items[%d]: duplicate env %q", i, it.Env)
		}
		seen[it.Env] = struct{}{}
		trimmedItem := strings.TrimSpace(it.Item)
		if trimmedItem == "" {
			return fmt.Errorf("items[%d]: item is required", i)
		}
		if len(it.Item) > 256 {
			return fmt.Errorf("items[%d]: item is too long", i)
		}
		if IsReservedItemName(it.Item) {
			return fmt.Errorf("items[%d]: item cannot be a reserved name", i)
		}
		if it.Field != "" && it.Field != FieldPassword && it.Field != FieldNote {
			return fmt.Errorf("items[%d]: field must be %q or %q", i, FieldPassword, FieldNote)
		}
	}
	return nil
}

// Validate checks BundlePayload invariants. When requestedLeaseTTL >= 0, LeaseTTL must not exceed it.
func (p BundlePayload) Validate(requestedLeaseTTL int) error {
	if p.Version != BundlePayloadVersion {
		return fmt.Errorf("unsupported bundle payload version %d", p.Version)
	}
	if p.Kind != BundlePayloadKind {
		return fmt.Errorf("unexpected bundle payload kind %q", p.Kind)
	}
	if p.Items == nil {
		return errors.New("bundle payload missing items")
	}
	if len(p.Items) > MaxBundleItems {
		return fmt.Errorf("bundle payload exceeds %d items", MaxBundleItems)
	}
	hasLeaseID := false
	seenLeaseIDs := make(map[string]struct{}, len(p.Items))
	seen := make(map[string]struct{}, len(p.Items))
	for i, it := range p.Items {
		if err := ValidateEnvName(it.Env); err != nil {
			return fmt.Errorf("bundle items[%d]: %w", i, err)
		}
		if _, dup := seen[it.Env]; dup {
			return fmt.Errorf("bundle items[%d]: duplicate env %q", i, it.Env)
		}
		seen[it.Env] = struct{}{}
		// Item display name in an approved bundle payload is advisory metadata (CLI uses env + value);
		// do not discard an approved payload solely because the vault display name exceeds 256 bytes.
		if TrimSpaceOrFormat(it.Item) == "" || IsReservedItemName(it.Item) {
			return fmt.Errorf("bundle items[%d]: invalid item name", i)
		}
		if it.Field != "" && it.Field != FieldPassword && it.Field != FieldNote {
			return fmt.Errorf("bundle items[%d]: invalid field %q", i, it.Field)
		}
		if it.LeaseID != "" {
			if !IsValidLeaseID(it.LeaseID) {
				return fmt.Errorf("bundle items[%d]: invalid lease_id", i)
			}
			if _, dup := seenLeaseIDs[it.LeaseID]; dup {
				return fmt.Errorf("bundle items[%d]: duplicate lease_id", i)
			}
			seenLeaseIDs[it.LeaseID] = struct{}{}
			hasLeaseID = true
		}
	}
	maxLeaseTTL := MaxLeaseTTLSeconds
	if hasLeaseID {
		if p.LeaseTTL == 0 {
			return errors.New("bundle payload lease_id requires positive lease_ttl")
		}
		maxLeaseTTL = MaxRevocableLeaseTTLSeconds
	}
	if p.LeaseTTL < 0 || p.LeaseTTL > maxLeaseTTL {
		return fmt.Errorf("bundle payload lease_ttl out of range: %d", p.LeaseTTL)
	}
	if requestedLeaseTTL >= 0 && p.LeaseTTL > requestedLeaseTTL {
		return fmt.Errorf("bundle payload lease_ttl %d exceeds requested %d", p.LeaseTTL, requestedLeaseTTL)
	}
	return nil
}

// EncodeBundlePayload validates and JSON-encodes a BundlePayload.
func EncodeBundlePayload(p BundlePayload) ([]byte, error) {
	if p.Version == 0 {
		p.Version = BundlePayloadVersion
	}
	if p.Kind == "" {
		p.Kind = BundlePayloadKind
	}
	if p.Items == nil {
		p.Items = []BundlePayloadItem{}
	}
	if err := p.Validate(-1); err != nil {
		return nil, err
	}
	return json.Marshal(p)
}

// DecodeBundlePayload strictly parses and validates a sealed BundlePayload.
// Non-JSON, unknown fields, trailing data, or raw secret strings from older approver apps are rejected.
func DecodeBundlePayload(raw []byte, requestedLeaseTTL int) (BundlePayload, error) {
	var p BundlePayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return BundlePayload{}, errors.New("payload is not a valid bundle JSON")
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		return BundlePayload{}, errors.New("payload is not a valid bundle JSON")
	}
	if err := p.Validate(requestedLeaseTTL); err != nil {
		return BundlePayload{}, err
	}
	return p, nil
}

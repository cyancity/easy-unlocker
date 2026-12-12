package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// IsSpaceOrFormatRune matches all whitespace, control, and format characters (including NEL U+0085 and BOM U+FEFF).
func IsSpaceOrFormatRune(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u0085' || r == '\ufeff'
}

// TrimSpaceOrFormat strips leading/trailing Unicode whitespace, control, and format characters.
func TrimSpaceOrFormat(s string) string {
	return strings.TrimFunc(s, IsSpaceOrFormatRune)
}

// TruncateCodePoints truncates s to at most maxRunes Unicode code points without splitting UTF-8 sequences.
func TruncateCodePoints(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}

// ParseStrictJSONObject decodes a single JSON object (rejecting null, arrays, scalars, trailing data,
// unknown keys, and case-mismatched keys). Keys are matched case-sensitively against allowed.
func ParseStrictJSONObject(raw []byte, allowed map[string]bool) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var fields map[string]json.RawMessage
	if err := dec.Decode(&fields); err != nil {
		return nil, err
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing JSON data")
	}
	if fields == nil {
		return nil, errors.New("expected JSON object")
	}
	for k := range fields {
		if !allowed[k] {
			return nil, fmt.Errorf("unknown field %q", k)
		}
	}
	return fields, nil
}

// ParseStrictInt64 parses a JSON number that represents an exact integer, matching
// JavaScript's Number.isSafeInteger semantics (including 7200.0 and 1e2).
func ParseStrictInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' ||
		bytes.Equal(trimmed, []byte("true")) || bytes.Equal(trimmed, []byte("false")) || bytes.Equal(trimmed, []byte("null")) {
		return 0, errors.New("expected integer number")
	}
	s := string(trimmed)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n < -(1<<53)+1 || n > 1<<53-1 {
			return 0, errors.New("integer out of range")
		}
		return n, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return 0, errors.New("expected integer number")
	}
	if f < -(1<<53)+1 || f > 1<<53-1 {
		return 0, errors.New("integer out of range")
	}
	return int64(f), nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// ParseStrictInt parses a JSON number that represents an exact integer (including 7200.0 and 1e2),
// matching JavaScript's `typeof v === "number" && Number.isInteger(v)`.
func ParseStrictInt(raw json.RawMessage) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' ||
		bytes.Equal(trimmed, []byte("true")) || bytes.Equal(trimmed, []byte("false")) || bytes.Equal(trimmed, []byte("null")) {
		return 0, errors.New("expected integer number")
	}
	s := string(trimmed)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, errors.New("integer out of range")
		}
		return int(n), nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return 0, errors.New("expected integer number")
	}
	if f < math.MinInt32 || f > math.MaxInt32 {
		return 0, errors.New("integer out of range")
	}
	return int(f), nil
}

func parseOptionalString(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || isJSONNull(raw) {
		return "", nil
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", errors.New("expected string")
	}
	return out, nil
}

func parseOptionalInt(raw json.RawMessage) (int, error) {
	if len(raw) == 0 || isJSONNull(raw) {
		return 0, nil
	}
	return ParseStrictInt(raw)
}

var allowedRequestKeys = map[string]bool{
	"item":            true,
	"mode":            true,
	"purpose":         true,
	"ttl":             true,
	"target":          true,
	"requester":       true,
	"delivery":        true,
	"field":           true,
	"public_key":      true,
	"ssh_user":        true,
	"cert_ttl":        true,
	"seal_public_key": true,
	"request_key":     true,
	"items":           true,
	"put_payload":     true,
	"lease_ttl":       true,
	"lease_mode":      true,
	"command_display": true,
}

var allowedBundleItemKeys = map[string]bool{
	"env":   true,
	"item":  true,
	"field": true,
}

// DecodeRequestJSON strictly decodes POST /v1/request JSON with case-sensitive keys,
// rejecting unknown fields and matching JavaScript integer semantics on numeric fields.
func DecodeRequestJSON(raw []byte) (Request, error) {
	fields, err := ParseStrictJSONObject(raw, allowedRequestKeys)
	if err != nil {
		return Request{}, err
	}
	var req Request
	strBindings := []struct {
		key string
		dst *string
	}{
		{"item", &req.Item},
		{"mode", &req.Mode},
		{"purpose", &req.Purpose},
		{"target", &req.Target},
		{"requester", &req.Requester},
		{"delivery", &req.Delivery},
		{"field", &req.Field},
		{"public_key", &req.PublicKey},
		{"ssh_user", &req.SSHUser},
		{"seal_public_key", &req.SealPublicKey},
		{"request_key", &req.RequestKey},
		{"put_payload", &req.PutPayload},
		{"lease_mode", &req.LeaseMode},
		{"command_display", &req.CommandDisplay},
	}
	for _, b := range strBindings {
		if v, ok := fields[b.key]; ok {
			s, perr := parseOptionalString(v)
			if perr != nil {
				return Request{}, fmt.Errorf("%s must be a string", b.key)
			}
			*b.dst = s
		}
	}
	if v, ok := fields["ttl"]; ok {
		n, perr := ParseStrictInt(v)
		if perr != nil {
			return Request{}, errors.New("ttl must be an integer")
		}
		req.TTL = n
	}
	if v, ok := fields["cert_ttl"]; ok {
		n, perr := parseOptionalInt(v)
		if perr != nil {
			return Request{}, errors.New("cert_ttl must be an integer")
		}
		req.CertTTL = n
	}
	if v, ok := fields["lease_ttl"]; ok {
		n, perr := parseOptionalInt(v)
		if perr != nil {
			return Request{}, errors.New("lease_ttl must be an integer")
		}
		req.LeaseTTL = n
	}
	if v, ok := fields["items"]; ok && !isJSONNull(v) {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(v, &rawItems); err != nil {
			return Request{}, errors.New("items must be an array")
		}
		req.Items = make([]BundleItem, 0, len(rawItems))
		for i, elem := range rawItems {
			obj, oerr := ParseStrictJSONObject(elem, allowedBundleItemKeys)
			if oerr != nil {
				return Request{}, fmt.Errorf("items[%d]: %w", i, oerr)
			}
			var bi BundleItem
			if b, ok := obj["env"]; ok {
				if bi.Env, err = parseOptionalString(b); err != nil {
					return Request{}, fmt.Errorf("items[%d]: env must be a string", i)
				}
			}
			if b, ok := obj["item"]; ok {
				if bi.Item, err = parseOptionalString(b); err != nil {
					return Request{}, fmt.Errorf("items[%d]: item must be a string", i)
				}
			}
			if b, ok := obj["field"]; ok {
				if bi.Field, err = parseOptionalString(b); err != nil {
					return Request{}, fmt.Errorf("items[%d]: field must be a string", i)
				}
			}
			req.Items = append(req.Items, bi)
		}
	}
	return req, nil
}

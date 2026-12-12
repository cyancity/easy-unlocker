package protocol

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxPutPlaintextBytes 是单条入库原文硬上限。整库同步上限是 2MiB，单条不能把它撑爆。
	MaxPutPlaintextBytes = 128 << 10
	// MaxPutPayloadEnvelopeBytes 覆盖 128KiB 明文 + JSON 字段 + base64/X25519/AES-GCM 信封开销。
	MaxPutPayloadEnvelopeBytes = 192 << 10
	// MaxPutRequestBodyBytes 是 POST /v1/request 在 mode=put 时的 HTTP 体上限。
	MaxPutRequestBodyBytes = 256 << 10
	// MaxPutAliases 是单条写入最多携带的别名数。
	MaxPutAliases = 8

	// PutPayloadVersion 2 binds seal_public_key into the sealed payload.
	// Approvers (desktop and Android) require v2 and reject v1 payloads
	// explicitly, so an old CLI fails closed instead of being silently
	// processed without receipt-key binding.
	PutPayloadVersion = 2
	PutPayloadKind    = "put"

	PutCategoryLogin = "login"
	PutCategoryTOTP  = "totp"
	PutCategoryAPI   = "api"
	PutCategoryToken = "token"
	PutCategoryDB    = "db"
	PutCategoryKey   = "key"

	PutConflictFail      = "fail"
	PutConflictSkip      = "skip"
	PutConflictOverwrite = "overwrite"
)

// PutPayload 是 mode=put 密封信封里的明文 JSON。它只能出现在 intake_pub 加密的
// boxpayload 内，Broker 与日志绝不能看到 value。
type PutPayload struct {
	Version     int      `json:"v"`
	Kind        string   `json:"kind"`
	Item        string   `json:"item"`
	Aliases     []string `json:"aliases,omitempty"`
	Category    string   `json:"category"`
	Field       string   `json:"field"`
	Value       string   `json:"value"`
	CreatedAt   int64    `json:"created_at"`
	Filename    string   `json:"filename,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	OnConflict  string   `json:"on_conflict"`
	Origin      string   `json:"origin,omitempty"`
	// SealPublicKey binds the one-time receipt public key into the sealed
	// payload so a broker cannot swap view.SealPublicKey undetected: approvers
	// must require it to equal the outer request field before writing.
	SealPublicKey string `json:"seal_public_key,omitempty"`
}

// PutBinding 是 mode=put boxpayload 的 HKDF info/AAD。request_key 是客户端事先生成的
// 128-bit 幂等键，因此不需要为拿服务端 request_id 增加两阶段协议；Broker 用别的
// request_key 重放同一信封时，批准端解不开。
func PutBinding(requestKey string) string {
	return "easy-unlocker/v1/put/" + requestKey
}

// IntakeKeyPut 是 POST /v1/vault/intake-key 的请求体。
type IntakeKeyPut struct {
	IntakePub string `json:"intake_pub"`
	// Replace must be explicit when overwriting a different existing tenant key.
	Replace bool `json:"replace,omitempty"`
}

var allowedIntakeKeyPutKeys = map[string]bool{"intake_pub": true, "replace": true}

func DecodeIntakeKeyPutJSON(raw []byte) (IntakeKeyPut, error) {
	if _, err := ParseStrictJSONObject(raw, allowedIntakeKeyPutKeys); err != nil {
		return IntakeKeyPut{}, err
	}
	var body IntakeKeyPut
	if err := json.Unmarshal(raw, &body); err != nil {
		return IntakeKeyPut{}, err
	}
	return body, nil
}

// IntakeKeyResponse 是 intake key 查询与登记响应；它只是公钥，不含 vault key 材料。
type IntakeKeyResponse struct {
	IntakePub string `json:"intake_pub"`
	UpdatedAt string `json:"updated_at"`
}

func ValidateIntakePublicKey(encoded string) error {
	if strings.TrimSpace(encoded) != encoded || encoded == "" {
		return errors.New("intake_pub must be a base64url X25519 public key")
	}
	if !IsValidX25519PublicKey(encoded) {
		return errors.New("intake_pub must be a non-low-order base64url X25519 public key")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(encoded)
	if base64.RawURLEncoding.EncodeToString(raw) != encoded {
		return errors.New("intake_pub must be canonical base64url")
	}
	return nil
}

// IntakePublicKeyFingerprint returns the six-digit human fingerprint used when
// pinning a tenant write-intake key. It is SHA-256 over a domain separator plus
// the raw 32-byte public key, first 32 bits modulo one million, shown as two
// groups of three digits.
func IntakePublicKeyFingerprint(encoded string) (string, error) {
	if err := ValidateIntakePublicKey(encoded); err != nil {
		return "", err
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte("easy-unlocker/v1/intake-fingerprint/"), raw...))
	n := binary.BigEndian.Uint32(sum[:4]) % 1000000
	return fmt.Sprintf("%03d %03d", n/1000, n%1000), nil
}

const (
	// PutPayloadMaxClockSkewSeconds is the approval-side freshness window. Brokers
	// cannot read the sealed payload, so approval devices must enforce it in
	// addition to validating presence/shape here.
	PutPayloadMaxClockSkewSeconds = 300
	maxPutPayloadCreatedAt        = 1<<53 - 1
)

func validConflictPolicy(value string) bool {
	return value == PutConflictFail || value == PutConflictSkip || value == PutConflictOverwrite
}

func validatePutName(name, what string) error {
	if !utf8.ValidString(name) {
		return fmt.Errorf("%s must be valid UTF-8", what)
	}
	if TrimSpaceOrFormat(name) != name || strings.TrimSpace(name) != name {
		return fmt.Errorf("%s must not have leading or trailing whitespace", what)
	}
	trimmed := name
	if TrimSpaceOrFormat(trimmed) == "" {
		return fmt.Errorf("%s is required", what)
	}
	// 与 vaultwrite.CleanItemName 对齐：入库名最长 200 字节、不能拿 # 开头、
	// 不能含控制或 Unicode 格式字符，避免批准页出现不可见混淆。
	if len(trimmed) > 200 {
		return fmt.Errorf("%s is too long", what)
	}
	if strings.HasPrefix(trimmed, "#") || IsReservedItemName(trimmed) {
		return fmt.Errorf("%s cannot be a reserved name", what)
	}
	if strings.IndexFunc(trimmed, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return fmt.Errorf("%s contains control or format characters", what)
	}
	return nil
}

func validateNoControl(value, what string, maxBytes int) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", what)
	}
	if len(value) > maxBytes {
		return fmt.Errorf("%s is too long", what)
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%s contains control or format characters", what)
		}
	}
	return nil
}

// Validate checks the plaintext payload invariants after the approver opens the box.
func (p PutPayload) Validate() error {
	if p.Version != PutPayloadVersion {
		return fmt.Errorf("unsupported put payload version %d", p.Version)
	}
	if p.Kind != PutPayloadKind {
		return fmt.Errorf("unexpected put payload kind %q", p.Kind)
	}
	if err := validatePutName(p.Item, "item"); err != nil {
		return err
	}
	if len(p.Aliases) > MaxPutAliases {
		return fmt.Errorf("aliases must have at most %d entries", MaxPutAliases)
	}
	seen := []string{strings.TrimSpace(p.Item)}
	for i, alias := range p.Aliases {
		if err := validatePutName(alias, "alias"); err != nil {
			return fmt.Errorf("aliases[%d]: %w", i, err)
		}
		trimmedAlias := strings.TrimSpace(alias)
		for _, existing := range seen {
			if strings.EqualFold(existing, trimmedAlias) {
				return fmt.Errorf("aliases[%d]: duplicate item or alias", i)
			}
		}
		seen = append(seen, trimmedAlias)
	}
	switch p.Category {
	case PutCategoryLogin, PutCategoryTOTP, PutCategoryAPI, PutCategoryToken, PutCategoryDB, PutCategoryKey:
	default:
		return errors.New("category must be login, totp, api, token, db or key")
	}
	if p.Field != FieldPassword && p.Field != FieldNote {
		return errors.New("field must be password or note")
	}
	if !utf8.ValidString(p.Value) || strings.IndexByte(p.Value, 0) >= 0 {
		return errors.New("value must be UTF-8 without NUL bytes")
	}
	if len(p.Value) == 0 || strings.TrimSpace(p.Value) == "" {
		return errors.New("value is required")
	}
	if p.CreatedAt <= 0 || p.CreatedAt > maxPutPayloadCreatedAt {
		return errors.New("created_at is invalid")
	}
	if len(p.Value) > MaxPutPlaintextBytes {
		return fmt.Errorf("value must be at most %d bytes", MaxPutPlaintextBytes)
	}
	if p.Filename != "" {
		if err := validateNoControl(p.Filename, "filename", 255); err != nil {
			return err
		}
		if p.Filename == "." || p.Filename == ".." || strings.ContainsAny(p.Filename, `/\`) {
			return errors.New("filename must be a plain base name")
		}
	}
	if err := validateNoControl(p.ContentType, "content_type", 128); err != nil {
		return err
	}
	if !validConflictPolicy(p.OnConflict) {
		return errors.New("on_conflict must be fail, skip or overwrite")
	}
	if err := validateNoControl(p.Origin, "origin", 128); err != nil {
		return err
	}
	// Desktop and Android approvers enforce presence+match against the outer
	// request seal_public_key as policy before any write; the schema layer
	// only bounds the field so stored v2 payloads remain decodable.
	return validateNoControl(p.SealPublicKey, "seal_public_key", 128)
}

// ValidatePutPayloadFreshness is the approval-side replay window check. The
// payload shape validation cannot know the approver's clock, so callers that
// open a sealed put payload must invoke this before writing anything.
func ValidatePutPayloadFreshness(p PutPayload, nowUnix int64) error {
	if err := p.Validate(); err != nil {
		return err
	}
	delta := nowUnix - p.CreatedAt
	if delta < 0 {
		delta = -delta
	}
	if delta > PutPayloadMaxClockSkewSeconds {
		return errors.New("put payload is outside the freshness window")
	}
	return nil
}

// ValidatePutPayloadForRequest is the approval-side cross-check against the
// plaintext request metadata. The encrypted item is authoritative; a mismatch
// means the requester tried to show the broker/approver a different name and
// must be rejected rather than "helpfully" normalized.
func ValidatePutPayloadForRequest(req Request, p PutPayload) error {
	if req.Mode != ModePut {
		return errors.New("request is not put mode")
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if req.Item != p.Item {
		return errors.New("put payload item does not match request item")
	}
	return nil
}

// EncodePutPayload validates and JSON-encodes a payload before sealing to intake_pub.
func EncodePutPayload(p PutPayload) ([]byte, error) {
	if p.Version == 0 {
		p.Version = PutPayloadVersion
	}
	if p.Kind == "" {
		p.Kind = PutPayloadKind
	}
	if p.OnConflict == "" {
		p.OnConflict = PutConflictFail
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = time.Now().Unix()
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(p)
}

var allowedPutPayloadKeys = map[string]bool{
	"v": true, "kind": true, "item": true, "aliases": true, "category": true,
	"field": true, "value": true, "created_at": true, "filename": true,
	"content_type": true, "on_conflict": true, "origin": true, "seal_public_key": true,
}

var allowedPutReceiptKeys = map[string]bool{
	"v": true, "kind": true, "item": true, "field": true, "action": true,
	"vault_rev": true, "lease_id": true, "lease_ttl": true,
}

// decodePutJSON 严格解析单个 JSON 对象：先区分大小写拒绝未知键，再按目标类型解码。
func decodePutJSON(raw []byte, out any, allowed map[string]bool) error {
	if _, err := ParseStrictJSONObject(raw, allowed); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// DecodePutPayload strictly parses an opened payload. Unknown fields are rejected so a
// hostile or confused writer cannot smuggle instructions past the approver.
func DecodePutPayload(raw []byte) (PutPayload, error) {
	if !utf8.Valid(raw) {
		return PutPayload{}, errors.New("payload must be valid UTF-8")
	}
	var p PutPayload
	if err := decodePutJSON(raw, &p, allowedPutPayloadKeys); err != nil {
		return PutPayload{}, errors.New("payload is not a valid put JSON")
	}
	if err := p.Validate(); err != nil {
		return PutPayload{}, err
	}
	return p, nil
}

const (
	PutReceiptVersion = 1
	PutReceiptKind    = "put_receipt"

	PutActionAdded   = "added"
	PutActionUpdated = "updated"
	PutActionSkipped = "skipped"
	maxPutReceiptRev = 1<<53 - 1
)

// PutReceipt 是批准端密封回请求方的入库回执（不含任何凭据明文）。
// put 不允许顺带签发租约；lease_id/lease_ttl 仅用于识别并拒绝旧实现回执。
type PutReceipt struct {
	Version  int    `json:"v"`
	Kind     string `json:"kind"`
	Item     string `json:"item"`
	Field    string `json:"field"`
	Action   string `json:"action"`
	VaultRev int64  `json:"vault_rev,omitempty"`
	LeaseID  string `json:"lease_id,omitempty"`
	LeaseTTL int    `json:"lease_ttl,omitempty"`
}

func (r PutReceipt) Validate() error {
	if r.Version != PutReceiptVersion {
		return fmt.Errorf("unsupported put receipt version %d", r.Version)
	}
	if r.Kind != PutReceiptKind {
		return fmt.Errorf("unexpected put receipt kind %q", r.Kind)
	}
	if err := validatePutName(r.Item, "item"); err != nil {
		return err
	}
	if r.Field != FieldPassword && r.Field != FieldNote {
		return errors.New("field must be password or note")
	}
	if r.Action != PutActionAdded && r.Action != PutActionUpdated && r.Action != PutActionSkipped {
		return errors.New("action must be added, updated or skipped")
	}
	if r.VaultRev < 0 || r.VaultRev > maxPutReceiptRev || (r.Action != PutActionSkipped && r.VaultRev == 0) {
		return errors.New("vault_rev is invalid")
	}
	if r.LeaseID != "" || r.LeaseTTL != 0 {
		return errors.New("put receipt must not grant a lease")
	}
	return nil
}

func EncodePutReceipt(r PutReceipt) ([]byte, error) {
	if r.Version == 0 {
		r.Version = PutReceiptVersion
	}
	if r.Kind == "" {
		r.Kind = PutReceiptKind
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

func DecodePutReceipt(raw []byte) (PutReceipt, error) {
	if !utf8.Valid(raw) {
		return PutReceipt{}, errors.New("receipt must be valid UTF-8")
	}
	var r PutReceipt
	if err := decodePutJSON(raw, &r, allowedPutReceiptKeys); err != nil {
		return PutReceipt{}, errors.New("payload is not a valid put receipt JSON")
	}
	if err := r.Validate(); err != nil {
		return PutReceipt{}, err
	}
	return r, nil
}

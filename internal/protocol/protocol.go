package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// maxCertTTLSeconds 是 sign 请求能要的最长证书有效期（24 小时）。请求想挂多久等
// 批准由 TTL 控制，证书有效多久由 CertTTL 控制，两者独立。
const maxCertTTLSeconds = 86400

const (
	DecisionKindPutReceipt = "put_receipt"

	ModeSign  = "sign"
	ModeWrite = "write"
	ModePut   = "put"

	// Field 指出这次要放出条目的哪一栏。空串 = 不指定，由批准端自己决定
	// （与旧版行为一致）。
	//   FieldPassword：密码栏（短值：token、密码）
	//   FieldNote：备注栏（长文本：SSH 私钥、整段 .env）
	//
	// 请求方指定它只是「建议」：批准端始终可以让用户改，值放错了栏是用户看得见的。
	FieldPassword = "password"
	FieldNote     = "note"

	// Delivery 说明值怎么交到请求方。write 模式才有意义。
	//   DeliveryFile（默认，空串等价）：写到 target 指定的文件，内容会留在那台机器上。
	//   DeliveryEphemeral：只交给请求方进程（环境变量 / 匿名 fd），用完即焚，不落盘。
	DeliveryFile      = "file"
	DeliveryEphemeral = "ephemeral"

	// ReservedListItem 与 ReservedBundleItem 是协议保留条目名。
	ReservedListItem   = "#items"
	ReservedBundleItem = "#bundle"

	// MaxBundleItems 是单次批量请求最多携带的条目数。
	MaxBundleItems = 16
	// MaxLeaseTTLSeconds 是租约时长硬上限（8 小时）。
	MaxLeaseTTLSeconds = 28800
	// MaxEnvNameLen 是环境变量名最大长度。
	MaxEnvNameLen = 128

	StatusApproved = "approved"
	StatusDenied   = "denied"
	StatusExpired  = "expired"
	StatusFailed   = "failed"
)

// Request is the wire format for POST /v1/request. The public_key and ssh_user
// fields are optional M3 additions used only for SSH certificate requests;
// they never contain a private key.
type Request struct {
	Item      string `json:"item"`
	Mode      string `json:"mode"`
	Purpose   string `json:"purpose"`
	TTL       int    `json:"ttl"`
	Target    string `json:"target"`
	Requester string `json:"requester"`

	// Delivery 只描述放出方式，供手机展示与用户确认；Broker 不据此做任何加密动作。
	Delivery string `json:"delivery,omitempty"`

	// Field 指出这次要哪一栏（password / note）。空串 = 不指定，批准端自己决定。
	// 只对 write 模式有意义：sign 模式放出的是证书，没有栏可选。
	Field string `json:"field,omitempty"`

	PublicKey string `json:"public_key,omitempty"`
	SSHUser   string `json:"ssh_user,omitempty"`

	// CertTTL 是 sign 请求想要的证书有效期（秒）；0 = 由签发方用默认值。
	// 与 TTL（请求挂多久等批准）是独立的两个时间。
	CertTTL int `json:"cert_ttl,omitempty"`

	// SealPublicKey is the CLI's one-time X25519 public key (raw URL base64).
	// When set, the phone encrypts the secret to this key; Broker only forwards.
	SealPublicKey string `json:"seal_public_key,omitempty"`

	// RequestKey 是客户端生成的幂等键：长轮询被代理/断网掐断后，CLI 带同 key
	// 重发即可续等原请求，不会在手机上重复出现。空 = 老客户端，断线即取消。
	RequestKey string `json:"request_key,omitempty"`

	// Items 仅在 item == "#bundle" 时非空，携带批量请求的变量与条目映射。
	Items []BundleItem `json:"items,omitempty"`

	// PutPayload 仅在 mode == "put" 时非空，是密封给租户 intake_pub 的 v2 boxpayload。
	// Broker 只转发密文；明文形状见 PutPayload。
	PutPayload string `json:"put_payload,omitempty"`

	// LeaseTTL 请求的租约时长（秒）；0 表示仅这次。
	// 未指定 lease_mode 时上限 28800（8 小时）；lease_mode="revocable" 时上限 2592000（30 天）。
	LeaseTTL int `json:"lease_ttl,omitempty"`

	// LeaseMode 可选，仅允许 "revocable"（2-of-2 可吊销租约）。
	LeaseMode string `json:"lease_mode,omitempty"`

	// CommandDisplay is an optional human-readable rendering of the exact
	// command the requester will run with the released credential (MCP
	// credentials_exec sets it to the full quoted argv). Approvers must show
	// it verbatim so consent covers the actual command, not a generic hint.
	// Broker only forwards it; approvers treat it as display text, never as
	// an instruction to execute.
	CommandDisplay string `json:"command_display,omitempty"`
}

func (r Request) Validate(maxTTL int) error {
	if strings.TrimSpace(r.Item) == "" {
		return errors.New("item is required")
	}
	if len(r.Item) > 256 {
		return errors.New("item is too long")
	}
	if r.Mode != ModeSign && r.Mode != ModeWrite && r.Mode != ModePut {
		return fmt.Errorf("mode must be %q, %q or %q", ModeSign, ModeWrite, ModePut)
	}
	if strings.TrimSpace(r.Purpose) == "" {
		return errors.New("purpose is required")
	}
	if len(r.Purpose) > 4096 {
		return errors.New("purpose is too long")
	}
	if r.TTL < 1 {
		return errors.New("ttl must be positive")
	}
	if maxTTL > 0 && r.TTL > maxTTL {
		return fmt.Errorf("ttl must be at most %d seconds", maxTTL)
	}
	if len(r.Target) > 4096 {
		return errors.New("target is too long")
	}
	if r.Delivery != "" && r.Delivery != DeliveryFile && r.Delivery != DeliveryEphemeral {
		return fmt.Errorf("delivery must be %q or %q", DeliveryFile, DeliveryEphemeral)
	}
	if r.Field != "" && r.Field != FieldPassword && r.Field != FieldNote {
		return fmt.Errorf("field must be %q or %q", FieldPassword, FieldNote)
	}
	if len(r.Requester) > 512 {
		return errors.New("requester is too long")
	}
	if len(r.PublicKey) > 8192 {
		return errors.New("public_key is too long")
	}
	if len(r.SSHUser) > 256 {
		return errors.New("ssh_user is too long")
	}
	if err := validateNoControl(r.CommandDisplay, "command_display", 4096); err != nil {
		return err
	}
	if len(r.SealPublicKey) > 128 {
		return errors.New("seal_public_key is too long")
	}
	if len(r.RequestKey) > 128 {
		return errors.New("request_key is too long")
	}
	if r.CertTTL < 0 || r.CertTTL > maxCertTTLSeconds {
		return fmt.Errorf("cert_ttl must be at most %d seconds", maxCertTTLSeconds)
	}
	if r.LeaseMode != "" && r.LeaseMode != LeaseModeRevocable {
		return fmt.Errorf("lease_mode must be %q", LeaseModeRevocable)
	}
	maxLeaseTTL := MaxLeaseTTLSeconds
	if r.LeaseMode == LeaseModeRevocable {
		maxLeaseTTL = MaxRevocableLeaseTTLSeconds
	}
	if r.LeaseTTL < 0 || r.LeaseTTL > maxLeaseTTL {
		return fmt.Errorf("lease_ttl must be between 0 and %d seconds", maxLeaseTTL)
	}
	if r.Mode == ModeSign && (r.LeaseTTL > 0 || r.LeaseMode != "") {
		return errors.New("lease is not allowed for sign mode")
	}
	if r.Item == ReservedListItem && (r.LeaseTTL > 0 || r.LeaseMode != "") {
		return errors.New("lease is not allowed for #items")
	}
	if r.Delivery != DeliveryEphemeral && (r.LeaseTTL > 0 || r.LeaseMode != "") {
		return errors.New("lease is only allowed for ephemeral delivery")
	}
	if err := validateBundleFields(r); err != nil {
		return err
	}
	if r.Mode != ModePut && r.PutPayload != "" {
		return errors.New("put_payload is only allowed for put mode")
	}
	if r.Mode == ModePut {
		if err := validatePutName(r.Item, "item"); err != nil {
			return err
		}
		if len(r.RequestKey) < 16 || TrimSpaceOrFormat(r.RequestKey) != r.RequestKey || strings.IndexFunc(r.RequestKey, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return errors.New("put mode requires a random request_key of at least 16 bytes")
		}
		if strings.TrimSpace(r.PutPayload) == "" {
			return errors.New("put_payload is required for put mode")
		}
		if len(r.PutPayload) > MaxPutPayloadEnvelopeBytes {
			return errors.New("put_payload is too long")
		}
		if !strings.HasPrefix(r.PutPayload, "v2.") {
			return errors.New("put_payload must be a v2 boxpayload")
		}
		if r.Delivery != DeliveryEphemeral {
			return errors.New("delivery must be ephemeral for put mode")
		}
		if strings.TrimSpace(r.SealPublicKey) == "" {
			return errors.New("seal_public_key is required for put receipts")
		}
		if r.Target != "" || r.PublicKey != "" || r.SSHUser != "" || r.CertTTL != 0 || r.Field != "" {
			return errors.New("put mode does not allow target, field, sign fields or cert_ttl")
		}
		if r.LeaseTTL != 0 || r.LeaseMode != "" {
			return errors.New("put mode does not allow leases")
		}
	}
	// 服务端没有 CA：sign 只能由手机签发并密封回来，少了这两样请求永远批不下来。
	if r.Mode == ModeSign {
		if strings.TrimSpace(r.PublicKey) == "" {
			return errors.New("public_key is required for sign")
		}
		if strings.TrimSpace(r.SealPublicKey) == "" {
			return errors.New("seal_public_key is required for sign")
		}
	}
	return nil
}

// Response is the wire format returned by the long-poll request. payload is
// always an application-encrypted envelope, never a plaintext credential.
type Response struct {
	Status    string        `json:"status"`
	Mode      string        `json:"mode,omitempty"`
	Payload   string        `json:"payload,omitempty"`
	RequestID string        `json:"request_id,omitempty"`
	Message   string        `json:"message,omitempty"`
	Leases    []LeaseIssued `json:"leases,omitempty"`
}

type Decision struct {
	Decision string `json:"decision"`
	// DecisionKind is an explicit capability proof for classes of approval that
	// legacy clients must never perform accidentally. mode=put approvals require
	// decision_kind="put_receipt"; other decisions must omit it.
	DecisionKind string       `json:"decision_kind,omitempty"`
	Sig          string       `json:"sig,omitempty"`
	Payload      string       `json:"payload,omitempty"`
	LeaseGrants  []LeaseGrant `json:"lease_grants,omitempty"`
}

var allowedDecisionKeys = map[string]bool{
	"decision": true, "decision_kind": true, "sig": true, "payload": true, "lease_grants": true,
}

var allowedLeaseGrantKeys = map[string]bool{
	"id": true, "item": true, "vault_item": true, "vault_item_id": true,
	"field": true, "requested_field": true, "ttl": true,
}

// DecodeDecisionJSON strictly decodes POST /v1/decision/{id}; top-level and nested
// lease_grants keys are case-sensitive because approvals are security-sensitive capability proof.
func DecodeDecisionJSON(raw []byte) (Decision, error) {
	fields, err := ParseStrictJSONObject(raw, allowedDecisionKeys)
	if err != nil {
		return Decision{}, err
	}
	if rawKind, ok := fields["decision_kind"]; ok {
		if isJSONNull(rawKind) {
			return Decision{}, errors.New("decision_kind must be a non-empty string when present")
		}
		var kind string
		if err := json.Unmarshal(rawKind, &kind); err != nil || kind == "" {
			return Decision{}, errors.New("decision_kind must be a non-empty string when present")
		}
	}
	if rawGrants, ok := fields["lease_grants"]; ok && !isJSONNull(rawGrants) {
		var elems []json.RawMessage
		if err := json.Unmarshal(rawGrants, &elems); err != nil {
			return Decision{}, errors.New("lease_grants must be an array")
		}
		for _, elem := range elems {
			if _, err := ParseStrictJSONObject(elem, allowedLeaseGrantKeys); err != nil {
				return Decision{}, err
			}
		}
	}
	var decision Decision
	if err := json.Unmarshal(raw, &decision); err != nil {
		return Decision{}, err
	}
	return decision, nil
}

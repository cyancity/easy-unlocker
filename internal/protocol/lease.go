package protocol

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// MaxRevocableLeaseTTLSeconds 是可吊销 2-of-2 租约硬上限（30 天）。
	// MaxLeaseTTLSeconds（8 小时）保留给老版本不可吊销内存租约，防止旧客户端申请超长租约。
	MaxRevocableLeaseTTLSeconds = 2592000

	LeaseModeRevocable = "revocable"
	LeaseModeNoDisk    = "no_disk"

	MaxLeaseGrantsPerDecision          = MaxBundleItems
	MaxActiveLeasesPerTenant           = 256
	MaxActiveLeasesPerDevice           = 64
	MaxLeaseUnlockPerDevicePerMinute   = 60
	DiskWriteTicketTTLSeconds          = 300
	DiskWriteUnconfirmedDelaySeconds   = 30
	DiskWriteEventRetentionSeconds     = 7 * 24 * 3600
	MaxDiskWriteEventsPerTenant        = 50
	MaxDiskWritePushPerTenantPerMinute = 10
	MaxDiskWritePathBytes              = 4096

	DiskWriteStatusConfirmed   = "confirmed"
	DiskWriteStatusUnconfirmed = "unconfirmed"
)

// LeaseGrant 是批准端随 POST /v1/decision/{id} 下发的一条可吊销租约授权。
type LeaseGrant struct {
	ID             string `json:"id"`
	Item           string `json:"item"`
	VaultItem      string `json:"vault_item,omitempty"`
	VaultItemID    string `json:"vault_item_id,omitempty"`
	Field          string `json:"field,omitempty"`
	RequestedField string `json:"requested_field,omitempty"`
	TTL            int    `json:"ttl"`
}

// LeaseIssued 仅在首次批准的长轮询 Response 中随 broker_share 返回一次。
type LeaseIssued struct {
	ID          string `json:"id"`
	Item        string `json:"item"`
	Field       string `json:"field,omitempty"`
	BrokerShare string `json:"broker_share"`
	ExpiresAt   string `json:"expires_at"`
}

// LeaseUnlockRequest 是 POST /v1/leases/{id}/unlock 的请求体。
type LeaseUnlockRequest struct {
	Item     string `json:"item"`
	Field    string `json:"field,omitempty"`
	Delivery string `json:"delivery"`
	Purpose  string `json:"purpose,omitempty"`
}

// LeaseUnlockResponse 是 POST /v1/leases/{id}/unlock 的响应体。
type LeaseUnlockResponse struct {
	LeaseID     string `json:"lease_id"`
	BrokerShare string `json:"broker_share"`
	ExpiresAt   string `json:"expires_at"`
	Mode        string `json:"mode"`
}

// LeaseView 是 GET /v1/leases 给批准端看的租约视图，绝不包含 broker_share。
type LeaseView struct {
	ID             string `json:"id"`
	DeviceID       string `json:"device_id"`
	DeviceName     string `json:"device_name,omitempty"`
	Item           string `json:"item"`
	VaultItem      string `json:"vault_item,omitempty"`
	VaultItemID    string `json:"vault_item_id,omitempty"`
	Field          string `json:"field,omitempty"`
	RequestedField string `json:"requested_field,omitempty"`
	Mode           string `json:"mode"`
	CreatedAt      string `json:"created_at"`
	ExpiresAt      string `json:"expires_at"`
	LastUsedAt     string `json:"last_used_at,omitempty"`
	UseCount       int    `json:"use_count"`
}

// LeaseListResponse 是 GET /v1/leases 的响应体。
type LeaseListResponse struct {
	Leases []LeaseView `json:"leases"`
}

// LeaseRevokeRequest 是 POST /v1/leases/revoke 的请求体。
type LeaseRevokeRequest struct {
	ID          string `json:"id,omitempty"`
	DeviceID    string `json:"device_id,omitempty"`
	VaultItemID string `json:"vault_item_id,omitempty"`
	All         bool   `json:"all,omitempty"`
}

// LeaseRevokeResponse 是吊销接口的响应体。
type LeaseRevokeResponse struct {
	Status  string `json:"status"`
	Revoked int    `json:"revoked"`
}

// DiskWriteAuditRequest 是 CLI 写盘完成后调用 POST /v1/audit/disk-write 的请求体。
type DiskWriteAuditRequest struct {
	RequestID string `json:"request_id"`
	Path      string `json:"path"`
	EnvKey    string `json:"env_key,omitempty"`
	WrittenAt string `json:"written_at,omitempty"`
}

// DiskWriteEvent 是 Broker 持久化的落盘审计记录（含 30s 未回报兜底告警）。
type DiskWriteEvent struct {
	ID         string `json:"id"`
	RequestID  string `json:"request_id"`
	DeviceID   string `json:"device_id,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	Item       string `json:"item"`
	Path       string `json:"path"`
	EnvKey     string `json:"env_key,omitempty"`
	Status     string `json:"status"`
	ApprovedAt string `json:"approved_at"`
	WrittenAt  string `json:"written_at,omitempty"`
	CreatedAt  string `json:"created_at"`
}

// DiskWriteEventListResponse 是 GET /v1/device/disk-write-events 的响应体。
type DiskWriteEventListResponse struct {
	Events []DiskWriteEvent `json:"events"`
}

// IsValidLeaseID 检查 128-bit 租约 ID（32 位小写十六进制）。
func IsValidLeaseID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < 32; i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isValidOptionalField(f string) bool {
	return f == "" || f == FieldPassword || f == FieldNote
}

// ValidateLeaseGrants 校验批准端下发的 lease_grants 数组。
func ValidateLeaseGrants(grants []LeaseGrant) error {
	if len(grants) < 1 || len(grants) > MaxLeaseGrantsPerDecision {
		return fmt.Errorf("lease_grants must have 1..%d entries", MaxLeaseGrantsPerDecision)
	}
	seen := make(map[string]struct{}, len(grants))
	for i, g := range grants {
		if !IsValidLeaseID(g.ID) {
			return fmt.Errorf("lease_grants[%d]: invalid id", i)
		}
		if _, dup := seen[g.ID]; dup {
			return fmt.Errorf("lease_grants[%d]: duplicate id", i)
		}
		seen[g.ID] = struct{}{}
		if TrimSpaceOrFormat(g.Item) == "" || len(g.Item) > 256 || IsReservedItemName(g.Item) {
			return fmt.Errorf("lease_grants[%d]: invalid item", i)
		}
		if len(g.VaultItem) > 256 {
			return fmt.Errorf("lease_grants[%d]: vault_item is too long", i)
		}
		if len(g.VaultItemID) > 128 {
			return fmt.Errorf("lease_grants[%d]: vault_item_id is too long", i)
		}
		if !isValidOptionalField(g.Field) {
			return fmt.Errorf("lease_grants[%d]: invalid field", i)
		}
		if !isValidOptionalField(g.RequestedField) {
			return fmt.Errorf("lease_grants[%d]: invalid requested_field", i)
		}
		if g.TTL < 1 || g.TTL > MaxRevocableLeaseTTLSeconds {
			return fmt.Errorf("lease_grants[%d]: ttl must be 1..%d", i, MaxRevocableLeaseTTLSeconds)
		}
	}
	return nil
}

// Validate 校验 POST /v1/leases/{id}/unlock 请求体。
func (r LeaseUnlockRequest) Validate() error {
	if r.Delivery != DeliveryEphemeral {
		return errors.New("delivery must be ephemeral")
	}
	if TrimSpaceOrFormat(r.Item) == "" || len(r.Item) > 256 || IsReservedItemName(r.Item) {
		return errors.New("invalid item")
	}
	if !isValidOptionalField(r.Field) {
		return errors.New("invalid field")
	}
	if len(r.Purpose) > 4096 {
		return errors.New("purpose is too long")
	}
	return nil
}

// SanitizeDiskWritePath 剥离控制字符并校验落盘路径长度上限。
func SanitizeDiskWritePath(raw string) (string, error) {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "", errors.New("path is required")
	}
	if len(cleaned) > MaxDiskWritePathBytes {
		return "", errors.New("path is too long")
	}
	return cleaned, nil
}

var strictRFC3339RE = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(?:Z|([+-])(\d{2}):(\d{2}))$`)

// ParseStrictRFC3339 matches the worker-side validator exactly: uppercase RFC3339,
// a real calendar date, 1–9 fractional digits, and numerically valid UTC offsets.
// Go's time.Parse alone accepts impossible offsets such as +24:00 or +23:60.
func ParseStrictRFC3339(raw string) (time.Time, bool) {
	m := strictRFC3339RE.FindStringSubmatch(raw)
	if m == nil {
		return time.Time{}, false
	}
	if m[7] != "" {
		oh, _ := strconv.Atoi(m[8])
		om, _ := strconv.Atoi(m[9])
		if oh > 23 || om > 59 {
			return time.Time{}, false
		}
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return ts.UTC(), true
}

// Validate 校验 POST /v1/audit/disk-write 请求体。
func (r DiskWriteAuditRequest) Validate() error {
	if TrimSpaceOrFormat(r.RequestID) == "" || len(r.RequestID) > 128 {
		return errors.New("invalid request_id")
	}
	if _, err := SanitizeDiskWritePath(r.Path); err != nil {
		return err
	}
	if r.EnvKey != "" {
		if err := ValidateEnvName(r.EnvKey); err != nil {
			return err
		}
	}
	if r.WrittenAt != "" {
		if _, ok := ParseStrictRFC3339(r.WrittenAt); !ok {
			return errors.New("written_at must be RFC3339")
		}
	}
	return nil
}

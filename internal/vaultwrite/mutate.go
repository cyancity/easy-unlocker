package vaultwrite

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const (
	MaxValueBytes        = 512 * 1024
	MaxMetaRunes         = 500
	MaxPurposeRunes      = 1000
	MaxAliases           = 32
	MaxRecoveryCodes     = 256
	MaxRecoveryCodeRunes = 256
	MaxVaultBlobBytes    = 2 << 20
)

var (
	ErrLocked        = errors.New("库已锁上，请先解锁")
	ErrConflict      = errors.New("库被其它设备同时修改，重试一次后仍冲突，未覆盖")
	ErrDuplicateName = errors.New("条目名或别名重复")
	ErrItemNotFound  = errors.New("库里找不到这条凭据")
	ErrInvalidInput  = errors.New("凭据输入不合法")
	ErrNoChanges     = errors.New("no vault changes")
	ErrKeyChanged    = errors.New("网关上的库已换了密钥，请先同步再解锁")
	ErrVaultMismatch = errors.New("网关上的库与当前库不匹配，已拒绝合并")
)

// ItemInput is the structured input for AddItem and UpdateItem.
// On UpdateItem, keys omitted from Fields keep existing values while "" clears them;
// Aliases == nil preserves existing aliases; Purpose == nil preserves existing purpose.
type ItemInput struct {
	Name     string            `json:"name"`
	Category string            `json:"category"`
	Aliases  []string          `json:"aliases,omitempty"`
	Fields   map[string]string `json:"fields"`
	Purpose  *string           `json:"purpose,omitempty"`
}

// RecoveryCode is one 2FA recovery code stored in Extra["recovery_codes"].
type RecoveryCode struct {
	Code string `json:"code"`
	Used bool   `json:"used"`
}

var (
	allowedValueFields = map[string]bool{"secret": true, "note": true, "recovery": true}
	allowedMetaFields  = map[string]bool{
		"title": true, "vendor": true, "var_name": true, "username": true, "site": true,
		"host": true, "port": true, "database": true, "scope": true, "expires_at": true,
		"fingerprint": true, "key_type": true, "key_path": true,
	}
)

// ValidCategory reports whether cat is one of the six v2 credential categories.
func ValidCategory(cat string) bool {
	for _, g := range dotenv.Groups {
		if string(g) == cat {
			return true
		}
	}
	return false
}

// CleanItemName trims and validates an item name or alias.
func CleanItemName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "" || protocol.TrimSpaceOrFormat(name) == "":
		return "", fmt.Errorf("%w：条目名不能为空", ErrInvalidInput)
	case len(name) > 200:
		return "", fmt.Errorf("%w：条目名太长", ErrInvalidInput)
	case strings.HasPrefix(name, "#") || protocol.IsReservedItemName(name):
		return "", fmt.Errorf("%w：以 # 开头的名字是保留名", ErrInvalidInput)
	case strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0:
		return "", fmt.Errorf("%w：条目名不能含控制或不可见格式字符", ErrInvalidInput)
	}
	return name, nil
}

// CleanAliases validates and deduplicates aliases (excluding name itself, case-insensitively).
func CleanAliases(name string, aliases []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{strings.ToLower(name): true}
	for _, raw := range aliases {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		clean, err := CleanItemName(raw)
		if err != nil {
			return nil, fmt.Errorf("%w：别名不可用", ErrInvalidInput)
		}
		if low := strings.ToLower(clean); !seen[low] {
			if len(out) >= MaxAliases {
				return nil, fmt.Errorf("%w：别名数量不能超过 %d 个", ErrInvalidInput, MaxAliases)
			}
			seen[low] = true
			out = append(out, clean)
		}
	}
	return out, nil
}

// NameIndex locates an item by primary name (case-insensitive), or returns -1.
func NameIndex(items []Item, name string) int {
	for i := range items {
		if strings.EqualFold(items[i].Name, name) {
			return i
		}
	}
	return -1
}

// ParseRecoveryLines parses newline-separated recovery codes with optional used suffixes.
func ParseRecoveryLines(text string) []RecoveryCode {
	var out []RecoveryCode
	for _, line := range strings.Split(text, "\n") {
		code := strings.TrimSpace(line)
		if code == "" {
			continue
		}
		used := false
		for _, suffix := range []string{"（已用）", "(used)", "[used]"} {
			if strings.HasSuffix(strings.ToLower(code), strings.ToLower(suffix)) {
				code = strings.TrimSpace(code[:len(code)-len(suffix)])
				used = true
				break
			}
		}
		if code != "" {
			out = append(out, RecoveryCode{Code: code, Used: used})
		}
	}
	return out
}

// ExtractRecoveryCodes reads recovery codes from Extra["recovery_codes"] or legacy Extra["recovery"],
// supporting object arrays, string arrays, and newline-separated text.
func ExtractRecoveryCodes(extra map[string]json.RawMessage) []RecoveryCode {
	for _, field := range []string{"recovery_codes", "recovery"} {
		raw, ok := extra[field]
		if !ok || len(raw) == 0 {
			continue
		}
		var entries []RecoveryCode
		if json.Unmarshal(raw, &entries) == nil && len(entries) > 0 {
			out := make([]RecoveryCode, 0, len(entries))
			for _, e := range entries {
				if code := strings.TrimSpace(e.Code); code != "" {
					out = append(out, RecoveryCode{Code: code, Used: e.Used})
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		var list []string
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			out := make([]RecoveryCode, 0, len(list))
			for _, s := range list {
				if code := strings.TrimSpace(s); code != "" {
					out = append(out, RecoveryCode{Code: code})
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if out := ParseRecoveryLines(text); len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

// ValidateItemInput validates name/category/fields/purpose without mutating any vault.
// Returned errors never contain field values.
func ValidateItemInput(in ItemInput, isAdd bool) error {
	if isAdd || strings.TrimSpace(in.Name) != "" {
		if _, err := CleanItemName(in.Name); err != nil {
			return err
		}
	}
	if cat := strings.TrimSpace(in.Category); (isAdd || cat != "") && !ValidCategory(cat) {
		return fmt.Errorf("%w：无效的凭据类别（仅支持 login、totp、api、token、db、key）", ErrInvalidInput)
	}
	if in.Aliases != nil {
		if _, err := CleanAliases(strings.TrimSpace(in.Name), in.Aliases); err != nil {
			return err
		}
	}
	for k, v := range in.Fields {
		switch {
		case allowedValueFields[k]:
			if len(v) > MaxValueBytes {
				return fmt.Errorf("%w：字段「%s」内容超过上限", ErrInvalidInput, k)
			}
			if k == "recovery" {
				codes := ParseRecoveryLines(v)
				if len(codes) > MaxRecoveryCodes {
					return fmt.Errorf("%w：恢复码条数不能超过 %d 条", ErrInvalidInput, MaxRecoveryCodes)
				}
				for _, c := range codes {
					if len([]rune(c.Code)) > MaxRecoveryCodeRunes {
						return fmt.Errorf("%w：单条恢复码太长", ErrInvalidInput)
					}
				}
			}
		case allowedMetaFields[k]:
			trimmed := strings.TrimSpace(v)
			if len([]rune(trimmed)) > MaxMetaRunes {
				return fmt.Errorf("%w：字段「%s」太长", ErrInvalidInput, k)
			}
			if strings.IndexFunc(trimmed, unicode.IsControl) >= 0 {
				return fmt.Errorf("%w：字段「%s」不能含控制字符", ErrInvalidInput, k)
			}
		default:
			return fmt.Errorf("%w：不支持的字段「%s」", ErrInvalidInput, k)
		}
	}
	if in.Purpose != nil && len([]rune(strings.TrimSpace(*in.Purpose))) > MaxPurposeRunes {
		return fmt.Errorf("%w：用途说明太长", ErrInvalidInput)
	}
	if isAdd && strings.TrimSpace(in.Fields["secret"]) == "" && strings.TrimSpace(in.Fields["note"]) == "" && len(ParseRecoveryLines(in.Fields["recovery"])) == 0 {
		return fmt.Errorf("%w：密码、备注或恢复码至少填一项", ErrInvalidInput)
	}
	return nil
}

// AddItem appends a new manual item to p, rejecting duplicate names/aliases and invalid inputs.
func AddItem(p *Plaintext, in ItemInput, now int64) (Item, error) {
	if p == nil {
		return Item{}, fmt.Errorf("%w：凭据库不能为空", ErrInvalidInput)
	}
	if err := ValidateItemInput(in, true); err != nil {
		return Item{}, err
	}
	name, _ := CleanItemName(in.Name)
	aliases, _ := CleanAliases(name, in.Aliases)
	if err := checkNameCollision(p.Items, -1, name, aliases); err != nil {
		return Item{}, err
	}
	id, err := newItemID()
	if err != nil {
		return Item{}, err
	}
	item := Item{ID: id, Name: name, Aliases: aliases, Extra: map[string]json.RawMessage{}}
	item.Extra["category"], _ = json.Marshal(strings.TrimSpace(in.Category))
	applyFields(&item, in.Fields)
	if in.Purpose != nil {
		applyPurpose(&item, *in.Purpose)
	}
	item.UpdatedAt = nextStamp(*p, id, now)
	delete(p.Deleted, id)
	p.Items = append(p.Items, item)
	return cloneItem(item), nil
}

// UpdateItem updates an existing item located by targetName (case-insensitive primary name).
func UpdateItem(p *Plaintext, targetName string, in ItemInput, now int64) (Item, error) {
	if p == nil {
		return Item{}, fmt.Errorf("%w：凭据库不能为空", ErrInvalidInput)
	}
	if err := ValidateItemInput(in, false); err != nil {
		return Item{}, err
	}
	idx := NameIndex(p.Items, strings.TrimSpace(targetName))
	if idx < 0 {
		return Item{}, ErrItemNotFound
	}
	updated := cloneItem(p.Items[idx])
	if strings.TrimSpace(in.Name) != "" {
		updated.Name, _ = CleanItemName(in.Name)
	}
	if in.Aliases != nil {
		updated.Aliases, _ = CleanAliases(updated.Name, in.Aliases)
	} else {
		filtered := make([]string, 0, len(updated.Aliases))
		for _, a := range updated.Aliases {
			if !strings.EqualFold(a, updated.Name) {
				filtered = append(filtered, a)
			}
		}
		updated.Aliases = filtered
	}
	if err := checkNameCollision(p.Items, idx, updated.Name, updated.Aliases); err != nil {
		return Item{}, err
	}
	if cat := strings.TrimSpace(in.Category); cat != "" {
		if updated.Extra == nil {
			updated.Extra = map[string]json.RawMessage{}
		}
		updated.Extra["category"], _ = json.Marshal(cat)
	}
	applyFields(&updated, in.Fields)
	if in.Purpose != nil {
		applyPurpose(&updated, *in.Purpose)
	}
	if !itemHasContent(updated) {
		return Item{}, fmt.Errorf("%w：密码、备注或恢复码至少保留一项", ErrInvalidInput)
	}
	updated.UpdatedAt = nextStamp(*p, updated.ID, now)
	delete(p.Deleted, updated.ID)
	p.Items[idx] = updated
	return cloneItem(updated), nil
}

// UpsertItem creates or updates an item by primary name (preserving legacy SaveItem semantics).
func UpsertItem(p *Plaintext, name string, aliases []string, secret, note string, now int64) (Item, error) {
	if p == nil {
		return Item{}, fmt.Errorf("%w：凭据库不能为空", ErrInvalidInput)
	}
	cleanName, err := CleanItemName(name)
	if err != nil {
		return Item{}, err
	}
	var effAliases []string
	if aliases != nil {
		if effAliases, err = CleanAliases(cleanName, aliases); err != nil {
			return Item{}, err
		}
	}
	idx := NameIndex(p.Items, cleanName)
	if effAliases == nil && idx >= 0 {
		effAliases = p.Items[idx].Aliases
	}
	if err := checkNameCollision(p.Items, idx, cleanName, effAliases); err != nil {
		return Item{}, err
	}
	if idx >= 0 {
		it := &p.Items[idx]
		it.Aliases, it.Secret, it.Note = effAliases, secret, note
		it.UpdatedAt = nextStamp(*p, it.ID, now)
		delete(p.Deleted, it.ID)
		return cloneItem(*it), nil
	}
	id, err := newItemID()
	if err != nil {
		return Item{}, err
	}
	if effAliases == nil {
		effAliases = []string{}
	}
	item := Item{ID: id, Name: cleanName, Aliases: effAliases, Secret: secret, Note: note, UpdatedAt: nextStamp(*p, id, now)}
	p.Items = append(p.Items, item)
	return cloneItem(item), nil
}

// DeleteItem deletes an item by primary name and writes a deletion tombstone.
func DeleteItem(p *Plaintext, name string, now int64) error {
	if p == nil {
		return fmt.Errorf("%w：凭据库不能为空", ErrInvalidInput)
	}
	idx := NameIndex(p.Items, strings.TrimSpace(name))
	if idx < 0 {
		return ErrItemNotFound
	}
	gone := p.Items[idx]
	if p.Deleted == nil {
		p.Deleted = map[string]int64{}
	}
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	p.Deleted[gone.ID] = max(now, gone.UpdatedAt)
	p.Items = append(p.Items[:idx], p.Items[idx+1:]...)
	return nil
}

func applyFields(it *Item, fields map[string]string) {
	for k, v := range fields {
		switch k {
		case "secret":
			it.Secret = v
		case "note":
			it.Note = v
		case "recovery":
			codes := ParseRecoveryLines(v)
			delete(it.Extra, "recovery")
			if len(codes) == 0 {
				delete(it.Extra, "recovery_codes")
			} else {
				ensureExtra(it)["recovery_codes"], _ = json.Marshal(codes)
			}
		default:
			if !allowedMetaFields[k] {
				continue
			}
			if trimmed := strings.TrimSpace(v); trimmed == "" {
				delete(it.Extra, k)
			} else {
				ensureExtra(it)[k], _ = json.Marshal(trimmed)
			}
		}
	}
}

func applyPurpose(it *Item, raw string) {
	if purpose := TrimPurpose(raw); purpose == "" {
		it.Extra = ClearPurposeExtra(it.Extra)
	} else {
		ex := ensureExtra(it)
		ex["purpose"], _ = json.Marshal(purpose)
		ex["purpose_short"], _ = json.Marshal(PurposeFirstSentence(purpose))
		ex["purpose_source"], _ = json.Marshal("user")
	}
}

// ClearPurposeExtra 把用途元数据作为一个逻辑字段组清空。条目级合并会补上败方独有键，
// 所以清空必须对整组键写 JSON 空串哨兵；即使当前副本原来没有某个键，也必须补写覆盖值。
func ClearPurposeExtra(extra map[string]json.RawMessage) map[string]json.RawMessage {
	if extra == nil {
		extra = map[string]json.RawMessage{}
	}
	for _, key := range []string{"purpose", "purpose_short", "purpose_source"} {
		extra[key], _ = json.Marshal("")
	}
	return extra
}

func ensureExtra(it *Item) map[string]json.RawMessage {
	if it.Extra == nil {
		it.Extra = map[string]json.RawMessage{}
	}
	return it.Extra
}

func itemHasContent(it Item) bool {
	if strings.TrimSpace(it.Secret) != "" || strings.TrimSpace(it.Note) != "" {
		return true
	}
	return len(ExtractRecoveryCodes(it.Extra)) > 0
}

func checkNameCollision(items []Item, skipIdx int, name string, aliases []string) error {
	mine := append([]string{name}, aliases...)
	for j, other := range items {
		if j == skipIdx {
			continue
		}
		for _, m := range mine {
			if strings.EqualFold(other.Name, m) {
				return fmt.Errorf("%w：名字或别名与「%s」重复", ErrDuplicateName, other.Name)
			}
			for _, oa := range other.Aliases {
				if strings.EqualFold(oa, m) {
					return fmt.Errorf("%w：名字或别名与「%s」重复", ErrDuplicateName, other.Name)
				}
			}
		}
	}
	return nil
}

func nextStamp(p Plaintext, id string, now int64) int64 {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	stamp := now
	for _, it := range p.Items {
		if it.ID == id {
			stamp = max(stamp, it.UpdatedAt+1)
			break
		}
	}
	if at, ok := p.Deleted[id]; ok {
		stamp = max(stamp, at+1)
	}
	return stamp
}

func newItemID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("无法生成条目 id")
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

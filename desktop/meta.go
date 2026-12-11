package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/dotenv"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// itemUsage 记录一条凭据在项目代码中的只读位置信息，不含任何明文值。
type itemUsage struct {
	Project string `json:"project"`
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Machine string `json:"machine,omitempty"`
}

// itemMeta 只给名字和形状，不含明文值。兼容旧前端字段并按 BRIDGE.md 提供 v2 扩展元数据。
type itemMeta struct {
	Name          string      `json:"name"`
	Aliases       []string    `json:"aliases"`
	HasValue      bool        `json:"has_value"`
	HasNote       bool        `json:"has_note"`
	Category      string      `json:"category,omitempty"`
	Title         string      `json:"title,omitempty"`
	Vendor        string      `json:"vendor,omitempty"`
	VarName       string      `json:"var_name,omitempty"`
	Tail          string      `json:"tail,omitempty"`
	Purpose       string      `json:"purpose,omitempty"`
	PurposeShort  string      `json:"purpose_short,omitempty"`
	PurposeSource string      `json:"purpose_source,omitempty"`
	Usages        []itemUsage `json:"usages,omitempty"`
	LastUsedAt    string      `json:"last_used_at,omitempty"`
	LastUsedNote  string      `json:"last_used_note,omitempty"`
	ExpiresAt     string      `json:"expires_at,omitempty"`
	Scope         string      `json:"scope,omitempty"`
	Site          string      `json:"site,omitempty"`
	Username      string      `json:"username,omitempty"`
	Host          string      `json:"host,omitempty"`
	Port          string      `json:"port,omitempty"`
	Database      string      `json:"database,omitempty"`
	Fingerprint   string      `json:"fingerprint,omitempty"`
	KeyType       string      `json:"key_type,omitempty"`
	KeyPath       string      `json:"key_path,omitempty"`
	RecoveryTotal int         `json:"recovery_total,omitempty"`
	RecoveryUsed  int         `json:"recovery_used,omitempty"`
}

type recoveryCodeEntry struct {
	Code string `json:"code"`
	Used bool   `json:"used"`
}

func isValidCategory(cat string) bool {
	for _, g := range dotenv.Groups {
		if string(g) == cat {
			return true
		}
	}
	return false
}

func extraString(extra map[string]json.RawMessage, key string) string {
	if extra == nil {
		return ""
	}
	raw, ok := extra[key]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func extraInt(extra map[string]json.RawMessage, key string) int {
	if extra == nil {
		return 0
	}
	raw, ok := extra[key]
	if !ok {
		return 0
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return 0
	}
	return n
}

func extractRecoveryCodes(item vaultItem) []recoveryCodeEntry {
	for _, field := range []string{"recovery_codes", "recovery"} {
		raw, ok := item.Extra[field]
		if !ok || len(raw) == 0 {
			continue
		}
		var entries []recoveryCodeEntry
		if json.Unmarshal(raw, &entries) == nil && len(entries) > 0 {
			out := make([]recoveryCodeEntry, 0, len(entries))
			for _, e := range entries {
				code := strings.TrimSpace(e.Code)
				if code != "" {
					out = append(out, recoveryCodeEntry{Code: code, Used: e.Used})
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		var list []string
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			out := make([]recoveryCodeEntry, 0, len(list))
			for _, s := range list {
				if code := strings.TrimSpace(s); code != "" {
					out = append(out, recoveryCodeEntry{Code: code})
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if out := parseRecoveryLines(text); len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

func parseRecoveryLines(text string) []recoveryCodeEntry {
	var out []recoveryCodeEntry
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
			out = append(out, recoveryCodeEntry{Code: code, Used: used})
		}
	}
	return out
}

func safeValueTail(category, secret string) string {
	if category == string(dotenv.GroupKey) || category == string(dotenv.GroupTOTP) {
		return ""
	}
	if strings.ContainsAny(secret, "\r\n") {
		return ""
	}
	runes := []rune(secret)
	if len(runes) < 8 {
		return ""
	}
	return string(runes[len(runes)-4:])
}

func buildItemMeta(item vaultItem) itemMeta {
	cat := extraString(item.Extra, "category")
	if !isValidCategory(cat) {
		cat = ""
	}
	meta := itemMeta{
		Name:          item.Name,
		Aliases:       append([]string(nil), item.Aliases...),
		HasValue:      item.Secret != "",
		HasNote:       item.Note != "",
		Category:      cat,
		Title:         extraString(item.Extra, "title"),
		Vendor:        extraString(item.Extra, "vendor"),
		VarName:       extraString(item.Extra, "var_name"),
		Tail:          safeValueTail(cat, item.Secret),
		Purpose:       extraString(item.Extra, "purpose"),
		PurposeShort:  extraString(item.Extra, "purpose_short"),
		PurposeSource: extraString(item.Extra, "purpose_source"),
		LastUsedAt:    extraString(item.Extra, "last_used_at"),
		LastUsedNote:  extraString(item.Extra, "last_used_note"),
		ExpiresAt:     extraString(item.Extra, "expires_at"),
		Scope:         extraString(item.Extra, "scope"),
		Site:          extraString(item.Extra, "site"),
		Username:      extraString(item.Extra, "username"),
		Host:          extraString(item.Extra, "host"),
		Port:          extraString(item.Extra, "port"),
		Database:      extraString(item.Extra, "database"),
		Fingerprint:   extraString(item.Extra, "fingerprint"),
		KeyType:       extraString(item.Extra, "key_type"),
		KeyPath:       extraString(item.Extra, "key_path"),
	}
	if meta.Aliases == nil {
		meta.Aliases = []string{}
	}
	if raw, ok := item.Extra["usages"]; ok {
		var usages []itemUsage
		if json.Unmarshal(raw, &usages) == nil && len(usages) > 0 {
			meta.Usages = usages
		}
	}
	if codes := extractRecoveryCodes(item); len(codes) > 0 {
		meta.RecoveryTotal = len(codes)
		for _, c := range codes {
			if c.Used {
				meta.RecoveryUsed++
			}
		}
	} else {
		meta.RecoveryTotal = extraInt(item.Extra, "recovery_total")
		meta.RecoveryUsed = extraInt(item.Extra, "recovery_used")
	}
	return meta
}

// ItemDetail 按条目名返回单个条目的元数据（只读，不含明文值）。
func (a *App) ItemDetail(name string) (itemMeta, error) {
	var out itemMeta
	err := a.withVault(func(v *vault) error {
		item := v.matchItem(name)
		if item == nil {
			return errors.New("库里找不到这条凭据")
		}
		out = buildItemMeta(*item)
		return nil
	})
	if err != nil {
		return itemMeta{}, err
	}
	return out, nil
}

// RevealItem 按需只读返回单条凭据的 secret、note 或两步验证 recovery 恢复码。
// 严格遵守锁库检查，锁着时硬拒绝；绝不打印或落盘。
func (a *App) RevealItem(name, field string) (any, error) {
	kind := strings.ToLower(strings.TrimSpace(field))
	switch kind {
	case "secret", "note", "recovery":
	default:
		return nil, errors.New("不支持查看该字段")
	}
	var result any
	err := a.withVault(func(v *vault) error {
		item := v.matchItem(name)
		if item == nil {
			return errors.New("库里找不到这条凭据")
		}
		switch kind {
		case "secret":
			if item.Secret == "" {
				return errors.New("这条没有密码或密钥内容")
			}
			result = item.Secret
		case "note":
			if item.Note == "" {
				return errors.New("这条没有备注内容")
			}
			result = item.Note
		case "recovery":
			codes := extractRecoveryCodes(*item)
			if len(codes) == 0 && extraString(item.Extra, "category") == string(dotenv.GroupTOTP) && item.Note != "" {
				codes = parseRecoveryLines(item.Note)
			}
			if len(codes) == 0 {
				return errors.New("这条没有恢复码")
			}
			result = codes
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SetItemPurpose 更新条目的中文用途并加密同步到云端。
func (a *App) SetItemPurpose(name, text string) error {
	name = strings.TrimSpace(name)
	purpose := strings.TrimSpace(text)
	if len([]rune(purpose)) > 1000 {
		return errors.New("用途说明太长")
	}
	return a.commitVaultEdit(func(p *vaultPlaintext) error {
		idx := nameIndex(p.Items, name)
		if idx < 0 {
			return errors.New("库里找不到这条凭据")
		}
		item := &p.Items[idx]
		if item.Extra == nil {
			item.Extra = map[string]json.RawMessage{}
		}
		if purpose == "" {
			delete(item.Extra, "purpose")
			delete(item.Extra, "purpose_source")
		} else {
			item.Extra["purpose"], _ = json.Marshal(purpose)
			item.Extra["purpose_source"], _ = json.Marshal("user")
		}
		item.UpdatedAt = max(time.Now().UnixMilli(), item.UpdatedAt+1)
		delete(p.Deleted, item.ID)
		return nil
	})
}

func (a *App) recordClipHash(sum [32]byte) {
	a.clipMu.Lock()
	a.lastClipHash = sum
	a.hasClipHash = true
	a.clipMu.Unlock()
}

func (a *App) clearClipHash() {
	a.clipMu.Lock()
	cli.ClearBytes(a.lastClipHash[:])
	a.hasClipHash = false
	a.clipMu.Unlock()
}

// clearTrackedClipboard 在锁库、解绑或换密钥自动锁库时同步清空本应用写入的剪贴板明文并归零哈希。
// 必须在释放 a.mu 之后调用，避免持 a.mu 触碰外部剪贴板或破坏锁序。
func (a *App) clearTrackedClipboard() {
	a.clipMu.Lock()
	has := a.hasClipHash
	a.clipMu.Unlock()
	if !has {
		a.clearClipHash()
		return
	}
	if a.clipboardSet != nil || a.ctx != nil {
		_ = a.ClearClipboard()
	}
	a.clearClipHash()
}

// ClearClipboard 清空由 Easy Unlocker 写入的剪贴板内容。
// 若已无待清记录且能读取剪贴板，或内容已换成用户自己的其他文本，则不误清。
func (a *App) ClearClipboard() error {
	a.clipMu.Lock()
	expected := a.lastClipHash
	hasExpected := a.hasClipHash
	cli.ClearBytes(a.lastClipHash[:])
	a.hasClipHash = false
	a.clipMu.Unlock()
	defer cli.ClearBytes(expected[:])

	if !hasExpected {
		if a.clipboardGet != nil {
			return nil
		}
	} else if a.clipboardGet != nil {
		if cur, err := a.clipboardGet(a.ctx); err == nil {
			curBytes := []byte(cur)
			sum := sha256.Sum256(curBytes)
			cli.ClearBytes(curBytes)
			matched := subtle.ConstantTimeCompare(sum[:], expected[:]) == 1
			cli.ClearBytes(sum[:])
			if !matched {
				return nil
			}
		}
	}
	setClip := a.clipboardSet
	if setClip == nil {
		setClip = wailsRuntime.ClipboardSetText
	}
	return setClip(a.ctx, "")
}

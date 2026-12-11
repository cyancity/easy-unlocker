// Package vaultwrite provides a reusable, fail-closed vault mutation, Android-compatible
// item-level merge, and optimistic-lock sync core shared by Desktop, future CLI put, and MCP.
package vaultwrite

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// Item mirrors Android VaultItem. Unknown fields stay in Extra verbatim across round-trips.
type Item struct {
	ID        string                     `json:"id"`
	Name      string                     `json:"name"`
	Aliases   []string                   `json:"aliases"`
	Secret    string                     `json:"secret"`
	Note      string                     `json:"note"`
	UpdatedAt int64                      `json:"updated_at,omitempty"`
	Extra     map[string]json.RawMessage `json:"-"`
}

// Plaintext mirrors Android VaultPlaintext ({"items":[...],"vault_id":...,"deleted":{...}}).
type Plaintext struct {
	Items   []Item                     `json:"items"`
	VaultID string                     `json:"vault_id"`
	Deleted map[string]int64           `json:"deleted,omitempty"`
	Extra   map[string]json.RawMessage `json:"-"`
}

func (it Item) MarshalJSON() ([]byte, error) {
	type known Item
	k := known(it)
	if k.Aliases == nil {
		k.Aliases = []string{}
	}
	return marshalWithExtra(k, it.Extra)
}

func (it *Item) UnmarshalJSON(raw []byte) error {
	type known Item
	var k known
	if err := json.Unmarshal(raw, &k); err != nil {
		return err
	}
	if k.UpdatedAt < 0 {
		k.UpdatedAt = 0
	}
	if k.Aliases == nil {
		k.Aliases = []string{}
	}
	extra, err := extraFields(raw, "id", "name", "aliases", "secret", "note", "updated_at")
	if err != nil {
		return err
	}
	k.Extra = extra
	*it = Item(k)
	return nil
}

func (p Plaintext) MarshalJSON() ([]byte, error) {
	type known Plaintext
	k := known(p)
	if k.Items == nil {
		k.Items = []Item{}
	}
	return marshalWithExtra(k, p.Extra)
}

func (p *Plaintext) UnmarshalJSON(raw []byte) error {
	type known Plaintext
	var k known
	if err := json.Unmarshal(raw, &k); err != nil {
		return err
	}
	if k.Items == nil {
		k.Items = []Item{}
	}
	for id, at := range k.Deleted {
		if strings.TrimSpace(id) == "" || at <= 0 {
			delete(k.Deleted, id)
		}
	}
	if len(k.Deleted) == 0 {
		k.Deleted = nil
	}
	extra, err := extraFields(raw, "items", "vault_id", "deleted")
	if err != nil {
		return err
	}
	k.Extra = extra
	*p = Plaintext(k)
	return nil
}

// DecodePlaintext parses vault plaintext JSON. When strict is true (remote payloads),
// items must be a JSON array and every item must carry a non-blank id and non-reserved name,
// matching Android VaultCodec.decodePlain(strict = true).
func DecodePlaintext(raw []byte, strict bool) (Plaintext, error) {
	if strict {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(raw, &top); err != nil || top == nil {
			return Plaintext{}, errors.New("vault 明文格式不对")
		}
		itemsRaw, ok := top["items"]
		if !ok || !bytes.HasPrefix(bytes.TrimSpace(itemsRaw), []byte("[")) {
			return Plaintext{}, errors.New("远端 vault 的 items 缺失或不是数组")
		}
	}
	var p Plaintext
	if err := json.Unmarshal(raw, &p); err != nil {
		return Plaintext{}, errors.New("vault 明文格式不对")
	}
	if strict {
		for _, it := range p.Items {
			name := strings.TrimSpace(it.Name)
			if strings.TrimSpace(it.ID) == "" || name == "" || strings.HasPrefix(name, "#") || protocol.IsReservedItemName(name) {
				return Plaintext{}, errors.New("远端 vault 含无效条目 id 或保留名")
			}
		}
	}
	return p, nil
}

// EncodePlaintext encodes p as JSON compatible with Android VaultCodec.encodePlain.
func EncodePlaintext(p Plaintext) ([]byte, error) { return json.Marshal(p) }

// ClonePlaintext returns a deep copy so edits and ClearPlaintext never alias caller state.
func ClonePlaintext(p Plaintext) Plaintext {
	out := Plaintext{Items: make([]Item, len(p.Items)), VaultID: p.VaultID, Extra: cloneExtra(p.Extra)}
	if len(p.Deleted) > 0 {
		out.Deleted = make(map[string]int64, len(p.Deleted))
		for k, v := range p.Deleted {
			out.Deleted[k] = v
		}
	}
	for i, it := range p.Items {
		out.Items[i] = cloneItem(it)
	}
	return out
}

func cloneItem(it Item) Item {
	cp := it
	cp.Aliases = append([]string{}, it.Aliases...)
	cp.Extra = cloneExtra(it.Extra)
	return cp
}

func cloneExtra(src map[string]json.RawMessage) map[string]json.RawMessage {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(src))
	for k, v := range src {
		out[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

// ClearPlaintext zeros sensitive Extra byte slices and resets fields in place.
func ClearPlaintext(p *Plaintext) {
	if p == nil {
		return
	}
	for i := range p.Items {
		for k, raw := range p.Items[i].Extra {
			clear(raw)
			delete(p.Items[i].Extra, k)
		}
		p.Items[i].Secret, p.Items[i].Note, p.Items[i].Extra = "", "", nil
	}
	for k, raw := range p.Extra {
		clear(raw)
		delete(p.Extra, k)
	}
	*p = Plaintext{}
}

func marshalWithExtra(v any, extra map[string]json.RawMessage) ([]byte, error) {
	base, err := json.Marshal(v)
	if err != nil || len(extra) == 0 {
		return base, err
	}
	merged := map[string]json.RawMessage{}
	if err := json.Unmarshal(base, &merged); err != nil {
		return nil, err
	}
	for k, val := range extra {
		if _, known := merged[k]; !known {
			merged[k] = val
		}
	}
	return json.Marshal(merged)
}

func extraFields(raw []byte, known ...string) (map[string]json.RawMessage, error) {
	all := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	for _, k := range known {
		delete(all, k)
	}
	if len(all) == 0 {
		return nil, nil
	}
	return all, nil
}

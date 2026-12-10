package vaultfile

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/dotenv"
)

// Change classifies what an import does to one key.
type Change string

const (
	ChangeAdd       Change = "add"
	ChangeUpdate    Change = "update"
	ChangeUnchanged Change = "unchanged"
	ChangeSkip      Change = "skip"
)

// Decision is the per-key outcome of an import. It never carries a value.
type Decision struct {
	Key    string
	Change Change
	Reason string
}

// originDotenv marks items created by import-env; overwrite only touches these.
const originDotenv = "dotenv"

// ErrConflict is returned by ImportEnv under PolicyFail when any key collides.
var ErrConflict = errors.New("库里已有同名条目且值不同，按 fail 策略整批放弃")

// Document is decrypted vault plaintext. Items stay as raw JSON objects so fields
// this package does not know about survive a round trip untouched.
type Document struct {
	top   map[string]json.RawMessage
	items []map[string]json.RawMessage
}

// ParseDocument decodes vault plaintext JSON ({"items":[...],"vault_id":...}).
func ParseDocument(plain []byte) (*Document, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(plain, &top); err != nil || top == nil {
		return nil, errors.New("vault 明文格式不对")
	}
	var items []map[string]json.RawMessage
	if raw, ok := top["items"]; ok && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, errors.New("vault 条目格式不对")
		}
	}
	return &Document{top: top, items: items}, nil
}

// Marshal encodes the document back to plaintext JSON. The caller clears the result.
func (d *Document) Marshal() ([]byte, error) {
	items := d.items
	if items == nil {
		items = []map[string]json.RawMessage{}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(d.top)+1)
	for k, v := range d.top {
		out[k] = v
	}
	out["items"] = raw
	return json.Marshal(out)
}

func (d *Document) ItemCount() int { return len(d.items) }

func (d *Document) text(item int, field string) string {
	var value string
	_ = json.Unmarshal(d.items[item][field], &value)
	return value
}

// hit is an existing item whose name or alias equals an imported key.
type hit struct {
	index    int
	viaAlias bool
}

// match returns items whose name or any alias equals key, case-insensitively.
func (d *Document) match(key string) []hit {
	var hits []hit
	for i := range d.items {
		if strings.EqualFold(strings.TrimSpace(d.text(i, "name")), key) {
			hits = append(hits, hit{index: i})
			continue
		}
		var aliases []string
		_ = json.Unmarshal(d.items[i]["aliases"], &aliases)
		for _, alias := range aliases {
			if strings.EqualFold(strings.TrimSpace(alias), key) {
				hits = append(hits, hit{index: i, viaAlias: true})
				break
			}
		}
	}
	return hits
}

// overwriteBlock explains why an existing item must not be overwritten by an
// import, or returns "" when overwriting it is safe.
func (d *Document) overwriteBlock(h hit) string {
	name := d.text(h.index, "name")
	switch {
	case h.viaAlias:
		return fmt.Sprintf("命中已有条目「%s」的别名，不经别名覆写", name)
	case d.text(h.index, "origin") != originDotenv:
		return fmt.Sprintf("命中手工条目「%s」的主名，不覆写非 .env 导入的条目", name)
	case d.text(h.index, "secret") != "" && d.text(h.index, "note") != "":
		return fmt.Sprintf("条目「%s」同时有密码和备注两栏，不自动覆写", name)
	}
	return ""
}

// stamp sets a monotonic updated_at (Unix ms) on item and drops its id from
// the top-level deleted tombstone table, so multi-device merge keeps this write.
func (d *Document) stamp(item map[string]json.RawMessage) {
	var previous int64
	_ = json.Unmarshal(item["updated_at"], &previous)
	item["updated_at"], _ = json.Marshal(max(time.Now().UnixMilli(), previous+1))
	var id string
	_ = json.Unmarshal(item["id"], &id)
	var deleted map[string]json.RawMessage
	if json.Unmarshal(d.top["deleted"], &deleted) != nil || deleted == nil {
		return
	}
	if _, ok := deleted[id]; ok {
		delete(deleted, id)
		top := make(map[string]json.RawMessage, len(d.top))
		for k, v := range d.top {
			top[k] = v
		}
		top["deleted"], _ = json.Marshal(deleted)
		d.top = top
	}
}

// fieldFor puts multi-line values into note and single-line values into secret.
func fieldFor(value []byte) string {
	if bytes.IndexByte(value, '\n') >= 0 {
		return "note"
	}
	return "secret"
}

func jsonString(value []byte) json.RawMessage {
	raw, _ := json.Marshal(string(value))
	return raw
}

func newItemID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("无法生成条目 ID")
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// ImportEnv merges entries into the document in file order and reports one
// Decision per entry. Under PolicyFail any collision returns ErrConflict and
// leaves the document unchanged.
func (d *Document) ImportEnv(entries []dotenv.Entry, policy dotenv.Policy) ([]Decision, error) {
	work := &Document{top: d.top, items: append([]map[string]json.RawMessage(nil), d.items...)}
	decisions := make([]Decision, 0, len(entries))
	conflicted := false
	for _, entry := range entries {
		decision, err := work.importOne(entry, policy)
		if errors.Is(err, ErrConflict) {
			conflicted = true
		} else if err != nil {
			return nil, err
		}
		decisions = append(decisions, decision)
	}
	if conflicted {
		return decisions, ErrConflict
	}
	d.top, d.items = work.top, work.items
	return decisions, nil
}

func (d *Document) importOne(entry dotenv.Entry, policy dotenv.Policy) (Decision, error) {
	decision := Decision{Key: entry.Key}
	if len(entry.Value) == 0 {
		decision.Change, decision.Reason = ChangeSkip, "值为空"
		return decision, nil
	}
	field := fieldFor(entry.Value)
	hits := d.match(entry.Key)
	switch {
	case len(hits) == 0:
		id, err := newItemID()
		if err != nil {
			return decision, err
		}
		item := map[string]json.RawMessage{
			"id":      jsonString([]byte(id)),
			"name":    jsonString([]byte(entry.Key)),
			"aliases": json.RawMessage("[]"),
			"secret":  json.RawMessage(`""`),
			"note":    json.RawMessage(`""`),
			"origin":  jsonString([]byte(originDotenv)),
		}
		item[field] = jsonString(entry.Value)
		d.stamp(item)
		d.items = append(d.items, item)
		decision.Change, decision.Reason = ChangeAdd, "新条目，存入 "+field
		return decision, nil
	case len(hits) > 1:
		decision.Change, decision.Reason = ChangeSkip, "库里有多条同名或同别名条目，无法确定覆盖哪条"
		if policy == dotenv.PolicyFail {
			return decision, ErrConflict
		}
		return decision, nil
	}
	h := hits[0]
	at := h.index
	if d.text(at, field) == string(entry.Value) && d.text(at, otherField(field)) == "" {
		decision.Change, decision.Reason = ChangeUnchanged, "库里的值相同"
		return decision, nil
	}
	block := d.overwriteBlock(h)
	switch {
	case policy == dotenv.PolicyFail:
		decision.Change, decision.Reason = ChangeSkip, joinReason("库里已有同名条目且值不同", block)
		return decision, ErrConflict
	case policy == dotenv.PolicySkip:
		decision.Change, decision.Reason = ChangeSkip, joinReason("库里已有同名条目且值不同，按 skip 保留库里的值", block)
		return decision, nil
	case block != "":
		decision.Change, decision.Reason = ChangeSkip, block
		return decision, nil
	}
	updated := make(map[string]json.RawMessage, len(d.items[at])+1)
	for k, v := range d.items[at] {
		updated[k] = v
	}
	updated[field] = jsonString(entry.Value)
	updated[otherField(field)] = json.RawMessage(`""`)
	d.stamp(updated)
	d.items[at] = updated
	decision.Change, decision.Reason = ChangeUpdate, "覆盖 .env 导入条目的 "+field+"，清空另一栏"
	return decision, nil
}

func otherField(field string) string {
	if field == "note" {
		return "secret"
	}
	return "note"
}

func joinReason(base, detail string) string {
	if detail == "" {
		return base
	}
	return base + "；" + detail
}

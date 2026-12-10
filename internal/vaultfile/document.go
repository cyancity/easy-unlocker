package vaultfile

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

// match returns the indexes of items whose name or any alias equals key, case-insensitively.
func (d *Document) match(key string) []int {
	var hits []int
	for i := range d.items {
		names := []string{d.text(i, "name")}
		var aliases []string
		_ = json.Unmarshal(d.items[i]["aliases"], &aliases)
		for _, name := range append(names, aliases...) {
			if strings.EqualFold(strings.TrimSpace(name), key) {
				hits = append(hits, i)
				break
			}
		}
	}
	return hits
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
	d.items = work.items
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
		}
		item[field] = jsonString(entry.Value)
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
	at := hits[0]
	if d.text(at, field) == string(entry.Value) {
		decision.Change, decision.Reason = ChangeUnchanged, "库里的值相同"
		return decision, nil
	}
	switch policy {
	case dotenv.PolicyOverwrite:
		updated := make(map[string]json.RawMessage, len(d.items[at]))
		for k, v := range d.items[at] {
			updated[k] = v
		}
		updated[field] = jsonString(entry.Value)
		d.items[at] = updated
		decision.Change, decision.Reason = ChangeUpdate, "覆盖已有条目的 "+field
		return decision, nil
	case dotenv.PolicyFail:
		decision.Change, decision.Reason = ChangeSkip, "库里已有同名条目且值不同"
		return decision, ErrConflict
	default:
		decision.Change, decision.Reason = ChangeSkip, "库里已有同名条目且值不同，按 skip 保留库里的值"
		return decision, nil
	}
}

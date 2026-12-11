package vaultwrite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// MergeStats counts item-level merge outcomes relative to local.
type MergeStats struct{ Added, Updated, Removed, Renamed int }

// MergeResult is the pure output of Merge(local, remote).
type MergeResult struct {
	Plaintext Plaintext
	Stats     MergeStats
}

// Merge performs deterministic item-level merge matching Android VaultMerger.kt:
//   - Same id: higher UpdatedAt wins; ties break by contentKey; Extra keeps loser-only keys.
//   - Tombstones: deletedAt >= winner.UpdatedAt deletes item and keeps tombstone (never resurrects).
//   - Name collisions across distinct ids: higher UpdatedAt (tie: smaller id) keeps name;
//     the other is renamed to "<name> (冲突 <id[:6]>)" with full-id and -N fallbacks.
func Merge(local, remote Plaintext) MergeResult {
	localByID, remoteByID := indexItems(local.Items), indexItems(remote.Items)
	tombs := map[string]int64{}
	for _, src := range []map[string]int64{local.Deleted, remote.Deleted} {
		for id, at := range src {
			if at > tombs[id] {
				tombs[id] = at
			}
		}
	}

	seen := map[string]bool{}
	var order []string
	for _, list := range [][]Item{local.Items, remote.Items} {
		for _, it := range list {
			if !seen[it.ID] {
				seen[it.ID] = true
				order = append(order, it.ID)
			}
		}
	}

	var stats MergeStats
	survivors := make([]Item, 0, len(order))
	keptTombs := map[string]int64{}
	for _, id := range order {
		mine, hasMine := localByID[id]
		theirs, hasTheirs := remoteByID[id]
		winner := pickItem(mine, hasMine, theirs, hasTheirs)
		if deletedAt := tombs[id]; deletedAt > 0 && deletedAt >= winner.UpdatedAt {
			keptTombs[id] = deletedAt
			if hasMine {
				stats.Removed++
			}
			continue
		}
		survivors = append(survivors, winner)
		if !hasMine {
			stats.Added++
		} else if !itemEqual(winner, mine) {
			stats.Updated++
		}
	}
	for id, at := range tombs {
		if _, inL := localByID[id]; !inL {
			if _, inR := remoteByID[id]; !inR && at > 0 {
				keptTombs[id] = at
			}
		}
	}

	items, renamed := resolveNames(survivors)
	stats.Renamed = renamed
	if len(keptTombs) == 0 {
		keptTombs = nil
	}
	vaultID := local.VaultID
	if strings.TrimSpace(vaultID) == "" {
		vaultID = remote.VaultID
	}
	return MergeResult{
		Plaintext: Plaintext{Items: items, VaultID: vaultID, Deleted: keptTombs, Extra: mergeExtra(local.Extra, remote.Extra)},
		Stats:     stats,
	}
}

// SameContent reports whether a and b hold identical vault data regardless of item order.
func SameContent(a, b Plaintext) bool {
	if a.VaultID != b.VaultID || len(a.Items) != len(b.Items) || len(a.Deleted) != len(b.Deleted) || !extraEqual(a.Extra, b.Extra) {
		return false
	}
	for k, v := range a.Deleted {
		if b.Deleted[k] != v {
			return false
		}
	}
	as, bs := append([]Item(nil), a.Items...), append([]Item(nil), b.Items...)
	sort.Slice(as, func(i, j int) bool { return as[i].ID < as[j].ID })
	sort.Slice(bs, func(i, j int) bool { return bs[i].ID < bs[j].ID })
	for i := range as {
		if !itemEqual(as[i], bs[i]) {
			return false
		}
	}
	return true
}

func indexItems(items []Item) map[string]Item {
	m := make(map[string]Item, len(items))
	for _, it := range items {
		m[it.ID] = it
	}
	return m
}

func pickItem(mine Item, hasMine bool, theirs Item, hasTheirs bool) Item {
	if !hasMine {
		return cloneItem(theirs)
	}
	if !hasTheirs {
		return cloneItem(mine)
	}
	winner, loser := mine, theirs
	if mine.UpdatedAt < theirs.UpdatedAt || (mine.UpdatedAt == theirs.UpdatedAt && contentKey(mine) < contentKey(theirs)) {
		winner, loser = theirs, mine
	}
	out := cloneItem(winner)
	for k, v := range loser.Extra {
		if out.Extra == nil {
			out.Extra = map[string]json.RawMessage{}
		}
		if _, ok := out.Extra[k]; !ok {
			out.Extra[k] = append(json.RawMessage(nil), v...)
		}
	}
	return out
}

func contentKey(it Item) string {
	return strings.Join([]string{it.Name, strings.Join(it.Aliases, "\x00"), it.Secret, it.Note, sortedExtraString(it.Extra)}, "\x01")
}

func sortedExtraString(extra map[string]json.RawMessage) string {
	if len(extra) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(k + "=" + compactJSON(extra[k]))
	}
	b.WriteByte('}')
	return b.String()
}

func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) == nil {
		return buf.String()
	}
	return strings.TrimSpace(string(raw))
}

func mergeExtra(a, b map[string]json.RawMessage) map[string]json.RawMessage {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := cloneExtra(a)
	if out == nil {
		out = make(map[string]json.RawMessage, len(b))
	}
	for k, v := range b {
		if cur, ok := out[k]; !ok || compactJSON(v) > compactJSON(cur) {
			out[k] = append(json.RawMessage(nil), v...)
		}
	}
	return out
}

func resolveNames(items []Item) ([]Item, int) {
	priority := append([]Item(nil), items...)
	sort.Slice(priority, func(i, j int) bool {
		if priority[i].UpdatedAt != priority[j].UpdatedAt {
			return priority[i].UpdatedAt > priority[j].UpdatedAt
		}
		return priority[i].ID < priority[j].ID
	})
	taken := make(map[string]bool, len(items)*2)
	fixed := make(map[string]Item, len(items))
	renamed := 0
	for _, item := range priority {
		name := item.Name
		if taken[strings.ToLower(name)] {
			name = uniqueConflictName(item, taken)
			renamed++
		}
		taken[strings.ToLower(name)] = true
		aliases := make([]string, 0, len(item.Aliases))
		for _, a := range item.Aliases {
			if low := strings.ToLower(a); !taken[low] {
				taken[low] = true
				aliases = append(aliases, a)
			}
		}
		cp := cloneItem(item)
		cp.Name, cp.Aliases = name, aliases
		fixed[item.ID] = cp
	}
	out := make([]Item, len(items))
	for i, it := range items {
		out[i] = fixed[it.ID]
	}
	return out, renamed
}

func uniqueConflictName(item Item, taken map[string]bool) string {
	shortID := item.ID
	if runes := []rune(shortID); len(runes) > 6 {
		shortID = string(runes[:6])
	}
	if short := fmt.Sprintf("%s (冲突 %s)", item.Name, shortID); !taken[strings.ToLower(short)] {
		return short
	}
	full := fmt.Sprintf("%s (冲突 %s)", item.Name, item.ID)
	candidate := full
	for n := 2; taken[strings.ToLower(candidate)]; n++ {
		candidate = fmt.Sprintf("%s-%d", full, n)
	}
	return candidate
}

func itemEqual(a, b Item) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Secret == b.Secret && a.Note == b.Note &&
		a.UpdatedAt == b.UpdatedAt && slices.Equal(a.Aliases, b.Aliases) && extraEqual(a.Extra, b.Extra)
}

func extraEqual(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || compactJSON(va) != compactJSON(vb) {
			return false
		}
	}
	return true
}

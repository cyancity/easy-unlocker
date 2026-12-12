package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
	"github.com/cyancity/easy-unlocker/internal/vaultwrite"
)

// ImportEnvMore 核对页展开后按需只读拉回其余行（分页，绝不返回明文值）。
func (a *App) ImportEnvMore(group string, offset, limit int) (importMoreResult, error) {
	if !a.isVaultUnlocked() {
		return importMoreResult{}, errVaultLocked
	}
	a.importMu.Lock()
	sess := a.importSess
	a.importMu.Unlock()
	if sess == nil {
		return importMoreResult{}, errors.New("还没有可展开的扫描结果，请先扫描")
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if group == "__config" {
		total := len(sess.ConfigFull)
		if offset >= total {
			return importMoreResult{Group: group, Total: total, Offset: offset, Config: []importConfigRow{}}, nil
		}
		end := min(offset+limit, total)
		return importMoreResult{
			Group:  group,
			Total:  total,
			Offset: offset,
			Config: append([]importConfigRow(nil), sess.ConfigFull[offset:end]...),
		}, nil
	}
	if !isValidCategory(group) {
		return importMoreResult{}, errors.New("无效的分组名称")
	}
	rows := sess.SortedFull[group]
	total := len(rows)
	if offset >= total {
		return importMoreResult{Group: group, Total: total, Offset: offset, Rows: []importSortedRow{}}, nil
	}
	end := min(offset+limit, total)
	return importMoreResult{
		Group:  group,
		Total:  total,
		Offset: offset,
		Rows:   append([]importSortedRow(nil), rows[offset:end]...),
	}, nil
}

// ImportEnvPayload 返回脱敏后的示例原文结构（桌面本地规则分类不外发任何代码或明文值）。
func (a *App) ImportEnvPayload() (importPayloadResult, error) {
	if !a.isVaultUnlocked() {
		return importPayloadResult{}, errVaultLocked
	}
	a.importMu.Lock()
	sess := a.importSess
	a.importMu.Unlock()
	if sess == nil {
		return importPayloadResult{}, errors.New("还没有扫描记录")
	}
	return sess.Payload, nil
}

// ImportEnvCommit 按用户核对决策在本地只读读取 .env 值一次，经 internal/vaultfile 合并并加密上传云端。
func (a *App) ImportEnvCommit(decisions map[string]string) (importCommitResult, error) {
	if !a.isVaultUnlocked() {
		return importCommitResult{}, errVaultLocked
	}
	a.importMu.Lock()
	sess := a.importSess
	a.importMu.Unlock()
	if sess == nil || len(sess.Files) == 0 {
		return importCommitResult{}, errors.New("还没有扫描结果，请先扫描 .env")
	}

	chosenCat := map[string]string{}
	for _, upper := range sess.Order {
		k := sess.ByKey[upper]
		dec, hasDec := lookupDecision(decisions, k.Key)
		if k.ConfigWhy != "" {
			if dec == "take" {
				chosenCat[upper] = string(dotenv.SuggestGroup(k.Key))
			}
			continue
		}
		if k.Unsure {
			target := k.GuessCat
			if hasDec {
				target = dec
			}
			if target == "" || target == "none" {
				continue
			}
			if !isValidCategory(target) {
				return importCommitResult{}, errors.New("存在无效的凭据分类")
			}
			chosenCat[upper] = target
			continue
		}
		if hasDec {
			if dec == "none" {
				continue
			}
			if !isValidCategory(dec) {
				return importCommitResult{}, errors.New("存在无效的凭据分类")
			}
			chosenCat[upper] = dec
		} else {
			chosenCat[upper] = k.Category
		}
	}

	selected, err := readSelectedDotenvEntries(sess.Files, sess.SkipSet, chosenCat)
	if err != nil {
		return importCommitResult{}, err
	}
	defer clearDotenvEntries(selected)

	out := importCommitResult{
		Read:  len(selected),
		ByCat: map[string]int{},
		Keys:  []string{},
	}
	if len(selected) == 0 {
		return out, nil
	}

	host, _ := os.Hostname()
	err = a.commitVaultEdit(func(p *vaultPlaintext) error {
		out = importCommitResult{
			Read:   len(selected),
			ByCat:  map[string]int{},
			Keys:   []string{},
			Ledger: make([]importLedgerRow, 0, len(selected)),
		}
		raw, merr := json.Marshal(p)
		if merr != nil {
			return errors.New("无法编码当前凭据库")
		}
		doc, perr := vaultfile.ParseDocument(raw)
		cli.ClearBytes(raw)
		if perr != nil {
			return perr
		}
		vDecisions, ierr := doc.ImportEnv(selected, dotenv.PolicySkip)
		if ierr != nil {
			return ierr
		}
		addedSet := map[string]bool{}
		changed := 0
		for _, d := range vDecisions {
			upper := strings.ToUpper(d.Key)
			cat := chosenCat[upper]
			if !isValidCategory(cat) {
				cat = string(dotenv.SuggestGroup(d.Key))
			}
			out.Ledger = append(out.Ledger, importLedgerRow{
				Key: d.Key, Category: cat, Change: string(d.Change), Reason: d.Reason,
			})
			switch d.Change {
			case vaultfile.ChangeAdd:
				out.Added++
				out.Stored++
				out.ByCat[cat]++
				out.Keys = append(out.Keys, d.Key)
				addedSet[upper] = true
				changed++
			case vaultfile.ChangeUpdate:
				out.Added++
				out.Stored++
				out.ByCat[cat]++
				changed++
			case vaultfile.ChangeUnchanged:
				out.Duplicate++
				out.Stored++
				out.ByCat[cat]++
			case vaultfile.ChangeSkip:
				out.Skipped++
			}
		}
		if changed == 0 {
			return errNoVaultChanges
		}
		mergedRaw, merr := doc.Marshal()
		if merr != nil {
			return errors.New("无法编码合并后的凭据库")
		}
		var nextPlain vaultPlaintext
		uerr := json.Unmarshal(mergedRaw, &nextPlain)
		cli.ClearBytes(mergedRaw)
		if uerr != nil {
			return errors.New("无法解析合并后的凭据库")
		}
		enrichImportedItems(nextPlain.Items, addedSet, chosenCat, sess.ByKey, host)
		*p = nextPlain
		return nil
	})
	if err != nil {
		return importCommitResult{}, err
	}
	return out, nil
}

func enrichImportedItems(items []vaultItem, addedSet map[string]bool, chosenCat map[string]string, byKey map[string]*scannedEnvKey, host string) {
	for i := range items {
		it := &items[i]
		upper := strings.ToUpper(it.Name)
		if !addedSet[upper] {
			continue
		}
		if it.Extra == nil {
			it.Extra = map[string]json.RawMessage{}
		}
		cat := chosenCat[upper]
		if isValidCategory(cat) {
			it.Extra["category"], _ = json.Marshal(cat)
		}
		it.Extra["var_name"], _ = json.Marshal(it.Name)
		if info := byKey[upper]; info != nil {
			purpose := info.Purpose
			if purpose == "" {
				purpose = inferKeyPurpose(it.Name, cat)
			}
			if purpose != "" {
				it.Extra["purpose"], _ = json.Marshal(purpose)
				it.Extra["purpose_short"], _ = json.Marshal(vaultwrite.PurposeFirstSentence(purpose))
				it.Extra["purpose_source"], _ = json.Marshal("auto")
			}
			if len(info.Usages) > 0 {
				usages := make([]itemUsage, len(info.Usages))
				for ui, u := range info.Usages {
					u.Machine = host
					usages[ui] = u
				}
				it.Extra["usages"], _ = json.Marshal(usages)
			}
		}
	}
}

func readSelectedDotenvEntries(files []string, skipSet map[string]bool, chosen map[string]string) ([]dotenv.Entry, error) {
	if len(chosen) == 0 {
		return nil, nil
	}
	index := map[string]int{}
	var out []dotenv.Entry
	var firstErr error
	for _, f := range files {
		if skipSet[normPathKey(f)] {
			continue
		}
		entries, err := readDotenvNoFollow(f, dotenv.PolicyOverwrite)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for i := range entries {
			upper := strings.ToUpper(entries[i].Key)
			if _, want := chosen[upper]; !want {
				cli.ClearBytes(entries[i].Value)
				continue
			}
			if at, seen := index[upper]; seen {
				if len(out[at].Value) == 0 && len(entries[i].Value) > 0 {
					cli.ClearBytes(out[at].Value)
					out[at] = entries[i]
				} else {
					cli.ClearBytes(entries[i].Value)
				}
				continue
			}
			index[upper] = len(out)
			out = append(out, entries[i])
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func lookupDecision(decisions map[string]string, key string) (string, bool) {
	if decisions == nil {
		return "", false
	}
	if v, ok := decisions[key]; ok {
		return strings.TrimSpace(v), true
	}
	return "", false
}

func countDistinctProjects(usages []itemUsage) int {
	seen := map[string]bool{}
	for _, u := range usages {
		if u.Project != "" {
			seen[u.Project] = true
		}
	}
	if len(seen) == 0 {
		return 1
	}
	return len(seen)
}

func buildRedactedPayload(order []string, byKey map[string]*scannedEnvKey) importPayloadResult {
	for _, upper := range order {
		k := byKey[upper]
		if k.ConfigWhy != "" {
			continue
		}
		cat := k.Category
		if cat == "" {
			cat = k.GuessCat
		}
		return importPayloadResult{
			Total: 0,
			Sample: importPayloadSample{
				Var: k.Key,
				Blocks: []importPayloadBlock{{
					Where: fmt.Sprintf("%s 第 %d 行", k.RelPath, k.Line),
					Lines: []any{
						[]importPayloadSegment{
							{T: k.Key + "="},
							{T: "••••••••（已打码）", Masked: true},
						},
					},
				}},
			},
			Reply: importPayloadReply{Purpose: k.Purpose, Category: cat},
		}
	}
	return importPayloadResult{}
}

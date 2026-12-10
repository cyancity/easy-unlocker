package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
)

// importLedger is the "where did every key go" record printed by import-env.
// It holds key names, groups and decisions only; it has no field for values.
type importLedger struct {
	source string
	rows   []vaultfile.Decision
	counts map[vaultfile.Change]int
	groups map[dotenv.Group]int
}

var changeLabels = []struct {
	change vaultfile.Change
	label  string
}{
	{vaultfile.ChangeAdd, "新增"},
	{vaultfile.ChangeUpdate, "更新"},
	{vaultfile.ChangeUnchanged, "未变"},
	{vaultfile.ChangeSkip, "跳过"},
}

func newImportLedger(source string, decisions []vaultfile.Decision) importLedger {
	ledger := importLedger{source: source, rows: decisions, counts: map[vaultfile.Change]int{}, groups: map[dotenv.Group]int{}}
	for _, d := range decisions {
		ledger.counts[d.Change]++
		ledger.groups[dotenv.SuggestGroup(d.Key)]++
	}
	return ledger
}

func (l importLedger) changed() bool {
	return l.counts[vaultfile.ChangeAdd]+l.counts[vaultfile.ChangeUpdate] > 0
}

func (l importLedger) print(out io.Writer) {
	fmt.Fprintln(out, "去向账本（只列键名，不含任何值）")
	fmt.Fprintf(out, "来源：%s（只读打开，未修改、未删除）\n", l.source)
	fmt.Fprintf(out, "读到 %d 个键\n", len(l.rows))
	width := 0
	for _, d := range l.rows {
		width = max(width, len(d.Key))
	}
	for _, d := range l.rows {
		fmt.Fprintf(out, "  %-9s %-*s  [%s]  %s\n", strings.ToUpper(string(d.Change)), width, d.Key, dotenv.SuggestGroup(d.Key), d.Reason)
	}
	var groups []string
	for _, g := range dotenv.Groups {
		groups = append(groups, fmt.Sprintf("%s %d", g, l.groups[g]))
	}
	fmt.Fprintf(out, "分组建议：%s\n", strings.Join(groups, "，"))
	var totals []string
	for _, c := range changeLabels {
		totals = append(totals, fmt.Sprintf("%s %d", c.label, l.counts[c.change]))
	}
	fmt.Fprintf(out, "合计：%s\n", strings.Join(totals, "，"))
	fmt.Fprintln(out, "明文值出本机：0（只会上传本机重新加密后的整库密文）")
}

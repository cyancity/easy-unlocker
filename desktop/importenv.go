package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/dotenv"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type importStats struct {
	EnvFiles   int `json:"env_files"`
	KeyFiles   int `json:"key_files"`
	Vars       int `json:"vars"`
	Config     int `json:"config"`
	ReposTotal int `json:"repos_total,omitempty"`
	ReposDone  int `json:"repos_done,omitempty"`
	Sent       int `json:"sent"`
}

type importUnsureRow struct {
	Var      string   `json:"var"`
	Where    string   `json:"where"`
	Guess    string   `json:"guess"`
	Options  []string `json:"options"`
	GuessCat string   `json:"guess_cat"`
}

type importSortedRow struct {
	Var      string `json:"var"`
	Purpose  string `json:"purpose"`
	Projects int    `json:"projects"`
	Evidence string `json:"evidence"`
}

type importSortedGroup struct {
	Cat   string            `json:"cat"`
	Count int               `json:"count"`
	Rows  []importSortedRow `json:"rows"`
}

type importConfigRow struct {
	Var string `json:"var"`
	Why string `json:"why"`
}

type importConfigGroup struct {
	Count int               `json:"count"`
	Rows  []importConfigRow `json:"rows"`
}

type importReviewResult struct {
	Stats    importStats         `json:"stats"`
	Unsure   []importUnsureRow   `json:"unsure"`
	Sorted   []importSortedGroup `json:"sorted"`
	Config   importConfigGroup   `json:"config"`
	BadFiles []string            `json:"bad_files,omitempty"`
}

type importMoreResult struct {
	Group  string            `json:"group"`
	Total  int               `json:"total"`
	Offset int               `json:"offset"`
	Rows   []importSortedRow `json:"rows,omitempty"`
	Config []importConfigRow `json:"config,omitempty"`
}

type importPayloadSegment struct {
	T      string `json:"t"`
	Masked bool   `json:"masked,omitempty"`
}

type importPayloadBlock struct {
	Where string `json:"where"`
	Lines []any  `json:"lines"`
}

type importPayloadSample struct {
	Var    string               `json:"var"`
	Blocks []importPayloadBlock `json:"blocks"`
}

type importPayloadReply struct {
	Purpose  string `json:"purpose,omitempty"`
	Category string `json:"category,omitempty"`
}

type importPayloadResult struct {
	Total  int                 `json:"total"`
	Sample importPayloadSample `json:"sample"`
	Reply  importPayloadReply  `json:"reply"`
}

type importLedgerRow struct {
	Key      string `json:"key"`
	Category string `json:"category"`
	Change   string `json:"change"`
	Reason   string `json:"reason"`
}

type importCommitResult struct {
	Read      int               `json:"read"`
	Stored    int               `json:"stored"`
	Added     int               `json:"added"`
	Duplicate int               `json:"duplicate"`
	Skipped   int               `json:"skipped,omitempty"`
	ByCat     map[string]int    `json:"by_cat"`
	Keys      []string          `json:"keys"`
	Ledger    []importLedgerRow `json:"ledger,omitempty"`
}

// importEnvSession 仅保存扫描期的键名与元数据，绝不保存任何明文值。
type importEnvSession struct {
	Files      []string
	SkipSet    map[string]bool
	ByKey      map[string]*scannedEnvKey
	Order      []string
	Unsure     []importUnsureRow
	SortedFull map[string][]importSortedRow
	ConfigFull []importConfigRow
	Stats      importStats
	Payload    importPayloadResult
}

func (a *App) resetImportState() {
	a.importMu.Lock()
	a.importSeq++
	cancel := a.importCancelFn
	a.importCancelFn = nil
	a.importSess = nil
	a.importMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ImportEnvLocations 只读发现常见本地 .env 位置，绝不遍历整个 HOME，也不修改或删除任何 .env。
func (a *App) ImportEnvLocations() (importLocationsResult, error) {
	if !a.isVaultUnlocked() {
		return importLocationsResult{}, errVaultLocked
	}
	roots := importCandidateRootsFn()
	locs := make([]importLocationOption, 0, len(roots))
	repoRoots := make([]string, 0, len(roots))
	totalRepos := 0
	for _, root := range roots {
		opt, repos := inspectLocationReadOnly(root)
		if repos > 0 {
			totalRepos += repos
			repoRoots = append(repoRoots, root)
		}
		if opt.Files > 0 || opt.Error != "" {
			locs = append(locs, opt)
		}
	}
	return importLocationsResult{
		Locations: locs,
		Repos:     importReposInfo{Count: totalRepos, Roots: repoRoots},
	}, nil
}

// ImportEnvPickFolder 让用户手工添加一个本地目录，只读检查其中的 .env 文件。
func (a *App) ImportEnvPickFolder() (*importLocationOption, error) {
	if !a.isVaultUnlocked() {
		return nil, errVaultLocked
	}
	pick := a.openDirDialog
	if pick == nil {
		pick = wailsRuntime.OpenDirectoryDialog
	}
	dir, err := pick(a.ctx, wailsRuntime.OpenDialogOptions{Title: "选择包含 .env 的文件夹"})
	if err != nil {
		return nil, errors.New("无法打开文件夹选择器")
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	opt, _ := inspectLocationReadOnly(dir)
	return &opt, nil
}

// ImportEnvPendingCount 返回常见位置中尚未进库的 .env 凭据变量个数（锁库时返回 0）。
func (a *App) ImportEnvPendingCount() int {
	existing := map[string]bool{}
	err := a.withVault(func(v *vault) error {
		for _, it := range v.plain.Items {
			existing[strings.ToUpper(strings.TrimSpace(it.Name))] = true
			for _, al := range it.Aliases {
				existing[strings.ToUpper(strings.TrimSpace(al))] = true
			}
		}
		return nil
	})
	if err != nil {
		return 0
	}
	a.importMu.Lock()
	sess := a.importSess
	a.importMu.Unlock()
	if sess != nil {
		count := 0
		for _, k := range sess.Order {
			info := sess.ByKey[k]
			if info.ConfigWhy != "" || info.Empty {
				continue
			}
			if !existing[k] {
				count++
			}
		}
		return count
	}
	locs, err := a.ImportEnvLocations()
	if err != nil {
		return 0
	}
	seenKeys := map[string]bool{}
	for _, loc := range locs.Locations {
		files, bads, _, _ := collectEnvFilesReadOnly(loc.Path, importMaxDepth)
		badNorm := make(map[string]bool, len(bads))
		for _, b := range bads {
			badNorm[normPathKey(b)] = true
		}
		for _, f := range files {
			if badNorm[normPathKey(f)] {
				continue
			}
			keys, rerr := readEnvKeySummaries(f)
			if rerr != nil {
				continue
			}
			for _, k := range keys {
				if k.Empty || configReasonForKey(k.Key) != "" {
					continue
				}
				upper := strings.ToUpper(k.Key)
				if !existing[upper] {
					seenKeys[upper] = true
				}
			}
		}
	}
	return len(seenKeys)
}

// ImportEnvCancel 取消正在进行的 .env 扫描。
func (a *App) ImportEnvCancel() error {
	a.importMu.Lock()
	cancel := a.importCancelFn
	a.importMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// ImportEnvScan 严格只读扫描选定位置的 .env 键名并按 6 类整理，绝不返回或留存明文值。
func (a *App) ImportEnvScan(paths []string, skipFiles []string) (importReviewResult, error) {
	a.mu.Lock()
	session, startEpoch := a.vault, a.epoch
	a.mu.Unlock()
	if session == nil {
		return importReviewResult{}, errVaultLocked
	}
	if len(paths) == 0 {
		return importReviewResult{}, errors.New("请至少选择一个扫描位置")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.importMu.Lock()
	if a.importCancelFn != nil {
		a.importCancelFn()
	}
	a.importSeq++
	mySeq := a.importSeq
	a.importCancelFn = cancel
	a.importMu.Unlock()
	defer func() {
		cancel()
		a.importMu.Lock()
		if a.importSeq == mySeq {
			a.importCancelFn = nil
		}
		a.importMu.Unlock()
	}()

	skipSet := make(map[string]bool, len(skipFiles))
	for _, sf := range skipFiles {
		if strings.TrimSpace(sf) != "" {
			skipSet[normPathKey(sf)] = true
		}
	}

	var allFiles []string
	fileSeen := map[string]bool{}
	badSet := map[string]bool{}
	badNormSet := map[string]bool{}
	var firstErr error
	for _, p := range paths {
		if ctx.Err() != nil {
			return importReviewResult{}, errors.New("已停止扫描")
		}
		found, bads, ferr, _ := collectEnvFilesReadOnly(p, importMaxDepth)
		for _, b := range bads {
			bk := normPathKey(b)
			badNormSet[bk] = true
			if !skipSet[bk] {
				badSet[b] = true
			}
		}
		if len(found) == 0 && ferr != "" && firstErr == nil {
			firstErr = errors.New(ferr)
		}
		for _, f := range found {
			fk := normPathKey(f)
			if skipSet[fk] || badNormSet[fk] || fileSeen[fk] {
				continue
			}
			fileSeen[fk] = true
			allFiles = append(allFiles, f)
		}
	}
	sort.Strings(allFiles)
	a.emitPayload("import:progress", map[string]any{"stage": "files", "env_files": len(allFiles), "key_files": 0})

	byKey := map[string]*scannedEnvKey{}
	var order []string
	var validFiles []string
	for _, f := range allFiles {
		if ctx.Err() != nil {
			return importReviewResult{}, errors.New("已停止扫描")
		}
		summaries, err := readEnvKeySummaries(f)
		if err != nil {
			badSet[f] = true
			if firstErr == nil {
				firstErr = fmt.Errorf("%s：%s", filepath.Base(f), err.Error())
			}
			continue
		}
		validFiles = append(validFiles, f)
		for _, s := range summaries {
			upper := strings.ToUpper(s.Key)
			usage := itemUsage{Project: s.Project, Path: filepath.Base(s.File), Line: s.Line}
			if existing, ok := byKey[upper]; ok {
				existing.Usages = append(existing.Usages, usage)
				existing.Projects = countDistinctProjects(existing.Usages)
				if existing.Empty && !s.Empty {
					existing.Empty = false
					existing.File = s.File
					existing.RelPath = s.RelPath
					existing.Line = s.Line
				}
				continue
			}
			copyKey := s
			copyKey.Projects = 1
			copyKey.Usages = []itemUsage{usage}
			byKey[upper] = &copyKey
			order = append(order, upper)
		}
	}
	if len(validFiles) == 0 && firstErr != nil {
		return importReviewResult{}, firstErr
	}
	a.emitPayload("import:progress", map[string]any{"stage": "names", "env_files": len(validFiles), "key_files": 0, "vars": len(order)})

	unsure := []importUnsureRow{}
	sortedFull := map[string][]importSortedRow{}
	configFull := []importConfigRow{}
	for _, upper := range order {
		if ctx.Err() != nil {
			return importReviewResult{}, errors.New("已停止扫描")
		}
		k := byKey[upper]
		classifyScannedKey(k)
		if k.ConfigWhy != "" {
			configFull = append(configFull, importConfigRow{Var: k.Key, Why: k.ConfigWhy})
			continue
		}
		if k.Unsure {
			unsure = append(unsure, importUnsureRow{
				Var:      k.Key,
				Where:    fmt.Sprintf("%s 第 %d 行", k.RelPath, k.Line),
				Guess:    k.Guess,
				Options:  k.Options,
				GuessCat: k.GuessCat,
			})
			continue
		}
		sortedFull[k.Category] = append(sortedFull[k.Category], importSortedRow{
			Var:      k.Key,
			Purpose:  k.Purpose,
			Projects: k.Projects,
			Evidence: fmt.Sprintf("%s 第 %d 行（值已脱敏，%d 字节）", k.RelPath, k.Line, k.ValueBytes),
		})
	}
	a.emitPayload("import:progress", map[string]any{"stage": "config", "config": len(configFull)})
	a.emitPayload("import:progress", map[string]any{"stage": "repos", "repos_total": 0, "repos_done": 0, "sent": 0})
	a.emitPayload("import:progress", map[string]any{"stage": "infer", "sent": 0})

	sortedPreview := make([]importSortedGroup, 0, len(dotenv.Groups))
	for _, cat := range []string{"api", "token", "db", "key", "login", "totp"} {
		rows := sortedFull[cat]
		if len(rows) == 0 {
			continue
		}
		preview := rows
		if len(preview) > importPreviewSortedLimit {
			preview = append([]importSortedRow(nil), rows[:importPreviewSortedLimit]...)
		}
		sortedPreview = append(sortedPreview, importSortedGroup{Cat: cat, Count: len(rows), Rows: preview})
	}
	cfgPreview := configFull
	if len(cfgPreview) > importPreviewConfigLimit {
		cfgPreview = append([]importConfigRow(nil), configFull[:importPreviewConfigLimit]...)
	}
	stats := importStats{EnvFiles: len(validFiles), KeyFiles: 0, Vars: len(order), Config: len(configFull), Sent: 0}
	badList := make([]string, 0, len(badSet))
	for b := range badSet {
		badList = append(badList, b)
	}
	sort.Strings(badList)

	sess := &importEnvSession{
		Files:      validFiles,
		SkipSet:    skipSet,
		ByKey:      byKey,
		Order:      order,
		Unsure:     unsure,
		SortedFull: sortedFull,
		ConfigFull: configFull,
		Stats:      stats,
		Payload:    buildRedactedPayload(order, byKey),
	}
	a.mu.Lock()
	stillUnlocked := a.vault == session && a.epoch == startEpoch
	a.mu.Unlock()
	if !stillUnlocked {
		return importReviewResult{}, errVaultLocked
	}
	a.importMu.Lock()
	validSeq := a.importSeq == mySeq
	if validSeq {
		a.importSess = sess
	}
	a.importMu.Unlock()
	if !validSeq {
		return importReviewResult{}, errVaultLocked
	}

	return importReviewResult{
		Stats:    stats,
		Unsure:   unsure,
		Sorted:   sortedPreview,
		Config:   importConfigGroup{Count: len(configFull), Rows: cfgPreview},
		BadFiles: badList,
	}, nil
}

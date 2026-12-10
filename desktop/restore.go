package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/vaultfile"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const maxRestoreBackupBytes = 4 << 20

type restoreSource struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // device | gateway | file
	Label     string `json:"label"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Count     *int   `json:"count,omitempty"`
}

type pendingRestoreVault struct {
	source restoreSource
	cache  vaultCache
}

// RestoreSources 列出当前可用于换机恢复的加密库来源（网关密文副本 / 已选备份文件 / 本机缓存）。
func (a *App) RestoreSources() ([]restoreSource, error) {
	a.mu.Lock()
	paired := a.cfg.Token != "" && a.cfg.Role == "approver"
	a.mu.Unlock()

	if paired {
		_, _ = a.SyncVault()
	}

	a.mu.Lock()
	cached := a.cached
	pending := a.pendingRestore
	var unlockedCount *int
	if a.vault != nil {
		n := len(a.vault.plain.Items)
		unlockedCount = &n
	}
	a.mu.Unlock()

	out := make([]restoreSource, 0, 2)
	if cached.Blob != "" {
		kind := "gateway"
		label := "同步网关上的密文副本"
		id := "gateway"
		if !paired {
			kind = "file"
			label = "本机缓存的密文副本"
			id = "local"
		}
		out = append(out, restoreSource{
			ID:        id,
			Kind:      kind,
			Label:     label,
			UpdatedAt: cached.UpdatedAt,
			Count:     unlockedCount,
		})
	}
	if pending != nil && pending.cache.Blob != "" {
		out = append(out, pending.source)
	}
	return out, nil
}

// RestoreFrom 选中一份恢复源作为下一步解锁目标。
func (a *App) RestoreFrom(id string) error {
	switch strings.TrimSpace(id) {
	case "gateway":
		a.mu.Lock()
		a.pendingRestore = nil
		a.mu.Unlock()
		found, err := a.SyncVault()
		if err != nil {
			return err
		}
		a.mu.Lock()
		hasBlob := a.cached.Blob != ""
		a.mu.Unlock()
		if !found && !hasBlob {
			return errors.New("同步网关上还没有加密库副本")
		}
		return nil
	case "local":
		a.mu.Lock()
		a.pendingRestore = nil
		hasBlob := a.cached.Blob != ""
		a.mu.Unlock()
		if !hasBlob {
			return errors.New("本机还没有加密库副本")
		}
		return nil
	case "file":
		a.mu.Lock()
		ok := a.pendingRestore != nil && a.pendingRestore.cache.Blob != ""
		a.mu.Unlock()
		if !ok {
			return errors.New("请先选择一个加密备份文件")
		}
		return nil
	default:
		return errors.New("找不到所选的恢复来源")
	}
}

// RestorePickFile 打开系统文件选择器挑选 .eu1 / .json 加密备份文件（只读校验，不解密）。
func (a *App) RestorePickFile() (*restoreSource, error) {
	pick := a.openFileDialog
	if pick == nil {
		pick = wailsRuntime.OpenFileDialog
	}
	path, err := pick(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: "选择 Easy Unlocker 加密备份文件",
		Filters: []wailsRuntime.FileFilter{
			{DisplayName: "Easy Unlocker 备份 (*.eu1, *.json)", Pattern: "*.eu1;*.json"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return nil, errors.New("无法打开文件选择器")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	return a.stageRestoreBackupFile(path)
}

func (a *App) stageRestoreBackupFile(path string) (*restoreSource, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errors.New("无法读取所选备份文件")
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("备份路径不是普通文件")
	}
	if info.Size() > maxRestoreBackupBytes {
		return nil, errors.New("备份文件超过 4 MiB 上限")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("无法打开备份文件")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxRestoreBackupBytes+1))
	if err != nil || len(raw) > maxRestoreBackupBytes {
		return nil, errors.New("读取备份文件失败或文件过大")
	}
	cache, err := parseRestoreBackup(raw, info.ModTime().UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	src := restoreSource{
		ID:        "file",
		Kind:      "file",
		Label:     filepath.Base(path),
		UpdatedAt: cache.UpdatedAt,
	}
	a.mu.Lock()
	a.pendingRestore = &pendingRestoreVault{source: src, cache: cache}
	a.mu.Unlock()
	return &src, nil
}

func parseRestoreBackup(raw []byte, fallbackTime string) (vaultCache, error) {
	var wrapped vaultCache
	if json.Unmarshal(raw, &wrapped) == nil && strings.TrimSpace(wrapped.Blob) != "" {
		if err := validateVaultBlob(wrapped.Blob); err != nil {
			return vaultCache{}, err
		}
		if wrapped.UpdatedAt == "" {
			wrapped.UpdatedAt = fallbackTime
		}
		return wrapped, nil
	}
	blob := strings.TrimSpace(string(raw))
	if err := validateVaultBlob(blob); err != nil {
		return vaultCache{}, err
	}
	return vaultCache{Blob: blob, UpdatedAt: fallbackTime}, nil
}

func validateVaultBlob(blob string) error {
	if _, err := vaultfile.ParseSealed(blob); err != nil {
		return errors.New("不是有效的 Easy Unlocker 加密备份文件")
	}
	var vf vaultFileJSON
	if err := json.Unmarshal([]byte(blob), &vf); err != nil || vf.Salt == "" || vf.Nonce == "" || vf.Ciphertext == "" {
		return errors.New("备份文件缺少必要的密文字段")
	}
	return nil
}

// BiometricAvailable 报告本机桌面端是否已具备原生生物识别解锁能力。
func (a *App) BiometricAvailable() bool {
	return false
}

// EnableBiometricUnlock 桌面端当前未接入系统生物识别，如实返回不支持。
func (a *App) EnableBiometricUnlock() error {
	return errors.New("当前桌面版本暂不支持系统生物识别解锁")
}

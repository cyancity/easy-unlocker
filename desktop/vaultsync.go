package main

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
)

const vaultPullInterval = 60 * time.Second

// 不变式：库已解锁时，a.vault.plain 总是 a.cached.Blob 的明文。
// 所有 /v1/vault 往返（拉取与上传）都持 a.syncMu 串行，回包不会乱序覆盖。

// SyncVault 从网关拉最新整库密文并写本地缓存。返回网关上是否有库。
func (a *App) SyncVault() (bool, error) {
	state, _, err := a.fetchVault()
	return state != vaultMissing, err
}

// pullVault 是后台定时拉取：返回库内容是否变了。
func (a *App) pullVault() (bool, error) {
	_, changed, err := a.fetchVault()
	return changed, err
}

func (a *App) watchVault() {
	ticker := time.NewTicker(vaultPullInterval)
	defer ticker.Stop()
	for range ticker.C {
		_, _ = a.pullVault()
	}
}

func (a *App) fetchVault() (vaultFetchState, bool, error) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	a.mu.Lock()
	cfg, sinceRev := a.cfg, a.cached.Rev
	a.mu.Unlock()
	if cfg.Token == "" || cfg.Role != "approver" {
		return vaultMissing, false, nil
	}
	remote, state, err := newBrokerClient(cfg.BrokerURL, cfg.Token).vaultFetch(sinceRev)
	if err != nil || state != vaultFetched {
		return state, false, err
	}
	a.mu.Lock()
	current := a.cached
	a.mu.Unlock()
	if current.Blob == remote.Blob && current.Wrap == remote.Wrap && current.Rev == remote.Rev {
		return state, false, nil
	}
	changed := current.Blob != remote.Blob || current.Wrap != remote.Wrap
	locked := a.adoptVaultCache(vaultCache{Blob: remote.Blob, Wrap: remote.Wrap, UpdatedAt: remote.UpdatedAt, Rev: remote.Rev})
	a.emitVaultEvents(changed, locked)
	return state, changed, nil
}

// adoptVaultCache 换上新密文（内存 + 磁盘），并让已解锁的明文跟上。返回是否因此锁了库。
func (a *App) adoptVaultCache(next vaultCache) (locked bool) {
	if next.UpdatedAt == "" {
		next.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	a.mu.Lock()
	a.cached = next
	if err := saveVaultCache(next); err != nil {
		log.Println("saveVaultCache:", err)
	}
	locked = a.refreshPlainLocked()
	a.mu.Unlock()
	if locked {
		a.clearTrackedClipboard()
		a.resetImportState()
	}
	return locked
}

// refreshPlainLocked 在持 a.mu 时调用：缓存密文换了就用会话 key 重解；
// 解不开（库在别处换了密钥）就锁库。返回是否锁了库。
func (a *App) refreshPlainLocked() bool {
	v := a.vault
	if v == nil || v.blob == a.cached.Blob {
		return false
	}
	plain, err := decryptVault(a.cached.Blob, v.key)
	if err != nil {
		a.epoch++
		v.clear()
		a.vault = nil
		return true
	}
	v.plain, v.blob, v.updated = plain, a.cached.Blob, a.cached.UpdatedAt
	return false
}

func (a *App) emitVaultEvents(changed, locked bool) {
	if changed {
		a.emitEvent("vault:changed")
	}
	if locked {
		a.emitEvent("vault:locked")
	}
}

func (a *App) emitEvent(name string) {
	if a.emit != nil {
		a.emit(name)
	}
}

func (a *App) emitPayload(name string, payload any) {
	if a.emitData != nil {
		a.emitData(name, payload)
	}
}

// Unlock 先试 password.wrap（解锁密码），不对再试恢复码——同一个入口，
// 用户不用管自己手上是哪把钥匙。若用户刚通过 RestorePickFile 选了加密备份，先尝试解该备份并在成功后采纳。
func (a *App) Unlock(secret string) (int, error) {
	a.mu.Lock()
	startEpoch := a.epoch
	cached := a.cached
	pending := a.pendingRestore
	beforeCommit := a.beforeUnlockCommit
	a.mu.Unlock()
	fromPending := false
	if pending != nil && pending.cache.Blob != "" {
		cached = pending.cache
		fromPending = true
	}
	if cached.Blob == "" {
		return 0, errors.New("还没有同步到 vault——在手机上开一次库让它推上来")
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return 0, errors.New("请输入解锁密码或恢复码")
	}
	var key []byte
	if cached.Wrap != "" {
		if k, err := unwrapVaultKey(cached.Wrap, secret); err == nil {
			key = k
		}
	}
	if key == nil {
		k, err := deriveVaultKeyFromRecovery(cached.Blob, secret)
		if err != nil {
			return 0, errors.New("解锁失败：既不是解锁密码也不是恢复码")
		}
		key = k
	}
	plain, err := decryptVault(cached.Blob, key)
	if err != nil {
		cli.ClearBytes(key)
		return 0, err
	}
	if beforeCommit != nil {
		beforeCommit()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.epoch != startEpoch || (fromPending && a.pendingRestore != pending) {
		cli.ClearBytes(key)
		clearVaultPlaintext(&plain)
		return 0, errors.New("解锁已取消：设备状态已变更，请重试")
	}
	if fromPending {
		a.cached = cached
		a.pendingRestore = nil
		if err := saveVaultCache(cached); err != nil {
			log.Println("saveVaultCache:", err)
		}
	}
	if a.vault != nil {
		a.vault.clear()
	}
	a.vault = &vault{key: key, plain: plain, blob: cached.Blob, updated: cached.UpdatedAt}
	if a.refreshPlainLocked() {
		return 0, errors.New("库刚在别处换了密钥，请重新解锁")
	}
	count := len(a.vault.plain.Items)
	// 解锁后才派生/登记租户级写入口公钥；私钥只在批准端内存中存活。
	a.syncIntakeKeyAsync()
	return count, nil
}

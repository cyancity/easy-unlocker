package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
	"github.com/cyancity/easy-unlocker/internal/vaultwrite"
)

var errNoVaultChanges = vaultwrite.ErrNoChanges

// ManualItemInput 是 AddItem / UpdateItem 的入参，复用 internal/vaultwrite.ItemInput。
type ManualItemInput = vaultwrite.ItemInput

// itemInput 是旧 SaveItem 的入参。Aliases 为 nil 表示保留原别名，空数组表示清空。
type itemInput struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
	Secret  string   `json:"secret"`
	Note    string   `json:"note"`
}

type brokerRemote struct{ client *brokerClient }

func (r brokerRemote) Fetch(_ context.Context, sinceRev int64) (vaultwrite.RemoteVault, vaultwrite.FetchState, error) {
	p, st, err := r.client.vaultFetch(sinceRev)
	switch st {
	case vaultUnchanged:
		return vaultwrite.RemoteVault{}, vaultwrite.FetchUnchanged, err
	case vaultFetched:
		return vaultwrite.RemoteVault{Blob: p.Blob, Wrap: p.Wrap, UpdatedAt: p.UpdatedAt, Rev: p.Rev}, vaultwrite.FetchOK, err
	default:
		return vaultwrite.RemoteVault{}, vaultwrite.FetchMissing, err
	}
}

func (r brokerRemote) Put(_ context.Context, blob, wrap string, expectedRev int64) (vaultwrite.PutResult, error) {
	stored, err := r.client.vaultPut(blob, wrap, expectedRev)
	if errors.Is(err, errVaultConflict) {
		return vaultwrite.PutResult{}, vaultwrite.ErrConflict
	}
	if err != nil {
		return vaultwrite.PutResult{}, errors.New("上传失败，改动没有保存：" + err.Error())
	}
	return vaultwrite.PutResult{UpdatedAt: stored.UpdatedAt, Rev: stored.Rev}, nil
}

// encryptVaultBlob 用同一把 vault key 重新加密：沿用 prevBlob 的 KDF 头并换新 nonce。
func encryptVaultBlob(prevBlob string, key []byte, plain vaultPlaintext) (string, error) {
	var header struct {
		Salt string `json:"salt"`
	}
	if err := json.Unmarshal([]byte(prevBlob), &header); err != nil || strings.TrimSpace(header.Salt) == "" {
		return "", errors.New("vault 密文格式不对")
	}
	sealed, err := vaultfile.ParseSealed(prevBlob)
	if err != nil {
		return "", err
	}
	raw, err := vaultwrite.EncodePlaintext(plain)
	if err != nil {
		return "", errors.New("无法编码 vault")
	}
	defer cli.ClearBytes(raw)
	return sealed.Seal(key, raw)
}

func nameIndex(items []vaultItem, name string) int { return vaultwrite.NameIndex(items, name) }

// AddItem 手动新增一条凭据，加密后带 expected_rev 推中继，成功后更新本地缓存并返回列表元数据。
// 锁库时硬拒绝；名字或别名重复明确报错；字段值绝不进日志。
func (a *App) AddItem(in ManualItemInput) (itemMeta, error) {
	if !a.isVaultUnlocked() {
		return itemMeta{}, errVaultLocked
	}
	if err := vaultwrite.ValidateItemInput(in, true); err != nil {
		return itemMeta{}, err
	}
	var savedID string
	res, err := a.commitVaultEditResult(func(p *vaultPlaintext) error {
		item, err := vaultwrite.AddItem(p, in, 0)
		savedID = item.ID
		return err
	})
	if err != nil {
		return itemMeta{}, err
	}
	defer vaultwrite.ClearPlaintext(&res.Plaintext)
	return committedItemMeta(res.Plaintext.Items, savedID)
}

// UpdateItem 按原主名更新一条已有凭据（支持改名、改类别、改字段、改用途）。
// 未传入的字段保留原值，传入空字符串清空；锁库时硬拒绝；改名/别名冲突明确报错；字段值绝不进日志。
func (a *App) UpdateItem(targetName string, in ManualItemInput) (itemMeta, error) {
	if !a.isVaultUnlocked() {
		return itemMeta{}, errVaultLocked
	}
	if strings.TrimSpace(targetName) == "" {
		return itemMeta{}, vaultwrite.ErrItemNotFound
	}
	if err := vaultwrite.ValidateItemInput(in, false); err != nil {
		return itemMeta{}, err
	}
	var savedID string
	res, err := a.commitVaultEditResult(func(p *vaultPlaintext) error {
		item, err := vaultwrite.UpdateItem(p, targetName, in, 0)
		savedID = item.ID
		return err
	})
	if err != nil {
		return itemMeta{}, err
	}
	defer vaultwrite.ClearPlaintext(&res.Plaintext)
	return committedItemMeta(res.Plaintext.Items, savedID)
}

func committedItemMeta(items []vaultItem, id string) (itemMeta, error) {
	for _, it := range items {
		if it.ID == id {
			return buildItemMeta(it), nil
		}
	}
	return itemMeta{}, errors.New("该凭据已在其他设备上被删除")
}

// SaveItem 新建或改写一条凭据（按主名匹配），加密后上传网关，成功后才改本地。
func (a *App) SaveItem(in itemInput) (itemMeta, error) {
	cleanName, err := vaultwrite.CleanItemName(in.Name)
	if err != nil {
		return itemMeta{}, err
	}
	var cleanAliases []string
	if in.Aliases != nil {
		cleanAliases, err = vaultwrite.CleanAliases(cleanName, in.Aliases)
		if err != nil {
			return itemMeta{}, err
		}
	}
	var savedID string
	res, err := a.commitVaultEditResult(func(p *vaultPlaintext) error {
		item, err := vaultwrite.UpsertItem(p, cleanName, cleanAliases, in.Secret, in.Note, 0)
		savedID = item.ID
		return err
	})
	if err != nil {
		return itemMeta{}, err
	}
	defer vaultwrite.ClearPlaintext(&res.Plaintext)
	return committedItemMeta(res.Plaintext.Items, savedID)
}

// DeleteItem 按主名删除一条凭据并留下墓碑，再上传。
func (a *App) DeleteItem(name string) error {
	return a.commitVaultEdit(func(p *vaultPlaintext) error {
		return vaultwrite.DeleteItem(p, name, 0)
	})
}

func (a *App) commitVaultEdit(edit func(*vaultPlaintext) error) error {
	res, err := a.commitVaultEditResult(edit)
	if err == nil {
		vaultwrite.ClearPlaintext(&res.Plaintext)
	}
	return err
}

// commitVaultEditResult 委托 internal/vaultwrite.Commit 完成加锁、重加密、expected_rev 乐观锁推送与
// 409 冲突拉取最新远端重放重试一次；只有上传成功且会话未变更才更新本地缓存并广播 vault:changed。
func (a *App) commitVaultEditResult(edit func(*vaultPlaintext) error) (vaultwrite.CommitResult, error) {
	a.mu.Lock()
	preSession, preEpoch := a.vault, a.epoch
	a.mu.Unlock()
	if preSession == nil {
		return vaultwrite.CommitResult{}, errVaultLocked
	}

	a.syncMu.Lock()
	defer a.syncMu.Unlock()

	a.mu.Lock()
	if a.vault == nil || a.vault != preSession || a.epoch != preEpoch {
		a.mu.Unlock()
		return vaultwrite.CommitResult{}, errVaultLocked
	}
	if a.cfg.Role != "approver" {
		a.mu.Unlock()
		return vaultwrite.CommitResult{}, errors.New("这台设备是取凭据角色，不能批准——用「配对桌面批准端」生成的码重配")
	}
	if a.cfg.Token == "" {
		a.mu.Unlock()
		return vaultwrite.CommitResult{}, errors.New("还没有配对——先在「设备」页输入手机上生成的配对码")
	}
	client := newBrokerClient(a.cfg.BrokerURL, a.cfg.Token)
	session := a.vault
	startEpoch := a.epoch
	key := append([]byte(nil), session.key...)
	local := a.cached
	a.mu.Unlock()
	defer cli.ClearBytes(key)

	stillUnlocked := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.vault == session && a.epoch == startEpoch
	}

	res, err := vaultwrite.Commit(context.Background(), brokerRemote{client: client}, vaultwrite.Session{
		Key:           key,
		Blob:          local.Blob,
		Wrap:          local.Wrap,
		Rev:           local.Rev,
		StillUnlocked: stillUnlocked,
	}, edit)
	if err != nil {
		if errors.Is(err, vaultwrite.ErrNoChanges) {
			return vaultwrite.CommitResult{}, nil
		}
		if errors.Is(err, vaultwrite.ErrLocked) {
			return vaultwrite.CommitResult{}, errVaultLocked
		}
		if errors.Is(err, vaultwrite.ErrKeyChanged) {
			a.lockIfSession(session, startEpoch)
		}
		return vaultwrite.CommitResult{}, err
	}
	adopted, locked := a.adoptVaultCacheForSession(vaultCache{Blob: res.Blob, Wrap: res.Wrap, UpdatedAt: res.UpdatedAt, Rev: res.Rev}, session, startEpoch)
	if !adopted {
		vaultwrite.ClearPlaintext(&res.Plaintext)
		return vaultwrite.CommitResult{}, errVaultLocked
	}
	a.emitVaultEvents(true, locked)
	return res, nil
}

// adoptVaultCacheForSession 仅在当前仍是同一解锁会话且代次未变时采纳新密文，避免在途写回覆盖切库后的新库。
func (a *App) adoptVaultCacheForSession(next vaultCache, session *vault, startEpoch uint64) (adopted, locked bool) {
	if next.UpdatedAt == "" {
		next.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	a.mu.Lock()
	if a.vault != session || a.epoch != startEpoch {
		a.mu.Unlock()
		return false, false
	}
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
	return true, locked
}

// lockIfSession 在远端换密钥等场景下仅锁当前同一会话并发射 vault:locked，不误锁并发切换的新库。
func (a *App) lockIfSession(session *vault, startEpoch uint64) {
	a.mu.Lock()
	if a.vault != session || a.epoch != startEpoch {
		a.mu.Unlock()
		return
	}
	a.epoch++
	a.vault.clear()
	a.vault = nil
	a.mu.Unlock()
	a.clearTrackedClipboard()
	a.resetImportState()
	a.emitEvent("vault:locked")
}

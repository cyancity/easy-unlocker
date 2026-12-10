package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const maxVaultPushAttempts = 3

// itemInput 是 SaveItem 的入参。Aliases 为 nil 表示保留原别名，空数组表示清空。
type itemInput struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
	Secret  string   `json:"secret"`
	Note    string   `json:"note"`
}

// encryptVaultBlob 用同一把 vault key 重新加密：沿用 prevBlob 的 salt/ops/memKiB（key 由它们派生），
// 每次换新 nonce。格式对齐 Android VaultRepository.persist。
func encryptVaultBlob(prevBlob string, key []byte, plain vaultPlaintext) (string, error) {
	var prev vaultFileJSON
	if err := json.Unmarshal([]byte(prevBlob), &prev); err != nil || prev.Salt == "" {
		return "", errors.New("vault 密文格式不对")
	}
	raw, err := json.Marshal(plain)
	if err != nil {
		return "", errors.New("无法编码 vault")
	}
	defer cli.ClearBytes(raw)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", errors.New("无法初始化加密器")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", errors.New("无法初始化认证器")
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", errors.New("无法生成随机数")
	}
	next := vaultFileJSON{
		V:          1,
		KDF:        "argon2id",
		Salt:       prev.Salt,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce, raw, vaultAAD)),
		Ops:        prev.Ops,
		MemKiB:     prev.MemKiB,
	}
	if next.Ops <= 0 {
		next.Ops = 3
	}
	if next.MemKiB <= 0 {
		next.MemKiB = 64 * 1024
	}
	out, err := json.Marshal(next)
	if err != nil {
		return "", errors.New("无法编码 vault")
	}
	return string(out), nil
}

func newItemID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("无法生成条目 id")
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func cleanItemName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errors.New("条目名不能为空")
	case len(name) > 200:
		return "", errors.New("条目名太长")
	case strings.HasPrefix(name, "#") || protocol.IsReservedItemName(name):
		return "", errors.New("以 # 开头的名字是保留名")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", errors.New("条目名不能含控制字符")
	}
	return name, nil
}

func cleanItemInput(in itemInput) (itemInput, error) {
	name, err := cleanItemName(in.Name)
	if err != nil {
		return itemInput{}, err
	}
	out := itemInput{Name: name, Secret: in.Secret, Note: in.Note}
	if in.Aliases != nil {
		out.Aliases = []string{}
		seen := map[string]bool{strings.ToLower(name): true}
		for _, alias := range in.Aliases {
			if strings.TrimSpace(alias) == "" {
				continue
			}
			clean, err := cleanItemName(alias)
			if err != nil {
				return itemInput{}, errors.New("别名「" + strings.TrimSpace(alias) + "」不可用：" + err.Error())
			}
			if seen[strings.ToLower(clean)] {
				continue
			}
			seen[strings.ToLower(clean)] = true
			out.Aliases = append(out.Aliases, clean)
		}
	}
	return out, nil
}

// nameIndex 只按主名（不看别名）大小写不敏感找条目。
func nameIndex(items []vaultItem, name string) int {
	for i := range items {
		if strings.EqualFold(items[i].Name, name) {
			return i
		}
	}
	return -1
}

func upsertItem(p *vaultPlaintext, in itemInput) (vaultItem, error) {
	idx := nameIndex(p.Items, in.Name)
	aliases := in.Aliases
	if aliases == nil && idx >= 0 {
		aliases = p.Items[idx].Aliases
	}
	for j, other := range p.Items {
		if j == idx {
			continue
		}
		for _, label := range append([]string{other.Name}, other.Aliases...) {
			for _, mine := range append([]string{in.Name}, aliases...) {
				if strings.EqualFold(label, mine) {
					return vaultItem{}, errors.New("名字或别名和「" + other.Name + "」重复")
				}
			}
		}
	}
	now := time.Now().UnixMilli()
	if idx >= 0 {
		item := &p.Items[idx]
		item.Aliases, item.Secret, item.Note = aliases, in.Secret, in.Note
		item.UpdatedAt = max(now, item.UpdatedAt+1)
		delete(p.Deleted, item.ID)
		return *item, nil
	}
	id, err := newItemID()
	if err != nil {
		return vaultItem{}, err
	}
	item := vaultItem{ID: id, Name: in.Name, Aliases: aliases, Secret: in.Secret, Note: in.Note, UpdatedAt: now}
	p.Items = append(p.Items, item)
	return item, nil
}

// SaveItem 新建或改写一条凭据（按主名匹配），加密后上传网关，成功后才改本地。
func (a *App) SaveItem(in itemInput) (itemMeta, error) {
	clean, err := cleanItemInput(in)
	if err != nil {
		return itemMeta{}, err
	}
	var saved vaultItem
	err = a.commitVaultEdit(func(p *vaultPlaintext) error {
		item, err := upsertItem(p, clean)
		saved = item
		return err
	})
	if err != nil {
		return itemMeta{}, err
	}
	return itemMeta{
		Name:     saved.Name,
		Aliases:  append([]string(nil), saved.Aliases...),
		HasValue: saved.Secret != "",
		HasNote:  saved.Note != "",
	}, nil
}

// DeleteItem 按主名删除一条凭据并留下墓碑，再上传。
func (a *App) DeleteItem(name string) error {
	name = strings.TrimSpace(name)
	return a.commitVaultEdit(func(p *vaultPlaintext) error {
		idx := nameIndex(p.Items, name)
		if idx < 0 {
			return errors.New("库里找不到这条凭据")
		}
		gone := p.Items[idx]
		if p.Deleted == nil {
			p.Deleted = map[string]int64{}
		}
		p.Deleted[gone.ID] = max(time.Now().UnixMilli(), gone.UpdatedAt)
		p.Items = append(p.Items[:idx], p.Items[idx+1:]...)
		return nil
	})
}

// commitVaultEdit 把 edit 重放到网关上的最新明文上再上传：手机刚改过的条目不会被桌面旧副本盖掉。
// 网关报过 rev 就带 expected_rev 乐观锁，冲突时重拉重放；旧网关不报 rev，只能先拉再推。
// 上传成功才换本地缓存与明文；任何一步失败本地都不动；途中锁了库就中止，不再用密钥副本。
func (a *App) commitVaultEdit(edit func(*vaultPlaintext) error) error {
	if err := a.requireApprover(); err != nil {
		return err
	}
	client, err := a.requireClient()
	if err != nil {
		return err
	}
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	var key []byte
	var session *vault
	if err := a.withVault(func(v *vault) error {
		key, session = append([]byte(nil), v.key...), v
		return nil
	}); err != nil {
		return err
	}
	defer cli.ClearBytes(key)
	stillUnlocked := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.vault == session
	}
	a.mu.Lock()
	local := a.cached
	a.mu.Unlock()
	for attempt := 0; attempt < maxVaultPushAttempts; attempt++ {
		base, state, err := client.vaultFetch(0)
		if err != nil {
			return err
		}
		if !stillUnlocked() {
			return errVaultLocked
		}
		if state == vaultMissing {
			base = vaultPayload{Blob: local.Blob, Wrap: local.Wrap}
		}
		plain, err := decryptVault(base.Blob, key)
		if err != nil {
			return errors.New("网关上的库已换了密钥，请先同步再解锁")
		}
		if err := edit(&plain); err != nil {
			return err
		}
		blob, err := encryptVaultBlob(base.Blob, key, plain)
		if err != nil {
			return err
		}
		if !stillUnlocked() {
			return errVaultLocked
		}
		stored, err := client.vaultPut(blob, base.Wrap, base.Rev)
		if errors.Is(err, errVaultConflict) {
			continue
		}
		if err != nil {
			return errors.New("上传失败，改动没有保存：" + err.Error())
		}
		locked := a.adoptVaultCache(vaultCache{Blob: blob, Wrap: base.Wrap, UpdatedAt: stored.UpdatedAt, Rev: stored.Rev})
		a.emitVaultEvents(true, locked)
		return nil
	}
	return errors.New("库被其它设备同时修改，重试几次仍冲突，请稍后再试")
}

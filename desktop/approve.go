package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// ---------- 待批准 ----------

func (a *App) Pending() ([]pendingCardView, error) {
	client, err := a.requireClient()
	if err != nil {
		return nil, err
	}
	list, err := client.pending()
	if err != nil {
		return nil, err
	}
	out := make([]pendingCardView, 0, len(list))
	for _, p := range list {
		if p.State == "waiting" {
			out = append(out, pendingCardView{pendingView: p, Card: classifyPending(p)})
		}
	}
	return out, nil
}

// Approve 把选中条目的密码（或备注）用请求的一次性公钥封回——v2 boxpayload，
// 与手机端同一条密封路径。保留旧签名：可吊销请求走它时只放这一次，不签发长租约。
func (a *App) Approve(requestID, itemName, field string) error {
	return a.approve(requestID, itemName, field, leaseUnchosen, "", false)
}

// ApproveWithLease 同 Approve，另带批准端选的租约秒数（0 = 仅这次）。
// 可吊销请求只能选卡片给出的档位；落盘、SSH、#items 请求带正数时长一律拒绝。
func (a *App) ApproveWithLease(requestID, itemName, field string, leaseTTL int) error {
	if leaseTTL < 0 {
		return errors.New("租约时长无效")
	}
	return a.approve(requestID, itemName, field, leaseTTL, "", false)
}

// ApproveConfirmed 是高风险批准的入口（落盘、SSH 签名、会签出租约）：
// 调用方必须在点批准的当场重新输入库密码，后端在封包前用密码包裹复验一次，
// 对齐手机端每次强确认的要求。leaseTTL 传 leaseUnchosen 表示不选时长。
func (a *App) ApproveConfirmed(requestID, itemName, field string, leaseTTL int, password string) error {
	if leaseTTL < leaseUnchosen {
		return errors.New("租约时长无效")
	}
	return a.approve(requestID, itemName, field, leaseTTL, password, true)
}

// verifyFreshVaultPassword 用刚输入的密码重新解开密码包裹，并与内存里的 vault key 对照。
// 没有密码包裹（只用恢复码开的库）无法在桌面端复验，高风险批准只能回手机端。
func (a *App) verifyFreshVaultPassword(password string) error {
	if strings.TrimSpace(password) == "" {
		return errors.New("这次批准需要重新输入库密码确认")
	}
	a.mu.Lock()
	wrap := a.cached.Wrap
	var currentKey []byte
	if a.vault != nil {
		currentKey = append([]byte(nil), a.vault.key...)
	}
	a.mu.Unlock()
	defer cli.ClearBytes(currentKey)
	if len(currentKey) == 0 {
		return errVaultLocked
	}
	if strings.TrimSpace(wrap) == "" {
		return errors.New("本地没有可复验的密码包裹，这次批准请在手机上进行")
	}
	derived, err := unwrapVaultKey(wrap, password)
	if err != nil {
		return errors.New("解锁密码不正确")
	}
	defer cli.ClearBytes(derived)
	if subtle.ConstantTimeCompare(derived, currentKey) != 1 {
		return errors.New("解锁密码不正确")
	}
	return nil
}

// leaseUnchosen 表示调用方没选时长（旧前端）：老式租约照请求给，可吊销租约只放这一次。
const leaseUnchosen = -1

// resolveLeaseTTL 算出这次实际授予的租约秒数，以及是否签发可吊销租约。
func resolveLeaseTTL(card approvalCard, chosen int) (int, bool, error) {
	switch {
	case card.Revocable && chosen == leaseUnchosen:
		return 0, false, nil
	case card.Revocable:
		if !card.allowsLease(chosen) {
			return 0, false, errors.New("租约时长不在可选范围内")
		}
		return chosen, chosen > 0, nil
	case chosen > 0 && card.LeaseTTL == 0:
		return 0, false, errors.New("这条请求不能授予租约（落盘、SSH、清单、批量或缺发起设备的请求都只能放这一次）")
	case chosen >= 0:
		return min(chosen, card.LeaseTTL), false, nil
	}
	return card.LeaseTTL, false, nil
}

// approvedValue 是封进 v2 box 之前的明文与要随决定下发的租约授权。
type approvedValue struct {
	plain  []byte
	grants []protocol.LeaseGrant
}

func (a *App) approve(requestID, itemName, field string, chosenLease int, password string, confirmed bool) error {
	if err := a.requireApprover(); err != nil {
		return err
	}
	client, err := a.requireClient()
	if err != nil {
		return err
	}
	if !a.isVaultUnlocked() {
		return errors.New("库已锁上，请先解锁")
	}
	list, err := client.pending()
	if err != nil {
		return err
	}
	var target *pendingView
	for i := range list {
		if list[i].RequestID == requestID {
			target = &list[i]
		}
	}
	if target == nil {
		return errors.New("请求已不在（过期或被其它设备处理）")
	}
	card := classifyPending(*target)
	if !card.Approvable {
		return errors.New(card.BlockReason)
	}
	leaseTTL, revocable, err := resolveLeaseTTL(card, chosenLease)
	if err != nil {
		return err
	}
	highRisk := card.Kind == kindSign || (card.Kind == kindSingle && card.Delivery == deliveryDisk) || leaseTTL > 0
	if highRisk {
		if !confirmed {
			return errors.New("这次批准需要重新输入库密码确认")
		}
		if err := a.verifyFreshVaultPassword(password); err != nil {
			return err
		}
	}
	if strings.TrimSpace(target.SealPublicKey) == "" {
		return errors.New("这次请求没有传输公钥，请用新版 easyGet 重发")
	}
	pub, err := boxpayload.ParsePublic(target.SealPublicKey)
	if err != nil {
		return errors.New("请求公钥无法解析")
	}
	var out approvedValue
	err = a.withVault(func(v *vault) error {
		if isCanonicalListItem(target.Item) {
			out.plain = a.itemListWire(v)
			return nil
		}
		if card.Kind == kindSign {
			var certErr error
			out.plain, certErr = buildSignedCert(v, target, itemName)
			return certErr
		}
		if card.Kind == kindBundle {
			var buildErr error
			out, buildErr = buildBundleApprovedValue(v, target, card, leaseTTL, revocable)
			return buildErr
		}
		var buildErr error
		out, buildErr = buildApprovedValue(v, target, card, itemName, field, leaseTTL, revocable)
		return buildErr
	})
	if err != nil {
		return err
	}
	envelope, err := boxpayload.Seal(pub, requestID, out.plain)
	cli.ClearBytes(out.plain)
	if err != nil {
		return errors.New("密封失败")
	}
	if len(out.grants) > 0 {
		return client.decideWithLeases(requestID, envelope, out.grants)
	}
	return client.decide(requestID, "approve", envelope)
}

// buildApprovedValue 在持有 a.mu 时调用：挑条目、挑栏位，按需包成带 lease_id 的 BundlePayload。
func buildApprovedValue(v *vault, target *pendingView, card approvalCard, itemName, field string, leaseTTL int, revocable bool) (approvedValue, error) {
	name := strings.TrimSpace(itemName)
	if name == "" {
		name = target.Item
	}
	item := v.matchItem(name)
	if item == nil {
		return approvedValue{}, errors.New("库里找不到这条凭据")
	}
	wanted := releaseField(field, target.Field, item)
	rawVal, protoField, err := vaultItemValue(item, wanted)
	if err != nil {
		return approvedValue{}, err
	}
	// 请求方要了租约（哪怕批准端只放这一次）就回 BundlePayload，CLI 才能按 lease_ttl 判断。
	if card.LeaseTTL == 0 {
		return approvedValue{plain: rawVal}, nil
	}
	entry := protocol.BundlePayloadItem{
		Env:   safeSingleEnvName(item.Name),
		Item:  item.Name,
		Field: protoField,
		Value: string(rawVal),
	}
	cli.ClearBytes(rawVal)
	var grants []protocol.LeaseGrant
	if revocable {
		leaseID, err := newLeaseID()
		if err != nil {
			return approvedValue{}, errors.New("无法生成租约编号")
		}
		entry.LeaseID = leaseID
		grants = []protocol.LeaseGrant{leaseGrantFor(leaseID, target, item, protoField, leaseTTL)}
	}
	encoded, err := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items:    []protocol.BundlePayloadItem{entry},
		LeaseTTL: leaseTTL,
	})
	if err != nil {
		return approvedValue{}, errors.New("租约载荷编码失败")
	}
	return approvedValue{plain: encoded, grants: grants}, nil
}

func vaultItemValue(item *vaultItem, wanted string) ([]byte, string, error) {
	if wanted == "note" {
		rawVal := []byte(item.Note)
		if len(rawVal) == 0 {
			return nil, "", errors.New("这条没有备注可放")
		}
		return rawVal, protocol.FieldNote, nil
	}
	rawVal := []byte(item.Secret)
	if len(rawVal) == 0 {
		return nil, "", errors.New("这条没有密码——若值在备注里，切到「备注」再批准")
	}
	return rawVal, protocol.FieldPassword, nil
}

// buildBundleApprovedValue 把批量请求里的每一条都按请求方点名的栏位封进同一个 BundlePayload。
// 任一条在库里找不到或没有可用值就整单失败、不发决定，与单条批准一致。
func buildBundleApprovedValue(v *vault, target *pendingView, card approvalCard, leaseTTL int, revocable bool) (approvedValue, error) {
	if len(target.Items) == 0 {
		return approvedValue{}, errors.New("批量请求没有条目")
	}
	entries := make([]protocol.BundlePayloadItem, 0, len(target.Items))
	var grants []protocol.LeaseGrant
	for _, reqItem := range target.Items {
		item := v.matchItem(reqItem.Item)
		if item == nil {
			return approvedValue{}, errors.New("库里找不到这条凭据：" + strings.TrimSpace(reqItem.Item))
		}
		wanted := releaseField("", reqItem.Field, item)
		rawVal, protoField, err := vaultItemValue(item, wanted)
		if err != nil {
			return approvedValue{}, err
		}
		envName := strings.TrimSpace(reqItem.Env)
		if protocol.ValidateEnvName(envName) != nil {
			envName = safeSingleEnvName(item.Name)
		}
		entry := protocol.BundlePayloadItem{
			Env:   envName,
			Item:  item.Name,
			Field: protoField,
			Value: string(rawVal),
		}
		cli.ClearBytes(rawVal)
		if revocable && leaseTTL > 0 {
			leaseID, err := newLeaseID()
			if err != nil {
				return approvedValue{}, errors.New("无法生成租约编号")
			}
			entry.LeaseID = leaseID
			grant := leaseGrantFor(leaseID, target, item, protoField, leaseTTL)
			grant.Item = strings.TrimSpace(reqItem.Item)
			grant.RequestedField = ""
			if reqItem.Field == protocol.FieldPassword || reqItem.Field == protocol.FieldNote {
				grant.RequestedField = reqItem.Field
			}
			grants = append(grants, grant)
		}
		entries = append(entries, entry)
	}
	encoded, err := protocol.EncodeBundlePayload(protocol.BundlePayload{Items: entries, LeaseTTL: leaseTTL})
	if err != nil {
		return approvedValue{}, errors.New("租约载荷编码失败")
	}
	return approvedValue{plain: encoded, grants: grants}, nil
}

func safeSingleEnvName(itemName string) string {
	if protocol.ValidateEnvName(itemName) == nil {
		return itemName
	}
	return "EASYGET_SECRET"
}

func isCanonicalListItem(item string) bool {
	return item == protocol.ReservedListItem
}

// releaseField 决定这次放哪一栏，返回 "note" 或 "secret"。
//
// 优先级：前端选的那栏（用户看得见）→ 请求方指定的栏（CLI 的 --field）→ 旧规矩
// （有密码放密码、没密码放备注）。
//
// 协议里的栏名是 password/note，前端的是 secret/note，这里翻译一次。
func releaseField(chosen, requested string, item *vaultItem) string {
	switch chosen {
	case "note", "secret":
		return chosen
	}
	switch requested {
	case "note":
		return "note"
	case "password":
		return "secret"
	}
	if item.Secret != "" {
		return "secret"
	}
	if item.Note != "" {
		return "note"
	}
	// 两栏都空：放密码，跟 Android/iOS 的 defaultFor 一致（调用方会拦下并提示）。
	return "secret"
}

func (a *App) Deny(requestID string) error {
	if err := a.requireApprover(); err != nil {
		return err
	}
	client, err := a.requireClient()
	if err != nil {
		return err
	}
	return client.decide(requestID, "deny", "")
}

// itemListWire 对齐 ItemList.kt / cli/items.go：{"v":1,"items":[{name,aliases}]}，只名不值。
func (a *App) itemListWire(v *vault) []byte {
	entries := make([]map[string]any, 0, len(v.plain.Items))
	for _, item := range v.plain.Items {
		entries = append(entries, map[string]any{"name": item.Name, "aliases": item.Aliases})
	}
	raw, _ := json.Marshal(map[string]any{"v": 1, "items": entries})
	return raw
}

package main

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// ---------- 待批准 ----------

func (a *App) Pending() ([]pendingView, error) {
	client, err := a.requireClient()
	if err != nil {
		return nil, err
	}
	list, err := client.pending()
	if err != nil {
		return nil, err
	}
	out := make([]pendingView, 0, len(list))
	for _, p := range list {
		if p.State == "waiting" {
			out = append(out, p)
		}
	}
	return out, nil
}

// Approve 把选中条目的密码（或备注）用请求的一次性公钥封回——v2 boxpayload，
// 与手机端同一条密封路径。
func (a *App) Approve(requestID, itemName, field string) error {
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
	if err := validateApproveTarget(target); err != nil {
		return err
	}
	if strings.TrimSpace(target.SealPublicKey) == "" {
		return errors.New("这次请求没有传输公钥，请用新版 easyGet 重发")
	}
	pub, err := boxpayload.ParsePublic(target.SealPublicKey)
	if err != nil {
		return errors.New("请求公钥无法解析")
	}
	var value []byte
	err = a.withVault(func(v *vault) error {
		if isCanonicalListItem(target.Item) {
			value = a.itemListWire(v)
			return nil
		}
		name := strings.TrimSpace(itemName)
		if name == "" {
			name = target.Item
		}
		item := v.matchItem(name)
		if item == nil {
			return errors.New("库里找不到这条凭据")
		}
		wanted := releaseField(field, target.Field, item)
		var rawVal []byte
		var protoField string
		if wanted == "note" {
			rawVal = []byte(item.Note)
			protoField = protocol.FieldNote
			if len(rawVal) == 0 {
				return errors.New("这条没有备注可放")
			}
		} else {
			rawVal = []byte(item.Secret)
			protoField = protocol.FieldPassword
			if len(rawVal) == 0 {
				return errors.New("这条没有密码——若值在备注里，切到「备注」再批准")
			}
		}
		if target.LeaseTTL > 0 && target.Delivery == protocol.DeliveryEphemeral {
			leaseTTL := target.LeaseTTL
			if leaseTTL > protocol.MaxLeaseTTLSeconds {
				leaseTTL = protocol.MaxLeaseTTLSeconds
			}
			encoded, encErr := protocol.EncodeBundlePayload(protocol.BundlePayload{
				Items: []protocol.BundlePayloadItem{{
					Env:   safeSingleEnvName(item.Name),
					Item:  item.Name,
					Field: protoField,
					Value: string(rawVal),
				}},
				LeaseTTL: leaseTTL,
			})
			cli.ClearBytes(rawVal)
			if encErr != nil {
				return errors.New("租约载荷编码失败")
			}
			value = encoded
			return nil
		}
		value = rawVal
		return nil
	})
	if err != nil {
		return err
	}
	envelope, err := boxpayload.Seal(pub, requestID, value)
	cli.ClearBytes(value)
	if err != nil {
		return errors.New("密封失败")
	}
	return client.decide(requestID, "approve", envelope)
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

func validateApproveTarget(target *pendingView) error {
	if target == nil {
		return errors.New("请求已不在（过期或被其它设备处理）")
	}
	mode := strings.ToLower(protocol.TrimSpaceOrFormat(target.Mode))
	if mode == protocol.ModeSign || strings.TrimSpace(target.PublicKey) != "" {
		return errors.New("SSH 签名请求请在手机上批准")
	}
	if mode != "" && mode != protocol.ModeWrite {
		return errors.New("桌面端不支持该请求模式，请在手机上批准")
	}
	if protocol.IsBundleItemName(target.Item) {
		return errors.New("批量请求请在 Android 上批准")
	}
	if protocol.IsReservedItemName(target.Item) && !isCanonicalListItem(target.Item) {
		return errors.New("保留条目名格式不规范，已拒绝批准")
	}
	delivery := strings.ToLower(protocol.TrimSpaceOrFormat(target.Delivery))
	if !isCanonicalListItem(target.Item) && delivery != protocol.DeliveryEphemeral {
		return errors.New("落盘写入请求请在手机上批准")
	}
	return nil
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

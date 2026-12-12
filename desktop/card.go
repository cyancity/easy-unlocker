package main

import (
	"fmt"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type approvalKind string

const (
	kindSingle      approvalKind = "single"
	kindItemList    approvalKind = "item_list"
	kindBundle      approvalKind = "bundle"
	kindSign        approvalKind = "sign"
	kindUnknownMode approvalKind = "unknown_mode"
	kindMalformed   approvalKind = "malformed"
)

type deliveryKind string

const (
	deliveryNone   deliveryKind = ""
	deliveryMemory deliveryKind = "memory"
	deliveryDisk   deliveryKind = "disk"
)

// approvalCard 是桌面端对一条待批请求的唯一判定：批准守卫、待批列表和托盘通知都读它。
type approvalCard struct {
	Kind        approvalKind          `json:"kind"`
	Title       string                `json:"title"`
	Delivery    deliveryKind          `json:"delivery_kind"`
	Target      string                `json:"target"`
	LeaseTTL    int                   `json:"lease_ttl"`
	BundleItems []protocol.BundleItem `json:"bundle_items"`
	Approvable  bool                  `json:"approvable"`
	BlockReason string                `json:"block_reason,omitempty"`
	Highlights  []string              `json:"highlights"`
	// Revocable 为 true 时批准端可选可吊销租约时长（LeaseOptions），LeaseTTL 是请求方要的上限。
	Revocable    bool          `json:"revocable"`
	LeaseOptions []leaseOption `json:"lease_options,omitempty"`
	// RequiresFreshPassword 为 true 时前端要先让用户重新输入库密码，后端在封包前再次复验；
	// 落盘、SSH 签名和会签出租约的批准都走这条，对齐手机端每次强确认的要求。
	RequiresFreshPassword bool `json:"requires_fresh_password"`
}

// leaseOption 是审批卡上的一个可选租约时长；TTL 0 表示仅这次。
type leaseOption struct {
	TTL   int    `json:"ttl"`
	Label string `json:"label"`
}

// revocableLeaseChoices 与 Android ApprovalPolicy 的 REVOCABLE_LEASE_CHOICES 对齐。
var revocableLeaseChoices = []int{0, 7200, 28800, protocol.MaxRevocableLeaseTTLSeconds}

// pendingCardView 保留 broker 原字段（前端现有代码照读），另挂一张 card。
type pendingCardView struct {
	pendingView
	Card approvalCard `json:"card"`
}

const bundleDiskBlockReason = "包含落盘标记的批量请求不允许批准"

var kindBlockReasons = map[approvalKind]string{
	kindUnknownMode: "桌面端不支持该请求模式，请在手机上批准",
	kindMalformed:   "保留条目名格式不规范，已拒绝批准",
}

func requestKind(p pendingView) approvalKind {
	mode := strings.ToLower(protocol.TrimSpaceOrFormat(p.Mode))
	switch {
	case mode == protocol.ModeSign || strings.TrimSpace(p.PublicKey) != "":
		return kindSign
	case mode != "" && mode != protocol.ModeWrite:
		return kindUnknownMode
	case protocol.IsBundleItemName(p.Item):
		return kindBundle
	case p.Item == protocol.ReservedListItem:
		return kindItemList
	case protocol.IsReservedItemName(p.Item):
		return kindMalformed
	}
	return kindSingle
}

func classifyPending(p pendingView) approvalCard {
	card := approvalCard{
		Kind:       requestKind(p),
		Title:      strings.TrimSpace(p.Item),
		Target:     strings.TrimSpace(p.Target),
		Highlights: []string{},
	}
	if card.Kind != kindSign && card.Kind != kindUnknownMode {
		card.Delivery = deliveryDisk
		if strings.ToLower(protocol.TrimSpaceOrFormat(p.Delivery)) == protocol.DeliveryEphemeral {
			card.Delivery = deliveryMemory
		}
	}
	// 可吊销租约只给：显式 write、不落盘、单条、带发起设备的请求。
	// 请求方要了可吊销租约但前提不满足时，不降级成老式租约：LeaseTTL 保持 0，只能放这一次。
	mode := strings.ToLower(protocol.TrimSpaceOrFormat(p.Mode))
	hasDevice := protocol.TrimSpaceOrFormat(p.DeviceID) != ""
	wantsRevocable := strings.ToLower(protocol.TrimSpaceOrFormat(p.LeaseMode)) == protocol.LeaseModeRevocable
	revocable := wantsRevocable && (card.Kind == kindSingle || card.Kind == kindBundle) && mode == protocol.ModeWrite &&
		card.Delivery == deliveryMemory && hasDevice
	if card.Delivery == deliveryMemory && card.Kind != kindItemList && p.LeaseTTL > 0 {
		switch {
		case revocable:
			card.LeaseTTL = min(p.LeaseTTL, protocol.MaxRevocableLeaseTTLSeconds)
		case wantsRevocable:
			card.Highlights = append(card.Highlights, "请求的可吊销租约缺少发起设备或请求模式，只能放这一次")
		default:
			card.LeaseTTL = min(p.LeaseTTL, protocol.MaxLeaseTTLSeconds)
		}
	}
	switch card.Kind {
	case kindSign:
		card.Highlights = append(card.Highlights, "SSH 签名：会动用 CA 私钥签发证书")
	case kindUnknownMode:
		card.Highlights = append(card.Highlights, "未知请求模式："+strings.TrimSpace(p.Mode))
	case kindItemList:
		card.Title = "条目清单"
	case kindBundle:
		card.Title = "批量请求（#bundle）"
		card.BundleItems = append([]protocol.BundleItem(nil), p.Items...)
		envs := make([]string, 0, len(p.Items))
		for _, it := range p.Items {
			envs = append(envs, it.Env)
		}
		card.Highlights = append(card.Highlights, fmt.Sprintf("批量 %d 条变量：%s", len(p.Items), strings.Join(envs, ", ")))
	}
	if card.Delivery == deliveryDisk && card.Kind != kindItemList {
		if card.Target != "" {
			card.Highlights = append(card.Highlights, "落盘写入：值会写到本机磁盘 "+card.Target)
		} else {
			card.Highlights = append(card.Highlights, "落盘写入：未指定目标路径")
		}
	}
	switch {
	case revocable && card.LeaseTTL > 0:
		card.Highlights = append(card.Highlights, "可吊销免批租约，最长 "+fmtSeconds(card.LeaseTTL)+"：仅不写磁盘生效，随时可吊销")
	case card.LeaseTTL > 0:
		card.Highlights = append(card.Highlights, "免批租约 "+fmtSeconds(card.LeaseTTL)+"：期间再取不再询问")
	}
	card.BlockReason = kindBlockReasons[card.Kind]
	if card.BlockReason == "" && card.Kind == kindBundle && card.Delivery == deliveryDisk {
		card.BlockReason = bundleDiskBlockReason
	}
	card.Approvable = card.BlockReason == ""
	switch {
	case !card.Approvable:
	case card.Kind == kindSign:
		card.RequiresFreshPassword = true
	case card.Kind == kindSingle && card.Delivery == deliveryDisk:
		card.RequiresFreshPassword = true
	case card.Kind == kindBundle && card.LeaseTTL > 0:
		card.RequiresFreshPassword = true
	case card.Kind == kindSingle && card.LeaseTTL > 0 && !revocable:
		card.RequiresFreshPassword = true
	}
	if revocable && card.Approvable && card.LeaseTTL > 0 {
		card.Revocable = true
		card.LeaseOptions = leaseOptionsFor(card.LeaseTTL)
	}
	return card
}

// leaseOptionsFor 只给不超过请求方上限的档位（批准端只能保持或缩短），上限不在档位里就补一档。
func leaseOptionsFor(maxTTL int) []leaseOption {
	out := make([]leaseOption, 0, len(revocableLeaseChoices)+1)
	hasMax := false
	for _, ttl := range revocableLeaseChoices {
		if ttl > maxTTL {
			break
		}
		if ttl == maxTTL {
			hasMax = true
		}
		out = append(out, leaseOption{TTL: ttl, Label: leaseLabel(ttl)})
	}
	if !hasMax {
		out = append(out, leaseOption{TTL: maxTTL, Label: leaseLabel(maxTTL)})
	}
	return out
}

func leaseLabel(ttl int) string {
	if ttl <= 0 {
		return "仅这次"
	}
	return fmtSeconds(ttl)
}

// allowsLease 判断批准端选的时长是否在卡片给出的档位里。
func (c approvalCard) allowsLease(ttl int) bool {
	for _, o := range c.LeaseOptions {
		if o.TTL == ttl {
			return true
		}
	}
	return false
}

// summary 是托盘通知的一行：标题加全部风险提示。
func (c approvalCard) summary() string {
	if len(c.Highlights) == 0 {
		return c.Title
	}
	return c.Title + "（" + strings.Join(c.Highlights, "；") + "）"
}

func fmtSeconds(sec int) string {
	switch {
	case sec >= 86400 && sec%86400 == 0:
		return fmt.Sprintf("%d 天", sec/86400)
	case sec%3600 == 0:
		return fmt.Sprintf("%d 小时", sec/3600)
	case sec%60 == 0:
		return fmt.Sprintf("%d 分钟", sec/60)
	}
	return fmt.Sprintf("%d 秒", sec)
}

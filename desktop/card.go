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
}

// pendingCardView 保留 broker 原字段（前端现有代码照读），另挂一张 card。
type pendingCardView struct {
	pendingView
	Card approvalCard `json:"card"`
}

const diskBlockReason = "落盘写入请求请在手机上批准"

var kindBlockReasons = map[approvalKind]string{
	kindSign:        "SSH 签名请求请在手机上批准",
	kindUnknownMode: "桌面端不支持该请求模式，请在手机上批准",
	kindBundle:      "批量请求请在 Android 上批准",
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
	if card.Delivery == deliveryMemory && p.LeaseTTL > 0 {
		card.LeaseTTL = min(p.LeaseTTL, protocol.MaxLeaseTTLSeconds)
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
	if card.LeaseTTL > 0 {
		card.Highlights = append(card.Highlights, "免批租约 "+fmtSeconds(card.LeaseTTL)+"：期间再取不再询问")
	}
	card.BlockReason = kindBlockReasons[card.Kind]
	if card.BlockReason == "" && card.Kind == kindSingle && card.Delivery == deliveryDisk {
		card.BlockReason = diskBlockReason
	}
	card.Approvable = card.BlockReason == ""
	return card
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
	case sec%3600 == 0:
		return fmt.Sprintf("%d 小时", sec/3600)
	case sec%60 == 0:
		return fmt.Sprintf("%d 分钟", sec/60)
	}
	return fmt.Sprintf("%d 秒", sec)
}

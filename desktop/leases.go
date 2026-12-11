package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// 可吊销 2-of-2 租约（最长 30 天，仅不落盘）的批准端一侧：签发 lease_id、列出、吊销，
// 以及查看落盘审计记录。所有网络调用都不持 a.mu（requireClient 只在取 client 时短暂加锁）。

const (
	maxLeaseGrantNameBytes = 256
	maxLeaseGrantIDBytes   = 128
)

// newLeaseID 生成 128-bit 随机租约编号（32 位小写十六进制），与 protocol.IsValidLeaseID 对齐。
func newLeaseID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// leaseGrantFor 组装随决定下发的 lease_grants 条目。Item 必须是请求方原样的条目名：
// CLI 用它核对网关回的 leases[].item；VaultItem 只是给批准端看的显示名。
func leaseGrantFor(leaseID string, target *pendingView, item *vaultItem, releasedField string, ttl int) protocol.LeaseGrant {
	grant := protocol.LeaseGrant{
		ID:        leaseID,
		Item:      target.Item,
		VaultItem: truncateUTF8(item.Name, maxLeaseGrantNameBytes),
		Field:     releasedField,
		TTL:       ttl,
	}
	if id := strings.TrimSpace(item.ID); id != "" && len(id) <= maxLeaseGrantIDBytes {
		grant.VaultItemID = id
	}
	switch target.Field {
	case protocol.FieldPassword, protocol.FieldNote:
		grant.RequestedField = target.Field
	}
	return grant
}

// truncateUTF8 按字节上限截断，不切开多字节字符。
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// leaseClient 是租约管理入口的共同前置：只有批准端、且库已解锁时才能列出和吊销。
func (a *App) leaseClient() (*brokerClient, error) {
	if err := a.requireApprover(); err != nil {
		return nil, err
	}
	// 锁库后不再拿 approver 令牌去读租约、落盘路径或吊销。
	if !a.isVaultUnlocked() {
		return nil, errVaultLocked
	}
	return a.requireClient()
}

// Leases 列出本租户所有活跃的可吊销租约（网关从不返回 broker_share）。
func (a *App) Leases() ([]protocol.LeaseView, error) {
	client, err := a.leaseClient()
	if err != nil {
		return nil, err
	}
	return client.leases("")
}

// RevokeLease 吊销单条租约，返回网关实际吊销的条数。
func (a *App) RevokeLease(id string) (int, error) {
	id = strings.TrimSpace(id)
	if !protocol.IsValidLeaseID(id) {
		return 0, errors.New("租约编号格式不对")
	}
	client, err := a.leaseClient()
	if err != nil {
		return 0, err
	}
	return client.revokeLease(protocol.LeaseRevokeRequest{ID: id})
}

// RevokeDeviceLeases 吊销某台设备名下的全部租约（设备本身不撤销）。
func (a *App) RevokeDeviceLeases(deviceID string) (int, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || len(deviceID) > maxLeaseGrantIDBytes {
		return 0, errors.New("没有选中设备")
	}
	client, err := a.leaseClient()
	if err != nil {
		return 0, err
	}
	return client.revokeLease(protocol.LeaseRevokeRequest{DeviceID: deviceID})
}

// DiskWriteEvents 拉取最近 7 天最多 50 条落盘审计记录（倒序）。
func (a *App) DiskWriteEvents() ([]protocol.DiskWriteEvent, error) {
	client, err := a.leaseClient()
	if err != nil {
		return nil, err
	}
	return client.diskWriteEvents()
}

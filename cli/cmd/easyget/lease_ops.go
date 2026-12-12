package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const (
	leaseUnlockTimeout   = 15 * time.Second
	diskWriteAuditTimout = 5 * time.Second
)

type revocableSaveEntry struct {
	Env            string
	Item           string
	RequestedField string
	ReleasedField  string
	LeaseID        string
	Value          string
}

// tryUnlockRevocableLease looks up a local 2-of-2 encrypted lease and fetches the
// broker_share online via POST /v1/leases/{id}/unlock.
//   - delivery != ephemeral -> immediate ErrLeaseOnlyEphemeral
//   - Broker 200 -> decrypt and return plaintext (caller must ClearBytes)
//   - Broker 404 -> delete dead local lease and return (nil, false, nil) to fall back to phone approval
//   - Broker unreachable / non-404 / decrypt error -> fail-closed error (never decrypt offline)
func tryUnlockRevocableLease(
	settings cli.Settings,
	configPath, delivery, item, wantedField, cwd, purpose string,
) ([]byte, bool, error) {
	if delivery != protocol.DeliveryEphemeral {
		return nil, false, cli.ErrLeaseOnlyEphemeral
	}
	scope := cli.LeaseScopeID(settings.BrokerURL, settings.PairingToken)
	if scope == "" {
		return nil, false, nil
	}
	store := cli.NewLeaseStore(configPath)
	rec, found, err := store.Find(scope, delivery, item, wantedField, cwd)
	if err != nil {
		return nil, false, fmt.Errorf("读取本机可吊销租约失败（%v）：已拒绝离线解封", err)
	}
	if !found {
		return nil, false, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), leaseUnlockTimeout)
	defer cancel()
	client := cli.Client{
		BrokerURL:    settings.BrokerURL,
		PairingToken: settings.PairingToken,
		NoProxy:      settings.NoProxy,
	}
	unlockResp, err := client.UnlockLease(ctx, rec.ID, protocol.LeaseUnlockRequest{
		Item:     item,
		Field:    wantedField,
		Delivery: protocol.DeliveryEphemeral,
		Purpose:  purpose,
	})
	if err != nil {
		if errors.Is(err, cli.ErrLeaseRevoked) {
			if _, derr := store.Delete(rec.ID); derr != nil {
				fmt.Fprintf(os.Stderr, "easyGet: 清理失效本机租约失败（%v）\n", derr)
			}
			fmt.Fprintln(os.Stderr, "easyGet: 本机租约已失效或已被吊销，已清理并回退到正常审批")
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("在线校验本机租约失败（%v）：已拒绝离线解封", err)
	}

	plain, err := store.Decrypt(rec, delivery, scope, unlockResp.BrokerShare, unlockResp.ExpiresAt)
	if err != nil {
		return nil, false, fmt.Errorf("本机租约解封校验失败（%v）：已拒绝执行", err)
	}
	return plain, true, nil
}

// saveRevocableLeases verifies each BundlePayloadItem.LeaseID against Response.Leases
// and persists verified 2-of-2 encrypted records to leases.enc.
// Legacy entries (no LeaseID AND no Response.Leases) are returned for optional fallback
// to the legacy memory agent when talking to an older broker/approver.
func saveRevocableLeases(
	settings cli.Settings,
	configPath, delivery, scopeDir string,
	bundleTTL int,
	respLeases []protocol.LeaseIssued,
	entries []revocableSaveEntry,
) []cli.LeaseEntryInput {
	if delivery != protocol.DeliveryEphemeral || bundleTTL <= 0 || len(entries) == 0 {
		return nil
	}
	issuedByID := make(map[string]protocol.LeaseIssued, len(respLeases))
	for _, l := range respLeases {
		issuedByID[l.ID] = l
	}
	scope := cli.LeaseScopeID(settings.BrokerURL, settings.PairingToken)
	store := cli.NewLeaseStore(configPath)
	now := time.Now().UTC()

	var legacyFallback []cli.LeaseEntryInput
	for _, entry := range entries {
		if entry.LeaseID == "" {
			// Only fall back to legacy agent when the broker itself did not issue revocable leases.
			// Never trust broker-injected Response.Leases without an approver-signed LeaseID.
			if len(respLeases) == 0 && bundleTTL <= protocol.MaxLeaseTTLSeconds {
				legacyFallback = append(legacyFallback, cli.LeaseEntryInput{
					Env:   entry.Env,
					Item:  entry.Item,
					Field: entry.RequestedField,
					Value: entry.Value,
				})
			}
			continue
		}
		issued, ok := issuedByID[entry.LeaseID]
		if !ok {
			fmt.Fprintf(os.Stderr, "easyGet: 条目 %s 缺少匹配的 Broker 租约密钥片，跳过保存本机租约\n", entry.Item)
			continue
		}
		exp, err := cli.ValidateIssuedLease(issued, entry.Item, entry.ReleasedField, bundleTTL, now)
		if err != nil {
			fmt.Fprintf(os.Stderr, "easyGet: 条目 %s 的租约校验失败（%v），跳过保存本机租约\n", entry.Item, err)
			continue
		}
		// 仅采信经 v2 端到端加密解密得到的 BundlePayloadItem.Field，绝不回退采信 Broker 明文 issued.Field。
		relField := entry.ReleasedField
		secretBytes := []byte(entry.Value)
		putErr := store.Put(cli.RevocableLeasePutInput{
			Delivery:       delivery,
			BrokerScope:    scope,
			LeaseID:        issued.ID,
			Item:           entry.Item,
			RequestedField: entry.RequestedField,
			Field:          relField,
			ScopeDir:       scopeDir,
			BrokerShare:    issued.BrokerShare,
			ExpiresAt:      exp,
			Secret:         secretBytes,
		})
		cli.ClearBytes(secretBytes)
		if putErr != nil {
			fmt.Fprintf(os.Stderr, "easyGet: 写入本机可吊销租约失败（%v），本次仍正常执行，后续将回退到正常审批\n", putErr)
		}
	}
	return legacyFallback
}

// reportDiskWriteAudit reports an already-completed atomic disk write to Broker.
// Reporting errors warn to stderr without failing the completed file write
// (the Broker's 30s unconfirmed fallback alarm covers missed reports).
func reportDiskWriteAudit(settings cli.Settings, requestID, target, envKey string) {
	_, _ = reportDiskWriteAuditResult(settings, requestID, target, envKey)
}

// reportDiskWriteAuditResult is reportDiskWriteAudit plus an honest success
// flag for callers (MCP) that must not claim an audit that never landed.
func reportDiskWriteAuditResult(settings cli.Settings, requestID, target, envKey string) bool {
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(settings.BrokerURL) == "" || strings.TrimSpace(settings.PairingToken) == "" {
		return false
	}
	absPath := target
	if resolved, err := filepath.Abs(target); err == nil {
		absPath = resolved
	}
	ctx, cancel := context.WithTimeout(context.Background(), diskWriteAuditTimout)
	defer cancel()
	client := cli.Client{
		BrokerURL:    settings.BrokerURL,
		PairingToken: settings.PairingToken,
		NoProxy:      settings.NoProxy,
	}
	_, err := client.ReportDiskWrite(ctx, protocol.DiskWriteAuditRequest{
		RequestID: requestID,
		Path:      absPath,
		EnvKey:    envKey,
		WrittenAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "easyGet: 落盘审计上报失败（%v），文件已写入，服务端将触发未回报兜底告警\n", err)
		return false
	}
	return true
}

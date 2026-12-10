package main

import (
	"errors"
	"log"
	"os"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
)

// mintRequesterToken 用 approver 令牌给本机铸一张独立的 requester 令牌：先要一个 requester 配对码，
// 再按普通配对流程认领。deviceID 由认领前后的设备列表对比得出，对不上时为空（令牌照样可用）。
func mintRequesterToken(cfg config) (token, deviceID string, err error) {
	client := newBrokerClient(cfg.BrokerURL, cfg.Token)
	before, err := client.devices()
	if err != nil {
		return "", "", err
	}
	code, err := client.pairCode("requester")
	if err != nil {
		return "", "", err
	}
	host, _ := os.Hostname()
	claimed, err := cli.PairClaimFull(cfg.BrokerURL, code, host+" (easyGet)")
	if err != nil {
		return "", "", err
	}
	if claimed.Role != "requester" || claimed.DeviceToken == "" {
		return "", "", errors.New("网关发回的不是 requester 令牌")
	}
	if after, err := client.devices(); err == nil {
		deviceID = newRequesterDeviceID(before, after)
	}
	return claimed.DeviceToken, deviceID, nil
}

func newRequesterDeviceID(before, after []deviceMeta) string {
	seen := make(map[string]bool, len(before))
	for _, d := range before {
		seen[d.ID] = true
	}
	found := ""
	for _, d := range after {
		if seen[d.ID] || d.Role != "requester" {
			continue
		}
		if found != "" {
			return ""
		}
		found = d.ID
	}
	return found
}

// adoptPairing 落下新配对：approver 顺手铸 requester 令牌，再写 desktop.json 与 easyGet 配置。
// 持 syncMu 切换，旧配对的库缓存、明文和待批记录全部丢掉；任何一步落盘失败都回滚并吊销新铸的设备。
func (a *App) adoptPairing(cfg config) (statusView, error) {
	if cfg.Role == "approver" {
		if tok, id, err := mintRequesterToken(cfg); err == nil {
			cfg.RequesterToken, cfg.RequesterDeviceID = tok, id
		} else {
			log.Println("mint requester token:", err)
		}
	}
	if err := a.switchPairing(cfg); err != nil {
		revokeMinted(cfg)
		return statusView{}, err
	}
	_, _ = a.SyncVault()
	return a.Status(), nil
}

func (a *App) switchPairing(cfg config) error {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	a.mu.Lock()
	prev := a.cfg
	a.mu.Unlock()
	if err := saveConfig(cfg); err != nil {
		return err
	}
	if err := writeEasyGetConfig(cfg); err != nil {
		if prev.Token == "" {
			_ = wipeConfig()
		} else {
			_ = saveConfig(prev)
		}
		return err
	}
	if path, err := vaultCachePath(); err == nil {
		_ = os.Remove(path)
	}
	a.mu.Lock()
	a.epoch++
	if a.vault != nil {
		a.vault.clear()
	}
	a.vault = nil
	a.cached = vaultCache{}
	a.pendingRestore = nil
	a.seenReqs = nil
	a.cfg = cfg
	a.requester = cfg.requesterClient()
	a.mu.Unlock()
	a.clearTrackedClipboard()
	a.resetImportState()
	return nil
}

func revokeMinted(cfg config) {
	if cfg.Role == "approver" && cfg.RequesterDeviceID != "" {
		_ = newBrokerClient(cfg.BrokerURL, cfg.Token).revokeDevice(cfg.RequesterDeviceID)
	}
}

// ensureRequesterToken 给升级上来、还没有 requester 令牌的 approver 补铸一张。
// 全程持 syncMu，与配对、解除配对互斥；easyGet 配置里已有用户自己的令牌时不覆盖，只给 GUI 取值用。
func (a *App) ensureRequesterToken() error {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()
	if cfg.Role != "approver" || cfg.Token == "" || cfg.RequesterToken != "" {
		return nil
	}
	tok, id, err := mintRequesterToken(cfg)
	if err != nil {
		return err
	}
	cfg.RequesterToken, cfg.RequesterDeviceID = tok, id
	a.mu.Lock()
	current := a.cfg
	a.mu.Unlock()
	if current.Token != cfg.Token || current.RequesterToken != "" {
		revokeMinted(cfg)
		return nil
	}
	if err := saveConfig(cfg); err != nil {
		revokeMinted(cfg)
		return err
	}
	a.mu.Lock()
	a.cfg = cfg
	a.requester = cfg.requesterClient()
	a.mu.Unlock()
	if easyGetHasToken(easyGetConfigPathFn()) {
		return nil
	}
	return writeEasyGetConfig(cfg)
}

func easyGetHasToken(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	defer cli.ClearBytes(raw)
	for _, line := range strings.Split(string(raw), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.TrimSpace(key) == "pairing_token" && strings.Trim(strings.TrimSpace(val), `"'`) != "" {
			return true
		}
	}
	return false
}

package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
)

var (
	configDirFn         = defaultConfigDir
	easyGetConfigPathFn = func() string { return cli.DefaultConfigPath("") }
)

// config 是桌面端自己的配置：设备令牌 + 角色 + 网关地址。
// 与 easyGet 的 ~/.config/easy-unlocker/config 并列但分开——GUI 额外记角色与设备名。
// approver 角色另持一张自己铸的 requester 令牌（RequesterToken），只给 easyGet 与 GUI 取值用。
type config struct {
	BrokerURL         string `json:"broker_url"`
	Token             string `json:"token"`
	Role              string `json:"role"`
	DeviceName        string `json:"device_name"`
	RequesterToken    string `json:"requester_token,omitempty"`
	RequesterDeviceID string `json:"requester_device_id,omitempty"`
}

// requesterToken 是本机发起取值请求时唯一可用的令牌；approver 令牌永远不会从这里流出。
func (c config) requesterToken() string {
	if c.Role == "requester" {
		return c.Token
	}
	return c.RequesterToken
}

func (c config) requesterClient() *cli.Client {
	tok := c.requesterToken()
	if tok == "" {
		return nil
	}
	return &cli.Client{BrokerURL: c.BrokerURL, PairingToken: tok}
}

// configDir 桌面端配置目录：%APPDATA%/easy-unlocker（Windows）、
// ~/Library/Application Support/easy-unlocker（macOS）、~/.config/easy-unlocker（linux）。
func defaultConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("找不到用户配置目录")
	}
	return filepath.Join(base, "easy-unlocker"), nil
}

func configDir() (string, error) {
	return configDirFn()
}

func configPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "desktop.json"), nil
}

func loadConfig() (config, error) {
	path, err := configPath()
	if err != nil {
		return config{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return config{}, nil
	}
	var cfg config
	if json.Unmarshal(raw, &cfg) != nil {
		return config{}, nil
	}
	return cfg, nil
}

// saveConfig 原子写 desktop.json（私有权限/ACL），不碰 easyGet 配置。
func saveConfig(cfg config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return errors.New("无法编码配置")
	}
	defer cli.ClearBytes(raw)
	return writePrivateFile(path, raw, 0o600)
}

// writeEasyGetConfig 把本机 requester 令牌写进 easyGet 配置；没有 requester 令牌就什么都不写。
func writeEasyGetConfig(cfg config) error {
	tok := cfg.requesterToken()
	if tok == "" {
		return nil
	}
	return cli.WriteConfig(easyGetConfigPathFn(), cfg.BrokerURL, tok)
}

// cleanupLeakedApproverToken checks whether an upgraded desktop approver previously wrote
// its high-privilege token into the easyGet CLI config and strips matching pairing_token lines.
func cleanupLeakedApproverToken(cfg config, cliCfgPath string) (bool, error) {
	approverToken := strings.TrimSpace(cfg.Token)
	if approverToken == "" || cfg.Role == "requester" || strings.TrimSpace(cliCfgPath) == "" {
		return false, nil
	}
	linfo, err := os.Lstat(cliCfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	isSymlink := linfo.Mode()&os.ModeSymlink != 0
	raw, err := os.ReadFile(cliCfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer cli.ClearBytes(raw)
	cleaned, matched := stripMatchingPairingToken(string(raw), approverToken)
	if !matched {
		return false, nil
	}
	if isSymlink {
		return false, errors.New("easyGet 配置文件是符号链接，真实目标仍含桌面 approver 令牌，请手动清理原文件并改配独立 requester 令牌")
	}
	targetPerm := os.FileMode(0o600)
	if info, statErr := os.Stat(cliCfgPath); statErr == nil {
		if narrowed := info.Mode().Perm() & 0o600; narrowed != 0 {
			targetPerm = narrowed
		}
	}
	cleanedBytes := []byte(cleaned)
	defer cli.ClearBytes(cleanedBytes)
	if err := writePrivateFile(cliCfgPath, cleanedBytes, targetPerm); err != nil {
		return false, err
	}
	return true, nil
}

func stripMatchingPairingToken(content, approverToken string) (string, bool) {
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	trimmed := strings.TrimSuffix(content, "\n")
	trimmed = strings.TrimSuffix(trimmed, "\r")
	if trimmed == "" {
		return content, false
	}
	lines := strings.Split(trimmed, "\n")
	out := make([]string, 0, len(lines))
	matched := false
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		stripped := strings.TrimSpace(line)
		if stripped != "" && !strings.HasPrefix(stripped, "#") {
			if parts := strings.SplitN(stripped, "=", 2); len(parts) == 2 && strings.TrimSpace(parts[0]) == "pairing_token" {
				val := strings.TrimSpace(parts[1])
				if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
					val = val[1 : len(val)-1]
				}
				if subtle.ConstantTimeCompare([]byte(val), []byte(approverToken)) == 1 {
					matched = true
					continue
				}
			}
		}
		out = append(out, line)
	}
	if !matched {
		return content, false
	}
	if len(out) == 0 {
		return "", true
	}
	return strings.Join(out, lineEnding) + lineEnding, true
}

// wipeConfig 登出：清掉 GUI 配置与本地缓存的 vault 密文。不动 easyGet 配置——
// 那里面的令牌已被服务端撤销，留着也无害，但主动删干净更稳妥？留着：
// 用户可能还在用 easyGet 指别的网关。这里只清 GUI 自己那份。
func wipeConfig() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	_ = os.Remove(path)
	blob, err := vaultCachePath()
	if err == nil {
		_ = os.Remove(blob)
	}
	return nil
}

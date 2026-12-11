package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// DefaultConfigPath 与 LoadSettings 的解析顺序一致：--config > 环境变量 > 用户目录。
func DefaultConfigPath(configPath string) string {
	if configPath != "" {
		return configPath
	}
	if configPath = os.Getenv("EASY_UNLOCKER_CONFIG"); configPath != "" {
		return configPath
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "easy-unlocker", "config")
	}
	return ""
}

// WriteConfig 原子更新配置中的 broker_url 与 pairing_token（0600 / Windows 私有 ACL）。
// 配置文件已存在时保留其余键（如 requester、lease 及未知键）、注释与原有行序。
func WriteConfig(configPath, brokerURL, token string) error {
	if strings.TrimSpace(configPath) == "" {
		return errors.New("配置路径不能为空")
	}
	if err := rejectControlRunes(brokerURL); err != nil {
		return err
	}
	if err := rejectControlRunes(token); err != nil {
		return err
	}
	cleanBroker := strings.TrimRight(strings.TrimSpace(brokerURL), "/")
	cleanToken := strings.TrimSpace(token)
	if cleanBroker == "" || cleanToken == "" {
		return errors.New("broker 地址和令牌都不能为空")
	}
	if err := validateConfigValue(cleanBroker); err != nil {
		return err
	}
	if err := validateConfigValue(cleanToken); err != nil {
		return err
	}
	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("无法创建配置目录")
	}
	targetPerm := os.FileMode(0o600)
	if info, statErr := os.Stat(configPath); statErr == nil {
		if narrowed := info.Mode().Perm() & 0o600; narrowed != 0 {
			targetPerm = narrowed
		}
	}
	existing, err := os.ReadFile(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("无法读取现有配置文件")
	}
	content, droppedLines := mergeConfigContent(string(existing), cleanBroker, cleanToken)
	tmp, err := os.CreateTemp(dir, ".easyget-config-*")
	if err != nil {
		return errors.New("无法写临时配置")
	}
	name := tmp.Name()
	discard := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		discard()
		return errors.New("无法保护配置文件")
	}
	if err := hardenPrivateFile(name); err != nil {
		discard()
		return errors.New("无法保护配置文件")
	}
	if _, err := tmp.WriteString(content); err != nil {
		discard()
		return errors.New("无法写入配置文件")
	}
	if err := tmp.Sync(); err != nil {
		discard()
		return errors.New("无法持久化配置文件")
	}
	if targetPerm != 0o600 {
		if err := tmp.Chmod(targetPerm); err != nil {
			discard()
			return errors.New("无法保留配置文件权限")
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return errors.New("无法关闭配置文件")
	}
	if err := os.Rename(name, configPath); err != nil {
		_ = os.Remove(name)
		return errors.New("无法替换配置文件")
	}
	if len(droppedLines) > 0 {
		nums := make([]string, len(droppedLines))
		for i, n := range droppedLines {
			nums[i] = strconv.Itoa(n)
		}
		fmt.Fprintf(os.Stderr, "easyGet: removed invalid config line(s) at line %s\n", strings.Join(nums, ","))
	}
	return nil
}

func rejectControlRunes(v string) error {
	for _, r := range v {
		if unicode.IsControl(r) {
			return errors.New("broker 地址和令牌不能包含引号、空白或控制字符")
		}
	}
	return nil
}

func validateConfigValue(v string) error {
	for _, r := range v {
		if r == '"' || r == '\'' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("broker 地址和令牌不能包含引号、空白或控制字符")
		}
	}
	return nil
}

func mergeConfigContent(existing, brokerURL, token string) (string, []int) {
	brokerLine := "broker_url=" + brokerURL
	tokenLine := "pairing_token=" + token
	if existing == "" {
		return brokerLine + "\n" + tokenLine + "\n", nil
	}

	lineEnding := "\n"
	if strings.Contains(existing, "\r\n") {
		lineEnding = "\r\n"
	}
	trimmed := strings.TrimSuffix(existing, "\n")
	trimmed = strings.TrimSuffix(trimmed, "\r")
	rawLines := strings.Split(trimmed, "\n")

	out := make([]string, 0, len(rawLines)+2)
	var droppedLines []int
	var seenBroker, seenToken bool
	for idx, raw := range rawLines {
		line := strings.TrimSuffix(raw, "\r")
		stripped := strings.TrimSpace(line)
		if stripped != "" && !strings.HasPrefix(stripped, "#") {
			parts := strings.SplitN(stripped, "=", 2)
			if len(parts) != 2 {
				droppedLines = append(droppedLines, idx+1)
				continue
			}
			switch strings.TrimSpace(parts[0]) {
			case "broker_url":
				if !seenBroker {
					out = append(out, brokerLine)
					seenBroker = true
				}
				continue
			case "pairing_token":
				if !seenToken {
					out = append(out, tokenLine)
					seenToken = true
				}
				continue
			}
		}
		out = append(out, line)
	}
	if !seenBroker {
		out = append(out, brokerLine)
	}
	if !seenToken {
		out = append(out, tokenLine)
	}
	return strings.Join(out, lineEnding) + lineEnding, droppedLines
}

// ClaimResult 是 /v1/pair/claim 的完整返回：桌面端要用 role 判断这台机器是
// 取凭据设备（requester）还是批准端（approver）。
type ClaimResult struct {
	DeviceToken string `json:"device_token"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	ExpiresAt   string `json:"expires_at"`
	IntakePub   string `json:"intake_pub"`
}

// PairClaim 用一次性配对码换设备令牌。配对码由手机 App 生成（10 分钟、单次使用）。
func PairClaim(brokerURL, code, name string) (deviceToken, deviceName, expiresAt string, err error) {
	result, err := PairClaimFull(brokerURL, code, name)
	if err != nil {
		return "", "", "", err
	}
	return result.DeviceToken, result.Name, result.ExpiresAt, nil
}

// PairClaimFull 同 PairClaim，但带回完整的角色信息。
func PairClaimFull(brokerURL, code, name string) (ClaimResult, error) {
	var zero ClaimResult
	brokerURL = strings.TrimRight(strings.TrimSpace(brokerURL), "/")
	if brokerURL == "" {
		return zero, errors.New("需要 --broker 指向网关")
	}
	if err := CheckBrokerURL(brokerURL); err != nil {
		return zero, err
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return zero, errors.New("需要 --code（手机 App 里生成的配对码）")
	}
	payload, err := json.Marshal(map[string]string{"code": code, "name": strings.TrimSpace(name)})
	if err != nil {
		return zero, errors.New("无法编码请求")
	}
	req, err := http.NewRequest(http.MethodPost, brokerURL+"/v1/pair/claim", strings.NewReader(string(payload)))
	if err != nil {
		return zero, errors.New("无法连接网关")
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return zero, errors.New("网关请求失败")
	}
	defer resp.Body.Close()
	var result ClaimResult
	var fail struct {
		Message string `json:"message"`
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return zero, errors.New("网关返回了无效响应")
	}
	if resp.StatusCode != http.StatusOK {
		_ = json.Unmarshal(raw, &fail)
		message := fail.Message
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return zero, fmt.Errorf("配对失败：%s", message)
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.DeviceToken == "" {
		return zero, errors.New("网关返回了无效响应")
	}
	return result, nil
}

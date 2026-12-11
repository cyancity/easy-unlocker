package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
)

const joinSASDomain = "eu-join/v2"

// JoinGrant is the sealed payload returned after the approver accepts a join request.
type JoinGrant struct {
	DeviceToken string `json:"device_token"`
	Role        string `json:"role"`
	Name        string `json:"name"`
	IntakePub   string `json:"intake_pub"`
}

// ParseJoinURL extracts (brokerURL, joinID) from https://<broker>/j/<join_id>.
func ParseJoinURL(raw string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", errors.New("加入链接格式无效（示例：https://broker.example.com/j/<join_id>）")
	}
	idx := strings.Index(u.Path, "/j/")
	if idx < 0 {
		return "", "", errors.New("加入链接缺少 /j/<join_id> 路径")
	}
	joinID := strings.Trim(u.Path[idx+3:], "/")
	if joinID == "" || strings.Contains(joinID, "/") {
		return "", "", errors.New("加入链接里的 join_id 无效")
	}
	basePath := strings.TrimRight(u.Path[:idx], "/")
	brokerURL := u.Scheme + "://" + u.Host + basePath
	if err := CheckBrokerURL(brokerURL); err != nil {
		return "", "", err
	}
	return brokerURL, joinID, nil
}

// ComputeJoinSAS derives the 6-digit human verification code:
// first 6 decimal digits of SHA-256("eu-join/v2" | session | pub | broker_nonce), formatted as "XXXX XX".
// Binding the broker-assigned random nonce prevents offline SAS grinding by an attacker.
func ComputeJoinSAS(session, pub, brokerNonce string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(joinSASDomain))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(session)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(pub)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(brokerNonce)))
	sum := h.Sum(nil)
	code := binary.BigEndian.Uint32(sum[:4]) % 1000000
	return fmt.Sprintf("%04d %02d", code/100, code%100)
}

type JoinOptions struct {
	JoinURL      string
	DeviceName   string
	NoProxy      bool
	PollInterval time.Duration
	OnSubmitted  func(sasCode, expiresAt string)
}

// RunJoin submits a push-join request, displays the SAS via OnSubmitted, polls until approved/denied/expired,
// and returns the broker URL + decrypted requester grant.
func RunJoin(ctx context.Context, opts JoinOptions) (string, JoinGrant, error) {
	brokerURL, joinID, err := ParseJoinURL(opts.JoinURL)
	if err != nil {
		return "", JoinGrant{}, err
	}
	kp, err := boxpayload.Generate()
	if err != nil {
		return "", JoinGrant{}, errors.New("无法生成配对密钥")
	}
	defer kp.Clear()

	sesBytes := make([]byte, 16)
	if _, err := rand.Read(sesBytes); err != nil {
		return "", JoinGrant{}, errors.New("无法生成会话标识")
	}
	session := hex.EncodeToString(sesBytes)
	pub := kp.PublicBase64()

	name := strings.TrimSpace(opts.DeviceName)
	if name == "" {
		name = defaultRequester()
	}

	client := (Client{BrokerURL: brokerURL, NoProxy: opts.NoProxy}).httpClient()
	submitBody, _ := json.Marshal(map[string]string{
		"join_id": joinID,
		"session": session,
		"pub":     pub,
		"name":    name,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, brokerURL+"/v1/pair/join", bytes.NewReader(submitBody))
	if err != nil {
		return "", JoinGrant{}, errors.New("无法连接网关")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", JoinGrant{}, errors.New("网关请求失败")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return "", JoinGrant{}, errors.New("加入请求过于频繁（429），请稍后重试")
	}
	if resp.StatusCode != http.StatusOK {
		return "", JoinGrant{}, fmt.Errorf("提交加入申请失败（HTTP %d）", resp.StatusCode)
	}
	var submitOut struct {
		ExpiresAt   string `json:"expires_at"`
		BrokerNonce string `json:"broker_nonce"`
	}
	_ = json.Unmarshal(raw, &submitOut)
	if strings.TrimSpace(submitOut.BrokerNonce) == "" {
		return "", JoinGrant{}, errors.New("网关未返回 broker_nonce，请升级网关后重试")
	}
	sas := ComputeJoinSAS(session, pub, submitOut.BrokerNonce)
	if opts.OnSubmitted != nil {
		opts.OnSubmitted(sas, submitOut.ExpiresAt)
	}

	interval := opts.PollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		pollReq, err := http.NewRequestWithContext(ctx, http.MethodGet, brokerURL+"/v1/pair/join/"+session, nil)
		if err != nil {
			return "", JoinGrant{}, errors.New("无法连接网关")
		}
		pollResp, err := client.Do(pollReq)
		if err == nil {
			pollRaw, _ := io.ReadAll(io.LimitReader(pollResp.Body, 8192))
			pollResp.Body.Close()
			var pollOut struct {
				Status   string `json:"status"`
				Envelope string `json:"envelope"`
			}
			if json.Unmarshal(pollRaw, &pollOut) == nil {
				switch pollOut.Status {
				case "approved":
					plain, err := boxpayload.Open(kp, session, pollOut.Envelope)
					if err != nil {
						return "", JoinGrant{}, errors.New("无法解开网关返回的配对信封")
					}
					defer ClearBytes(plain)
					var grant JoinGrant
					if err := json.Unmarshal(plain, &grant); err != nil || grant.DeviceToken == "" {
						return "", JoinGrant{}, errors.New("配对信封内容无效")
					}
					return brokerURL, grant, nil
				case "denied":
					return "", JoinGrant{}, errors.New("手机端拒绝了加入申请")
				case "expired":
					return "", JoinGrant{}, errors.New("加入申请已过期（10 分钟内未处理）")
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", JoinGrant{}, errors.New("等待加入批准超时或已取消")
		case <-ticker.C:
		}
	}
}

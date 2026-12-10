package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// VaultSnapshot is the synced vault as the broker holds it: opaque ciphertext plus revision.
type VaultSnapshot struct {
	Blob string `json:"blob"`
	Wrap string `json:"wrap"`
	Rev  int64  `json:"rev"`
}

// VaultConflictError means another device wrote the vault after Rev was read.
type VaultConflictError struct{ Rev int64 }

func (e *VaultConflictError) Error() string {
	return fmt.Sprintf("库在这期间被其他设备改过（Broker 当前 rev=%d），没有覆盖；请重新运行以基于最新库合并", e.Rev)
}

var (
	ErrNoVault     = errors.New("Broker 上还没有同步过的库：先在手机端解锁一次让它上传")
	ErrNotApprover = errors.New("Broker 拒绝：需要批准端（approver）设备令牌，可用 EASY_UNLOCKER_APPROVER_TOKEN 注入")
)

type vaultPutBody struct {
	Blob        string `json:"blob"`
	Wrap        string `json:"wrap"`
	ExpectedRev int64  `json:"expected_rev"`
}

// VaultClient talks to /v1/vault with an approver device token.
type VaultClient struct {
	BrokerURL string
	Token     string
	NoProxy   bool
}

func (c VaultClient) do(ctx context.Context, method string, body *vaultPutBody) (*http.Response, []byte, error) {
	if err := CheckBrokerURL(c.BrokerURL); err != nil {
		return nil, nil, err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BrokerURL, "/")+"/v1/vault", reader)
	if err != nil {
		return nil, nil, errors.New("Broker 地址无效")
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := (Client{BrokerURL: c.BrokerURL, NoProxy: c.NoProxy}).httpClient().Do(request)
	if err != nil {
		return nil, nil, errors.New("连不上 Broker")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBody))
	if err != nil {
		return nil, nil, errors.New("读取 Broker 响应失败")
	}
	return response, data, nil
}

func (c VaultClient) Fetch(ctx context.Context) (VaultSnapshot, error) {
	response, data, err := c.do(ctx, http.MethodGet, nil)
	if err != nil {
		return VaultSnapshot{}, err
	}
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return VaultSnapshot{}, ErrNoVault
	case http.StatusUnauthorized:
		return VaultSnapshot{}, ErrNotApprover
	default:
		return VaultSnapshot{}, fmt.Errorf("Broker 读取库失败（HTTP %d）", response.StatusCode)
	}
	var snapshot VaultSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Blob == "" {
		return VaultSnapshot{}, errors.New("Broker 返回的库格式不对")
	}
	if snapshot.Rev <= 0 {
		return VaultSnapshot{}, errors.New("Broker 不支持 rev 乐观锁，拒绝导入以免覆盖其他设备的改动；请先升级 Broker")
	}
	return snapshot, nil
}

// Push uploads re-sealed ciphertext only if the broker still holds expectedRev.
func (c VaultClient) Push(ctx context.Context, blob, wrap string, expectedRev int64) (int64, error) {
	response, data, err := c.do(ctx, http.MethodPost, &vaultPutBody{Blob: blob, Wrap: wrap, ExpectedRev: expectedRev})
	if err != nil {
		return 0, err
	}
	var result struct {
		Rev int64 `json:"rev"`
	}
	_ = json.Unmarshal(data, &result)
	switch response.StatusCode {
	case http.StatusOK:
		return result.Rev, nil
	case http.StatusConflict:
		return 0, &VaultConflictError{Rev: result.Rev}
	case http.StatusUnauthorized:
		return 0, ErrNotApprover
	default:
		return 0, fmt.Errorf("Broker 拒绝上传（HTTP %d）", response.StatusCode)
	}
}

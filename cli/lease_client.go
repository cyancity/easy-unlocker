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

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

var (
	// ErrLeaseRevoked indicates Broker returned 404 for /v1/leases/{id}/unlock
	// (revoked on phone/desktop, expired, or device revoked).
	ErrLeaseRevoked = errors.New("lease revoked or expired on broker")

	// ErrLeaseRateLimited indicates Broker returned 429 for /v1/leases/{id}/unlock.
	ErrLeaseRateLimited = errors.New("lease unlock rate limited by broker")
)

// UnlockLease performs the online 2-of-2 broker_share fetch for an active ephemeral lease.
// It fails closed on any non-200/non-404 status or network error, and returns ErrLeaseRevoked on 404.
func (c Client) UnlockLease(ctx context.Context, leaseID string, req protocol.LeaseUnlockRequest) (protocol.LeaseUnlockResponse, error) {
	if strings.TrimSpace(c.BrokerURL) == "" || c.PairingToken == "" {
		return protocol.LeaseUnlockResponse{}, errors.New("Broker 地址和设备令牌都是必需的")
	}
	if err := CheckBrokerURL(c.BrokerURL); err != nil {
		return protocol.LeaseUnlockResponse{}, err
	}
	if !protocol.IsValidLeaseID(leaseID) {
		return protocol.LeaseUnlockResponse{}, errors.New("无效的租约 ID")
	}
	if req.Delivery != protocol.DeliveryEphemeral {
		return protocol.LeaseUnlockResponse{}, ErrLeaseOnlyEphemeral
	}
	if err := req.Validate(); err != nil {
		return protocol.LeaseUnlockResponse{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return protocol.LeaseUnlockResponse{}, errors.New("无法编码换片请求")
	}
	endpoint := strings.TrimRight(c.BrokerURL, "/") + "/v1/leases/" + leaseID + "/unlock"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return protocol.LeaseUnlockResponse{}, errors.New("无法创建换片请求")
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.PairingToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return protocol.LeaseUnlockResponse{}, fmt.Errorf("Broker 不可达: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return protocol.LeaseUnlockResponse{}, errors.New("无法读取 Broker 换片响应")
	}
	defer ClearBytes(respBody)
	switch resp.StatusCode {
	case http.StatusOK:
		var out protocol.LeaseUnlockResponse
		if err := json.Unmarshal(respBody, &out); err != nil {
			return protocol.LeaseUnlockResponse{}, errors.New("Broker 返回了无效换片响应")
		}
		if out.LeaseID != leaseID || out.Mode != protocol.LeaseModeNoDisk || strings.TrimSpace(out.BrokerShare) == "" || strings.TrimSpace(out.ExpiresAt) == "" {
			return protocol.LeaseUnlockResponse{}, errors.New("Broker 换片响应校验失败")
		}
		return out, nil
	case http.StatusNotFound:
		return protocol.LeaseUnlockResponse{}, ErrLeaseRevoked
	case http.StatusTooManyRequests:
		return protocol.LeaseUnlockResponse{}, ErrLeaseRateLimited
	case http.StatusUnauthorized:
		return protocol.LeaseUnlockResponse{}, errors.New("设备令牌无效或已被撤销（401）")
	default:
		return protocol.LeaseUnlockResponse{}, fmt.Errorf("Broker 拒绝换片（HTTP %d）", resp.StatusCode)
	}
}

// SelfRevokeLease asks Broker to immediately destroy the server-side broker_share for leaseID.
func (c Client) SelfRevokeLease(ctx context.Context, leaseID string) (int, error) {
	if strings.TrimSpace(c.BrokerURL) == "" || c.PairingToken == "" {
		return 0, errors.New("Broker 地址和设备令牌都是必需的")
	}
	if err := CheckBrokerURL(c.BrokerURL); err != nil {
		return 0, err
	}
	if !protocol.IsValidLeaseID(leaseID) {
		return 0, errors.New("无效的租约 ID")
	}
	endpoint := strings.TrimRight(c.BrokerURL, "/") + "/v1/leases/" + leaseID + "/self-revoke"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
	if err != nil {
		return 0, errors.New("无法创建吊销请求")
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.PairingToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return 0, fmt.Errorf("Broker 不可达: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return 0, errors.New("无法读取 Broker 吊销响应")
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("Broker 吊销失败（HTTP %d）", resp.StatusCode)
	}
	var out protocol.LeaseRevokeResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return 0, errors.New("Broker 返回了无效吊销响应")
	}
	return out.Revoked, nil
}

// ReportDiskWrite reports an atomic disk write (--write-to / --write-env-key) to Broker
// so the approver device receives a disk_write push audit notification.
func (c Client) ReportDiskWrite(ctx context.Context, req protocol.DiskWriteAuditRequest) (string, error) {
	if strings.TrimSpace(c.BrokerURL) == "" || c.PairingToken == "" {
		return "", errors.New("Broker 地址和设备令牌都是必需的")
	}
	if err := CheckBrokerURL(c.BrokerURL); err != nil {
		return "", err
	}
	if err := req.Validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", errors.New("无法编码落盘审计请求")
	}
	endpoint := strings.TrimRight(c.BrokerURL, "/") + "/v1/audit/disk-write"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("无法创建落盘审计请求")
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.PairingToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("Broker 不可达: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return "", errors.New("无法读取 Broker 落盘审计响应")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Broker 落盘审计上报失败（HTTP %d）", resp.StatusCode)
	}
	var out struct {
		Status  string `json:"status"`
		EventID string `json:"event_id"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", errors.New("Broker 返回了无效落盘审计响应")
	}
	return out.EventID, nil
}

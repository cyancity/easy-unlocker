package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// brokerClient 桌面端专用：待批准 / 决定 / vault 同步 / 设备管理。
// 复用 cli.Client 的请求长轮询不动——GUI 里发起请求走同一份 Request 逻辑。
type brokerClient struct {
	base  string
	token string
	http  *http.Client
}

func newBrokerClient(brokerURL, token string) *brokerClient {
	return &brokerClient{
		base:  strings.TrimRight(strings.TrimSpace(brokerURL), "/"),
		token: strings.TrimSpace(token),
		http:  &http.Client{Timeout: 20 * time.Second},
	}
}

// brokerReply 是一次往返的原始结果；非 2xx 时 err 带网关给的 message。
type brokerReply struct {
	status int
	header http.Header
	body   []byte
}

func (c *brokerClient) do(method, path string, body any) (brokerReply, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return brokerReply{}, errors.New("无法编码请求")
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return brokerReply{}, errors.New("无法连接网关")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return brokerReply{}, errors.New("网关不可达")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return brokerReply{}, errors.New("网关响应无法读取")
	}
	reply := brokerReply{status: resp.StatusCode, header: resp.Header, body: raw}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var fail struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &fail)
		if fail.Message == "" {
			fail.Message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return reply, errors.New(fail.Message)
	}
	return reply, nil
}

func (c *brokerClient) call(method, path string, body any, out any) (int, error) {
	reply, err := c.do(method, path, body)
	if err != nil {
		return reply.status, err
	}
	if out != nil && len(reply.body) > 0 {
		if err := json.Unmarshal(reply.body, out); err != nil {
			return reply.status, errors.New("网关返回了无效响应")
		}
	}
	return reply.status, nil
}

// ---------- 待批准 ----------

type pendingView struct {
	RequestID     string `json:"request_id"`
	Item          string `json:"item"`
	Mode          string `json:"mode"`
	Purpose       string `json:"purpose"`
	TTL           int    `json:"ttl"`
	Target        string `json:"target"`
	Requester     string `json:"requester"`
	Delivery      string `json:"delivery"`
	State         string `json:"state"`
	SealPublicKey string `json:"seal_public_key"`
	PublicKey     string `json:"public_key"`
	SSHUser       string `json:"ssh_user"`
	CertTTL       int    `json:"cert_ttl"`
	// Field 是请求方要的栏（password / note）；空 = 请求方没指定，批准端自己定。
	Field      string                `json:"field"`
	Items      []protocol.BundleItem `json:"items,omitempty"`
	LeaseTTL   int                   `json:"lease_ttl"`
	ExpiresAt  string                `json:"expires_at"`
	ReceivedAt string                `json:"received_at"`
	DeviceID   string                `json:"device_id"`
	DeviceName string                `json:"device_name"`
	// LeaseMode 为 "revocable" 时，批准端可授 2-of-2 可吊销租约（最长 30 天，仅不落盘）。
	LeaseMode string `json:"lease_mode"`
	// PutPayload/RequestKey 仅 mode=put 使用：密文与客户端幂等键绑定，Broker 只转发。
	PutPayload string `json:"put_payload"`
	RequestKey string `json:"request_key"`
	// CommandDisplay 是 MCP exec 声明的完整命令展示文本，卡片须原样展示。
	CommandDisplay string `json:"command_display,omitempty"`
}

func (c *brokerClient) pending() ([]pendingView, error) {
	var list []pendingView
	_, err := c.call(http.MethodGet, "/v1/device/pending", nil, &list)
	return list, err
}

// decisionPath 拒绝空的或带路径分隔符的 requestID，其余一律转义，防止拼出别的网关路径。
func decisionPath(requestID string) (string, error) {
	if strings.TrimSpace(requestID) == "" || strings.ContainsAny(requestID, "/\\") {
		return "", errors.New("请求编号不合法")
	}
	return "/v1/decision/" + url.PathEscape(requestID), nil
}

func (c *brokerClient) decide(requestID, decision, payload string) error {
	path, err := decisionPath(requestID)
	if err != nil {
		return err
	}
	body := map[string]string{"decision": decision}
	if payload != "" {
		body["payload"] = payload
	}
	_, err = c.call(http.MethodPost, path, body, nil)
	return err
}

// decideWithLeases 批准并随决定下发 lease_grants（仅 approver 令牌、仅不落盘请求，网关会再校验一遍）。
func (c *brokerClient) decideWithLeases(requestID, payload string, grants []protocol.LeaseGrant) error {
	path, err := decisionPath(requestID)
	if err != nil {
		return err
	}
	if err := protocol.ValidateLeaseGrants(grants); err != nil {
		return errors.New("租约授权不合法")
	}
	body := protocol.Decision{Decision: "approve", Payload: payload, LeaseGrants: grants}
	_, err = c.call(http.MethodPost, path, body, nil)
	return err
}

// decidePutReceipt 提交 mode=put 的密封入库回执。decision_kind 是能力声明，
// 防止不理解 put 的旧批准端把读取密文误当写入回执。
func (c *brokerClient) decidePutReceipt(requestID, payload string) error {
	path, err := decisionPath(requestID)
	if err != nil {
		return err
	}
	body := protocol.Decision{Decision: "approve", DecisionKind: protocol.DecisionKindPutReceipt, Payload: payload}
	status, err := c.call(http.MethodPost, path, body, nil)
	if err != nil && (status == http.StatusBadRequest || status == http.StatusForbidden || status == http.StatusNotFound || status == http.StatusConflict || status == http.StatusGone || status == http.StatusUnprocessableEntity) {
		return fmt.Errorf("%w: broker status %d", errPutReceiptRejected, status)
	}
	return err
}

// reportVaultWrite 上报新增入库的元数据审计；绝不携带值、filename 或内容。
func (c *brokerClient) reportVaultWrite(req protocol.VaultWriteAuditRequest) error {
	if err := req.Validate(); err != nil {
		return errors.New("入库审计元数据不合法")
	}
	_, err := c.call(http.MethodPost, "/v1/audit/vault-write", req, nil)
	return err
}

func (c *brokerClient) intakeKey() (protocol.IntakeKeyResponse, int, error) {
	var out protocol.IntakeKeyResponse
	status, err := c.call(http.MethodGet, "/v1/vault/intake-key", nil, &out)
	return out, status, err
}

func (c *brokerClient) putIntakeKey(intakePub string, replace bool) error {
	body := protocol.IntakeKeyPut{IntakePub: intakePub, Replace: replace}
	_, err := c.call(http.MethodPut, "/v1/vault/intake-key", body, nil)
	return err
}

// ---------- 可吊销租约与落盘审计 ----------

var errLeaseAPIUnsupported = errors.New("网关版本过旧，暂不支持租约与落盘记录")

func (c *brokerClient) leases(deviceID string) ([]protocol.LeaseView, error) {
	path := "/v1/leases"
	if id := strings.TrimSpace(deviceID); id != "" {
		path += "?device_id=" + url.QueryEscape(id)
	}
	var out protocol.LeaseListResponse
	status, err := c.call(http.MethodGet, path, nil, &out)
	if status == http.StatusNotFound {
		return nil, errLeaseAPIUnsupported
	}
	if out.Leases == nil {
		out.Leases = []protocol.LeaseView{}
	}
	return out.Leases, err
}

// revokeLease 吊销选中的租约。选择器先 trim；全空时拒绝，绝不把空请求发给网关。
func (c *brokerClient) revokeLease(req protocol.LeaseRevokeRequest) (int, error) {
	req.ID = strings.TrimSpace(req.ID)
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	req.VaultItemID = strings.TrimSpace(req.VaultItemID)
	if req.ID == "" && req.DeviceID == "" && req.VaultItemID == "" && !req.All {
		return 0, errors.New("没有选中要吊销的租约")
	}
	if req.ID != "" && !protocol.IsValidLeaseID(req.ID) {
		return 0, errors.New("租约编号格式不对")
	}
	var out protocol.LeaseRevokeResponse
	status, err := c.call(http.MethodPost, "/v1/leases/revoke", req, &out)
	if status == http.StatusNotFound {
		return 0, errLeaseAPIUnsupported
	}
	return out.Revoked, err
}

func (c *brokerClient) diskWriteEvents() ([]protocol.DiskWriteEvent, error) {
	var out protocol.DiskWriteEventListResponse
	status, err := c.call(http.MethodGet, "/v1/device/disk-write-events", nil, &out)
	if status == http.StatusNotFound {
		return nil, errLeaseAPIUnsupported
	}
	if out.Events == nil {
		out.Events = []protocol.DiskWriteEvent{}
	}
	return out.Events, err
}

// ---------- vault 同步 ----------

// vaultPayload.Rev 为 0 表示网关没报版本号（旧网关）：此时不发 since_rev/expected_rev，
// 因为旧网关的 JSON 解码拒绝未知字段。
type vaultPayload struct {
	Blob      string `json:"blob"`
	Wrap      string `json:"wrap"`
	UpdatedAt string `json:"updated_at"`
	Rev       int64  `json:"rev"`
}

type vaultFetchState int

const (
	vaultMissing vaultFetchState = iota
	vaultUnchanged
	vaultFetched
)

var errVaultConflict = errors.New("库已被其它设备改过")

func decodeVaultReply(reply brokerReply) (vaultPayload, error) {
	var out vaultPayload
	if len(reply.body) > 0 {
		if err := json.Unmarshal(reply.body, &out); err != nil {
			return vaultPayload{}, errors.New("网关返回了无效响应")
		}
	}
	if out.Rev == 0 {
		out.Rev, _ = strconv.ParseInt(strings.TrimSpace(reply.header.Get("X-Vault-Rev")), 10, 64)
	}
	return out, nil
}

// vaultFetch 拉整库密文。sinceRev>0 时带 since_rev，新网关可回 304 表示没变。
func (c *brokerClient) vaultFetch(sinceRev int64) (vaultPayload, vaultFetchState, error) {
	path := "/v1/vault"
	if sinceRev > 0 {
		path += "?since_rev=" + strconv.FormatInt(sinceRev, 10)
	}
	reply, err := c.do(http.MethodGet, path, nil)
	switch {
	case reply.status == http.StatusNotModified:
		return vaultPayload{}, vaultUnchanged, nil
	case reply.status == http.StatusNotFound:
		return vaultPayload{}, vaultMissing, nil
	case err != nil:
		return vaultPayload{}, vaultMissing, err
	}
	out, err := decodeVaultReply(reply)
	if err != nil || out.Blob == "" {
		return vaultPayload{}, vaultMissing, errors.New("网关返回了无效响应")
	}
	return out, vaultFetched, nil
}

// vaultPut 上传整库密文；expectedRev>0 时带 expected_rev 乐观锁，冲突返回 errVaultConflict。
func (c *brokerClient) vaultPut(blob, wrap string, expectedRev int64) (vaultPayload, error) {
	body := map[string]any{"blob": blob, "wrap": wrap}
	if expectedRev > 0 {
		body["expected_rev"] = expectedRev
	}
	reply, err := c.do(http.MethodPost, "/v1/vault", body)
	if reply.status == http.StatusConflict {
		return vaultPayload{}, errVaultConflict
	}
	if err != nil {
		return vaultPayload{}, err
	}
	out, err := decodeVaultReply(reply)
	if err != nil {
		return vaultPayload{}, err
	}
	return vaultPayload{Blob: blob, Wrap: wrap, UpdatedAt: out.UpdatedAt, Rev: out.Rev}, nil
}

// ---------- 设备管理 ----------

type deviceMeta struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	LastUsed  string `json:"last_used_at"`
	Current   bool   `json:"current"`
}

func (c *brokerClient) devices() ([]deviceMeta, error) {
	var out struct {
		Devices []deviceMeta `json:"devices"`
	}
	_, err := c.call(http.MethodGet, "/v1/device/devices", nil, &out)
	return out.Devices, err
}

func (c *brokerClient) revokeDevice(id string) error {
	_, err := c.call(http.MethodPost, "/v1/device/revoke", map[string]string{"id": id}, nil)
	return err
}

func (c *brokerClient) pairCode(role string) (string, error) {
	var out struct {
		Code string `json:"code"`
	}
	if _, err := c.call(http.MethodPost, "/v1/device/pair-code", map[string]string{"role": role}, &out); err != nil {
		return "", err
	}
	if out.Code == "" {
		return "", errors.New("网关没有返回配对码")
	}
	return out.Code, nil
}

func (c *brokerClient) renameDevice(id, name string) error {
	_, err := c.call(http.MethodPost, "/v1/device/rename", map[string]string{"id": id, "name": name}, nil)
	return err
}

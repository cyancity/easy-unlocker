package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// PutInput is the safe metadata for one vault write. Value is sensitive: callers
// pass it only in memory, never through argv, logs, stdout, or a temp file.
type PutInput struct {
	Item          string
	Aliases       []string
	Category      string
	Field         string
	Value         string
	Filename      string
	ContentType   string
	OnConflict    string
	Origin        string
	Purpose       string
	Requester     string
	TTL           int
	LeaseTTL      int
	LeaseScopeDir string
	// ExpectIntakeFingerprint optionally pins down the first fetched intake key before use.
	// NormalizeIntakeFingerprint canonicalizes it as "000 000".
	ExpectIntakeFingerprint string
}

// PutResult contains only non-secret metadata about the completed write.
type PutResult struct {
	Action            string
	RequestID         string
	VaultRev          int64
	LeaseID           string
	LeaseTTL          int
	LeaseSaved        bool
	LeaseWarning      string
	IntakeFingerprint string
}

type intakePinInfo struct {
	PublicKey   string
	Fingerprint string
}

// NormalizeIntakeFingerprint accepts the six digits with or without the display space
// and returns the canonical "000 000" form used on approval devices.
func NormalizeIntakeFingerprint(raw string) (string, error) {
	compact := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if len(compact) != 6 {
		return "", errors.New("intake 指纹必须是 6 位数字（格式 000 000）")
	}
	for _, r := range compact {
		if r < '0' || r > '9' {
			return "", errors.New("intake 指纹必须是 6 位数字（格式 000 000）")
		}
	}
	return compact[:3] + " " + compact[3:], nil
}

func intakeFingerprintInfo(publicKey, expected string) (intakePinInfo, error) {
	fp, err := protocol.IntakePublicKeyFingerprint(publicKey)
	if err != nil {
		return intakePinInfo{}, err
	}
	if expected != "" && fp != expected {
		return intakePinInfo{}, fmt.Errorf("vault intake 公钥指纹 %s 与期望的 %s 不一致；已拒绝发送写入内容", fp, expected)
	}
	return intakePinInfo{PublicKey: publicKey, Fingerprint: fp}, nil
}

func intakePinMismatchError(pinnedPub, fetchedPub, pinPath string) error {
	oldFP, oldErr := protocol.IntakePublicKeyFingerprint(pinnedPub)
	newFP, newErr := protocol.IntakePublicKeyFingerprint(fetchedPub)
	if oldErr == nil && newErr == nil {
		return fmt.Errorf("%w（本机 pin 指纹 %s，Broker 返回 %s）；如已在批准端人工核对确认轮换，可删除 %s 后重新 pin", ErrIntakePinMismatch, oldFP, newFP, pinPath)
	}
	return ErrIntakePinMismatch
}

// acquireIntakePin loads the local pin, or fetches the public key once and pins it.
// Later changes for the same broker/device scope are fail-closed in SaveIntakePin.
func acquireIntakePin(ctx context.Context, client Client, pinPath, scope, expectedFingerprint string) (intakePinInfo, error) {
	if strings.TrimSpace(expectedFingerprint) != "" {
		normalized, err := NormalizeIntakeFingerprint(expectedFingerprint)
		if err != nil {
			return intakePinInfo{}, err
		}
		expectedFingerprint = normalized
	}
	pin, err := FindIntakePin(pinPath, scope)
	if err == nil {
		info, fpErr := intakeFingerprintInfo(pin.IntakePub, expectedFingerprint)
		if fpErr != nil {
			return intakePinInfo{}, fpErr
		}
		fetched, fetchErr := client.FetchIntakeKey(ctx)
		if fetchErr != nil {
			return intakePinInfo{}, fetchErr
		}
		if fetched.IntakePub != pin.IntakePub {
			return intakePinInfo{}, intakePinMismatchError(pin.IntakePub, fetched.IntakePub, pinPath)
		}
		return info, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return intakePinInfo{}, err
	}

	fetched, err := client.FetchIntakeKey(ctx)
	if err != nil {
		return intakePinInfo{}, err
	}
	info, err := intakeFingerprintInfo(fetched.IntakePub, expectedFingerprint)
	if err != nil {
		return intakePinInfo{}, err
	}
	if err := SaveIntakePin(pinPath, scope, fetched.IntakePub); err != nil {
		if errors.Is(err, ErrIntakePinMismatch) {
			if existing, findErr := FindIntakePin(pinPath, scope); findErr == nil {
				return intakePinInfo{}, intakePinMismatchError(existing.IntakePub, fetched.IntakePub, pinPath)
			}
		}
		return intakePinInfo{}, err
	}
	return info, nil
}

// SubmitPut seals one credential to the tenant intake key, submits mode=put with
// the existing idempotent long-poll machinery, opens the metadata-only receipt,
// and optionally stores the just-written value as a local 2-of-2 lease.
func SubmitPut(ctx context.Context, settings Settings, configPath string, input PutInput) (PutResult, error) {
	if strings.TrimSpace(settings.BrokerURL) == "" || strings.TrimSpace(settings.PairingToken) == "" {
		return PutResult{}, errors.New("Broker 地址和设备令牌都是必需的")
	}
	if input.TTL <= 0 {
		input.TTL = 300
	}
	if input.Origin == "" {
		input.Origin = "agent-put"
	}
	if input.Category == "" {
		input.Category = string(dotenv.SuggestGroup(strings.ReplaceAll(input.Item, "-", "_")))
	}
	if input.Field == "" {
		input.Field = protocol.FieldPassword
	}
	if input.OnConflict == "" {
		input.OnConflict = protocol.PutConflictFail
	}
	payload := protocol.PutPayload{
		Version: protocol.PutPayloadVersion, Kind: protocol.PutPayloadKind,
		Item: input.Item, Aliases: append([]string(nil), input.Aliases...), Category: input.Category,
		Field: input.Field, Value: input.Value, Filename: input.Filename, ContentType: input.ContentType,
		OnConflict: input.OnConflict, Origin: input.Origin,
	}
	plainPayload, err := protocol.EncodePutPayload(payload)
	if err != nil {
		return PutResult{}, fmt.Errorf("写入内容不符合 put 协议：%w", err)
	}
	defer ClearBytes(plainPayload)

	client := Client{BrokerURL: settings.BrokerURL, PairingToken: settings.PairingToken, NoProxy: settings.NoProxy}
	pinPath := IntakePinPath(configPath)
	scope := LeaseScopeID(settings.BrokerURL, settings.PairingToken)
	pin, err := acquireIntakePin(ctx, client, pinPath, scope, input.ExpectIntakeFingerprint)
	if err != nil {
		return PutResult{}, err
	}
	intakePub, err := boxpayload.ParsePublic(pin.PublicKey)
	if err != nil {
		return PutResult{}, errors.New("本机 intake pin 无法解析")
	}
	requestKey, err := newRequestKey()
	if err != nil {
		return PutResult{}, errors.New("无法创建请求键")
	}
	sealedPut, err := boxpayload.Seal(intakePub, protocol.PutBinding(requestKey), plainPayload)
	if err != nil {
		return PutResult{}, errors.New("无法密封写入内容")
	}
	if len(sealedPut) > protocol.MaxPutPayloadEnvelopeBytes {
		return PutResult{}, fmt.Errorf("密封后的写入信封超过 %d 字节上限（JSON 转义会膨胀；请减小 value）", protocol.MaxPutPayloadEnvelopeBytes)
	}

	receiptKey, err := boxpayload.Generate()
	if err != nil {
		return PutResult{}, errors.New("无法创建回执传输密钥")
	}
	defer receiptKey.Clear()
	req := protocol.Request{
		Item: payload.Item, Mode: protocol.ModePut, Purpose: input.Purpose, TTL: input.TTL,
		Requester: input.Requester, Delivery: protocol.DeliveryEphemeral,
		SealPublicKey: receiptKey.PublicBase64(), PutPayload: sealedPut, RequestKey: requestKey,
	}
	if input.LeaseTTL > 0 {
		req.LeaseTTL = input.LeaseTTL
		req.LeaseMode = protocol.LeaseModeRevocable
	}
	if err := req.Validate(3600); err != nil {
		return PutResult{}, fmt.Errorf("put 请求不符合协议：%w", err)
	}
	fmt.Fprintf(os.Stderr, "easyGet: vault intake 公钥指纹 %s（已在本机 pin）；高保证场景请在批准端核对\n", pin.Fingerprint)
	response, err := client.Request(ctx, req)
	if err != nil {
		return PutResult{}, err
	}
	result := PutResult{RequestID: response.RequestID, IntakeFingerprint: pin.Fingerprint}
	switch response.Status {
	case protocol.StatusDenied:
		return result, errors.New("request denied")
	case protocol.StatusExpired:
		return result, errors.New("request expired")
	case protocol.StatusApproved:
	default:
		return result, fmt.Errorf("凭据写入失败（%s: %s）", response.Status, response.Message)
	}

	receiptRaw, err := OpenBoxPayload(response, receiptKey)
	if err != nil {
		return result, errors.New("写入回执校验失败")
	}
	defer ClearBytes(receiptRaw)
	receipt, err := protocol.DecodePutReceipt(receiptRaw)
	if err != nil {
		return result, errors.New("写入回执不是有效的 put receipt")
	}
	if receipt.Item != payload.Item || receipt.Field != payload.Field {
		return result, errors.New("写入回执的条目或字段与请求不一致")
	}
	validAction := receipt.Action == protocol.PutActionAdded ||
		(payload.OnConflict == protocol.PutConflictSkip && receipt.Action == protocol.PutActionSkipped) ||
		(payload.OnConflict == protocol.PutConflictOverwrite && receipt.Action == protocol.PutActionUpdated)
	if !validAction {
		return result, fmt.Errorf("写入回执动作 %s 违反 on_conflict=%s", receipt.Action, payload.OnConflict)
	}
	if receipt.LeaseID != "" && (input.LeaseTTL == 0 || receipt.LeaseTTL > input.LeaseTTL) {
		return result, errors.New("写入回执的租约超出本次请求范围")
	}
	result.Action = receipt.Action
	result.VaultRev = receipt.VaultRev
	result.LeaseID = receipt.LeaseID
	result.LeaseTTL = receipt.LeaseTTL

	if input.LeaseTTL > 0 && (receipt.Action == protocol.PutActionAdded || receipt.Action == protocol.PutActionUpdated) {
		result.LeaseSaved, result.LeaseWarning = savePutLease(settings, configPath, input, payload, response, receipt)
	}
	return result, nil
}

func savePutLease(settings Settings, configPath string, input PutInput, payload protocol.PutPayload, response protocol.Response, receipt protocol.PutReceipt) (bool, string) {
	if receipt.LeaseID == "" || receipt.LeaseTTL == 0 {
		return false, "批准端没有签发本机租约"
	}
	var issued protocol.LeaseIssued
	found := false
	for _, candidate := range response.Leases {
		if candidate.ID == receipt.LeaseID {
			issued = candidate
			found = true
			break
		}
	}
	if !found {
		return false, "Broker 响应缺少匹配租约密钥片"
	}
	exp, err := ValidateIssuedLease(issued, payload.Item, payload.Field, receipt.LeaseTTL, time.Now().UTC())
	if err != nil {
		return false, "租约校验失败"
	}
	secretBytes := []byte(payload.Value)
	err = NewLeaseStore(configPath).Put(RevocableLeasePutInput{
		Delivery:       protocol.DeliveryEphemeral,
		BrokerScope:    LeaseScopeID(settings.BrokerURL, settings.PairingToken),
		LeaseID:        issued.ID,
		Item:           payload.Item,
		RequestedField: payload.Field,
		Field:          payload.Field,
		ScopeDir:       input.LeaseScopeDir,
		BrokerShare:    issued.BrokerShare,
		ExpiresAt:      exp,
		Secret:         secretBytes,
	})
	ClearBytes(secretBytes)
	if err != nil {
		return false, fmt.Sprintf("写入本机租约失败（%v）", err)
	}
	return true, ""
}

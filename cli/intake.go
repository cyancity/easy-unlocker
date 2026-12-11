package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const intakePinVersion = 1

var ErrIntakePinMismatch = errors.New("本机已钉住不同的 vault intake 公钥，已拒绝自动换 pin")

// IntakePinPath keeps the tenant write-intake key pin next to the user config.
// The pinned value is a public key, but the file is still written 0600 so local
// tampering stays inside the same threat boundary as pairing_token and leases.enc.
func IntakePinPath(configPath string) string {
	resolved := DefaultConfigPath(configPath)
	if resolved == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(resolved), "intake.json")
}

type intakePinFile struct {
	Version int         `json:"v"`
	Pins    []IntakePin `json:"pins"`
}

// IntakePin is one broker/device-scope pin. Scope is LeaseScopeID(broker, token),
// so switching broker or re-pairing another tenant cannot accidentally reuse a key.
type IntakePin struct {
	Scope     string `json:"scope"`
	IntakePub string `json:"intake_pub"`
	PinnedAt  string `json:"pinned_at"`
}

func loadIntakePins(path string) (intakePinFile, error) {
	var out intakePinFile
	if strings.TrimSpace(path) == "" {
		return out, errors.New("intake pin path is empty")
	}
	raw, err := readPrivateNoFollow(path)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Version != intakePinVersion {
		return out, errors.New("intake pin file is invalid")
	}
	for _, pin := range out.Pins {
		if pin.Scope == "" || protocol.ValidateIntakePublicKey(pin.IntakePub) != nil {
			return out, errors.New("intake pin file is invalid")
		}
	}
	return out, nil
}

func writeIntakePins(path string, file intakePinFile) error {
	encoded, err := json.Marshal(file)
	if err != nil {
		return errors.New("cannot encode intake pin file")
	}
	return writePrivateAtomic(path, encoded)
}

// FindIntakePin returns the pinned key for scope. os.ErrNotExist means no pin yet.
func FindIntakePin(path, scope string) (IntakePin, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return IntakePin{}, errors.New("intake pin scope is empty")
	}
	file, err := loadIntakePins(path)
	if err != nil {
		return IntakePin{}, err
	}
	for _, pin := range file.Pins {
		if pin.Scope == scope {
			return pin, nil
		}
	}
	return IntakePin{}, os.ErrNotExist
}

// SaveIntakePin records a first-pin or verifies an existing pin. A different key
// for the same scope is always fail-closed; recovery means explicit user reset,
// never silent replacement by a broker response.
func SaveIntakePin(path, scope, intakePub string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("intake pin path is empty")
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return errors.New("intake pin scope is empty")
	}
	if err := protocol.ValidateIntakePublicKey(intakePub); err != nil {
		return err
	}
	unlock, err := lockLeaseStore(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("cannot lock intake pin file: %w", err)
	}
	defer unlock()
	file, err := loadIntakePins(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if file.Version == 0 {
		file.Version = intakePinVersion
	}
	for i := range file.Pins {
		if file.Pins[i].Scope == scope {
			if file.Pins[i].IntakePub != intakePub {
				return ErrIntakePinMismatch
			}
			return nil
		}
	}
	file.Pins = append(file.Pins, IntakePin{Scope: scope, IntakePub: intakePub, PinnedAt: time.Now().UTC().Format(time.RFC3339)})
	return writeIntakePins(path, file)
}

// PinIntakeKeyFromGrant is called after a pairing ceremony. It is safe for that
// key to be absent on old brokers/approvers; the first put will fetch and pin it.
func PinIntakeKeyFromGrant(configPath, brokerURL, deviceToken, intakePub string) error {
	if strings.TrimSpace(intakePub) == "" {
		return nil
	}
	scope := LeaseScopeID(brokerURL, deviceToken)
	return SaveIntakePin(IntakePinPath(configPath), scope, intakePub)
}

// FetchIntakeKey reads the tenant write-intake public key. Any paired device in
// the tenant may read it; the response is still validated before use or pinning.
func (c Client) FetchIntakeKey(ctx context.Context) (protocol.IntakeKeyResponse, error) {
	if strings.TrimSpace(c.BrokerURL) == "" || c.PairingToken == "" {
		return protocol.IntakeKeyResponse{}, errors.New("Broker 地址和设备令牌都是必需的")
	}
	if err := CheckBrokerURL(c.BrokerURL); err != nil {
		return protocol.IntakeKeyResponse{}, err
	}
	endpoint := strings.TrimRight(c.BrokerURL, "/") + "/v1/vault/intake-key"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return protocol.IntakeKeyResponse{}, errors.New("无法创建 intake key 请求")
	}
	req.Header.Set("Authorization", "Bearer "+c.PairingToken)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return protocol.IntakeKeyResponse{}, fmt.Errorf("Broker 不可达: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return protocol.IntakeKeyResponse{}, errors.New("无法读取 intake key 响应")
	}
	if resp.StatusCode == http.StatusNotFound {
		return protocol.IntakeKeyResponse{}, errors.New("Broker 不支持或批准端还没有注册 vault intake key；请先升级 Broker/手机/桌面批准端，并解锁批准端一次")
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return protocol.IntakeKeyResponse{}, errors.New("设备令牌无效或已被撤销（401）")
	}
	if resp.StatusCode != http.StatusOK {
		return protocol.IntakeKeyResponse{}, fmt.Errorf("Broker 查询 intake key 失败（HTTP %d）", resp.StatusCode)
	}
	var out protocol.IntakeKeyResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return protocol.IntakeKeyResponse{}, errors.New("Broker 返回了无效 intake key")
	}
	if err := protocol.ValidateIntakePublicKey(out.IntakePub); err != nil {
		return protocol.IntakeKeyResponse{}, errors.New("Broker 返回了无效 intake key")
	}
	return out, nil
}

// Package vaultfile opens and re-seals vault.eu1 blobs, byte-compatible with the
// Android VaultCrypto.kt and PasswordWrap.kt formats:
//
//	vault key = argon2id(recovery16B, salt, ops, memKiB, p=1) → AES-256-GCM(AAD "easy-unlocker-vault")
//	wrap key  = argon2id(password,    salt, ops, memKiB, p=1) → AES-256-GCM(AAD "easy-unlocker-password-wrap")
package vaultfile

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"golang.org/x/crypto/argon2"
)

var (
	vaultAAD = []byte("easy-unlocker-vault")
	wrapAAD  = []byte("easy-unlocker-password-wrap")
)

const (
	defaultOps    = 3
	defaultMemKiB = 64 * 1024
	maxMemKiB     = 256 * 1024
	maxOps        = 16
)

type wrapFile struct {
	Salt   string `json:"salt"`
	IV     string `json:"iv"`
	CT     string `json:"ct"`
	Ops    int    `json:"ops"`
	MemKiB int    `json:"memKiB"`
}

func kdfParams(ops, memKiB int) (uint32, uint32, error) {
	if ops <= 0 {
		ops = defaultOps
	}
	if memKiB <= 0 {
		memKiB = defaultMemKiB
	}
	if ops > maxOps || memKiB > maxMemKiB {
		return 0, 0, errors.New("密码包裹的 KDF 参数超出允许范围")
	}
	return uint32(ops), uint32(memKiB), nil
}

func b64d(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("密钥长度不对")
	}
	return cipher.NewGCM(block)
}

// UnwrapKey derives the vault key from password.wrap and the unlock password.
// The caller clears both the password and the returned key.
func UnwrapKey(wrapJSON string, password []byte) ([]byte, error) {
	var wf wrapFile
	if err := json.Unmarshal([]byte(wrapJSON), &wf); err != nil {
		return nil, errors.New("密码包裹格式不对")
	}
	salt, errSalt := b64d(wf.Salt)
	iv, errIV := b64d(wf.IV)
	ct, errCT := b64d(wf.CT)
	if errSalt != nil || errIV != nil || errCT != nil {
		return nil, errors.New("密码包裹无法解析")
	}
	ops, mem, err := kdfParams(wf.Ops, wf.MemKiB)
	if err != nil {
		return nil, err
	}
	derived := argon2.IDKey(password, salt, ops, mem, 1, 32)
	defer clear(derived)
	aead, err := gcm(derived)
	if err != nil || len(iv) != aead.NonceSize() {
		return nil, errors.New("密码包裹无法解析")
	}
	key, err := aead.Open(nil, iv, ct, wrapAAD)
	if err != nil {
		return nil, errors.New("解锁密码不对")
	}
	return key, nil
}

// Sealed is a parsed vault.eu1 blob. Fields other than nonce and ciphertext are
// kept verbatim so a re-sealed blob only differs in those two.
type Sealed struct {
	fields map[string]json.RawMessage
}

func ParseSealed(blob string) (Sealed, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(blob), &fields); err != nil || fields == nil {
		return Sealed{}, errors.New("vault 密文格式不对")
	}
	return Sealed{fields: fields}, nil
}

func (s Sealed) field(name string) ([]byte, error) {
	var text string
	if err := json.Unmarshal(s.fields[name], &text); err != nil {
		return nil, errors.New("vault 密文无法解析")
	}
	return b64d(text)
}

// Open decrypts the plaintext JSON. The caller clears the result.
func (s Sealed) Open(key []byte) ([]byte, error) {
	nonce, err := s.field("nonce")
	if err != nil {
		return nil, err
	}
	ct, err := s.field("ciphertext")
	if err != nil {
		return nil, err
	}
	aead, err := gcm(key)
	if err != nil || len(nonce) != aead.NonceSize() {
		return nil, errors.New("vault 密文无法解析")
	}
	plain, err := aead.Open(nil, nonce, ct, vaultAAD)
	if err != nil {
		return nil, errors.New("密钥不对，无法解开 vault")
	}
	return plain, nil
}

// Seal encrypts plaintext under key with a fresh nonce and returns the new blob.
func (s Sealed) Seal(key, plaintext []byte) (string, error) {
	aead, err := gcm(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", errors.New("无法生成随机数")
	}
	ct := aead.Seal(nil, nonce, plaintext, vaultAAD)
	out := make(map[string]json.RawMessage, len(s.fields)+2)
	for k, v := range s.fields {
		out[k] = v
	}
	out["nonce"], _ = json.Marshal(base64.StdEncoding.EncodeToString(nonce))
	out["ciphertext"], _ = json.Marshal(base64.StdEncoding.EncodeToString(ct))
	raw, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

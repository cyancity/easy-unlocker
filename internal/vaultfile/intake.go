package vaultfile

import (
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"
)

var intakeKeySalt = []byte("easy-unlocker/v1/intake-x25519/")

// DeriveIntakeKey derives the tenant-scoped X25519 write-intake key pair from the
// unlocked vault key. Every approver derives the same pair locally, so requester
// machines can seal new credentials without ever holding vault_key or an approver token.
// The caller clears the returned private key with KeyPair.Clear when done.
func DeriveIntakeKey(vaultKey []byte, vaultID string) (boxpayload.KeyPair, error) {
	var pair boxpayload.KeyPair
	if len(vaultKey) != 32 {
		return pair, errors.New("vault key must be 32 bytes")
	}
	vaultID = strings.TrimSpace(vaultID)
	if vaultID == "" || len(vaultID) > 128 {
		return pair, errors.New("vault_id is invalid")
	}
	if !utf8.ValidString(vaultID) {
		return pair, errors.New("vault_id is invalid")
	}
	for _, r := range vaultID {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return pair, errors.New("vault_id is invalid")
		}
	}
	reader := hkdf.New(sha256.New, vaultKey, intakeKeySalt, []byte(vaultID))
	if _, err := io.ReadFull(reader, pair.Private[:]); err != nil {
		return pair, errors.New("cannot derive intake private key")
	}
	pub, err := curve25519.X25519(pair.Private[:], curve25519.Basepoint)
	if err != nil {
		pair.Clear()
		return pair, errors.New("cannot derive intake public key")
	}
	copy(pair.Public[:], pub)
	return pair, nil
}

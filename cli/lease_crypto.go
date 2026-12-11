package cli

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
	"golang.org/x/crypto/hkdf"
)

const (
	leaseShareBytes        = 32
	leaseNonceBytes        = 12
	leaseClockSkewGraceSec = 120
)

var leaseDEKSalt = []byte("easy-unlocker/v3/lease-dek/")

// ValidateIssuedLease checks that Broker's LeaseIssued entry matches the approver-signed
// BundlePayloadItem and does not extend expiry past bundleTTL + clock skew grace.
func ValidateIssuedLease(issued protocol.LeaseIssued, wantItem, bundleField string, bundleTTL int, now time.Time) (time.Time, error) {
	if !protocol.IsValidLeaseID(issued.ID) {
		return time.Time{}, errors.New("invalid issued lease id")
	}
	if issued.Item != wantItem {
		return time.Time{}, errors.New("issued lease item mismatch")
	}
	if bundleField != "" && issued.Field != "" && bundleField != issued.Field {
		return time.Time{}, errors.New("issued lease field mismatch")
	}
	if bundleTTL < 1 || bundleTTL > protocol.MaxRevocableLeaseTTLSeconds {
		return time.Time{}, errors.New("issued lease ttl out of range")
	}
	exp, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(issued.ExpiresAt))
	if err != nil {
		return time.Time{}, errors.New("invalid issued lease expires_at")
	}
	exp = exp.UTC().Truncate(time.Second)
	if !exp.After(now.UTC()) {
		return time.Time{}, errors.New("issued lease already expired")
	}
	maxExp := now.UTC().Add(time.Duration(bundleTTL+leaseClockSkewGraceSec) * time.Second)
	if exp.After(maxExp) {
		return time.Time{}, errors.New("issued lease expires_at exceeds approved ttl")
	}
	shareBytes, err := decodeShare(issued.BrokerShare)
	if err != nil {
		return time.Time{}, err
	}
	ClearBytes(shareBytes)
	return exp, nil
}

func buildLeaseAAD(rec RevocableLeaseRecord, expiresUnix int64) []byte {
	var b strings.Builder
	b.WriteString("eu-lease/v3|")
	for _, f := range []string{
		rec.ID,
		rec.BrokerScope,
		rec.Item,
		rec.RequestedField,
		rec.Field,
		rec.Mode,
		rec.ScopeDir,
		rec.ExpiresAt,
		strconv.FormatInt(expiresUnix, 10),
	} {
		b.WriteString(strconv.Itoa(len(f)))
		b.WriteByte(':')
		b.WriteString(f)
		b.WriteByte('|')
	}
	return []byte(b.String())
}

func deriveLeaseDEK(localShare, brokerShare, aad []byte) ([]byte, error) {
	if len(localShare) != leaseShareBytes || len(brokerShare) != leaseShareBytes {
		return nil, errors.New("invalid lease share length")
	}
	ikm := make([]byte, leaseShareBytes*2)
	copy(ikm[:leaseShareBytes], localShare)
	copy(ikm[leaseShareBytes:], brokerShare)
	defer ClearBytes(ikm)

	dek := make([]byte, 32)
	r := hkdf.New(sha256.New, ikm, leaseDEKSalt, aad)
	if _, err := io.ReadFull(r, dek); err != nil {
		ClearBytes(dek)
		return nil, errors.New("hkdf derivation failed")
	}
	return dek, nil
}

func wrapLocalShare(masterKey, localShare []byte, leaseID, brokerScope string) (string, error) {
	aad := []byte("eu-lease-wrap/v3|" + leaseID + "|" + brokerScope)
	return sealGCM(masterKey, aad, localShare)
}

func unwrapLocalShare(masterKey []byte, encoded, leaseID, brokerScope string) ([]byte, error) {
	aad := []byte("eu-lease-wrap/v3|" + leaseID + "|" + brokerScope)
	plain, err := openGCM(masterKey, aad, encoded)
	if err != nil {
		return nil, errors.New("failed to unwrap local lease share")
	}
	if len(plain) != leaseShareBytes {
		ClearBytes(plain)
		return nil, errors.New("invalid unwrapped local share length")
	}
	return plain, nil
}

func sealLeaseSecret(localShare, brokerShare, aad, plaintext []byte) (string, error) {
	dek, err := deriveLeaseDEK(localShare, brokerShare, aad)
	if err != nil {
		return "", err
	}
	defer ClearBytes(dek)
	return sealGCM(dek, aad, plaintext)
}

func openLeaseSecret(localShare, brokerShare, aad []byte, encoded string) ([]byte, error) {
	dek, err := deriveLeaseDEK(localShare, brokerShare, aad)
	if err != nil {
		return nil, err
	}
	defer ClearBytes(dek)
	plain, err := openGCM(dek, aad, encoded)
	if err != nil {
		return nil, errors.New("lease ciphertext authentication failed")
	}
	return plain, nil
}

func sealGCM(key, aad, plaintext []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, leaseNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, aad)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func openGCM(key, aad []byte, encoded string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) < leaseNonceBytes {
		return nil, errors.New("invalid ciphertext encoding")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := raw[:leaseNonceBytes]
	ct := raw[leaseNonceBytes:]
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, err
	}
	return plain, nil
}

func decodeShare(b64 string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) != leaseShareBytes {
		ClearBytes(raw)
		return nil, errors.New("invalid 256-bit lease share")
	}
	return raw, nil
}

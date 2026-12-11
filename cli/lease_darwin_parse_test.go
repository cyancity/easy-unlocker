package cli

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

func TestDarwinKeychainClassificationRegression(t *testing.T) {
	validKey := bytes.Repeat([]byte{0xab}, 32)
	validHex := []byte(hex.EncodeToString(validKey) + "\n")

	t.Run("locked keychain with SecKeychainSearchCopyNext must fail closed", func(t *testing.T) {
		key, found, err := classifyDarwinReadResult(
			36,
			errors.New("exit status 36"),
			nil,
			[]byte("security: SecKeychainSearchCopyNext: User interaction is not allowed.\n"),
		)
		if err == nil || found || key != nil {
			t.Fatalf("locked keychain classified as (key=%v, found=%v, err=%v), want explicit error", key, found, err)
		}
	})

	t.Run("exit 0 with empty stdout and stderr error must fail closed", func(t *testing.T) {
		key, found, err := classifyDarwinReadResult(
			0,
			nil,
			nil,
			[]byte("security: SecKeychainSearchCopyNext: User interaction is not allowed.\n"),
		)
		if err == nil || found || key != nil {
			t.Fatalf("exit 0 empty stdout classified as (key=%v, found=%v, err=%v), want explicit error", key, found, err)
		}
	})

	t.Run("exit 44 not found returns found=false err=nil", func(t *testing.T) {
		key, found, err := classifyDarwinReadResult(
			44,
			errors.New("exit status 44"),
			nil,
			[]byte("security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.\n"),
		)
		if err != nil || found || key != nil {
			t.Fatalf("not found classified as (key=%v, found=%v, err=%v), want (nil, false, nil)", key, found, err)
		}
	})

	t.Run("exit 0 with valid 32-byte hex returns key", func(t *testing.T) {
		key, found, err := classifyDarwinReadResult(0, nil, validHex, nil)
		if err != nil || !found || !bytes.Equal(key, validKey) {
			t.Fatalf("valid key classified as (found=%v, err=%v)", found, err)
		}
		ClearBytes(key)
	})

	t.Run("write exit 0 with non-empty stderr from security -i must fail", func(t *testing.T) {
		err := checkDarwinWriteResult(nil, []byte("security: SecKeychainItemAdd: User interaction is not allowed.\n"))
		if err == nil {
			t.Fatal("checkDarwinWriteResult returned nil when security -i wrote error to stderr")
		}
	})

	t.Run("write exit 0 with empty stderr succeeds", func(t *testing.T) {
		if err := checkDarwinWriteResult(nil, []byte("  \n")); err != nil {
			t.Fatalf("checkDarwinWriteResult failed on empty stderr: %v", err)
		}
	})
}

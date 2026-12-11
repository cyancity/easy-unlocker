//go:build darwin

package cli

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	leaseMasterKeyBytes = 32
	darwinKeyService    = "easy-unlocker-lease-key-v3"
	darwinLeaseKeyFile  = "lease-key.bin"
)

// loadOrCreateLocalMasterKey protects local_master_key in macOS Keychain.
// Reads run `security find-generic-password` directly (no secret in argv, real exit code);
// writes pipe `add-generic-password` to `/usr/bin/security -i` via stdin (zero argv leak),
// fail on any stderr output, and verify by reading back.
// Setting EASYGET_LEASE_KEY_STORAGE=file opts into a 0600 private file for headless SSH.
func loadOrCreateLocalMasterKey(dir string, create bool) ([]byte, error) {
	if err := checkPrivateLeaseDir(dir, create); err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("EASYGET_LEASE_KEY_STORAGE")), "file") {
		return loadOrCreateDarwinKeyFile(dir, create)
	}
	account := darwinKeyAccount(dir)
	key, found, err := readDarwinKeychainKey(account)
	if err != nil {
		return nil, fmt.Errorf("macOS Keychain 不可用或已锁定（%v）：请先解锁钥匙串（security unlock-keychain）或设置 EASYGET_LEASE_KEY_STORAGE=file", err)
	}
	if found {
		return key, nil
	}
	if !create {
		return nil, os.ErrNotExist
	}
	newKey := make([]byte, leaseMasterKeyBytes)
	if _, err := rand.Read(newKey); err != nil {
		ClearBytes(newKey)
		return nil, errors.New("failed to generate local lease key")
	}
	if err := writeDarwinKeychainKey(account, newKey); err != nil {
		ClearBytes(newKey)
		return nil, fmt.Errorf("写入 macOS Keychain 失败（%v）：请先解锁钥匙串或设置 EASYGET_LEASE_KEY_STORAGE=file", err)
	}
	return newKey, nil
}

func darwinKeyAccount(dir string) string {
	clean := filepath.Clean(dir)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	sum := sha256.Sum256([]byte("eu-darwin-key/v3|" + clean))
	return "acct-" + hex.EncodeToString(sum[:16])
}

func readDarwinKeychainKey(account string) ([]byte, bool, error) {
	// Read carries no secret in argv and returns the real security(1) exit code (44 = not found).
	cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", darwinKeyService, "-a", account, "-w")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	defer ClearBytes(stdout.Bytes())

	exitCode := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	return classifyDarwinReadResult(exitCode, err, stdout.Bytes(), stderr.Bytes())
}

func writeDarwinKeychainKey(account string, key []byte) error {
	hexKey := make([]byte, hex.EncodedLen(len(key)))
	hex.Encode(hexKey, key)
	defer ClearBytes(hexKey)

	var script bytes.Buffer
	script.WriteString("add-generic-password -U -s ")
	script.WriteString(darwinKeyService)
	script.WriteString(" -a ")
	script.WriteString(account)
	script.WriteString(" -w ")
	script.Write(hexKey)
	script.WriteByte('\n')
	defer ClearBytes(script.Bytes())

	cmd := exec.Command("/usr/bin/security", "-i")
	cmd.Stdin = bytes.NewReader(script.Bytes())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := checkDarwinWriteResult(cmd.Run(), stderr.Bytes()); err != nil {
		return err
	}
	// Read back to verify Keychain persisted the exact key material.
	verified, found, verr := readDarwinKeychainKey(account)
	if verr != nil || !found {
		ClearBytes(verified)
		return errors.New("keychain store read-back verification failed")
	}
	defer ClearBytes(verified)
	if subtle.ConstantTimeCompare(verified, key) != 1 {
		return errors.New("keychain store read-back mismatch")
	}
	return nil
}

func loadOrCreateDarwinKeyFile(dir string, create bool) ([]byte, error) {
	keyPath := filepath.Join(dir, darwinLeaseKeyFile)
	key, err := readPrivateNoFollow(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, os.ErrNotExist
		}
		key = make([]byte, leaseMasterKeyBytes)
		if _, rerr := rand.Read(key); rerr != nil {
			ClearBytes(key)
			return nil, errors.New("failed to generate local lease key")
		}
		if werr := writePrivateAtomic(keyPath, key); werr != nil {
			ClearBytes(key)
			return nil, werr
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	if len(key) != leaseMasterKeyBytes {
		ClearBytes(key)
		return nil, errors.New("corrupted local lease key length")
	}
	return key, nil
}

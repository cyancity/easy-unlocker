//go:build darwin

package cli

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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

// loadOrCreateLocalMasterKey protects local_master_key in macOS Keychain via
// `/usr/bin/security -i` using stdin pipes so key material never enters argv/ps.
// Setting EASYGET_LEASE_KEY_STORAGE=file opts into a 0600 private file for
// headless SSH sessions where the login keychain is locked.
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
	script := fmt.Sprintf("find-generic-password -s %s -a %s -w\n", darwinKeyService, account)
	cmd := exec.Command("/usr/bin/security", "-i")
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	outBytes := bytes.TrimSpace(stdout.Bytes())
	defer ClearBytes(stdout.Bytes())
	if err != nil {
		errText := stderr.String()
		if strings.Contains(errText, "could not be found") || strings.Contains(errText, "SecKeychainSearchCopyNext") {
			return nil, false, nil
		}
		return nil, false, errors.New("keychain lookup failed")
	}
	if len(outBytes) == 0 {
		return nil, false, nil
	}
	raw := make([]byte, hex.DecodedLen(len(outBytes)))
	n, decErr := hex.Decode(raw, outBytes)
	if decErr != nil || n != leaseMasterKeyBytes {
		ClearBytes(raw)
		return nil, false, errors.New("corrupted keychain lease key")
	}
	return raw[:n], true, nil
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
	if err := cmd.Run(); err != nil {
		return errors.New("keychain store failed")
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

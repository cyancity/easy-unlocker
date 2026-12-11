package cli

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
)

const darwinLeaseMasterKeyBytes = 32

// classifyDarwinReadResult parses the output and exit status of
// `/usr/bin/security find-generic-password -s <svc> -a <acct> -w`.
// Locked keychains, access denials, empty stdout, and any non-44 errors fail closed;
// only explicit item-not-found (exit code 44 / errSecItemNotFound / "could not be found")
// returns (nil, false, nil).
func classifyDarwinReadResult(exitCode int, runErr error, stdout, stderr []byte) ([]byte, bool, error) {
	errLower := strings.ToLower(strings.TrimSpace(string(stderr)))
	if runErr != nil {
		if strings.Contains(errLower, "user interaction is not allowed") ||
			strings.Contains(errLower, "errsecinteractionnotallowed") ||
			strings.Contains(errLower, "errsecauthfailed") ||
			strings.Contains(errLower, "denied") {
			return nil, false, errors.New("keychain locked or access denied")
		}
		if exitCode == 44 ||
			strings.Contains(errLower, "could not be found") ||
			strings.Contains(errLower, "errsecitemnotfound") {
			return nil, false, nil
		}
		return nil, false, errors.New("keychain lookup failed")
	}
	if errLower != "" {
		return nil, false, errors.New("keychain lookup reported stderr error")
	}
	outBytes := bytes.TrimSpace(stdout)
	if len(outBytes) == 0 {
		return nil, false, errors.New("keychain lookup returned empty output")
	}
	raw := make([]byte, hex.DecodedLen(len(outBytes)))
	n, decErr := hex.Decode(raw, outBytes)
	if decErr != nil || n != darwinLeaseMasterKeyBytes {
		ClearBytes(raw)
		return nil, false, errors.New("corrupted keychain lease key")
	}
	return raw[:n], true, nil
}

// checkDarwinWriteResult validates `/usr/bin/security -i` write execution.
// Interactive mode can exit 0 even when `add-generic-password` fails and prints
// to stderr, so any non-empty stderr MUST be treated as a write failure.
func checkDarwinWriteResult(runErr error, stderr []byte) error {
	if runErr != nil {
		return errors.New("keychain store failed")
	}
	if strings.TrimSpace(string(stderr)) != "" {
		return errors.New("keychain store reported stderr error")
	}
	return nil
}

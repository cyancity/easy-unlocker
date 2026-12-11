//go:build linux

package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/hkdf"
)

const (
	leaseMasterKeyBytes = 32
	linuxLeaseKeyFile   = "lease-key.bin"
)

var linuxMachineIDPaths = []string{
	"/etc/machine-id",
	"/var/lib/dbus/machine-id",
}

// loadOrCreateLocalMasterKey loads (or creates when create=true) the 32-byte
// local master key on headless Linux. The persisted random seed is stored in a
// 0600 private file (O_NOFOLLOW) and bound to /etc/machine-id (when readable)
// plus the current UID via HKDF-SHA256.
func loadOrCreateLocalMasterKey(dir string, create bool) ([]byte, error) {
	if err := checkPrivateLeaseDir(dir, create); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, linuxLeaseKeyFile)
	seed, err := readPrivateNoFollow(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, os.ErrNotExist
		}
		seed = make([]byte, leaseMasterKeyBytes)
		if _, rerr := rand.Read(seed); rerr != nil {
			ClearBytes(seed)
			return nil, errors.New("failed to generate local lease key")
		}
		if werr := writePrivateAtomic(keyPath, seed); werr != nil {
			ClearBytes(seed)
			return nil, werr
		}
	} else if err != nil {
		return nil, err
	}
	defer ClearBytes(seed)
	if len(seed) != leaseMasterKeyBytes {
		return nil, errors.New("corrupted local lease key length")
	}

	binding := computeLinuxHostBinding()
	defer ClearBytes(binding)

	out := make([]byte, leaseMasterKeyBytes)
	reader := hkdf.New(sha256.New, seed, binding, []byte("easy-unlocker/v3/local-master-key"))
	if _, err := io.ReadFull(reader, out); err != nil {
		ClearBytes(out)
		return nil, errors.New("failed to derive local master key")
	}
	return out, nil
}

func computeLinuxHostBinding() []byte {
	machineID := ""
	for _, p := range linuxMachineIDPaths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if trimmed := strings.TrimSpace(string(raw)); trimmed != "" {
			machineID = trimmed
			break
		}
	}
	h := sha256.New()
	_, _ = h.Write([]byte("eu-lease-host/v3|"))
	_, _ = h.Write([]byte(machineID))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strconv.Itoa(os.Getuid())))
	return h.Sum(nil)
}

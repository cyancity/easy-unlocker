//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestLinuxLeaseKeyBindsMachineID(t *testing.T) {
	origPaths := linuxMachineIDPaths
	t.Cleanup(func() { linuxMachineIDPaths = origPaths })

	machineIDFile := filepath.Join(t.TempDir(), "machine-id")
	if err := os.WriteFile(machineIDFile, []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linuxMachineIDPaths = []string{machineIDFile}

	dir := testLeaseDir(t)
	store := NewLeaseStore(filepath.Join(dir, "config"))
	scope := LeaseScopeID("https://broker.example.com", "dev-tok")
	share := randomTestShare(t)
	exp := time.Now().UTC().Add(24 * time.Hour)

	if err := store.Put(RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: scope,
		LeaseID:     "55555555555555555555555555555555",
		Item:        "linux-item",
		BrokerShare: share,
		ExpiresAt:   exp,
		Secret:      []byte("host-bound-secret"),
	}); err != nil {
		t.Fatal(err)
	}

	// Verify key file mode is strictly 0600.
	keyInfo, err := os.Stat(filepath.Join(dir, linuxLeaseKeyFile))
	if err != nil || keyInfo.Mode().Perm() != 0o600 {
		t.Fatalf("lease-key.bin mode=%o err=%v, want 0600", keyInfo.Mode().Perm(), err)
	}

	rec, ok, err := store.Find(scope, protocol.DeliveryEphemeral, "linux-item", "", "")
	if err != nil || !ok {
		t.Fatalf("Find = (%v, %v)", ok, err)
	}
	plain, err := store.Decrypt(rec, protocol.DeliveryEphemeral, scope, share, "")
	if err != nil || string(plain) != "host-bound-secret" {
		t.Fatalf("Decrypt on same host = (%q, %v)", string(plain), err)
	}
	ClearBytes(plain)

	// Copying the directory to another machine (different machine-id) must fail unwrap.
	if err := os.WriteFile(machineIDFile, []byte("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Decrypt(rec, protocol.DeliveryEphemeral, scope, share, ""); err == nil {
		t.Fatal("Decrypt succeeded after /etc/machine-id changed")
	}
}

//go:build !windows

package broker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestRegressionP1_2LeaseFileRejectsSymlinkAndFIFO(t *testing.T) {
	t.Run("symlink_fail_closed_load_and_save", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "forged.json")
		forged := leasePersistedSnapshot{
			Leases: map[string]leaseRecord{
				hexLeaseID(5001): {
					ID:          hexLeaseID(5001),
					Tenant:      "t1",
					DeviceID:    "dev-1",
					Item:        "openai",
					Mode:        protocol.LeaseModeNoDisk,
					BrokerShare: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
					CreatedAt:   time.Now().UTC(),
					ExpiresAt:   time.Now().UTC().Add(time.Hour),
				},
			},
		}
		raw, err := json.Marshal(forged)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "leases.json")
		if err := os.Symlink(target, linkPath); err != nil {
			t.Fatal(err)
		}

		ls := newLeaseState(linkPath, nil)
		defer ls.close()
		ls.loadLeases()
		if got := len(ls.listLeases("t1", "")); got != 0 {
			t.Fatalf("loadLeases followed symlink and loaded %d leases, want 0", got)
		}

		ls.mu.Lock()
		saveErr := ls.saveLeasesLocked()
		ls.mu.Unlock()
		if saveErr == nil {
			t.Fatal("saveLeasesLocked must refuse to overwrite symlink target")
		}
		// Verify symlink is still intact and target was not overwritten.
		fi, err := os.Lstat(linkPath)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink to remain untouched, err=%v mode=%v", err, fi.Mode())
		}
	})

	t.Run("fifo_nonblocking_fail_closed", func(t *testing.T) {
		dir := t.TempDir()
		fifoPath := filepath.Join(dir, "leases.json")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatal(err)
		}

		ls := newLeaseState(fifoPath, nil)
		defer ls.close()

		done := make(chan struct{})
		go func() {
			ls.loadLeases()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			t.Fatal("loadLeases blocked on FIFO for >1s")
		}
		if got := len(ls.listLeases("t1", "")); got != 0 {
			t.Fatalf("expected 0 leases from FIFO, got %d", got)
		}

		ls.mu.Lock()
		saveErr := ls.saveLeasesLocked()
		ls.mu.Unlock()
		if saveErr == nil {
			t.Fatal("saveLeasesLocked must refuse to overwrite FIFO target")
		}
	})
}

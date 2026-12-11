//go:build windows

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestWindowsLeaseStoreDPAPIAndPrivateACL(t *testing.T) {
	dir := testLeaseDir(t)
	store := NewLeaseStore(filepath.Join(dir, "config"))
	scope := LeaseScopeID("https://broker.example.com", "win-dev-tok")
	share := randomTestShare(t)
	exp := time.Now().UTC().Add(48 * time.Hour)

	if err := store.Put(RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: scope,
		LeaseID:     "66666666666666666666666666666666",
		Item:        "win-item",
		BrokerShare: share,
		ExpiresAt:   exp,
		Secret:      []byte("windows-dpapi-secret"),
	}); err != nil {
		t.Fatalf("Put on Windows failed: %v", err)
	}

	assertWindowsPrivate(t, dir)
	assertWindowsPrivate(t, store.Path)
	assertWindowsPrivate(t, filepath.Join(dir, windowsLeaseKeyFile))

	rec, ok, err := store.Find(scope, protocol.DeliveryEphemeral, "win-item", "", "")
	if err != nil || !ok {
		t.Fatalf("Find on Windows = (%v, %v)", ok, err)
	}
	plain, err := store.Decrypt(rec, protocol.DeliveryEphemeral, scope, share, "")
	if err != nil || string(plain) != "windows-dpapi-secret" {
		t.Fatalf("Decrypt on Windows = (%q, %v)", string(plain), err)
	}
	ClearBytes(plain)
}

func TestWindowsLeaseStoreRejectsReparsePointDir(t *testing.T) {
	realDir := testLeaseDir(t)
	if err := ensurePrivateAgentDir(realDir); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	junction := filepath.Join(parent, "j")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, realDir).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junction) })

	store := NewLeaseStore(filepath.Join(junction, "config"))
	err = store.Put(RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: LeaseScopeID("https://broker.example.com", "tok"),
		LeaseID:     "77777777777777777777777777777777",
		Item:        "x",
		BrokerShare: randomTestShare(t),
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
		Secret:      []byte("val"),
	})
	if err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("Put on junction = %v, want reparse point rejection", err)
	}
	if _, _, err := store.Find(LeaseScopeID("https://broker.example.com", "tok"), protocol.DeliveryEphemeral, "x", "", ""); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("Find on junction dir = %v, want reparse point rejection", err)
	}
}

func TestWindowsLeaseStoreWideDirWithoutFileAllowsFallbackAndRejectsExistingFile(t *testing.T) {
	scope := LeaseScopeID("https://broker.example.com", "win-wide-tok")

	// 1) Broad inherited Everyone ACL dir with NO leases.enc must not block Find/List.
	parent := t.TempDir()
	setWindowsTestDACL(t, parent, "D:P(A;OICI;FA;;;"+windowsTestSID(t).String()+")(A;OICI;FR;;;WD)")
	wideDir := filepath.Join(parent, "wide")
	if err := os.Mkdir(wideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wideStore := NewLeaseStore(filepath.Join(wideDir, "config"))
	if _, found, err := wideStore.Find(scope, protocol.DeliveryEphemeral, "api", "", ""); err != nil || found {
		t.Fatalf("Find on wide ACL dir without leases.enc = (found=%v, err=%v), want (false, nil)", found, err)
	}
	if list, err := wideStore.List(scope); err != nil || len(list) != 0 {
		t.Fatalf("List on wide ACL dir without leases.enc = (%d, %v), want (0, nil)", len(list), err)
	}

	// 2) Once leases.enc actually exists inside a broad ACL dir, Find MUST fail closed.
	if err := os.WriteFile(wideStore.Path, []byte(`{"v":3,"records":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := wideStore.Find(scope, protocol.DeliveryEphemeral, "api", "", ""); err == nil {
		t.Fatal("Find accepted existing leases.enc inside broad ACL directory")
	}
}

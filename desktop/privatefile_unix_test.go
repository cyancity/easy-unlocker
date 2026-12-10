//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateFilesAreOwnerOnlyOnDisk(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	if err := os.MkdirAll(desktopDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(desktopDir, "desktop.json")
	if err := os.WriteFile(cfgPath, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveConfig(config{BrokerURL: "https://broker.example.com", Token: "approver-token-fixture", Role: "approver"}); err != nil {
		t.Fatal(err)
	}
	if err := saveVaultCache(vaultCache{Blob: "{}", Rev: 4}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"desktop.json", "vault-cache.json"} {
		info, err := os.Stat(filepath.Join(desktopDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s perm = %o, want 600", name, perm)
		}
	}
	if got := loadVaultCache(); got.Rev != 4 {
		t.Fatalf("vault cache rev not persisted: %+v", got)
	}
	entries, _ := os.ReadDir(desktopDir)
	for _, e := range entries {
		if e.Name() != "desktop.json" && e.Name() != "vault-cache.json" {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}

	loose := filepath.Join(desktopDir, "loose.json")
	if err := os.WriteFile(loose, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := hardenExistingPrivateFile(loose); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(loose); info.Mode().Perm() != 0o600 {
		t.Fatalf("hardenExistingPrivateFile left %o", info.Mode().Perm())
	}
}

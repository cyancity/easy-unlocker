//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// assertOwnerOnlyACL checks the DACL is protected (no inherited ACEs) and grants access to the current user only.
func assertOwnerOnlyACL(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("%s DACL still inherits from parent", path)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		t.Fatalf("%s has no DACL: %v", path, err)
	}
	if acl.AceCount == 0 {
		t.Fatalf("%s DACL is empty", path)
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(user.User.Sid) {
			t.Fatalf("%s ACE %d grants %s, want current user only", path, i, sid.String())
		}
	}
}

func TestPrivateFilesHaveOwnerOnlyNTFSACL(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	if err := saveConfig(config{BrokerURL: "https://broker.example.com", Token: "approver-token-fixture", Role: "approver"}); err != nil {
		t.Fatal(err)
	}
	if err := saveVaultCache(vaultCache{Blob: "{}", Rev: 4}); err != nil {
		t.Fatal(err)
	}
	assertOwnerOnlyACL(t, filepath.Join(desktopDir, "desktop.json"))
	assertOwnerOnlyACL(t, filepath.Join(desktopDir, "vault-cache.json"))

	loose := filepath.Join(desktopDir, "loose.json")
	if err := os.WriteFile(loose, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := hardenExistingPrivateFile(loose); err != nil {
		t.Fatal(err)
	}
	assertOwnerOnlyACL(t, loose)
}

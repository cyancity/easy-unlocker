package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSecureDeleteFileRemovesRegularFileAndRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	if err := os.WriteFile(path, []byte("dummy-test-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SecureDeleteFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("source still exists: %v", err)
	}

	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := SecureDeleteFile(link); err == nil {
		t.Fatal("symlink accepted")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "keep" {
		t.Fatalf("symlink target damaged: %q err=%v", got, err)
	}
}

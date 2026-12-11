//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSecureDeleteFileRejectsFIFOWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- SecureDeleteFile(path) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO accepted for secure deletion")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SecureDeleteFile blocked on FIFO")
	}
}

func TestSecureDeleteVerifiedFileRefusesHardLinkedSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	other := filepath.Join(dir, "other-name.json")
	original := []byte("dummy-test-secret")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, other); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	originalFile, identity := openSecureDeleteSource(t, path)
	if err := SecureDeleteVerifiedFile(path, originalFile, identity, original); err == nil || !strings.Contains(err.Error(), "hard links") {
		t.Fatalf("hard-linked source must be refused, got %v", err)
	}
	for _, candidate := range []string{path, other} {
		raw, err := os.ReadFile(candidate)
		if err != nil || string(raw) != string(original) {
			t.Fatalf("hard-linked file damaged at %s: %q err=%v", candidate, raw, err)
		}
	}
}

func TestSecureDeleteVerifiedFileRefusesSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.json")
	original := []byte("dummy-test-secret")
	if err := os.WriteFile(secret, original, 0o600); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(root, "linked-parent")
	if err := os.Symlink(outside, linkParent); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	viaLink := filepath.Join(linkParent, "secret.json")
	file, _, err := OpenRegularFile(viaLink)
	if err == nil {
		_ = file.Close()
		t.Fatal("symlinked parent accepted for source open")
	}
	originalFile, identity := openSecureDeleteSource(t, secret)
	if err := SecureDeleteVerifiedFile(viaLink, originalFile, identity, original); err == nil {
		t.Fatal("symlinked parent accepted for verified deletion")
	}
	raw, err := os.ReadFile(secret)
	if err != nil || string(raw) != string(original) {
		t.Fatalf("outside file damaged through symlinked parent: %q err=%v", raw, err)
	}
}

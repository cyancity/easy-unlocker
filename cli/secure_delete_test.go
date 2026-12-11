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

func TestSecureDeleteFileRefusesHardLinkedFile(t *testing.T) {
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
	if err := SecureDeleteFile(path); err == nil {
		t.Fatal("hard-linked file accepted for in-place overwrite")
	}
	for _, candidate := range []string{path, other} {
		raw, err := os.ReadFile(candidate)
		if err != nil || string(raw) != string(original) {
			t.Fatalf("hard-linked file damaged at %s: %q err=%v", candidate, raw, err)
		}
	}
}

func openSecureDeleteSource(t *testing.T, path string) (*os.File, string) {
	t.Helper()
	file, _, identity, err := OpenRegularFileWithIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file, identity
}

func TestSecureDeleteVerifiedFileDeletesOnlyUnchangedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	original := []byte("dummy-test-secret")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	originalFile, identity := openSecureDeleteSource(t, path)
	if err := os.WriteFile(path, []byte("changed-test-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SecureDeleteVerifiedFile(path, originalFile, identity, original); err == nil {
		t.Fatal("changed source accepted for verified deletion")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "changed-test-secret" {
		t.Fatalf("changed source was altered: %q err=%v", raw, err)
	}

	successPath := filepath.Join(dir, "unchanged.json")
	if err := os.WriteFile(successPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	successFile, successIdentity := openSecureDeleteSource(t, successPath)
	if err := SecureDeleteVerifiedFile(successPath, successFile, successIdentity, original); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(successPath); !os.IsNotExist(err) {
		t.Fatalf("unchanged source still exists: %v", err)
	}
}

func TestSecureDeleteVerifiedFileRejectsReplacedFileEvenWithSameBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	original := []byte("dummy-test-secret")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	originalFile, identity := openSecureDeleteSource(t, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SecureDeleteVerifiedFile(path, originalFile, identity, original); err == nil {
		t.Fatal("replacement file with same bytes accepted for deletion")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != string(original) {
		t.Fatalf("replacement file was damaged: %q err=%v", raw, err)
	}
}

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func writeIntakeFixture(t *testing.T, path string) {
	t.Helper()
	raw, err := json.Marshal(intakePinFile{Version: intakePinVersion, Pins: []IntakePin{{Scope: "scope-a", IntakePub: testIntakePub, PinnedAt: "2026-01-02T03:04:05Z"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIntakePinRejectsWorldReadableFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are Unix-specific")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "intake.json")
	writeIntakeFixture(t, path)
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := FindIntakePin(path, "scope-a"); err == nil {
		t.Fatal("0666 intake.json was accepted")
	}
}

func TestIntakePinRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "attacker-controlled.json")
	writeIntakeFixture(t, target)
	path := filepath.Join(dir, "intake.json")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := FindIntakePin(path, "scope-a"); err == nil {
		t.Fatal("symlinked intake.json was accepted")
	}
}

func TestSaveIntakePinConcurrentWritersDoNotLoseScopes(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "intake.json")
	const writers = 32
	var start sync.WaitGroup
	var done sync.WaitGroup
	start.Add(1)
	done.Add(writers)
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		i := i
		go func() {
			defer done.Done()
			start.Wait()
			if err := SaveIntakePin(path, fmt.Sprintf("scope-%02d", i), testIntakePub); err != nil {
				errs <- err
			}
		}()
	}
	start.Done()
	done.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent save failed: %v", err)
		}
	}
	file, err := loadIntakePins(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Pins) != writers {
		t.Fatalf("concurrent saves lost pins: got %d, want %d", len(file.Pins), writers)
	}
}

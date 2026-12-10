package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func TestImportEnvBlocksUnskippedSymlinkAndTOCTOU(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}
	isolateConfig(t)
	origRoots := importCandidateRootsFn
	t.Cleanup(func() { importCandidateRootsFn = origRoots })

	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "outside.secret")
	if err := os.WriteFile(outsideSecret, []byte("OUTSIDE_API_KEY=must-never-leak-outside-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	scanDir := t.TempDir()
	projDir := filepath.Join(scanDir, "app")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legitEnv := filepath.Join(projDir, ".env")
	if err := os.WriteFile(legitEnv, []byte("LEGIT_API_KEY=legit-value-123456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	symEnv := filepath.Join(projDir, ".env.local")
	if err := os.Symlink(outsideSecret, symEnv); err != nil {
		t.Fatal(err)
	}

	importCandidateRootsFn = func() []string { return []string{scanDir} }
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, `{"vault_id":"v-sym","items":[]}`)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	// 1) Unskipped symlink must NEVER be scanned or counted.
	if n := app.ImportEnvPendingCount(); n != 1 {
		t.Fatalf("ImportEnvPendingCount = %d, want 1 (symlink target must not be counted)", n)
	}
	review, err := app.ImportEnvScan([]string{scanDir}, nil)
	if err != nil {
		t.Fatalf("ImportEnvScan: %v", err)
	}
	rawReview, _ := json.Marshal(review)
	if strings.Contains(string(rawReview), "OUTSIDE_API_KEY") {
		t.Fatalf("unskipped symlink target was scanned: %s", rawReview)
	}

	// 2) TOCTOU: replace legitEnv with symlink to outsideSecret between Scan and Commit.
	if err := os.Remove(legitEnv); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideSecret, legitEnv); err != nil {
		t.Fatal(err)
	}
	res, err := app.ImportEnvCommit(nil)
	if err == nil && (res.Added > 0 || res.Stored > 0) {
		t.Fatalf("TOCTOU symlink replacement must not import outside secret: res=%+v", res)
	}
	doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
	items, _ := doc["items"].([]any)
	if len(items) != 0 {
		t.Fatalf("vault must remain empty after TOCTOU symlink swap, got %v", items)
	}
}

func TestImportEnvLockBoundaryFailClosed(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("OPENAI_API_KEY=sk-lock-test-123456\nTOKEN=tok-123456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, `{"vault_id":"v-lock","items":[]}`)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	if _, err := app.ImportEnvScan([]string{dir}, nil); err != nil {
		t.Fatalf("ImportEnvScan while unlocked: %v", err)
	}
	app.Lock()

	if _, err := app.ImportEnvLocations(); err == nil {
		t.Fatal("locked vault must refuse ImportEnvLocations")
	}
	dialogCalled := false
	app.openDirDialog = func(_ context.Context, _ wailsRuntime.OpenDialogOptions) (string, error) {
		dialogCalled = true
		return dir, nil
	}
	if _, err := app.ImportEnvPickFolder(); err == nil {
		t.Fatal("locked vault must refuse ImportEnvPickFolder")
	}
	if dialogCalled {
		t.Fatal("locked vault must not open folder dialog")
	}
	if _, err := app.ImportEnvScan([]string{dir}, nil); err == nil {
		t.Fatal("locked vault must refuse ImportEnvScan")
	}
	if _, err := app.ImportEnvMore("api", 0, 10); err == nil {
		t.Fatal("locked vault must refuse ImportEnvMore")
	}
	if _, err := app.ImportEnvPayload(); err == nil {
		t.Fatal("locked vault must refuse ImportEnvPayload")
	}
	if _, err := app.ImportEnvCommit(map[string]string{"OPENAI_API_KEY": "none", "TOKEN": "none"}); err == nil {
		t.Fatal("locked vault must refuse ImportEnvCommit even when all decisions are none")
	}

	// Re-unlock: stale pre-lock session must have been wiped by Lock().
	plain, err := decryptVault(blob, testVaultKey)
	if err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.vault = &vault{key: append([]byte(nil), testVaultKey...), plain: plain, blob: blob}
	app.mu.Unlock()
	if _, err := app.ImportEnvMore("api", 0, 10); err == nil {
		t.Fatal("stale pre-lock import session survived Lock()")
	}
}

func TestClearClipboardSecondCallPreservesUserClipboardAndWipesExtra(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, `{"vault_id":"v-clip","items":[{"id":"1","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-secret-value-9999","note":"","recovery_codes":[{"code":"RC-SECRET-1","used":false}]}]}`)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	clip := ""
	app.clipboardSet = func(_ context.Context, v string) error { clip = v; return nil }
	app.clipboardGet = func(_ context.Context) (string, error) { return clip, nil }

	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if clip != "" {
		t.Fatalf("first ClearClipboard did not clear secret: %q", clip)
	}
	// User copies their own text; a second ClearClipboard call must NOT wipe it.
	clip = "user-unrelated-text"
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if clip != "user-unrelated-text" {
		t.Fatalf("second ClearClipboard wiped user clipboard: %q", clip)
	}

	// Keep direct slice reference to Extra raw bytes and verify Lock() wipes it in place.
	var extraRef []byte
	_ = app.withVault(func(v *vault) error {
		extraRef = v.plain.Items[0].Extra["recovery_codes"]
		return nil
	})
	if len(extraRef) == 0 {
		t.Fatal("expected non-empty recovery_codes Extra slice")
	}
	app.Lock()
	for i, b := range extraRef {
		if b != 0 {
			t.Fatalf("Extra raw byte[%d] = %d, want 0 after Lock()", i, b)
		}
	}
	app.clipMu.Lock()
	hasHash := app.hasClipHash
	hashCopy := app.lastClipHash
	app.clipMu.Unlock()
	if hasHash {
		t.Fatal("Lock() must clear hasClipHash")
	}
	for i, b := range hashCopy {
		if b != 0 {
			t.Fatalf("lastClipHash[%d] = %d, want 0 after Lock()", i, b)
		}
	}
}

func TestUnlockFromPendingRacingUnpairDoesNotResurrectVaultOrCache(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	fb := newFakeBroker(t)

	// Build a valid backup blob encrypted with a real recovery code (fast KDF params for test).
	recoveryCode := "00112233-44556677-8899aabb-ccddeeff"
	recoveryBytes, err := normalizeRecovery(recoveryCode)
	if err != nil {
		t.Fatal(err)
	}
	salt := make([]byte, 16)
	nonce := make([]byte, 12)
	_, _ = rand.Read(salt)
	_, _ = rand.Read(nonce)
	key := argonKey(recoveryBytes, salt, 1, 8*1024)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	ct := gcm.Seal(nil, nonce, []byte(`{"vault_id":"v-backup","items":[{"id":"1","name":"RESTORED","aliases":[],"secret":"s","note":""}]}`), vaultAAD)
	rawBlob, _ := json.Marshal(map[string]any{
		"v": 1, "kdf": "argon2id", "ops": 1, "memKiB": 8 * 1024,
		"salt":       base64.StdEncoding.EncodeToString(salt),
		"nonce":      base64.StdEncoding.EncodeToString(nonce),
		"ciphertext": base64.StdEncoding.EncodeToString(ct),
	})
	backupPath := filepath.Join(t.TempDir(), "backup.eu1")
	if err := os.WriteFile(backupPath, rawBlob, 0o600); err != nil {
		t.Fatal(err)
	}

	app := &App{
		cfg:  config{BrokerURL: fb.URL(), Token: fbApproverToken, Role: "approver"},
		emit: func(string) {},
		openFileDialog: func(_ context.Context, _ wailsRuntime.OpenDialogOptions) (string, error) {
			return backupPath, nil
		},
	}
	if _, err := app.RestorePickFile(); err != nil {
		t.Fatalf("RestorePickFile: %v", err)
	}

	// Simulate Unpair() completing right after Argon2id+decrypt finishes and before Unlock commits.
	app.beforeUnlockCommit = func() {
		if uerr := app.Unpair(); uerr != nil {
			t.Errorf("Unpair during Unlock: %v", uerr)
		}
	}
	if _, err := app.Unlock(recoveryCode); err == nil {
		t.Fatal("Unlock must fail when Unpair ran concurrently")
	}
	if app.isVaultUnlocked() {
		t.Fatal("Unlock resurrected a.vault after Unpair")
	}
	if _, err := os.Stat(filepath.Join(desktopDir, "vault-cache.json")); !os.IsNotExist(err) {
		t.Fatalf("Unlock rewrote vault-cache.json after Unpair, stat err = %v", err)
	}
}

func TestDefaultImportCandidateRootsRejectsHomeRootAndHardcodedVDrive(t *testing.T) {
	origWd := osGetwdFn
	origHome := osUserHomeDirFn
	t.Cleanup(func() {
		osGetwdFn = origWd
		osUserHomeDirFn = origHome
	})

	fakeHome := t.TempDir()
	wsDir := filepath.Join(fakeHome, "workspace")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	osUserHomeDirFn = func() (string, error) { return fakeHome, nil }
	osGetwdFn = func() (string, error) { return fakeHome, nil }

	roots := defaultImportCandidateRoots()
	for _, r := range roots {
		if normPathKey(r) == normPathKey(fakeHome) {
			t.Fatalf("defaultImportCandidateRoots included $HOME (%q): %v", fakeHome, roots)
		}
	}
	foundWS := false
	for _, r := range roots {
		if normPathKey(r) == normPathKey(wsDir) {
			foundWS = true
		}
	}
	if !foundWS {
		t.Fatalf("expected ~/workspace to remain in candidate roots, got %v", roots)
	}

	// Root paths on Unix and Windows must always be rejected.
	for _, bad := range []string{"", "/", `\`, `C:\`, `C:`, `D:\`, fakeHome} {
		if !isUnsafeCandidateRoot(bad, fakeHome) {
			t.Fatalf("isUnsafeCandidateRoot(%q) = false, want true", bad)
		}
	}

	// Verify no hardcoded V:\workspace remains in desktop/importenv_scan.go.
	src, err := os.ReadFile("importenv_scan.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), `V:\workspace`) || strings.Contains(string(src), `V:/workspace`) {
		t.Fatal("hardcoded V:\\workspace must be removed from importenv_scan.go")
	}
}

func TestLockAndRekeyAutoLockClearTrackedClipboard(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, `{"vault_id":"v-clip-lock","items":[{"id":"1","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-secret-value-9999","note":""}]}`)
	fb.setVault(blob, "wrap-fixture")

	reunlock := func(app *App) {
		plain, err := decryptVault(blob, testVaultKey)
		if err != nil {
			t.Fatal(err)
		}
		app.mu.Lock()
		app.cached = vaultCache{Blob: blob, Wrap: "wrap-fixture", UpdatedAt: "2026-12-10T00:00:00Z"}
		app.vault = &vault{key: append([]byte(nil), testVaultKey...), plain: plain, blob: blob}
		app.mu.Unlock()
	}

	app := unlockedTestApp(t, fb.URL(), blob)
	clip := ""
	app.clipboardSet = func(_ context.Context, v string) error { clip = v; return nil }
	app.clipboardGet = func(_ context.Context) (string, error) { return clip, nil }

	// 1) Win+L / manual Lock() clears copied secret immediately; subsequent ClearClipboard from vault:locked is a safe no-op.
	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	if clip != "sk-secret-value-9999" {
		t.Fatalf("clip = %q, want copied secret", clip)
	}
	app.Lock()
	if clip != "" {
		t.Fatalf("Lock() left plaintext secret in clipboard: %q", clip)
	}
	clip = "user-copied-after-lock"
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if clip != "user-copied-after-lock" {
		t.Fatalf("post-lock ClearClipboard overwrote user clipboard: %q", clip)
	}

	// 2) Lock() preserves user's unrelated clipboard if user already overwrote it before lock.
	reunlock(app)
	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	clip = "user-overwrote-before-lock"
	app.Lock()
	if clip != "user-overwrote-before-lock" {
		t.Fatalf("Lock() overwrote unrelated user clipboard: %q", clip)
	}

	// 3) Remote rekey auto-lock via adoptVaultCache clears copied secret immediately.
	reunlock(app)
	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	otherKey := []byte("fedcba9876543210fedcba9876543210")
	rotatedBlob := sealTestBlob(t, otherKey, `{"vault_id":"v-clip-lock","items":[]}`)
	if locked := app.adoptVaultCache(vaultCache{Blob: rotatedBlob, Wrap: "wrap-other", UpdatedAt: "2026-12-11T00:00:00Z"}); !locked {
		t.Fatal("expected adoptVaultCache with rotated key to lock vault")
	}
	if clip != "" {
		t.Fatalf("adoptVaultCache auto-lock left plaintext secret in clipboard: %q", clip)
	}

	// 4) Remote rekey auto-lock preserves unrelated user clipboard.
	reunlock(app)
	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	clip = "user-overwrote-before-rekey"
	if locked := app.adoptVaultCache(vaultCache{Blob: rotatedBlob, Wrap: "wrap-other", UpdatedAt: "2026-12-11T00:01:00Z"}); !locked {
		t.Fatal("expected adoptVaultCache with rotated key to lock vault")
	}
	if clip != "user-overwrote-before-rekey" {
		t.Fatalf("adoptVaultCache auto-lock overwrote unrelated user clipboard: %q", clip)
	}
}

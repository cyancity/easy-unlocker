package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func itemNames(t *testing.T, app *App) []string {
	t.Helper()
	metas, err := app.Items()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(metas))
	for _, m := range metas {
		out = append(out, m.Name)
	}
	return out
}

func blobItems(t *testing.T, blob string) []map[string]any {
	t.Helper()
	doc := openTestBlob(t, testVaultKey, blob)
	raw, _ := doc["items"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		out = append(out, it.(map[string]any))
	}
	return out
}

func TestEncryptVaultBlobRoundTripKeepsKDFParamsAndUnknownFields(t *testing.T) {
	prev := sealTestBlob(t, testVaultKey, testPlainJSON)
	plain, err := decryptVault(prev, testVaultKey)
	if err != nil {
		t.Fatal(err)
	}
	next, err := encryptVaultBlob(prev, testVaultKey, plain)
	if err != nil {
		t.Fatal(err)
	}
	var a, b vaultFileJSON
	_ = json.Unmarshal([]byte(prev), &a)
	_ = json.Unmarshal([]byte(next), &b)
	if b.V != 1 || b.KDF != "argon2id" || a.Salt != b.Salt || a.Ops != b.Ops || a.MemKiB != b.MemKiB {
		t.Fatalf("kdf header changed: %+v -> %+v", a, b)
	}
	if a.Nonce == b.Nonce {
		t.Fatal("nonce reused across encryptions")
	}
	if n, _ := base64.StdEncoding.DecodeString(b.Nonce); len(n) != 12 {
		t.Fatalf("nonce length %d, want 12", len(n))
	}
	doc := openTestBlob(t, testVaultKey, next)
	if doc["schema"] != "future" || doc["vault_id"] != "vault-test-1" {
		t.Fatalf("top-level fields lost: %v", doc)
	}
	items := blobItems(t, next)
	if items[1]["purpose"] != "from-phone" {
		t.Fatalf("unknown item field lost: %v", items[1])
	}
	if _, ok := items[0]["aliases"].([]any); !ok {
		t.Fatalf("aliases must stay a JSON array for Android: %v", items[0])
	}
}

func TestSaveItemOnLegacyBrokerUploadsWithoutRevAndUpdatesCache(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	meta, err := app.SaveItem(itemInput{Name: "GITHUB_TOKEN", Secret: "ghp-fixture", Aliases: []string{"gh"}})
	if err != nil {
		t.Fatalf("SaveItem: %v", err)
	}
	if meta.Name != "GITHUB_TOKEN" || !meta.HasValue {
		t.Fatalf("meta = %+v", meta)
	}
	puts := fb.putBodies()
	if len(puts) != 1 {
		t.Fatalf("puts = %d, want 1", len(puts))
	}
	if _, sent := puts[0]["expected_rev"]; sent {
		t.Fatal("expected_rev must not reach a broker that never reported a rev")
	}
	if puts[0]["wrap"] != "wrap-fixture" {
		t.Fatalf("password wrap must ride along unchanged: %v", puts[0]["wrap"])
	}
	items := blobItems(t, fb.currentVault().Blob)
	if len(items) != 3 || items[2]["name"] != "GITHUB_TOKEN" || items[2]["secret"] != "ghp-fixture" {
		t.Fatalf("uploaded items = %v", items)
	}
	if id, _ := items[2]["id"].(string); len(id) < 32 {
		t.Fatalf("new item needs a stable id, got %q", id)
	}
	if items[1]["purpose"] != "from-phone" {
		t.Fatalf("existing unknown field lost on upload: %v", items[1])
	}
	if got := strings.Join(itemNames(t, app), ","); got != "my-ca,OPENAI_API_KEY,GITHUB_TOKEN" {
		t.Fatalf("unlocked items = %s", got)
	}
	raw, err := os.ReadFile(filepath.Join(desktopDir, "vault-cache.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk vaultCache
	_ = json.Unmarshal(raw, &disk)
	if disk.Blob != fb.currentVault().Blob || strings.Contains(string(raw), "ghp-fixture") {
		t.Fatal("disk cache must hold the uploaded ciphertext and never plaintext")
	}
}

func TestSaveItemRebasesOnConflictWithRev(t *testing.T) {
	for _, mode := range []string{"json", "header"} {
		t.Run(mode, func(t *testing.T) {
			isolateConfig(t)
			fb := newFakeBroker(t)
			fb.revMode = mode
			blob := sealTestBlob(t, testVaultKey, testPlainJSON)
			fb.setVault(blob, "wrap-fixture")
			app := unlockedTestApp(t, fb.URL(), blob)
			phoneEdit := strings.Replace(testPlainJSON, `],"schema"`, `,{"id":"3","name":"PHONE_ADDED","aliases":[],"secret":"p","note":""}],"schema"`, 1)
			phoneBlob := sealTestBlob(t, testVaultKey, phoneEdit)
			fb.conflictsLeft = 1
			fb.onConflict = func(f *fakeBroker) {
				f.vault = &vaultPayload{Blob: phoneBlob, Wrap: "wrap-fixture", UpdatedAt: "2026-12-10T01:00:00Z"}
				f.rev++
			}

			if _, err := app.SaveItem(itemInput{Name: "DESKTOP_ADDED", Secret: "d"}); err != nil {
				t.Fatalf("SaveItem: %v", err)
			}
			puts := fb.putBodies()
			if len(puts) != 2 {
				t.Fatalf("puts = %d, want conflict then retry", len(puts))
			}
			if puts[0]["expected_rev"] != float64(1) || puts[1]["expected_rev"] != float64(2) {
				t.Fatalf("expected_rev sequence = %v, %v", puts[0]["expected_rev"], puts[1]["expected_rev"])
			}
			names := []string{}
			for _, it := range blobItems(t, fb.currentVault().Blob) {
				names = append(names, it["name"].(string))
			}
			if got := strings.Join(names, ","); got != "my-ca,OPENAI_API_KEY,PHONE_ADDED,DESKTOP_ADDED" {
				t.Fatalf("rebased vault = %s, phone edit must survive", got)
			}
			app.mu.Lock()
			rev := app.cached.Rev
			app.mu.Unlock()
			if rev != 3 {
				t.Fatalf("cached rev = %d, want 3", rev)
			}
		})
	}
}

func TestSaveItemFailureLeavesLocalStateUntouched(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	fb.failPut = true
	app := unlockedTestApp(t, fb.URL(), blob)
	if _, err := app.SaveItem(itemInput{Name: "NEW", Secret: "x"}); err == nil {
		t.Fatal("SaveItem must fail when the upload fails")
	}
	if got := strings.Join(itemNames(t, app), ","); got != "my-ca,OPENAI_API_KEY" {
		t.Fatalf("local items changed after failed upload: %s", got)
	}
	app.mu.Lock()
	same := app.cached.Blob == blob
	app.mu.Unlock()
	if !same {
		t.Fatal("cache changed after failed upload")
	}
}

func TestSaveItemValidationAndDelete(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	for _, bad := range []itemInput{{Name: " "}, {Name: "#bundle", Secret: "x"}, {Name: "openai", Secret: "x"}, {Name: "a\nb", Secret: "x"}} {
		if _, err := app.SaveItem(bad); err == nil {
			t.Fatalf("SaveItem(%q) must be rejected", bad.Name)
		}
	}
	if len(fb.putBodies()) != 0 {
		t.Fatal("rejected input reached the broker")
	}
	if _, err := app.SaveItem(itemInput{Name: "openai_api_key", Secret: "sk-new", Note: "rotated"}); err != nil {
		t.Fatalf("update by case-insensitive name: %v", err)
	}
	items := blobItems(t, fb.currentVault().Blob)
	if items[1]["id"] != "2" || items[1]["secret"] != "sk-new" || items[1]["name"] != "OPENAI_API_KEY" || items[1]["purpose"] != "from-phone" {
		t.Fatalf("update must keep id, display name and unknown fields: %v", items[1])
	}
	if err := app.DeleteItem("my-ca"); err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteItem("missing"); err == nil {
		t.Fatal("deleting a missing item must fail")
	}
	if got := strings.Join(itemNames(t, app), ","); got != "OPENAI_API_KEY" {
		t.Fatalf("after delete = %s", got)
	}

	app.Lock()
	if _, err := app.SaveItem(itemInput{Name: "X", Secret: "y"}); err == nil {
		t.Fatal("locked vault must refuse writes")
	}
	requester := unlockedTestApp(t, fb.URL(), blob)
	requester.cfg.Role = "requester"
	if _, err := requester.SaveItem(itemInput{Name: "X", Secret: "y"}); err == nil {
		t.Fatal("requester role must refuse writes")
	}
}

func TestPullVaultRefreshesUnlockedPlaintext(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	var events []string
	app.emit = func(name string) { events = append(events, name) }

	if changed, err := app.pullVault(); err != nil || changed {
		t.Fatalf("unchanged remote: changed=%v err=%v", changed, err)
	}
	phone := strings.Replace(testPlainJSON, "sk-fixture-secret", "sk-rotated-on-phone", 1)
	fb.setVault(sealTestBlob(t, testVaultKey, phone), "wrap-fixture")
	if changed, err := app.pullVault(); err != nil || !changed {
		t.Fatalf("changed remote: changed=%v err=%v", changed, err)
	}
	var got string
	_ = app.withVault(func(v *vault) error { got = v.matchItem("openai").Secret; return nil })
	if got != "sk-rotated-on-phone" {
		t.Fatalf("plaintext not refreshed, secret=%q", got)
	}
	if strings.Join(events, ",") != "vault:changed" {
		t.Fatalf("events = %v", events)
	}
	raw, _ := os.ReadFile(filepath.Join(desktopDir, "vault-cache.json"))
	if !strings.Contains(string(raw), "ciphertext") || strings.Contains(string(raw), "sk-rotated") {
		t.Fatal("disk cache not updated with ciphertext")
	}
}

func TestPullVaultUsesSinceRevAndAcceptsRevReset(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	app.cached.Rev = 1
	if changed, err := app.pullVault(); err != nil || changed {
		t.Fatalf("304 path: changed=%v err=%v", changed, err)
	}
	if q := fb.getQueries(); len(q) != 1 || q[0] != "since_rev=1" {
		t.Fatalf("GET queries = %v", q)
	}
	app.cached.Rev = 9
	reset := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(reset, "wrap-fixture")
	if changed, err := app.pullVault(); err != nil || !changed {
		t.Fatalf("a broker whose rev went backwards is still the source of truth: changed=%v err=%v", changed, err)
	}
	app.mu.Lock()
	gotBlob, gotRev := app.cached.Blob, app.cached.Rev
	app.mu.Unlock()
	if gotBlob != reset || gotRev != 2 {
		t.Fatalf("cache = rev %d, want broker copy at rev 2", gotRev)
	}
}

func TestPullVaultLocksWhenRemoteWasRekeyed(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	app := unlockedTestApp(t, fb.URL(), blob)
	var events []string
	app.emit = func(name string) { events = append(events, name) }
	otherKey := []byte("fedcba9876543210fedcba9876543210")
	fb.setVault(sealTestBlob(t, otherKey, testPlainJSON), "wrap-other")
	if changed, err := app.pullVault(); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if app.isVaultUnlocked() {
		t.Fatal("vault must lock when the new blob no longer opens with the session key")
	}
	if strings.Join(events, ",") != "vault:changed,vault:locked" {
		t.Fatalf("events = %v", events)
	}
}

func TestSyncVaultRequesterRoleSkipsVault(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	app := &App{cfg: config{BrokerURL: fb.URL(), Token: fbRequesterToken, Role: "requester"}, emit: func(string) {}}
	if found, err := app.SyncVault(); err != nil || found {
		t.Fatalf("requester SyncVault = %v, %v; want silent no-op", found, err)
	}
	if len(fb.getQueries()) != 0 {
		t.Fatal("requester must not call /v1/vault")
	}
}

func TestVaultConcurrentWritePullReadLockRace(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	app.clipboardSet = func(context.Context, string) error { return nil }

	const loops = 15
	var wg sync.WaitGroup
	run := func(fn func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < loops; i++ {
				fn(i)
			}
		}()
	}
	run(func(i int) { _, _ = app.SaveItem(itemInput{Name: "RACE_ITEM", Secret: strings.Repeat("s", i+1)}) })
	run(func(int) { _, _ = app.pullVault() })
	run(func(int) { _, _ = app.Items() })
	run(func(int) { _ = app.CopyItem("OPENAI_API_KEY", "secret") })
	run(func(int) { _ = app.Status() })
	run(func(int) {
		app.Lock()
		plain, err := decryptVault(fb.currentVault().Blob, testVaultKey)
		if err != nil {
			t.Error(err)
			return
		}
		app.mu.Lock()
		app.vault = &vault{key: append([]byte(nil), testVaultKey...), plain: plain, blob: fb.currentVault().Blob}
		app.mu.Unlock()
	})
	wg.Wait()

	if _, err := app.pullVault(); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	cached := app.cached.Blob
	app.mu.Unlock()
	if cached != fb.currentVault().Blob {
		t.Fatal("cache diverged from broker after concurrent sync")
	}
}

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSaveItemKeepsSyncedAtWhenPutReplyLacksUpdatedAt(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	fb.omitPutUpdatedAt = true
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	if _, err := app.SaveItem(itemInput{Name: "NEW_ITEM", Secret: "v"}); err != nil {
		t.Fatalf("SaveItem against expected_rev broker: %v", err)
	}
	if puts := fb.putBodies(); len(puts) != 1 || puts[0]["expected_rev"] != float64(1) {
		t.Fatalf("puts = %v, want one put with expected_rev 1", puts)
	}
	synced := app.Status().SyncedAt
	if _, err := time.Parse(time.RFC3339, synced); err != nil {
		t.Fatalf("SyncedAt = %q, want an RFC3339 time when the reply has no updated_at", synced)
	}
}

func TestEnsureRequesterTokenRacingUnpairLeavesNothingBehind(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	fb := newFakeBroker(t)
	if err := saveConfig(config{BrokerURL: fb.URL(), Token: fbApproverToken, Role: "approver"}); err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.emit = func(string) {}
	var unpairDone sync.WaitGroup
	var once sync.Once
	fb.beforeClaim = func() {
		once.Do(func() {
			unpairDone.Add(1)
			go func() {
				defer unpairDone.Done()
				_ = app.Unpair()
			}()
			time.Sleep(300 * time.Millisecond)
		})
	}
	_ = app.ensureRequesterToken()
	unpairDone.Wait()

	if _, err := os.Stat(filepath.Join(desktopDir, "desktop.json")); !os.IsNotExist(err) {
		t.Fatalf("desktop.json must stay deleted after unpair, stat err = %v", err)
	}
	if got := strings.Join(fb.revokedIDs(), ","); !strings.Contains(got, fbRequesterID) {
		t.Fatalf("revoked = %v, the requester minted during unpair must be revoked", fb.revokedIDs())
	}
	app.mu.Lock()
	cfg, req := app.cfg, app.requester
	app.mu.Unlock()
	if cfg.Token != "" || cfg.RequesterToken != "" || req != nil {
		t.Fatalf("in-memory pairing survived unpair: %+v", cfg)
	}
}

func TestCommitVaultEditAbortsWhenLockedMidFlight(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	var once sync.Once
	fb.beforeVaultGet = func() { once.Do(app.Lock) }
	_, err := app.SaveItem(itemInput{Name: "AFTER_LOCK", Secret: "v"})
	if err == nil || err.Error() != "库已锁上，请先解锁" {
		t.Fatalf("SaveItem after mid-flight lock = %v, want locked error", err)
	}
	if puts := fb.putBodies(); len(puts) != 0 {
		t.Fatalf("locked session still uploaded %d vault(s)", len(puts))
	}
}

func TestRepairingDropsPreviousTenantVaultState(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	oldBlob := sealTestBlob(t, testVaultKey, testPlainJSON)
	app := unlockedTestApp(t, "https://old-tenant.example.com", oldBlob)
	app.cached.Rev = 1
	app.seenReqs = map[string]struct{}{"old-req": {}}
	if err := saveVaultCache(app.cached); err != nil {
		t.Fatal(err)
	}

	fb := newFakeBroker(t)
	fb.revMode = "json"
	newBlob := sealTestBlob(t, []byte("fedcba9876543210fedcba9876543210"), `{"vault_id":"tenant-b","items":[]}`)
	fb.setVault(newBlob, "wrap-b")
	if _, err := app.Pair(fb.URL(), "APPROVER-CODE"); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	cached, unlocked, seen := app.cached, app.vault != nil, len(app.seenReqs)
	app.mu.Unlock()
	if cached.Blob != newBlob || unlocked || seen != 0 {
		t.Fatalf("after re-pair: new blob=%v unlocked=%v seen=%d; old tenant state must be gone", cached.Blob == newBlob, unlocked, seen)
	}
	raw, _ := os.ReadFile(filepath.Join(desktopDir, "vault-cache.json"))
	var disk vaultCache
	_ = json.Unmarshal(raw, &disk)
	if disk.Blob != newBlob {
		t.Fatal("disk vault cache still holds the previous tenant")
	}
}

func blockPath(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(file, "child")
}

func TestAdoptPairingRollsBackWhenDesktopConfigCannotBeSaved(t *testing.T) {
	isolateConfig(t)
	bad := blockPath(t)
	configDirFn = func() (string, error) { return bad, nil }
	fb := newFakeBroker(t)
	app := &App{emit: func(string) {}}
	if _, err := app.Pair(fb.URL(), "APPROVER-CODE"); err == nil {
		t.Fatal("Pair must fail when desktop.json cannot be written")
	}
	if got := strings.Join(fb.revokedIDs(), ","); !strings.Contains(got, fbRequesterID) {
		t.Fatalf("revoked = %v, minted requester must be revoked on failure", fb.revokedIDs())
	}
	app.mu.Lock()
	cfg := app.cfg
	app.mu.Unlock()
	if cfg.Token != "" {
		t.Fatalf("memory switched to a pairing that was not saved: %+v", cfg)
	}
}

func TestAdoptPairingRollsBackWhenEasyGetConfigCannotBeWritten(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	prev := config{BrokerURL: "https://prev.example.com", Token: "prev-approver-token-fixture", Role: "approver", RequesterToken: "prev-requester-token-fixture"}
	if err := saveConfig(prev); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(desktopDir, "desktop.json"))
	bad := blockPath(t)
	easyGetConfigPathFn = func() string { return bad }
	fb := newFakeBroker(t)
	app := &App{cfg: prev, emit: func(string) {}}
	app.requester = prev.requesterClient()
	if _, err := app.Pair(fb.URL(), "APPROVER-CODE"); err == nil {
		t.Fatal("Pair must fail when easyGet config cannot be written")
	}
	after, _ := os.ReadFile(filepath.Join(desktopDir, "desktop.json"))
	if string(after) != string(before) {
		t.Fatal("desktop.json must be restored to the previous pairing")
	}
	if got := strings.Join(fb.revokedIDs(), ","); !strings.Contains(got, fbRequesterID) {
		t.Fatalf("revoked = %v, minted requester must be revoked on failure", fb.revokedIDs())
	}
	app.mu.Lock()
	cfg := app.cfg
	app.mu.Unlock()
	if cfg != prev {
		t.Fatalf("memory must keep the previous pairing, got %+v", cfg)
	}
}

func TestAliasCaseDuplicatesStillMatch(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	meta, err := app.SaveItem(itemInput{Name: "GITHUB_TOKEN", Secret: "v", Aliases: []string{"gh", "GH", " gh ", "github_token"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(meta.Aliases, ",") != "gh" {
		t.Fatalf("aliases = %v, want case-insensitive dedupe without the main name", meta.Aliases)
	}

	phone := sealTestBlob(t, testVaultKey, `{"vault_id":"v","items":[{"id":"9","name":"DB_URL","aliases":["db","DB"],"secret":"s","note":""}]}`)
	dup := unlockedTestApp(t, fb.URL(), phone)
	var hit string
	_ = dup.withVault(func(v *vault) error {
		if it := v.matchItem("db"); it != nil {
			hit = it.Name
		}
		return nil
	})
	if hit != "DB_URL" {
		t.Fatalf("matchItem(db) = %q, a duplicate alias inside one item must not count as ambiguous", hit)
	}
}

func TestStartQRPairClearsReplacedSessionKey(t *testing.T) {
	app := &App{emit: func(string) {}}
	if _, err := app.StartQRPair("https://broker.example.com"); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	old := app.qrSession
	app.mu.Unlock()
	if _, err := app.StartQRPair("https://broker.example.com"); err != nil {
		t.Fatal(err)
	}
	app.CancelQRPair()
	for _, b := range old.key.Private {
		if b != 0 {
			t.Fatal("replaced QR session private key was not wiped")
		}
	}
}

func TestSaveAndDeleteWriteMonotonicUpdatedAtAndTombstones(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	future := time.Now().Add(time.Hour).UnixMilli()
	plain := `{"vault_id":"v","deleted":{"old-gone":1700000000000,"3":1700000000001},"items":[` +
		`{"id":"1","name":"FUTURE","aliases":[],"secret":"s","note":"","updated_at":` + strconvI(future) + `},` +
		`{"id":"2","name":"STALE","aliases":[],"secret":"s","note":""}],"schema":"future"}`
	blob := sealTestBlob(t, testVaultKey, plain)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	before := time.Now().UnixMilli()
	if _, err := app.SaveItem(itemInput{Name: "FUTURE", Secret: "s2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SaveItem(itemInput{Name: "FRESH", Secret: "f"}); err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteItem("STALE"); err != nil {
		t.Fatal(err)
	}
	doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
	items := doc["items"].([]any)
	byName := map[string]map[string]any{}
	for _, it := range items {
		m := it.(map[string]any)
		byName[m["name"].(string)] = m
	}
	if got := int64(byName["FUTURE"]["updated_at"].(float64)); got != future+1 {
		t.Fatalf("FUTURE updated_at = %d, want old+1 = %d (monotonic)", got, future+1)
	}
	if got := int64(byName["FRESH"]["updated_at"].(float64)); got < before {
		t.Fatalf("FRESH updated_at = %d, want >= %d", got, before)
	}
	if _, still := byName["STALE"]; still {
		t.Fatal("deleted item still present")
	}
	deleted := doc["deleted"].(map[string]any)
	if ts, ok := deleted["2"].(float64); !ok || int64(ts) < before {
		t.Fatalf("tombstone for deleted item = %v, want >= %d", deleted["2"], before)
	}
	if deleted["old-gone"] != float64(1700000000000) || doc["schema"] != "future" {
		t.Fatalf("old tombstones or unknown top-level fields lost: %v", doc)
	}

	resurrect := sealTestBlob(t, testVaultKey, `{"vault_id":"v","deleted":{"7":1700000000000},"items":[]}`)
	fb.setVault(resurrect, "wrap-fixture")
	app2 := unlockedTestApp(t, fb.URL(), resurrect)
	if err := app2.commitVaultEdit(func(p *vaultPlaintext) error {
		p.Items = append(p.Items, vaultItem{ID: "7", Name: "BACK", Secret: "b"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app2.SaveItem(itemInput{Name: "BACK", Secret: "b2"}); err != nil {
		t.Fatal(err)
	}
	doc2 := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
	if d, ok := doc2["deleted"].(map[string]any); ok && d["7"] != nil {
		t.Fatalf("re-saving item 7 must clear its tombstone, deleted = %v", d)
	}
}

func strconvI(v int64) string { return strconv.FormatInt(v, 10) }

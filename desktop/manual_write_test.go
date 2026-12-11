package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func ptrStr(s string) *string { return &s }

func TestAddAndUpdateItemSingleMultiFieldMultilineAndNoLogLeak(t *testing.T) {
	desktopDir, _ := isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	app.cached.Rev = 1

	var events []string
	app.emit = func(name string) { events = append(events, name) }

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	const secretAPI = "sk-super-secret-api-value-9876"
	const secretDB = "pg-super-secret-password-4321"
	const saJSON = "{\n  \"type\": \"service_account\",\n  \"project_id\": \"demo-proj\",\n  \"private_key\": \"-----BEGIN PRIVATE KEY-----\\nSECRET_KEY_LINE\\n-----END PRIVATE KEY-----\"\n}"

	// 1) Add single-value API key.
	metaAPI, err := app.AddItem(ManualItemInput{
		Name:     "ANTHROPIC_API_KEY",
		Category: "api",
		Aliases:  []string{"claude"},
		Fields:   map[string]string{"secret": secretAPI, "vendor": "Anthropic", "var_name": "ANTHROPIC_API_KEY"},
		Purpose:  ptrStr("脚本调用 Claude"),
	})
	if err != nil {
		t.Fatalf("AddItem api: %v", err)
	}
	if metaAPI.Name != "ANTHROPIC_API_KEY" || metaAPI.Category != "api" || !metaAPI.HasValue || metaAPI.HasNote || metaAPI.Tail != "9876" || metaAPI.Purpose != "脚本调用 Claude" || metaAPI.PurposeSource != "user" {
		t.Fatalf("metaAPI = %+v", metaAPI)
	}

	// 2) Add multi-field database credential.
	metaDB, err := app.AddItem(ManualItemInput{
		Name:     "PROD_DB",
		Category: "db",
		Fields: map[string]string{
			"title": "生产订单库", "host": "pg.internal", "port": "5432",
			"username": "app", "database": "orders", "var_name": "DATABASE_URL",
			"secret": secretDB, "note": "sslmode=require",
		},
		Purpose: ptrStr("读写订单"),
	})
	if err != nil {
		t.Fatalf("AddItem db: %v", err)
	}
	if metaDB.Host != "pg.internal" || metaDB.Port != "5432" || metaDB.Database != "orders" || !metaDB.HasValue || !metaDB.HasNote {
		t.Fatalf("metaDB = %+v", metaDB)
	}

	// 3) Add multi-line JSON file content (note only, empty secret).
	metaJSON, err := app.AddItem(ManualItemInput{
		Name:     "gcp-sa-json",
		Category: "key",
		Fields:   map[string]string{"title": "GCP 服务账号", "key_type": "JSON 凭据文件", "note": saJSON},
		Purpose:  ptrStr("CI 上传"),
	})
	if err != nil {
		t.Fatalf("AddItem multiline json: %v", err)
	}
	if metaJSON.HasValue || !metaJSON.HasNote || metaJSON.Tail != "" || metaJSON.KeyType != "JSON 凭据文件" {
		t.Fatalf("metaJSON = %+v", metaJSON)
	}
	gotJSON, err := app.RevealItem("gcp-sa-json", "note")
	if err != nil || gotJSON != saJSON {
		t.Fatalf("RevealItem multiline json: got=%q err=%v", gotJSON, err)
	}

	// 4) UpdateItem: partial update keeps secret & unknown Android fields; supports rename & purpose edit.
	updated, err := app.UpdateItem("OPENAI_API_KEY", ManualItemInput{
		Name:     "OPENAI_PROD_KEY",
		Category: "api",
		Fields:   map[string]string{"vendor": "OpenAI", "var_name": "OPENAI_API_KEY"},
		Purpose:  ptrStr("生产推理"),
	})
	if err != nil {
		t.Fatalf("UpdateItem: %v", err)
	}
	if updated.Name != "OPENAI_PROD_KEY" || updated.Vendor != "OpenAI" || updated.Purpose != "生产推理" || !updated.HasValue {
		t.Fatalf("updated = %+v", updated)
	}
	secAfter, err := app.RevealItem("OPENAI_PROD_KEY", "secret")
	if err != nil || secAfter != "sk-fixture-secret" {
		t.Fatalf("partial UpdateItem must preserve secret: got=%v err=%v", secAfter, err)
	}

	// Verify no field values leaked to itemMeta JSON, disk cache, or log output.
	metas, _ := app.Items()
	metaBytes, _ := json.Marshal(metas)
	cacheBytes, _ := os.ReadFile(filepath.Join(desktopDir, "vault-cache.json"))
	for _, secret := range []string{secretAPI, secretDB, "SECRET_KEY_LINE"} {
		if strings.Contains(string(metaBytes), secret) || strings.Contains(string(cacheBytes), secret) || strings.Contains(logBuf.String(), secret) {
			t.Fatalf("sensitive value %q leaked into metadata, disk cache, or logs", secret)
		}
	}
	if len(events) < 4 {
		t.Fatalf("expected vault:changed events, got %v", events)
	}
}

func TestAddAndUpdateItemDuplicateLockedAndMidFlightLockFailClosed(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	app.cached.Rev = 1

	// Duplicate primary name & alias on AddItem / UpdateItem.
	if _, err := app.AddItem(ManualItemInput{
		Name: "openai_api_key", Category: "api", Fields: map[string]string{"secret": "DUP_SECRET_1"},
	}); err == nil || strings.Contains(err.Error(), "DUP_SECRET_1") {
		t.Fatalf("AddItem duplicate name err=%v", err)
	}
	if _, err := app.AddItem(ManualItemInput{
		Name: "NEW_ITEM", Aliases: []string{"OPENAI"}, Category: "api", Fields: map[string]string{"secret": "DUP_SECRET_2"},
	}); err == nil {
		t.Fatal("AddItem duplicate alias must fail")
	}
	if _, err := app.UpdateItem("my-ca", ManualItemInput{Name: "openai"}); err == nil {
		t.Fatal("UpdateItem rename collision with alias must fail")
	}
	if _, err := app.UpdateItem("NON_EXISTENT", ManualItemInput{Fields: map[string]string{"secret": "x"}}); err == nil {
		t.Fatal("UpdateItem on missing item must fail")
	}
	if len(fb.putBodies()) != 0 {
		t.Fatalf("rejected writes reached broker: %d", len(fb.putBodies()))
	}

	// Mid-flight lock during initial Fetch (rev=0) must abort before Put.
	app.cached.Rev = 0
	fb.beforeVaultGet = func() { app.Lock() }
	if _, err := app.AddItem(ManualItemInput{
		Name: "ABORTED", Category: "api", Fields: map[string]string{"secret": "s"},
	}); err == nil {
		t.Fatal("mid-flight lock must fail closed")
	}
	fb.beforeVaultGet = nil
	if len(fb.putBodies()) != 0 {
		t.Fatal("mid-flight locked write reached broker")
	}

	// Locked vault & requester role must fail closed before any network call.
	if _, err := app.AddItem(ManualItemInput{Name: "X", Category: "api", Fields: map[string]string{"secret": "s"}}); err == nil {
		t.Fatal("locked vault must refuse AddItem")
	}
	if _, err := app.UpdateItem("my-ca", ManualItemInput{Fields: map[string]string{"secret": "s"}}); err == nil {
		t.Fatal("locked vault must refuse UpdateItem")
	}
	reqApp := unlockedTestApp(t, fb.URL(), blob)
	reqApp.cfg.Role = "requester"
	if _, err := reqApp.AddItem(ManualItemInput{Name: "X", Category: "api", Fields: map[string]string{"secret": "s"}}); err == nil {
		t.Fatal("requester role must refuse AddItem")
	}
}

func TestAddItemRevConflictMergeRetryAndTombstoneNoResurrection(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	initial := `{"vault_id":"vault-android-1","items":[` +
		`{"id":"id-del","name":"PHONE_DELETED","aliases":[],"secret":"old","note":"","updated_at":100},` +
		`{"id":"id-2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-v1","note":"","updated_at":100,"purpose":"from-phone"}` +
		`],"deleted":{"id-ancient":10},"schema":"future"}`
	blob1 := sealTestBlob(t, testVaultKey, initial)
	fb.setVault(blob1, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob1)
	app.cached.Rev = 1

	// Phone deletes id-del (tombstone=200) and adds PHONE_NEW (updated_at=210).
	afterPhone := `{"vault_id":"vault-android-1","items":[` +
		`{"id":"id-2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-v1","note":"","updated_at":100,"purpose":"from-phone"},` +
		`{"id":"id-phone","name":"PHONE_NEW","aliases":[],"secret":"p-sec","note":"","updated_at":210}` +
		`],"deleted":{"id-ancient":10,"id-del":200},"schema":"future"}`
	blob2 := sealTestBlob(t, testVaultKey, afterPhone)

	fb.conflictsLeft = 1
	fb.onConflict = func(f *fakeBroker) {
		f.vault = &vaultPayload{Blob: blob2, Wrap: "wrap-phone", UpdatedAt: "2026-12-11T01:00:00Z"}
		f.rev = 2
	}

	meta, err := app.AddItem(ManualItemInput{
		Name: "DESK_NEW", Category: "token",
		Fields:  map[string]string{"secret": "tok-12345678", "scope": "deploy"},
		Purpose: ptrStr("桌面手动新增"),
	})
	if err != nil {
		t.Fatalf("AddItem conflict retry: %v", err)
	}
	if meta.Name != "DESK_NEW" || meta.Category != "token" || meta.Scope != "deploy" {
		t.Fatalf("meta = %+v", meta)
	}
	puts := fb.putBodies()
	if len(puts) != 2 || puts[0]["expected_rev"] != float64(1) || puts[1]["expected_rev"] != float64(2) {
		t.Fatalf("puts = %v", puts)
	}
	doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
	if doc["schema"] != "future" {
		t.Fatalf("top-level unknown field lost: %v", doc)
	}
	deleted, _ := doc["deleted"].(map[string]any)
	if deleted["id-del"] != float64(200) || deleted["id-ancient"] != float64(10) {
		t.Fatalf("tombstones lost: %v", deleted)
	}
	gotNames := strings.Join(itemNames(t, app), ",")
	if strings.Contains(gotNames, "PHONE_DELETED") {
		t.Fatalf("tombstoned item resurrected: %s", gotNames)
	}
	if !strings.Contains(gotNames, "PHONE_NEW") || !strings.Contains(gotNames, "DESK_NEW") {
		t.Fatalf("merged items missing expected entries: %s", gotNames)
	}

	// Second conflict on retry must fail without overwriting remote or mutating local state.
	beforeBlob := fb.currentVault().Blob
	fb.onConflict = nil
	fb.conflictsLeft = 5
	if _, err := app.AddItem(ManualItemInput{
		Name: "WILL_FAIL", Category: "api", Fields: map[string]string{"secret": "s"},
	}); err == nil {
		t.Fatal("double conflict must return error")
	}
	if fb.currentVault().Blob != beforeBlob || strings.Contains(strings.Join(itemNames(t, app), ","), "WILL_FAIL") {
		t.Fatal("double conflict must not overwrite remote or local vault")
	}
}

// Regression F1: requireClient/requireApprover must run after syncMu.Lock() so concurrent
// Unpair/re-pair + Unlock(Vault B) never uploads Vault B ciphertext to old Broker A.
func TestRegressionF1_RepairedBeforeSyncMuNeverUploadsToOldBroker(t *testing.T) {
	isolateConfig(t)
	brokerA := newFakeBroker(t)
	brokerA.revMode = "json"
	blobA := sealTestBlob(t, testVaultKey, `{"vault_id":"vault-A","items":[{"id":"a1","name":"A_ITEM","aliases":[],"secret":"sa","note":""}]}`)
	brokerA.setVault(blobA, "wrap-A")

	brokerB := newFakeBroker(t)
	brokerB.revMode = "json"
	keyB := []byte("fedcba9876543210fedcba9876543210")
	blobB := sealTestBlob(t, keyB, `{"vault_id":"vault-B","items":[{"id":"b1","name":"B_SECRET_ITEM","aliases":[],"secret":"sb-confidential","note":""}]}`)
	brokerB.setVault(blobB, "wrap-B")

	app := unlockedTestApp(t, brokerA.URL(), blobA)
	app.cached.Rev = 1

	app.syncMu.Lock()
	var wg sync.WaitGroup
	var addErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, addErr = app.AddItem(ManualItemInput{
			Name: "B_NEW_ITEM", Category: "api",
			Fields: map[string]string{"secret": "sk-vault-B-secret"},
		})
	}()
	time.Sleep(50 * time.Millisecond)

	plainB, err := decryptVault(blobB, keyB)
	if err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.epoch++
	app.vault.clear()
	app.cfg = config{BrokerURL: brokerB.URL(), Token: fbApproverToken, Role: "approver"}
	app.cached = vaultCache{Blob: blobB, Wrap: "wrap-B", UpdatedAt: "2026-12-11T01:00:00Z", Rev: 1}
	app.vault = &vault{key: append([]byte(nil), keyB...), plain: plainB, blob: blobB}
	app.mu.Unlock()

	app.syncMu.Unlock()
	wg.Wait()

	if len(brokerA.putBodies()) != 0 {
		t.Fatalf("F1: Vault B ciphertext leaked to old Broker A (puts=%d, addErr=%v)", len(brokerA.putBodies()), addErr)
	}
}

// Regression F3 (Desktop): 409 conflict replays on latest remote for partial UpdateItem,
// UpdateItem vs remote deletion tombstone, and ImportEnvCommit PolicySkip.
func TestRegressionF3_DesktopConflictReplaysPreservingRotationTombstoneAndImportPolicy(t *testing.T) {
	t.Run("PartialUpdatePreservesPhoneRotation", func(t *testing.T) {
		isolateConfig(t)
		fb := newFakeBroker(t)
		fb.revMode = "json"
		v1 := `{"vault_id":"v-rot","items":[{"id":"2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-OLD-REVOKED-SECRET","note":"","updated_at":100,"category":"api","purpose":"old"}]}`
		v2 := `{"vault_id":"v-rot","items":[{"id":"2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-NEW-ROTATED-ON-PHONE","note":"","updated_at":` + strconvI(time.Now().UnixMilli()-1000) + `,"category":"api","purpose":"old"}]}`
		blob1, blob2 := sealTestBlob(t, testVaultKey, v1), sealTestBlob(t, testVaultKey, v2)
		fb.setVault(blob1, "wrap-1")
		app := unlockedTestApp(t, fb.URL(), blob1)
		app.cached.Rev = 1

		fb.conflictsLeft = 1
		fb.onConflict = func(f *fakeBroker) {
			f.vault = &vaultPayload{Blob: blob2, Wrap: "wrap-1", UpdatedAt: "2026-12-11T01:00:00Z"}
			f.rev = 2
		}
		meta, err := app.UpdateItem("OPENAI_API_KEY", ManualItemInput{Purpose: ptrStr("生产环境推理")})
		if err != nil {
			t.Fatalf("UpdateItem failed: %v", err)
		}
		doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
		item := doc["items"].([]any)[0].(map[string]any)
		if item["secret"] != "sk-NEW-ROTATED-ON-PHONE" || meta.Tail != "HONE" || meta.Purpose != "生产环境推理" {
			t.Fatalf("F3: phone secret rotation rolled back: secret=%v meta=%+v", item["secret"], meta)
		}
	})

	t.Run("UpdateOnDeletedItemDoesNotResurrectTombstone", func(t *testing.T) {
		isolateConfig(t)
		fb := newFakeBroker(t)
		fb.revMode = "json"
		v1 := `{"vault_id":"v-tomb","items":[{"id":"2","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-1","note":"","updated_at":100,"category":"api"}]}`
		deletedAt := time.Now().UnixMilli() - 5000
		v2 := `{"vault_id":"v-tomb","items":[],"deleted":{"2":` + strconvI(deletedAt) + `}}`
		blob1, blob2 := sealTestBlob(t, testVaultKey, v1), sealTestBlob(t, testVaultKey, v2)
		fb.setVault(blob1, "wrap-1")
		app := unlockedTestApp(t, fb.URL(), blob1)
		app.cached.Rev = 1

		fb.conflictsLeft = 1
		fb.onConflict = func(f *fakeBroker) {
			f.vault = &vaultPayload{Blob: blob2, Wrap: "wrap-1", UpdatedAt: "2026-12-11T01:00:00Z"}
			f.rev = 2
		}
		if _, err := app.UpdateItem("OPENAI_API_KEY", ManualItemInput{Purpose: ptrStr("编辑已删条目")}); err == nil {
			t.Fatal("F3: UpdateItem on remote-deleted item must fail instead of resurrecting tombstone")
		}
		doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
		if len(doc["items"].([]any)) != 0 || doc["deleted"] == nil {
			t.Fatalf("F3: remote deletion tombstone resurrected: %v", doc)
		}
	})

	t.Run("ImportEnvCommitConflictRespectsPolicySkip", func(t *testing.T) {
		isolateConfig(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("OPENAI_API_KEY=sk-from-dotenv-12345\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fb := newFakeBroker(t)
		fb.revMode = "json"
		blob1 := sealTestBlob(t, testVaultKey, `{"vault_id":"v-imp-race","items":[]}`)
		fb.setVault(blob1, "wrap-1")
		app := unlockedTestApp(t, fb.URL(), blob1)
		app.cached.Rev = 1
		if _, err := app.ImportEnvScan([]string{dir}, nil); err != nil {
			t.Fatalf("ImportEnvScan: %v", err)
		}

		phonePlain := `{"vault_id":"v-imp-race","items":[{"id":"phone-manual-id","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-PHONE-MANUAL-SECRET","note":"","updated_at":` + strconvI(time.Now().UnixMilli()-2000) + `}]}`
		blob2 := sealTestBlob(t, testVaultKey, phonePlain)
		fb.conflictsLeft = 1
		fb.onConflict = func(f *fakeBroker) {
			f.vault = &vaultPayload{Blob: blob2, Wrap: "wrap-1", UpdatedAt: "2026-12-11T01:00:00Z"}
			f.rev = 2
		}
		res, err := app.ImportEnvCommit(nil)
		if err != nil {
			t.Fatalf("ImportEnvCommit err: %v", err)
		}
		doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
		items := doc["items"].([]any)
		if res.Added != 0 || res.Skipped != 1 || len(items) != 1 {
			t.Fatalf("F3: ImportEnvCommit violated PolicySkip: res=%+v items=%v", res, items)
		}
		only := items[0].(map[string]any)
		if only["name"] != "OPENAI_API_KEY" || only["secret"] != "sk-PHONE-MANUAL-SECRET" {
			t.Fatalf("F3: phone manual item was altered: %v", only)
		}
	})
}

// Regression F4: Lock() or vault switch during in-flight POST /v1/vault must fail closed,
// emit no vault:changed, return no metadata, and never overwrite/lock the new vault.
func TestRegressionF4_MidFlightLockAndVaultSwitchDuringPutFailClosed(t *testing.T) {
	t.Run("LockDuringPut", func(t *testing.T) {
		isolateConfig(t)
		var hook func()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/vault" && r.Method == http.MethodPost {
				if hook != nil {
					hook()
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "rev": 2, "updated_at": "2026-12-11T02:00:00Z"})
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		blob1 := sealTestBlob(t, testVaultKey, testPlainJSON)
		app := unlockedTestApp(t, srv.URL, blob1)
		app.cached.Rev = 1
		var events []string
		app.emit = func(name string) { events = append(events, name) }
		hook = func() { app.Lock() }

		meta, err := app.AddItem(ManualItemInput{
			Name: "LEAKED_AFTER_LOCK", Category: "api",
			Fields: map[string]string{"secret": "sk-12345678-TAIL", "vendor": "OpenAI"}, Purpose: ptrStr("敏感用途"),
		})
		if err == nil || meta.Name != "" || len(events) != 0 {
			t.Fatalf("F4: lock during PUT must fail closed: err=%v meta=%+v events=%v", err, meta, events)
		}
	})

	t.Run("SwitchVaultDuringPut", func(t *testing.T) {
		desktopDir, _ := isolateConfig(t)
		var hook func()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/vault" && r.Method == http.MethodPost {
				if hook != nil {
					hook()
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "rev": 2, "updated_at": "2026-12-11T02:00:00Z"})
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		blob1 := sealTestBlob(t, testVaultKey, testPlainJSON)
		key2 := []byte("fedcba9876543210fedcba9876543210")
		blob2 := sealTestBlob(t, key2, `{"vault_id":"vault-NEW-2","items":[{"id":"n1","name":"NEW_VAULT_ITEM","aliases":[],"secret":"s2","note":""}]}`)

		app := unlockedTestApp(t, srv.URL, blob1)
		app.cached.Rev = 1
		var events []string
		app.emit = func(name string) { events = append(events, name) }
		hook = func() {
			plain2, _ := decryptVault(blob2, key2)
			app.mu.Lock()
			app.epoch++
			if app.vault != nil {
				app.vault.clear()
			}
			app.cached = vaultCache{Blob: blob2, Wrap: "wrap-2", UpdatedAt: "2026-12-11T01:59:00Z"}
			_ = saveVaultCache(app.cached)
			app.vault = &vault{key: append([]byte(nil), key2...), plain: plain2, blob: blob2}
			app.mu.Unlock()
		}

		if _, err := app.AddItem(ManualItemInput{Name: "OLD_VAULT_WRITE", Category: "api", Fields: map[string]string{"secret": "sk-old-12345678"}}); err == nil {
			t.Fatal("F4: switch vault during PUT must return error")
		}
		app.mu.Lock()
		cachedBlob, unlocked := app.cached.Blob, app.vault != nil
		app.mu.Unlock()
		diskRaw, _ := os.ReadFile(filepath.Join(desktopDir, "vault-cache.json"))
		var diskCache vaultCache
		_ = json.Unmarshal(diskRaw, &diskCache)
		if !unlocked || cachedBlob != blob2 || diskCache.Blob != blob2 || len(events) != 0 {
			t.Fatalf("F4: old PUT corrupted new vault: unlocked=%v cachedOK=%v diskOK=%v events=%v",
				unlocked, cachedBlob == blob2, diskCache.Blob == blob2, events)
		}
	})
}

// Regression F9: ErrKeyChanged during write must automatically lock vault and emit vault:locked.
func TestRegressionF9_RemoteRekeyAutoLocksVault(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob1 := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob1, "wrap-1")
	app := unlockedTestApp(t, fb.URL(), blob1)
	app.cached.Rev = 1

	var events []string
	app.emit = func(name string) { events = append(events, name) }

	otherKey := []byte("fedcba9876543210fedcba9876543210")
	rekeyedBlob := sealTestBlob(t, otherKey, `{"vault_id":"vault-test-1","items":[{"id":"1","name":"REKEYED","aliases":[],"secret":"new","note":""}]}`)
	fb.setVault(rekeyedBlob, "wrap-2")

	if _, err := app.AddItem(ManualItemInput{Name: "AFTER_REKEY", Category: "api", Fields: map[string]string{"secret": "sk-attempt"}}); err == nil {
		t.Fatal("F9: write after remote rekey must fail")
	}
	if app.isVaultUnlocked() || strings.Join(events, ",") != "vault:locked" || fb.currentVault().Blob != rekeyedBlob {
		t.Fatalf("F9: remote rekey must auto-lock and preserve remote: unlocked=%v events=%v", app.isVaultUnlocked(), events)
	}
}

// Regression F10: mock-bridge.js must match Go contract on case-insensitive alias dedupe and
// rejecting clearing the last recovery code on a recovery-only item.
func TestRegressionF10_MockBridgeMatchesGoContract(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
const fs = require("fs");
const vm = require("vm");
const code = fs.readFileSync("frontend/tests/mock-bridge.js", "utf8");
const ctx = { window: { __EU_MOCK: { fixture: "empty", caps: "all" } }, setTimeout, clearTimeout, Date, Promise, Error, Object, Array, Set, Map, JSON, String, Number, RegExp, encodeURIComponent };
ctx.globalThis = ctx;
vm.runInNewContext(code, ctx);
const App = ctx.window.go.main.App;
(async () => {
  const m1 = await App.AddItem({ name: "TEST_ALIAS", category: "api", aliases: ["gh", "GH"], fields: { secret: "sk-12345678" } });
  if (JSON.stringify(m1.aliases) !== JSON.stringify(["gh"])) throw new Error("aliases not case-insensitive deduped: " + JSON.stringify(m1.aliases));
  await App.AddItem({ name: "RC_ONLY", category: "totp", fields: { recovery: "RC-1\nRC-2 (used)" } });
  let rejected = false;
  try {
    await App.UpdateItem("RC_ONLY", { fields: { recovery: "" } });
  } catch (e) { rejected = true; }
  if (!rejected) throw new Error("clearing last recovery code must be rejected");
})().catch((e) => { console.error(e.message); process.exit(1); });
`
	out, err := exec.Command(nodeBin, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("F10 mock-bridge contract mismatch: %v\n%s", err, out)
	}
}

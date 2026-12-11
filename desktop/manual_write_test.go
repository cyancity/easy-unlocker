package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

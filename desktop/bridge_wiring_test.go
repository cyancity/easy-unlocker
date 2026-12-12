package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/vaultwrite"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func TestItemDetailRevealPurposeAndClearClipboard(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	plain := `{"vault_id":"v-meta","items":[` +
		`{"id":"1","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-live-secret-9876","note":"prod note","category":"api","purpose":"初始用途","purpose_source":"auto"},` +
		`{"id":"2","name":"SHORT_PIN","aliases":[],"secret":"1234","note":""},` +
		`{"id":"3","name":"github-2fa","aliases":[],"secret":"JBSWY3DPEHPK3PXP","note":"","category":"totp","recovery_codes":[{"code":"RC-1111","used":true},{"code":"RC-2222","used":false}]},` +
		`{"id":"4","name":"totp-note","aliases":[],"secret":"ABCDEF","note":"NOTE-RC-1\nNOTE-RC-2（已用）","category":"totp"}` +
		`]}`
	blob := sealTestBlob(t, testVaultKey, plain)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	clipValue := ""
	app.clipboardSet = func(_ context.Context, v string) error { clipValue = v; return nil }
	app.clipboardGet = func(_ context.Context) (string, error) { return clipValue, nil }

	// 1) ItemDetail & Items expose v2 metadata without leaking plaintext.
	detail, err := app.ItemDetail("openai")
	if err != nil {
		t.Fatalf("ItemDetail: %v", err)
	}
	if detail.Category != "api" || detail.Tail != "9876" || detail.Purpose != "初始用途" {
		t.Fatalf("detail = %+v", detail)
	}
	rawMeta, _ := json.Marshal(detail)
	if strings.Contains(string(rawMeta), "sk-live-secret") || strings.Contains(string(rawMeta), "prod note") {
		t.Fatalf("ItemDetail leaked plaintext: %s", rawMeta)
	}
	shortMeta, err := app.ItemDetail("SHORT_PIN")
	if err != nil || shortMeta.Tail != "" {
		t.Fatalf("short secret must not expose tail: meta=%+v err=%v", shortMeta, err)
	}
	totpMeta, err := app.ItemDetail("github-2fa")
	if err != nil || totpMeta.RecoveryTotal != 2 || totpMeta.RecoveryUsed != 1 || totpMeta.Tail != "" {
		t.Fatalf("totp meta = %+v err=%v", totpMeta, err)
	}

	// 2) RevealItem returns secret, note, and recovery codes.
	sec, err := app.RevealItem("OPENAI_API_KEY", "secret")
	if err != nil || sec != "sk-live-secret-9876" {
		t.Fatalf("RevealItem(secret) = %v, %v", sec, err)
	}
	note, err := app.RevealItem("OPENAI_API_KEY", "note")
	if err != nil || note != "prod note" {
		t.Fatalf("RevealItem(note) = %v, %v", note, err)
	}
	rec, err := app.RevealItem("github-2fa", "recovery")
	if err != nil {
		t.Fatalf("RevealItem(recovery): %v", err)
	}
	codes, ok := rec.([]recoveryCodeEntry)
	if !ok || len(codes) != 2 || codes[0].Code != "RC-1111" || !codes[0].Used || codes[1].Code != "RC-2222" || codes[1].Used {
		t.Fatalf("unexpected recovery codes: %#v", rec)
	}
	recFallback, err := app.RevealItem("totp-note", "recovery")
	if err != nil {
		t.Fatalf("RevealItem(recovery note fallback): %v", err)
	}
	fbCodes := recFallback.([]recoveryCodeEntry)
	if len(fbCodes) != 2 || fbCodes[0].Code != "NOTE-RC-1" || fbCodes[0].Used || fbCodes[1].Code != "NOTE-RC-2" || !fbCodes[1].Used {
		t.Fatalf("unexpected note fallback recovery codes: %#v", fbCodes)
	}
	if _, err := app.RevealItem("OPENAI_API_KEY", "bogus"); err == nil {
		t.Fatal("expected unsupported field error")
	}

	// 3) SetItemPurpose syncs via expected_rev and sets purpose_source=user.
	if err := app.SetItemPurpose("OPENAI_API_KEY", "用于脚本调用 OpenAI"); err != nil {
		t.Fatalf("SetItemPurpose: %v", err)
	}
	updatedDetail, err := app.ItemDetail("OPENAI_API_KEY")
	if err != nil || updatedDetail.Purpose != "用于脚本调用 OpenAI" || updatedDetail.PurposeSource != "user" {
		t.Fatalf("updated detail = %+v err=%v", updatedDetail, err)
	}
	if puts := fb.putBodies(); len(puts) != 1 || puts[0]["expected_rev"] != float64(1) {
		t.Fatalf("SetItemPurpose puts = %v", puts)
	}

	// 4) ClearClipboard clears matching secret, preserves unrelated user clipboard.
	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	if clipValue != "sk-live-secret-9876" {
		t.Fatalf("clipValue = %q", clipValue)
	}
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if clipValue != "" {
		t.Fatalf("clipboard not cleared: %q", clipValue)
	}
	if err := app.CopyItem("OPENAI_API_KEY", "secret"); err != nil {
		t.Fatal(err)
	}
	clipValue = "user-copied-something-else"
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if clipValue != "user-copied-something-else" {
		t.Fatalf("ClearClipboard overwrote unrelated user clipboard: %q", clipValue)
	}

	// 5) Locked vault hard-refuses RevealItem, ItemDetail, SetItemPurpose.
	app.Lock()
	for _, field := range []string{"secret", "note", "recovery"} {
		if _, err := app.RevealItem("OPENAI_API_KEY", field); err == nil {
			t.Fatalf("locked vault must refuse RevealItem(%s)", field)
		}
	}
	if _, err := app.ItemDetail("OPENAI_API_KEY"); err == nil {
		t.Fatal("locked vault must refuse ItemDetail")
	}
	if err := app.SetItemPurpose("OPENAI_API_KEY", "x"); err == nil {
		t.Fatal("locked vault must refuse SetItemPurpose")
	}
}

// Regression: desktop SetItemPurpose("") must write empty-string sentinels so a stale
// device copy cannot resurrect purpose metadata through item-level merge.
func TestSetItemPurposeClearSurvivesMergeWithStaleCopy(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	plain := `{"vault_id":"v-purpose-clear","items":[` +
		`{"id":"1","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-fixture","note":"","updated_at":100,` +
		`"purpose":"旧用途","purpose_short":"旧短用途","purpose_source":"user"}` +
		`]}`
	staleBlob := sealTestBlob(t, testVaultKey, plain)
	fb.setVault(staleBlob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), staleBlob)

	if err := app.SetItemPurpose("OPENAI_API_KEY", ""); err != nil {
		t.Fatalf("SetItemPurpose clear: %v", err)
	}
	clearedPlain, err := decryptVault(fb.currentVault().Blob, testVaultKey)
	if err != nil {
		t.Fatalf("decrypt uploaded vault: %v", err)
	}
	stalePlain, err := decryptVault(staleBlob, testVaultKey)
	if err != nil {
		t.Fatalf("decrypt stale vault: %v", err)
	}
	merged := vaultwrite.Merge(clearedPlain, stalePlain).Plaintext
	if len(merged.Items) != 1 {
		t.Fatalf("merged items = %+v", merged.Items)
	}
	extra := merged.Items[0].Extra
	for _, key := range []string{"purpose", "purpose_short", "purpose_source"} {
		if string(extra[key]) != `""` {
			t.Fatalf("merged %s = %s, want empty-string sentinel; all extra=%v", key, extra[key], extra)
		}
	}
}

func TestSetItemPurposeDivergentClearDoesNotResurrectPurposeShort(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	desktopPlain := `{"vault_id":"v-purpose-divergent-desktop","items":[` +
		`{"id":"1","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-fixture","note":"","updated_at":100,` +
		`"purpose":"旧桌面用途","purpose_source":"user"}` +
		`]}`
	androidPlain := `{"vault_id":"v-purpose-divergent-desktop","items":[` +
		`{"id":"1","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-fixture","note":"","updated_at":150,` +
		`"purpose":"安卓新用途。第二句","purpose_short":"安卓新用途","purpose_source":"user"}` +
		`]}`
	desktopBlob := sealTestBlob(t, testVaultKey, desktopPlain)
	androidBlob := sealTestBlob(t, testVaultKey, androidPlain)
	fb.setVault(desktopBlob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), desktopBlob)

	beforeClear, err := decryptVault(desktopBlob, testVaultKey)
	if err != nil {
		t.Fatalf("decrypt desktop base vault: %v", err)
	}
	if len(beforeClear.Items) != 1 {
		t.Fatalf("desktop base items = %+v", beforeClear.Items)
	}
	if _, ok := beforeClear.Items[0].Extra["purpose_short"]; ok {
		t.Fatal("test setup must start from a desktop copy without purpose_short")
	}
	androidCopy, err := decryptVault(androidBlob, testVaultKey)
	if err != nil {
		t.Fatalf("decrypt android divergent vault: %v", err)
	}
	if len(androidCopy.Items) != 1 || string(androidCopy.Items[0].Extra["purpose_short"]) != `"安卓新用途"` {
		t.Fatalf("android divergent copy does not carry the updated purpose_short: %+v", androidCopy.Items)
	}

	if err := app.SetItemPurpose("OPENAI_API_KEY", ""); err != nil {
		t.Fatalf("SetItemPurpose clear: %v", err)
	}
	clearedPlain, err := decryptVault(fb.currentVault().Blob, testVaultKey)
	if err != nil {
		t.Fatalf("decrypt uploaded vault: %v", err)
	}

	for _, tc := range []struct {
		name          string
		local, remote vaultwrite.Plaintext
	}{
		{name: "clear-local-android-remote", local: clearedPlain, remote: androidCopy},
		{name: "android-local-clear-remote", local: androidCopy, remote: clearedPlain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := vaultwrite.Merge(tc.local, tc.remote).Plaintext
			if len(merged.Items) != 1 {
				t.Fatalf("merged items = %+v", merged.Items)
			}
			extra := merged.Items[0].Extra
			for _, key := range []string{"purpose", "purpose_short", "purpose_source"} {
				if string(extra[key]) != `""` {
					t.Fatalf("merged %s = %s, want empty-string sentinel; all extra=%v", key, extra[key], extra)
				}
			}
		})
	}
}

func TestSetItemPurposeWritesPurposeShort(t *testing.T) {
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	plain := `{"vault_id":"v-purpose-write","items":[` +
		`{"id":"1","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-fixture","note":"","updated_at":100}` +
		`]}`
	blob := sealTestBlob(t, testVaultKey, plain)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	if err := app.SetItemPurpose("OPENAI_API_KEY", "新用途。第二句"); err != nil {
		t.Fatalf("SetItemPurpose write: %v", err)
	}
	written, err := decryptVault(fb.currentVault().Blob, testVaultKey)
	if err != nil {
		t.Fatalf("decrypt uploaded vault: %v", err)
	}
	if len(written.Items) != 1 {
		t.Fatalf("written items = %+v", written.Items)
	}
	extra := written.Items[0].Extra
	if string(extra["purpose"]) != `"新用途。第二句"` || string(extra["purpose_short"]) != `"新用途"` || string(extra["purpose_source"]) != `"user"` {
		t.Fatalf("purpose write extra = %v", extra)
	}
}

func TestImportEnvFullFlowReadOnlyNoLeakAndCommit(t *testing.T) {
	isolateConfig(t)
	origRoots := importCandidateRootsFn
	t.Cleanup(func() { importCandidateRootsFn = origRoots })

	root := t.TempDir()
	projA := filepath.Join(root, "projA")
	projB := filepath.Join(root, "projB")
	if err := os.MkdirAll(filepath.Join(projA, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o700); err != nil {
		t.Fatal(err)
	}

	envAContent := strings.Join([]string{
		"# comment",
		"OPENAI_API_KEY=sk-manual-value-from-env",
		"ANTHROPIC_API_KEY=sk-ant-secret-alpha-1111",
		"GEMINI_API_KEY=gem-secret-beta-2222",
		"LINEAR_API_KEY=lin-secret-gamma-3333",
		"RESEND_API_KEY=re-secret-delta-4444",
		"SLACK_BOT_TOKEN=xoxb-secret-epsilon-5555",
		"DATABASE_URL=postgres://user:db-secret-zeta-6666@db.internal/app",
		"GITHUB_TOTP_SECRET=totp-secret-eta-7777",
		"ADMIN_PASSWORD=login-secret-theta-8888",
		`DEPLOY_PRIVATE_KEY="line1-secret-iota\nline2-secret-kappa"`,
		"TOKEN=ambig-secret-lambda-9999",
		"KEY=skip-me-secret-mu-0000",
		"PORT=8080",
		"NODE_ENV=production",
		"LOG_LEVEL=info",
		"DEBUG=false",
		"TZ=UTC",
		"APP_ENV=prod",
		"PUBLIC_SITE_NAME=demo",
		"APP_PORT=3000",
		"",
	}, "\n")
	envAPath := filepath.Join(projA, ".env")
	if err := os.WriteFile(envAPath, []byte(envAContent), 0o600); err != nil {
		t.Fatal(err)
	}
	// .env.example must be ignored.
	examplePath := filepath.Join(projA, ".env.example")
	if err := os.WriteFile(examplePath, []byte("EXAMPLE_ONLY_KEY=example-secret-should-not-scan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Bad file with unclosed quote in projB.
	badEnvPath := filepath.Join(projB, ".env")
	badContent := "BROKEN_KEY=\"unclosed-secret-omega\n"
	if err := os.WriteFile(badEnvPath, []byte(badContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Also test symlink rejection on non-Windows.
	var symPath string
	if runtime.GOOS != "windows" {
		symPath = filepath.Join(projB, ".env.local")
		if err := os.Symlink(envAPath, symPath); err != nil {
			t.Fatal(err)
		}
	}

	statBeforeA, err := os.Stat(envAPath)
	if err != nil {
		t.Fatal(err)
	}
	statBeforeBad, err := os.Stat(badEnvPath)
	if err != nil {
		t.Fatal(err)
	}

	importCandidateRootsFn = func() []string { return []string{root} }

	fb := newFakeBroker(t)
	fb.revMode = "json"
	// Existing vault has manual OPENAI_API_KEY (must NOT be overwritten) + already-imported SLACK_BOT_TOKEN with same value.
	existingPlain := `{"vault_id":"v-imp","deleted":{"old":1700000000000},"items":[` +
		`{"id":"m1","name":"OPENAI_API_KEY","aliases":[],"secret":"manual-original-secret","note":""},` +
		`{"id":"d1","name":"SLACK_BOT_TOKEN","aliases":[],"secret":"xoxb-secret-epsilon-5555","note":"","origin":"dotenv"}` +
		`]}`
	blob := sealTestBlob(t, testVaultKey, existingPlain)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)

	var progressStages []string
	app.emitData = func(name string, data ...any) {
		if name == "import:progress" && len(data) > 0 {
			if m, ok := data[0].(map[string]any); ok {
				if st, _ := m["stage"].(string); st != "" {
					progressStages = append(progressStages, st)
				}
			}
		}
	}

	// 1) ImportEnvLocations discovers root, ignores .env.example, counts repo, detects symlink if present.
	locs, err := app.ImportEnvLocations()
	if err != nil {
		t.Fatalf("ImportEnvLocations: %v", err)
	}
	if len(locs.Locations) != 1 || locs.Locations[0].Path != root {
		t.Fatalf("locations = %+v", locs.Locations)
	}
	if locs.Repos.Count != 1 {
		t.Fatalf("repos count = %d, want 1", locs.Repos.Count)
	}
	if symPath != "" && len(locs.Locations[0].BadFiles) == 0 {
		t.Fatalf("expected symlink .env.local to be reported in bad_files: %+v", locs.Locations[0])
	}

	// 2) Pending count works while unlocked and returns 0 while locked.
	if pending := app.ImportEnvPendingCount(); pending == 0 {
		t.Fatal("expected positive ImportEnvPendingCount while unlocked")
	}

	// 3) ImportEnvScan skips bad files, emits progress, returns preview + paginates via ImportEnvMore, NEVER leaks values.
	skipFiles := []string{badEnvPath}
	if symPath != "" {
		skipFiles = append(skipFiles, symPath)
	}
	review, err := app.ImportEnvScan([]string{root}, skipFiles)
	if err != nil {
		t.Fatalf("ImportEnvScan: %v", err)
	}
	if review.Stats.EnvFiles != 1 || review.Stats.Sent != 0 {
		t.Fatalf("stats = %+v", review.Stats)
	}
	if len(progressStages) < 5 {
		t.Fatalf("expected all 5 progress stages, got %v", progressStages)
	}
	// Preview cap: api has 5 keys (OPENAI, ANTHROPIC, GEMINI, LINEAR, RESEND), preview returns 3; ImportEnvMore fetches remaining 2.
	var apiGroup *importSortedGroup
	for i := range review.Sorted {
		if review.Sorted[i].Cat == "api" {
			apiGroup = &review.Sorted[i]
		}
	}
	if apiGroup == nil || apiGroup.Count != 5 || len(apiGroup.Rows) != 3 {
		t.Fatalf("api group preview = %+v, want count=5 rows=3", apiGroup)
	}
	moreAPI, err := app.ImportEnvMore("api", 3, 50)
	if err != nil || moreAPI.Total != 5 || len(moreAPI.Rows) != 2 {
		t.Fatalf("ImportEnvMore(api) = %+v err=%v", moreAPI, err)
	}
	// Config preview cap is 6; we have 8 config vars, so ImportEnvMore("__config", 6, 50) returns 2.
	if review.Config.Count != 8 || len(review.Config.Rows) != 6 {
		t.Fatalf("config preview = %+v, want count=8 rows=6", review.Config)
	}
	moreCfg, err := app.ImportEnvMore("__config", 6, 50)
	if err != nil || moreCfg.Total != 8 || len(moreCfg.Config) != 2 {
		t.Fatalf("ImportEnvMore(__config) = %+v err=%v", moreCfg, err)
	}
	payload, err := app.ImportEnvPayload()
	if err != nil || payload.Total != 0 {
		t.Fatalf("ImportEnvPayload = %+v err=%v", payload, err)
	}

	// Verify ZERO plaintext values appear anywhere in scan/more/payload JSON!
	secrets := []string{
		"sk-manual-value-from-env", "sk-ant-secret-alpha-1111", "gem-secret-beta-2222",
		"lin-secret-gamma-3333", "re-secret-delta-4444", "xoxb-secret-epsilon-5555",
		"db-secret-zeta-6666", "totp-secret-eta-7777", "login-secret-theta-8888",
		"line1-secret-iota", "line2-secret-kappa", "ambig-secret-lambda-9999",
		"skip-me-secret-mu-0000", "example-secret-should-not-scan", "unclosed-secret-omega",
	}
	for _, obj := range []any{locs, review, moreAPI, moreCfg, payload} {
		raw, _ := json.Marshal(obj)
		text := string(raw)
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Fatalf("plaintext secret %q leaked in bridge response: %s", s, text)
			}
		}
	}

	// 4) Invalid category in decisions is rejected before touching broker.
	if _, err := app.ImportEnvCommit(map[string]string{"TOKEN": "evil-cat"}); err == nil {
		t.Fatal("expected invalid category error")
	}

	// 5) ImportEnvCommit merges via vaultfile, writes origin:"dotenv" + updated_at, uploads via expected_rev.
	beforeCommit := time.Now().UnixMilli()
	res, err := app.ImportEnvCommit(map[string]string{
		"TOKEN": "token",
		"KEY":   "none",
		"PORT":  "take",
	})
	if err != nil {
		t.Fatalf("ImportEnvCommit: %v", err)
	}
	// Check commit result contains no plaintext!
	commitJSON, _ := json.Marshal(res)
	for _, s := range secrets {
		if strings.Contains(string(commitJSON), s) {
			t.Fatalf("plaintext secret %q leaked in commit response: %s", s, commitJSON)
		}
	}
	if res.Duplicate != 1 {
		t.Fatalf("expected 1 duplicate (SLACK_BOT_TOKEN), got %+v", res)
	}
	if res.Skipped != 1 {
		t.Fatalf("expected 1 skipped (manual OPENAI_API_KEY), got %+v", res)
	}
	if res.Added != 10 || len(res.Keys) != 10 {
		t.Fatalf("expected 10 added items (4 api + db + totp + login + key + TOKEN + PORT), got %+v", res)
	}
	puts := fb.putBodies()
	if len(puts) != 1 || puts[0]["expected_rev"] != float64(1) {
		t.Fatalf("expected 1 vault PUT with expected_rev=1, got %v", puts)
	}

	// Inspect decrypted uploaded vault on broker.
	doc := openTestBlob(t, testVaultKey, fb.currentVault().Blob)
	byName := map[string]map[string]any{}
	for _, raw := range doc["items"].([]any) {
		m := raw.(map[string]any)
		byName[m["name"].(string)] = m
	}
	if byName["OPENAI_API_KEY"]["secret"] != "manual-original-secret" {
		t.Fatalf("manual item was overwritten: %v", byName["OPENAI_API_KEY"])
	}
	if _, exists := byName["KEY"]; exists {
		t.Fatal("KEY marked as 'none' must not be imported")
	}
	if byName["ANTHROPIC_API_KEY"]["origin"] != "dotenv" || byName["ANTHROPIC_API_KEY"]["category"] != "api" {
		t.Fatalf("ANTHROPIC_API_KEY missing origin/category: %v", byName["ANTHROPIC_API_KEY"])
	}
	if byName["ANTHROPIC_API_KEY"]["purpose"] != "ANTHROPIC 接口密钥" || byName["ANTHROPIC_API_KEY"]["purpose_short"] != "ANTHROPIC 接口密钥" || byName["ANTHROPIC_API_KEY"]["purpose_source"] != "auto" {
		t.Fatalf("ANTHROPIC_API_KEY missing synchronized purpose metadata: %v", byName["ANTHROPIC_API_KEY"])
	}
	if ts, _ := byName["ANTHROPIC_API_KEY"]["updated_at"].(float64); int64(ts) < beforeCommit {
		t.Fatalf("ANTHROPIC_API_KEY updated_at = %v, want >= %d", ts, beforeCommit)
	}
	if byName["DEPLOY_PRIVATE_KEY"]["note"] != "line1-secret-iota\nline2-secret-kappa" || byName["DEPLOY_PRIVATE_KEY"]["secret"] != "" {
		t.Fatalf("multiline key should land in note: %v", byName["DEPLOY_PRIVATE_KEY"])
	}
	if byName["PORT"]["secret"] != "8080" || byName["TOKEN"]["category"] != "token" {
		t.Fatalf("decision overrides not applied: PORT=%v TOKEN=%v", byName["PORT"], byName["TOKEN"])
	}

	// 6) Original .env files are 100% untouched (bytes & mtime unchanged).
	afterA, _ := os.ReadFile(envAPath)
	if string(afterA) != envAContent {
		t.Fatal("original .env file content was modified")
	}
	statAfterA, _ := os.Stat(envAPath)
	if !statAfterA.ModTime().Equal(statBeforeA.ModTime()) {
		t.Fatal("original .env file mtime changed")
	}
	afterBad, _ := os.ReadFile(badEnvPath)
	if string(afterBad) != badContent {
		t.Fatal("bad .env file content was modified")
	}
	statAfterBad, _ := os.Stat(badEnvPath)
	if !statAfterBad.ModTime().Equal(statBeforeBad.ModTime()) {
		t.Fatal("bad .env file mtime changed")
	}

	// 7) Locked vault refuses ImportEnvCommit and returns 0 pending.
	app.Lock()
	if n := app.ImportEnvPendingCount(); n != 0 {
		t.Fatalf("locked vault ImportEnvPendingCount = %d, want 0", n)
	}
	if _, err := app.ImportEnvCommit(nil); err == nil {
		t.Fatal("locked vault must refuse ImportEnvCommit")
	}
}

func TestImportEnvPickFolderAndRestoreBindings(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("STRIPE_API_KEY=sk_test_1234567890\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fb := newFakeBroker(t)
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	app.openDirDialog = func(_ context.Context, _ wailsRuntime.OpenDialogOptions) (string, error) {
		return dir, nil
	}
	picked, err := app.ImportEnvPickFolder()
	if err != nil || picked == nil || picked.Files != 1 {
		t.Fatalf("ImportEnvPickFolder = %+v, %v", picked, err)
	}
	app.openDirDialog = func(_ context.Context, _ wailsRuntime.OpenDialogOptions) (string, error) {
		return "", nil
	}
	cancelled, err := app.ImportEnvPickFolder()
	if err != nil || cancelled != nil {
		t.Fatalf("cancelled ImportEnvPickFolder = %+v, %v", cancelled, err)
	}

	// RestoreSources & RestoreFrom & RestorePickFile & Biometric
	sources, err := app.RestoreSources()
	if err != nil || len(sources) != 1 || sources[0].ID != "gateway" {
		t.Fatalf("RestoreSources = %+v, %v", sources, err)
	}
	if err := app.RestoreFrom("gateway"); err != nil {
		t.Fatalf("RestoreFrom(gateway): %v", err)
	}
	if err := app.RestoreFrom("unknown"); err == nil {
		t.Fatal("expected error for unknown restore source")
	}

	backupPath := filepath.Join(dir, "backup.eu1")
	if err := os.WriteFile(backupPath, []byte(blob), 0o600); err != nil {
		t.Fatal(err)
	}
	app.openFileDialog = func(_ context.Context, _ wailsRuntime.OpenDialogOptions) (string, error) {
		return backupPath, nil
	}
	fsrc, err := app.RestorePickFile()
	if err != nil || fsrc == nil || fsrc.Kind != "file" || fsrc.Label != "backup.eu1" {
		t.Fatalf("RestorePickFile = %+v, %v", fsrc, err)
	}
	if err := app.RestoreFrom("file"); err != nil {
		t.Fatalf("RestoreFrom(file): %v", err)
	}

	// Invalid backup file must be rejected.
	badBackup := filepath.Join(dir, "bad.eu1")
	if err := os.WriteFile(badBackup, []byte(`{"not":"a-vault"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app.openFileDialog = func(_ context.Context, _ wailsRuntime.OpenDialogOptions) (string, error) {
		return badBackup, nil
	}
	if _, err := app.RestorePickFile(); err == nil {
		t.Fatal("expected invalid backup file to be rejected")
	}

	if app.BiometricAvailable() {
		t.Fatal("BiometricAvailable must honestly report false on desktop without native bio implementation")
	}
	if err := app.EnableBiometricUnlock(); err == nil {
		t.Fatal("EnableBiometricUnlock must return honest unsupported error")
	}
}

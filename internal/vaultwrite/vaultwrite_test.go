package vaultwrite

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func strPtr(s string) *string { return &s }

// sealAndroidFixture constructs a vault.eu1 blob matching Android VaultCrypto.kt independently.
func sealAndroidFixture(t *testing.T, key []byte, plainJSON string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, _ := cipher.NewGCM(block)
	salt := make([]byte, 16)
	nonce := make([]byte, 12)
	_, _ = rand.Read(salt)
	_, _ = rand.Read(nonce)
	ct := gcm.Seal(nil, nonce, []byte(plainJSON), []byte("easy-unlocker-vault"))
	raw, _ := json.Marshal(map[string]any{
		"v": 1, "kdf": "argon2id", "ops": 3, "memKiB": 65536,
		"salt":       base64.StdEncoding.EncodeToString(salt),
		"nonce":      base64.StdEncoding.EncodeToString(nonce),
		"ciphertext": base64.StdEncoding.EncodeToString(ct),
	})
	return string(raw)
}

type fakeRemote struct {
	blob          string
	wrap          string
	rev           int64
	conflictsLeft int
	onConflict    func(r *fakeRemote)
	beforeFetch   func()
	beforePut     func()
	puts          []int64
	fetches       int
}

func (f *fakeRemote) Fetch(_ context.Context, _ int64) (RemoteVault, FetchState, error) {
	f.fetches++
	if f.beforeFetch != nil {
		f.beforeFetch()
	}
	if f.blob == "" {
		return RemoteVault{}, FetchMissing, nil
	}
	return RemoteVault{Blob: f.blob, Wrap: f.wrap, UpdatedAt: "2026-12-11T00:00:00Z", Rev: f.rev}, FetchOK, nil
}

func (f *fakeRemote) Put(_ context.Context, blob, wrap string, expectedRev int64) (PutResult, error) {
	if f.beforePut != nil {
		f.beforePut()
	}
	f.puts = append(f.puts, expectedRev)
	if f.conflictsLeft > 0 {
		f.conflictsLeft--
		if f.onConflict != nil {
			f.onConflict(f)
		}
		return PutResult{}, ErrConflict
	}
	if expectedRev > 0 && expectedRev != f.rev {
		return PutResult{}, ErrConflict
	}
	f.blob, f.wrap = blob, wrap
	f.rev++
	return PutResult{UpdatedAt: "2026-12-11T00:01:00Z", Rev: f.rev}, nil
}

func TestAddAndUpdateItemSingleMultiFieldAndMultilineJSON(t *testing.T) {
	p := Plaintext{
		VaultID: "v-1",
		Items: []Item{{
			ID: "id-existing", Name: "EXISTING_KEY", Aliases: []string{"ext"},
			Secret: "old-secret", Note: "", UpdatedAt: 100,
			Extra: map[string]json.RawMessage{"android_custom": json.RawMessage(`{"keep":true}`)},
		}},
	}

	// 1) Add single-value API key.
	addedAPI, err := AddItem(&p, ItemInput{
		Name:     "OPENAI_API_KEY",
		Category: "api",
		Aliases:  []string{"openai", "OPENAI"},
		Fields:   map[string]string{"secret": "sk-test-value-1234", "vendor": "OpenAI", "var_name": "OPENAI_API_KEY"},
		Purpose:  strPtr("脚本调用 GPT"),
	}, 200)
	if err != nil {
		t.Fatalf("AddItem api: %v", err)
	}
	if addedAPI.Name != "OPENAI_API_KEY" || len(addedAPI.Aliases) != 1 || addedAPI.Aliases[0] != "openai" || addedAPI.UpdatedAt != 200 {
		t.Fatalf("unexpected addedAPI: %+v", addedAPI)
	}

	// 2) Add multi-field DB credential.
	addedDB, err := AddItem(&p, ItemInput{
		Name:     "PROD_DB",
		Category: "db",
		Fields: map[string]string{
			"title": "生产库", "host": "pg.internal", "port": "5432",
			"username": "app", "database": "orders", "secret": "db-pass-999",
		},
		Purpose: strPtr("订单数据库"),
	}, 210)
	if err != nil {
		t.Fatalf("AddItem db: %v", err)
	}
	if string(addedDB.Extra["host"]) != `"pg.internal"` || string(addedDB.Extra["category"]) != `"db"` {
		t.Fatalf("db extra = %v", addedDB.Extra)
	}

	// 3) Add multi-line JSON file content (only note, empty secret).
	saJSON := "{\n  \"type\": \"service_account\",\n  \"project_id\": \"demo\",\n  \"private_key\": \"-----BEGIN PRIVATE KEY-----\\nABC\\n-----END PRIVATE KEY-----\"\n}"
	addedJSON, err := AddItem(&p, ItemInput{
		Name:     "gcp-sa-json",
		Category: "key",
		Fields:   map[string]string{"title": "GCP 服务账号", "key_type": "JSON", "note": saJSON},
		Purpose:  strPtr("CI 上传"),
	}, 220)
	if err != nil {
		t.Fatalf("AddItem multiline json: %v", err)
	}
	if addedJSON.Secret != "" || addedJSON.Note != saJSON {
		t.Fatalf("multiline json altered: secret=%q note=%q", addedJSON.Secret, addedJSON.Note)
	}

	// 4) UpdateItem: partial update preserves existing secret & unknown android_custom extra.
	updated, err := UpdateItem(&p, "existing_key", ItemInput{
		Name:     "RENAMED_KEY",
		Category: "token",
		Fields:   map[string]string{"scope": "read:all"},
		Purpose:  strPtr("新用途"),
	}, 300)
	if err != nil {
		t.Fatalf("UpdateItem: %v", err)
	}
	if updated.ID != "id-existing" || updated.Name != "RENAMED_KEY" || updated.Secret != "old-secret" || updated.UpdatedAt != 300 {
		t.Fatalf("updated = %+v", updated)
	}
	if string(updated.Extra["android_custom"]) != `{"keep":true}` || string(updated.Extra["purpose_source"]) != `"user"` || string(updated.Extra["purpose_short"]) != `"新用途"` {
		t.Fatalf("updated extra = %v", updated.Extra)
	}

	// 5) UpdateItem clearing purpose and missing item rejection.
	cleared, err := UpdateItem(&p, "RENAMED_KEY", ItemInput{Purpose: strPtr("")}, 310)
	if err != nil {
		t.Fatalf("UpdateItem clear purpose: %v", err)
	}
	for _, key := range []string{"purpose", "purpose_short", "purpose_source"} {
		if string(cleared.Extra[key]) != `""` {
			t.Fatalf("clearing purpose must write the whole group as empty-string sentinels: %s missing in %v", key, cleared.Extra)
		}
	}
	if _, err := UpdateItem(&p, "NO_SUCH_ITEM", ItemInput{Fields: map[string]string{"secret": "x"}}, 320); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("missing item err = %v, want ErrItemNotFound", err)
	}
}

// Regression: a desktop-side purpose clear must survive merging with a stale copy that still has the old metadata.
func TestClearedPurposeSurvivesMergeWithStaleCopy(t *testing.T) {
	stale := Plaintext{
		VaultID: "v-purpose",
		Items: []Item{{
			ID: "id-purpose", Name: "OPENAI_API_KEY", Aliases: []string{}, Secret: "secret", UpdatedAt: 100,
			Extra: map[string]json.RawMessage{
				"purpose":        json.RawMessage(`"旧用途"`),
				"purpose_short":  json.RawMessage(`"旧短用途"`),
				"purpose_source": json.RawMessage(`"user"`),
			},
		}},
	}
	cleared := ClonePlaintext(stale)
	if _, err := UpdateItem(&cleared, "OPENAI_API_KEY", ItemInput{Purpose: strPtr("")}, 200); err != nil {
		t.Fatalf("UpdateItem clear purpose: %v", err)
	}

	merged := Merge(cleared, stale).Plaintext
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

func TestDivergentPurposeClearCoversWholeGroupBothDirections(t *testing.T) {
	desktopBase := Plaintext{
		VaultID: "v-purpose-divergent",
		Items: []Item{{
			ID: "id-purpose", Name: "OPENAI_API_KEY", Aliases: []string{}, Secret: "secret", UpdatedAt: 100,
			Extra: map[string]json.RawMessage{
				"vendor":         json.RawMessage(`"OpenAI"`),
				"purpose":        json.RawMessage(`"旧桌面用途"`),
				"purpose_source": json.RawMessage(`"user"`),
			},
		}},
	}
	if _, ok := desktopBase.Items[0].Extra["purpose_short"]; ok {
		t.Fatal("test setup must start from a desktop copy without purpose_short")
	}
	androidCopy := ClonePlaintext(desktopBase)
	androidCopy.Items[0].UpdatedAt = 150
	androidCopy.Items[0].Extra["purpose"] = json.RawMessage(`"安卓新用途。第二句"`)
	androidCopy.Items[0].Extra["purpose_short"] = json.RawMessage(`"安卓新用途"`)

	cleared := ClonePlaintext(desktopBase)
	if _, err := UpdateItem(&cleared, "OPENAI_API_KEY", ItemInput{Purpose: strPtr("")}, 200); err != nil {
		t.Fatalf("UpdateItem clear purpose: %v", err)
	}

	for _, tc := range []struct {
		name          string
		local, remote Plaintext
	}{
		{name: "clear-local-stale-remote", local: cleared, remote: androidCopy},
		{name: "stale-local-clear-remote", local: androidCopy, remote: cleared},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := Merge(tc.local, tc.remote).Plaintext
			if len(merged.Items) != 1 {
				t.Fatalf("merged items = %+v", merged.Items)
			}
			extra := merged.Items[0].Extra
			for _, key := range []string{"purpose", "purpose_short", "purpose_source"} {
				if string(extra[key]) != `""` {
					t.Fatalf("merged %s = %s, want empty-string sentinel; all extra=%v", key, extra[key], extra)
				}
			}
			if string(extra["vendor"]) != `"OpenAI"` {
				t.Fatalf("unrelated loser/winner metadata must survive: %v", extra)
			}
		})
	}
}

func TestDuplicateNameAndValidationNeverLeakValues(t *testing.T) {
	p := Plaintext{
		VaultID: "v-1",
		Items: []Item{
			{ID: "1", Name: "GITHUB", Aliases: []string{"gh"}, Secret: "s1", UpdatedAt: 10},
			{ID: "2", Name: "OPENAI", Aliases: []string{}, Secret: "s2", UpdatedAt: 10},
		},
	}

	// Duplicate primary name & duplicate alias on AddItem.
	for _, dup := range []ItemInput{
		{Name: "github", Category: "login", Fields: map[string]string{"secret": "SUPER_SECRET_1"}},
		{Name: "GH", Category: "login", Fields: map[string]string{"secret": "SUPER_SECRET_2"}},
		{Name: "NEW", Aliases: []string{"openai"}, Category: "api", Fields: map[string]string{"secret": "SUPER_SECRET_3"}},
	} {
		_, err := AddItem(&p, dup, 20)
		if !errors.Is(err, ErrDuplicateName) {
			t.Fatalf("AddItem(%q) err=%v, want ErrDuplicateName", dup.Name, err)
		}
		if strings.Contains(err.Error(), "SUPER_SECRET") {
			t.Fatalf("error leaked secret value: %v", err)
		}
	}

	// Duplicate rename on UpdateItem.
	if _, err := UpdateItem(&p, "OPENAI", ItemInput{Name: "gh"}, 20); !errors.Is(err, ErrDuplicateName) {
		t.Fatalf("UpdateItem duplicate rename err=%v, want ErrDuplicateName", err)
	}

	// Invalid category, unknown field, reserved name, empty value -> never leak field values.
	for _, bad := range []ItemInput{
		{Name: "A", Category: "bogus", Fields: map[string]string{"secret": "VAL_LEAK_1"}},
		{Name: "A", Category: "api", Fields: map[string]string{"secret": "VAL_LEAK_2", "id": "VAL_LEAK_3"}},
		{Name: "#items", Category: "api", Fields: map[string]string{"secret": "VAL_LEAK_4"}},
		{Name: "A", Category: "api", Fields: map[string]string{"vendor": "OpenAI"}},
	} {
		_, err := AddItem(&p, bad, 20)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("AddItem(%+v) err=%v, want ErrInvalidInput", bad.Name, err)
		}
		if strings.Contains(err.Error(), "VAL_LEAK") {
			t.Fatalf("validation error leaked field value: %v", err)
		}
	}
}

func TestCommitLockedFailClosed(t *testing.T) {
	blob := sealAndroidFixture(t, testKey, `{"vault_id":"v-1","items":[]}`)
	rem := &fakeRemote{blob: blob, wrap: "w", rev: 1}

	// Empty key refused before any network call.
	if _, err := Commit(context.Background(), rem, Session{Blob: blob, Rev: 1}, func(p *Plaintext) error { return nil }); !errors.Is(err, ErrLocked) {
		t.Fatalf("empty key err=%v, want ErrLocked", err)
	}
	// Already locked refused before any network call.
	if _, err := Commit(context.Background(), rem, Session{Key: testKey, Blob: blob, Rev: 1, StillUnlocked: func() bool { return false }}, func(p *Plaintext) error { return nil }); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked session err=%v, want ErrLocked", err)
	}
	if rem.fetches != 0 || len(rem.puts) != 0 {
		t.Fatalf("locked commit touched remote: fetches=%d puts=%v", rem.fetches, rem.puts)
	}

	// Mid-flight lock during initial Fetch (rev=0) aborts before Put.
	unlocked := true
	rem.beforeFetch = func() { unlocked = false }
	_, err := Commit(context.Background(), rem, Session{
		Key: testKey, Blob: blob, Rev: 0,
		StillUnlocked: func() bool { return unlocked },
	}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "X", Category: "api", Fields: map[string]string{"secret": "s"}}, 10)
		return e
	})
	if !errors.Is(err, ErrLocked) || len(rem.puts) != 0 {
		t.Fatalf("mid-flight lock: err=%v puts=%v", err, rem.puts)
	}
}

func TestCommitRevConflictMergeRetryAndTombstoneNoResurrection(t *testing.T) {
	initial := `{"vault_id":"v-sync","items":[` +
		`{"id":"id-old","name":"TO_DELETE","aliases":[],"secret":"old","note":"","updated_at":100},` +
		`{"id":"id-keep","name":"KEEP","aliases":[],"secret":"k1","note":"","updated_at":100}` +
		`],"deleted":{"id-gone":50}}`
	blob1 := sealAndroidFixture(t, testKey, initial)

	// Remote concurrently deleted id-old (tombstone at 150) and added PHONE_ITEM (at 160).
	remoteAfterPhone := `{"vault_id":"v-sync","items":[` +
		`{"id":"id-keep","name":"KEEP","aliases":[],"secret":"k2-phone","note":"","updated_at":155},` +
		`{"id":"id-phone","name":"PHONE_ITEM","aliases":[],"secret":"p","note":"","updated_at":160}` +
		`],"deleted":{"id-gone":50,"id-old":150}}`
	blob2 := sealAndroidFixture(t, testKey, remoteAfterPhone)

	rem := &fakeRemote{
		blob: blob1, wrap: "wrap-1", rev: 1,
		conflictsLeft: 1,
		onConflict: func(f *fakeRemote) {
			f.blob = blob2
			f.wrap = "wrap-2"
			f.rev = 2
		},
	}

	res, err := Commit(context.Background(), rem, Session{Key: testKey, Blob: blob1, Wrap: "wrap-1", Rev: 1}, func(p *Plaintext) error {
		_, err := AddItem(p, ItemInput{
			Name: "DESKTOP_NEW", Category: "api",
			Fields: map[string]string{"secret": "desk-secret"},
		}, 200)
		return err
	})
	if err != nil {
		t.Fatalf("Commit with single conflict retry failed: %v", err)
	}
	if len(rem.puts) != 2 || rem.puts[0] != 1 || rem.puts[1] != 2 || res.Rev != 3 || res.Wrap != "wrap-2" {
		t.Fatalf("unexpected retry sequence: puts=%v rev=%d wrap=%q", rem.puts, res.Rev, res.Wrap)
	}

	// Verify merged vault: TO_DELETE stayed deleted (tombstone not resurrected), KEEP got phone's newer value, PHONE_ITEM & DESKTOP_NEW both present.
	byName := map[string]Item{}
	for _, it := range res.Plaintext.Items {
		byName[it.Name] = it
	}
	if _, resurrected := byName["TO_DELETE"]; resurrected {
		t.Fatal("deleted item TO_DELETE was resurrected during conflict merge")
	}
	if res.Plaintext.Deleted["id-old"] != 150 || res.Plaintext.Deleted["id-gone"] != 50 {
		t.Fatalf("tombstones lost: %v", res.Plaintext.Deleted)
	}
	if byName["KEEP"].Secret != "k2-phone" || byName["PHONE_ITEM"].Secret != "p" || byName["DESKTOP_NEW"].Secret != "desk-secret" {
		t.Fatalf("merged items mismatch: %+v", byName)
	}

	// Double conflict must abort after 1 retry (2 PUTs total) without overwriting remote.
	rem2 := &fakeRemote{blob: blob2, wrap: "wrap-2", rev: 2, conflictsLeft: 5}
	_, err = Commit(context.Background(), rem2, Session{Key: testKey, Blob: blob2, Wrap: "wrap-2", Rev: 2}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "NEVER_WRITTEN", Category: "api", Fields: map[string]string{"secret": "x"}}, 300)
		return e
	})
	if !errors.Is(err, ErrConflict) || len(rem2.puts) != 2 || rem2.blob != blob2 {
		t.Fatalf("double conflict must fail without overwrite: err=%v puts=%v", err, rem2.puts)
	}

	// Re-saving an existing item when local blob equals remote (rev=0) clears its stale tombstone.
	staleTombBlob := sealAndroidFixture(t, testKey, `{"vault_id":"v-sync","items":[{"id":"7","name":"BACK","aliases":[],"secret":"b","note":""}],"deleted":{"7":1700000000000}}`)
	remSame := &fakeRemote{blob: staleTombBlob, wrap: "w", rev: 0}
	sameRes, err := Commit(context.Background(), remSame, Session{Key: testKey, Blob: staleTombBlob, Wrap: "w", Rev: 0}, func(p *Plaintext) error {
		_, e := UpsertItem(p, "BACK", nil, "b2", "", 1700000000500)
		return e
	})
	if err != nil {
		t.Fatalf("Commit same blob with stale tombstone: %v", err)
	}
	if _, still := sameRes.Plaintext.Deleted["7"]; still {
		t.Fatalf("re-saving item 7 must clear stale tombstone, deleted=%v", sameRes.Plaintext.Deleted)
	}

	// Rekeyed remote and vault_id mismatch on conflict must fail closed without overwriting.
	otherKey := []byte("fedcba9876543210fedcba9876543210")
	rekeyed := sealAndroidFixture(t, otherKey, remoteAfterPhone)
	remRekey := &fakeRemote{blob: blob1, rev: 1, conflictsLeft: 1, onConflict: func(f *fakeRemote) { f.blob = rekeyed; f.rev = 2 }}
	if _, err := Commit(context.Background(), remRekey, Session{Key: testKey, Blob: blob1, Rev: 1}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "X", Category: "api", Fields: map[string]string{"secret": "s"}}, 300)
		return e
	}); !errors.Is(err, ErrKeyChanged) || len(remRekey.puts) != 1 {
		t.Fatalf("rekeyed remote err=%v puts=%v, want ErrKeyChanged & 1 put", err, remRekey.puts)
	}
	otherVault := sealAndroidFixture(t, testKey, `{"vault_id":"v-other","items":[]}`)
	remMismatch := &fakeRemote{blob: blob1, rev: 1, conflictsLeft: 1, onConflict: func(f *fakeRemote) { f.blob = otherVault; f.rev = 2 }}
	if _, err := Commit(context.Background(), remMismatch, Session{Key: testKey, Blob: blob1, Rev: 1}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "X", Category: "api", Fields: map[string]string{"secret": "s"}}, 300)
		return e
	}); !errors.Is(err, ErrVaultMismatch) || len(remMismatch.puts) != 1 {
		t.Fatalf("vault mismatch err=%v puts=%v, want ErrVaultMismatch & 1 put", err, remMismatch.puts)
	}
}

func TestAndroidFormatRoundTripAndMergeSemantics(t *testing.T) {
	// Exact Android VaultCodec.encodePlain JSON shape with extra fields, tombstones, empty aliases/note.
	androidPlain := `{"items":[{"id":"aaaaaaaa1","name":"GitHub","aliases":["gh"],"secret":"s-android","note":"","updated_at":1700000000123,"url":"https://github.com"}],"vault_id":"v-android","deleted":{"gone-1":1700000000000},"origin":"android"}`
	androidBlob := sealAndroidFixture(t, testKey, androidPlain)

	rem := &fakeRemote{blob: androidBlob, wrap: "wrap-a", rev: 4}
	res, err := Commit(context.Background(), rem, Session{Key: testKey, Blob: androidBlob, Wrap: "wrap-a", Rev: 4}, func(p *Plaintext) error {
		_, err := AddItem(p, ItemInput{
			Name: "CERT_FILE", Category: "key",
			Fields:  map[string]string{"note": "line1\nline2"},
			Purpose: strPtr("证书"),
		}, 1700000000500)
		return err
	})
	if err != nil {
		t.Fatalf("Commit on Android fixture: %v", err)
	}

	// Verify outer vault.eu1 envelope preserves KDF params and uses fresh nonce.
	var beforeEnv, afterEnv map[string]any
	_ = json.Unmarshal([]byte(androidBlob), &beforeEnv)
	_ = json.Unmarshal([]byte(res.Blob), &afterEnv)
	for _, k := range []string{"v", "kdf", "salt", "ops", "memKiB"} {
		if beforeEnv[k] != afterEnv[k] {
			t.Fatalf("envelope %s changed: %v -> %v", k, beforeEnv[k], afterEnv[k])
		}
	}
	if beforeEnv["nonce"] == afterEnv["nonce"] {
		t.Fatal("re-sealed blob must use fresh nonce")
	}

	// Verify decrypted JSON strictly satisfies Android VaultCodec.decodePlain(strict=true) expectations.
	opened, err := openRemoteBlob(res.Blob, testKey, "v-android")
	if err != nil {
		t.Fatalf("openRemoteBlob: %v", err)
	}
	raw, _ := EncodePlaintext(opened)
	var wire map[string]any
	_ = json.Unmarshal(raw, &wire)
	if wire["origin"] != "android" || wire["vault_id"] != "v-android" {
		t.Fatalf("top-level Android fields lost: %v", wire)
	}
	items := wire["items"].([]any)
	cert := items[1].(map[string]any)
	if _, hasSecret := cert["secret"]; !hasSecret {
		t.Fatal("Android VaultCodec requires secret key to always be present")
	}
	if _, isArr := cert["aliases"].([]any); !isArr {
		t.Fatalf("aliases must be JSON array, got %T", cert["aliases"])
	}

	// Verify VaultMerger.kt commutativity, tombstone tie-break (delete wins), and conflict rename.
	a := Plaintext{
		VaultID: "v-1",
		Items: []Item{
			{ID: "aaaaaaaa1", Name: "GitHub", Aliases: []string{"gh", "code"}, Secret: "a", UpdatedAt: 10},
			{ID: "tie-del", Name: "TIE", Aliases: []string{}, Secret: "t", UpdatedAt: 15},
		},
	}
	b := Plaintext{
		VaultID: "v-1",
		Items: []Item{
			{ID: "bbbbbbbb2", Name: "github", Aliases: []string{"GH"}, Secret: "b", UpdatedAt: 20},
		},
		Deleted: map[string]int64{"tie-del": 15},
	}
	ab, ba := Merge(a, b).Plaintext, Merge(b, a).Plaintext
	if !SameContent(ab, ba) {
		t.Fatalf("Merge is not commutative:\nab=%+v\nba=%+v", ab, ba)
	}
	if len(ab.Items) != 2 || ab.Deleted["tie-del"] != 15 {
		t.Fatalf("tombstone tie must delete item: items=%+v deleted=%v", ab.Items, ab.Deleted)
	}
	if ab.Items[0].Name != "GitHub (冲突 aaaaaa)" || len(ab.Items[0].Aliases) != 1 || ab.Items[0].Aliases[0] != "code" {
		t.Fatalf("conflict rename/alias drop mismatch: %+v", ab.Items[0])
	}
}

// Regression F2: remote clearing password.wrap ("") must not be resurrected by stale local wrap.
func TestRegressionF2_RemoteClearedWrapNotResurrected(t *testing.T) {
	blob1 := sealAndroidFixture(t, testKey, `{"items":[],"vault_id":"v-wrap","deleted":{}}`)
	blob2 := sealAndroidFixture(t, testKey, `{"items":[{"id":"p1","name":"PHONE","aliases":[],"secret":"s","note":"","updated_at":100}],"vault_id":"v-wrap","deleted":{}}`)

	rem := &fakeRemote{
		blob: blob1, wrap: "old-password-wrap", rev: 1,
		conflictsLeft: 1,
		onConflict: func(r *fakeRemote) {
			r.blob, r.wrap, r.rev = blob2, "", 2
		},
	}
	res, err := Commit(context.Background(), rem, Session{Key: testKey, Blob: blob1, Wrap: "old-password-wrap", Rev: 1}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "DESK", Category: "api", Fields: map[string]string{"secret": "s"}}, 200)
		return e
	})
	if err != nil {
		t.Fatalf("Commit 409 failed: %v", err)
	}
	if res.Wrap != "" || rem.wrap != "" {
		t.Fatalf("F2: 409 conflict resurrected cleared wrap: res.Wrap=%q rem.wrap=%q", res.Wrap, rem.wrap)
	}

	rem2 := &fakeRemote{blob: blob2, wrap: "", rev: 2}
	res2, err := Commit(context.Background(), rem2, Session{Key: testKey, Blob: blob1, Wrap: "old-password-wrap", Rev: 0}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "DESK2", Category: "api", Fields: map[string]string{"secret": "s"}}, 200)
		return e
	})
	if err != nil {
		t.Fatalf("Commit rev=0 failed: %v", err)
	}
	if res2.Wrap != "" || rem2.wrap != "" {
		t.Fatalf("F2: rev=0 fetch resurrected cleared wrap: res2.Wrap=%q rem2.wrap=%q", res2.Wrap, rem2.wrap)
	}
}

// Regression F3: 409 conflict must replay mutation on latest remote (preserve secret rotation,
// refuse updating deleted item without resurrecting tombstone, reject duplicate add, replay delete).
func TestRegressionF3_ConflictReplaysMutationOnLatestRemote(t *testing.T) {
	// 1) Partial UpdateItem (purpose only) must not roll back Phone's newly rotated secret.
	v1 := `{"vault_id":"v-rot","items":[{"id":"2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-OLD-REVOKED","note":"","updated_at":100,"category":"api","purpose":"old"}]}`
	v2 := `{"vault_id":"v-rot","items":[{"id":"2","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"sk-NEW-ROTATED-ON-PHONE","note":"","updated_at":150,"category":"api","purpose":"old"}]}`
	blob1, blob2 := sealAndroidFixture(t, testKey, v1), sealAndroidFixture(t, testKey, v2)
	rem := &fakeRemote{
		blob: blob1, wrap: "w", rev: 1, conflictsLeft: 1,
		onConflict: func(r *fakeRemote) { r.blob, r.rev = blob2, 2 },
	}
	res, err := Commit(context.Background(), rem, Session{Key: testKey, Blob: blob1, Wrap: "w", Rev: 1}, func(p *Plaintext) error {
		_, e := UpdateItem(p, "OPENAI_API_KEY", ItemInput{Purpose: strPtr("生产推理")}, 200)
		return e
	})
	if err != nil {
		t.Fatalf("partial UpdateItem conflict failed: %v", err)
	}
	if got := res.Plaintext.Items[0].Secret; got != "sk-NEW-ROTATED-ON-PHONE" {
		t.Fatalf("F3: partial UpdateItem rolled back rotated secret to %q", got)
	}
	if string(res.Plaintext.Items[0].Extra["purpose"]) != `"生产推理"` {
		t.Fatalf("F3: purpose not applied on replay: %v", res.Plaintext.Items[0].Extra)
	}

	// 2) UpdateItem on stale rev when Phone deleted item must return ErrItemNotFound and keep tombstone.
	vDeleted := `{"vault_id":"v-rot","items":[],"deleted":{"2":150}}`
	blobDel := sealAndroidFixture(t, testKey, vDeleted)
	remDel := &fakeRemote{
		blob: blob1, wrap: "w", rev: 1, conflictsLeft: 1,
		onConflict: func(r *fakeRemote) { r.blob, r.rev = blobDel, 2 },
	}
	_, err = Commit(context.Background(), remDel, Session{Key: testKey, Blob: blob1, Wrap: "w", Rev: 1}, func(p *Plaintext) error {
		_, e := UpdateItem(p, "OPENAI_API_KEY", ItemInput{Purpose: strPtr("改已删条目")}, 200)
		return e
	})
	if !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("F3: updating remote-deleted item err=%v, want ErrItemNotFound", err)
	}
	if len(remDel.puts) != 1 || remDel.blob != blobDel {
		t.Fatalf("F3: updating deleted item pushed overwrite or resurrected tombstone: puts=%v", remDel.puts)
	}

	// 3) AddItem when Phone already added same name must return ErrDuplicateName on replay (no conflict-rename).
	blobEmpty := sealAndroidFixture(t, testKey, `{"vault_id":"v-rot","items":[],"deleted":{}}`)
	remDup := &fakeRemote{
		blob: blobEmpty, wrap: "w", rev: 1, conflictsLeft: 1,
		onConflict: func(r *fakeRemote) { r.blob, r.rev = blob2, 2 },
	}
	_, err = Commit(context.Background(), remDup, Session{Key: testKey, Blob: blobEmpty, Wrap: "w", Rev: 1}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "OPENAI_API_KEY", Category: "api", Fields: map[string]string{"secret": "sk-desk"}}, 200)
		return e
	})
	if !errors.Is(err, ErrDuplicateName) || len(remDup.puts) != 1 {
		t.Fatalf("F3: duplicate AddItem on conflict err=%v puts=%v, want ErrDuplicateName & 1 put", err, remDup.puts)
	}

	// 4) DeleteItem on conflict replays delete on latest remote while keeping Phone's newly added item.
	vBoth := `{"vault_id":"v-rot","items":[{"id":"2","name":"OPENAI_API_KEY","aliases":[],"secret":"sk-NEW","note":"","updated_at":150},{"id":"3","name":"PHONE_NEW","aliases":[],"secret":"p","note":"","updated_at":160}]}`
	blobBoth := sealAndroidFixture(t, testKey, vBoth)
	remDrop := &fakeRemote{
		blob: blob1, wrap: "w", rev: 1, conflictsLeft: 1,
		onConflict: func(r *fakeRemote) { r.blob, r.rev = blobBoth, 2 },
	}
	resDrop, err := Commit(context.Background(), remDrop, Session{Key: testKey, Blob: blob1, Wrap: "w", Rev: 1}, func(p *Plaintext) error {
		return DeleteItem(p, "OPENAI_API_KEY", 200)
	})
	if err != nil {
		t.Fatalf("F3: DeleteItem conflict replay failed: %v", err)
	}
	if len(resDrop.Plaintext.Items) != 1 || resDrop.Plaintext.Items[0].Name != "PHONE_NEW" || resDrop.Plaintext.Deleted["2"] != 200 {
		t.Fatalf("F3: DeleteItem conflict replay state=%+v", resDrop.Plaintext)
	}
}

// Regression F5: DecodePlaintext(strict=true) must match Android VaultCodec (allow non-reserved '#'-prefixed names).
func TestRegressionF5_StrictDecodeAllowsAndroidHashPrefixedItems(t *testing.T) {
	androidPlain := `{"items":[{"id":"a1","name":"#staging-key","aliases":[],"secret":"s1","note":"","updated_at":100}],"vault_id":"v-hash","deleted":{}}`
	blob1 := sealAndroidFixture(t, testKey, `{"items":[],"vault_id":"v-hash","deleted":{}}`)
	blob2 := sealAndroidFixture(t, testKey, androidPlain)

	rem := &fakeRemote{
		blob: blob1, wrap: "w", rev: 1, conflictsLeft: 1,
		onConflict: func(r *fakeRemote) { r.blob, r.rev = blob2, 2 },
	}
	res, err := Commit(context.Background(), rem, Session{Key: testKey, Blob: blob1, Wrap: "w", Rev: 1}, func(p *Plaintext) error {
		_, e := AddItem(p, ItemInput{Name: "DESK_KEY", Category: "api", Fields: map[string]string{"secret": "sk-1"}}, 200)
		return e
	})
	if err != nil {
		t.Fatalf("F5: Commit against Android vault containing #staging-key failed: %v", err)
	}
	if len(res.Plaintext.Items) != 2 || res.Plaintext.Items[0].Name != "#staging-key" {
		t.Fatalf("F5: unexpected items: %+v", res.Plaintext.Items)
	}
	// Truly reserved Android names (#items, #bundle) must still be rejected.
	for _, reserved := range []string{"#items", "#ITEMS", "#bundle", "#BUNDLE"} {
		bad := fmt.Sprintf(`{"items":[{"id":"a1","name":%q,"aliases":[],"secret":"s","note":""}],"vault_id":"v"}`, reserved)
		if _, err := DecodePlaintext([]byte(bad), true); err == nil {
			t.Fatalf("F5: strict decode must still reject reserved %q", reserved)
		}
	}
}

// Regression F6: recovery amplification cap, alias count cap, zero-width name rejection, and 2 MiB sealed blob cap.
func TestRegressionF6_RecoveryAliasesZeroWidthAndBlobSizeLimits(t *testing.T) {
	p := Plaintext{VaultID: "v-lim"}
	// 1) 512 KiB recovery amplification (> MaxRecoveryCodes) must be rejected.
	bigRecovery := strings.Repeat("a\n", 256*1024)
	if _, err := AddItem(&p, ItemInput{Name: "BIG_RC", Category: "totp", Fields: map[string]string{"recovery": bigRecovery}}, 100); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F6: excessive recovery codes err=%v, want ErrInvalidInput", err)
	}
	// 2) Excessive aliases (> MaxAliases) must be rejected.
	aliases := make([]string, 2000)
	for i := range aliases {
		aliases[i] = fmt.Sprintf("alias-%04d", i)
	}
	if _, err := AddItem(&p, ItemInput{Name: "MANY_ALIASES", Category: "api", Aliases: aliases, Fields: map[string]string{"secret": "s"}}, 100); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F6: 2000 aliases err=%v, want ErrInvalidInput", err)
	}
	// 3) Zero-width / format character item name must be rejected.
	for _, badName := range []string{"\u200b", "ok\u200bname", "a\u202eb"} {
		if _, err := AddItem(&p, ItemInput{Name: badName, Category: "api", Fields: map[string]string{"secret": "s"}}, 100); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("F6: invisible/format name %q err=%v, want ErrInvalidInput", badName, err)
		}
	}
	// 4) Sealed vault exceeding 2 MiB broker cap must fail locally with clear error before upload.
	blobBase := sealAndroidFixture(t, testKey, `{"vault_id":"v-lim","items":[]}`)
	huge := Plaintext{VaultID: "v-lim"}
	chunk := strings.Repeat("A", 400*1024)
	for i := 0; i < 5; i++ {
		huge.Items = append(huge.Items, Item{ID: fmt.Sprintf("id-%d", i), Name: fmt.Sprintf("BIG_%d", i), Aliases: []string{}, Secret: chunk})
	}
	if _, err := sealBlob(blobBase, testKey, huge); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F6: >2MiB sealed blob err=%v, want ErrInvalidInput", err)
	}
}

// Regression F7: legacy Extra["recovery"] & string-array recovery_codes satisfy itemHasContent on UpdateItem.
func TestRegressionF7_LegacyRecoveryFormatPreservedOnUpdate(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]json.RawMessage
	}{
		{"legacy_string", map[string]json.RawMessage{"category": json.RawMessage(`"totp"`), "recovery": json.RawMessage(`"CODE-1\nCODE-2"`)}},
		{"string_array", map[string]json.RawMessage{"category": json.RawMessage(`"totp"`), "recovery_codes": json.RawMessage(`["RC-A","RC-B"]`)}},
	}
	for _, tc := range cases {
		p := Plaintext{
			VaultID: "v-1",
			Items:   []Item{{ID: "id-rc", Name: "LEGACY_TOTP", Aliases: []string{}, Extra: tc.extra, UpdatedAt: 10}},
		}
		updated, err := UpdateItem(&p, "LEGACY_TOTP", ItemInput{Purpose: strPtr("改用途")}, 20)
		if err != nil {
			t.Fatalf("F7 (%s): UpdateItem rejected legacy recovery item: %v", tc.name, err)
		}
		if string(updated.Extra["purpose"]) != `"改用途"` {
			t.Fatalf("F7 (%s): purpose not saved: %v", tc.name, updated.Extra)
		}
	}
}

// Regression F8: nil *Plaintext must return ErrInvalidInput without panicking.
func TestRegressionF8_NilPlaintextNoPanic(t *testing.T) {
	if _, err := AddItem(nil, ItemInput{Name: "X", Category: "api", Fields: map[string]string{"secret": "s"}}, 1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F8: AddItem(nil) err=%v, want ErrInvalidInput", err)
	}
	if _, err := UpdateItem(nil, "X", ItemInput{Fields: map[string]string{"secret": "s"}}, 1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F8: UpdateItem(nil) err=%v, want ErrInvalidInput", err)
	}
	if _, err := UpsertItem(nil, "X", nil, "s", "", 1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F8: UpsertItem(nil) err=%v, want ErrInvalidInput", err)
	}
	if err := DeleteItem(nil, "X", 1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("F8: DeleteItem(nil) err=%v, want ErrInvalidInput", err)
	}
}

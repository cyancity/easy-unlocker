package vaultwrite

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	if string(updated.Extra["android_custom"]) != `{"keep":true}` || string(updated.Extra["purpose_source"]) != `"user"` {
		t.Fatalf("updated extra = %v", updated.Extra)
	}

	// 5) UpdateItem clearing purpose and missing item rejection.
	cleared, err := UpdateItem(&p, "RENAMED_KEY", ItemInput{Purpose: strPtr("")}, 310)
	if err != nil {
		t.Fatalf("UpdateItem clear purpose: %v", err)
	}
	if _, ok := cleared.Extra["purpose"]; ok {
		t.Fatal("purpose must be deleted when set to empty string")
	}
	if _, err := UpdateItem(&p, "NO_SUCH_ITEM", ItemInput{Fields: map[string]string{"secret": "x"}}, 320); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("missing item err = %v, want ErrItemNotFound", err)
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

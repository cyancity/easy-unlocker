package vaultfile

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"golang.org/x/crypto/argon2"
)

// fixture builds password.wrap and vault.eu1 the way Android PasswordWrap.kt and
// VaultCrypto.kt do, with cheap KDF parameters, independent of the code under test.
func fixture(t *testing.T, password string, plaintext string) (wrap string, blob string, key []byte) {
	t.Helper()
	key = make([]byte, 32)
	salt := make([]byte, 16)
	_, _ = rand.Read(key)
	_, _ = rand.Read(salt)
	derived := argon2.IDKey([]byte(password), salt, 1, 1024, 1, 32)
	iv, ct := sealRaw(t, derived, key, "easy-unlocker-password-wrap")
	wrapJSON, _ := json.Marshal(map[string]any{"v": 1, "kdf": "argon2id", "salt": b64(salt), "ops": 1, "memKiB": 1024, "iv": b64(iv), "ct": b64(ct)})
	nonce, vct := sealRaw(t, key, []byte(plaintext), "easy-unlocker-vault")
	blobJSON, _ := json.Marshal(map[string]any{"v": 1, "kdf": "argon2id", "salt": b64(salt), "nonce": b64(nonce), "ciphertext": b64(vct), "ops": 1, "memKiB": 1024})
	return string(wrapJSON), string(blobJSON), key
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func sealRaw(t *testing.T, key, plain []byte, aad string) ([]byte, []byte) {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	return nonce, aead.Seal(nil, nonce, plain, []byte(aad))
}

const samplePlain = `{"items":[{"id":"i1","name":"OPENAI_API_KEY","aliases":["openai"],"secret":"old","note":"","origin":"dotenv","future_field":{"x":1}},{"id":"i2","name":"dup","aliases":[],"secret":"a","note":""},{"id":"i3","name":"other","aliases":["DUP"],"secret":"b","note":""}],"vault_id":"vault-123","extra_top":true}`

func TestUnwrapOpenSealRoundTrip(t *testing.T) {
	wrap, blob, want := fixture(t, "correct horse", samplePlain)
	if _, err := UnwrapKey(wrap, []byte("wrong")); err == nil || !strings.Contains(err.Error(), "解锁密码不对") {
		t.Fatalf("wrong password err=%v", err)
	}
	key, err := UnwrapKey(wrap, []byte("correct horse"))
	if err != nil || string(key) != string(want) {
		t.Fatalf("unwrap err=%v", err)
	}
	sealed, err := ParseSealed(blob)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := sealed.Open(key)
	if err != nil || string(plain) != samplePlain {
		t.Fatalf("open err=%v", err)
	}
	reblob, err := sealed.Seal(key, []byte(`{"items":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var before, after map[string]any
	_ = json.Unmarshal([]byte(blob), &before)
	_ = json.Unmarshal([]byte(reblob), &after)
	for _, k := range []string{"v", "kdf", "salt", "ops", "memKiB"} {
		if before[k] != after[k] {
			t.Fatalf("field %s changed: %v -> %v", k, before[k], after[k])
		}
	}
	if before["nonce"] == after["nonce"] {
		t.Fatal("re-seal must use a fresh nonce")
	}
	resealed, _ := ParseSealed(reblob)
	if plain, err := resealed.Open(key); err != nil || string(plain) != `{"items":[]}` {
		t.Fatalf("reopen err=%v plain=%s", err, plain)
	}
}

func TestUnwrapRejectsHostileKDFParams(t *testing.T) {
	wrap := `{"salt":"AAAA","iv":"AAAAAAAAAAAAAAAA","ct":"AAAA","ops":3,"memKiB":4194304}`
	if _, err := UnwrapKey(wrap, []byte("pw")); err == nil || !strings.Contains(err.Error(), "超出") {
		t.Fatalf("huge memKiB must be refused before hashing, err=%v", err)
	}
}

func entries(pairs ...string) []dotenv.Entry {
	var out []dotenv.Entry
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, dotenv.Entry{Key: pairs[i], Value: []byte(pairs[i+1])})
	}
	return out
}

func changes(ds []Decision) string {
	var parts []string
	for _, d := range ds {
		parts = append(parts, d.Key+":"+string(d.Change))
	}
	return strings.Join(parts, ",")
}

func TestImportEnvPolicies(t *testing.T) {
	input := entries("OPENAI_API_KEY", "new", "NEW_KEY", "v", "PEM", "line1\nline2", "EMPTY", "", "Dup", "x", "OPENAI", "old")
	cases := map[dotenv.Policy]string{
		dotenv.PolicySkip:      "OPENAI_API_KEY:skip,NEW_KEY:add,PEM:add,EMPTY:skip,Dup:skip,OPENAI:unchanged",
		dotenv.PolicyOverwrite: "OPENAI_API_KEY:update,NEW_KEY:add,PEM:add,EMPTY:skip,Dup:skip,OPENAI:skip",
	}
	for policy, want := range cases {
		doc, _ := ParseDocument([]byte(samplePlain))
		ds, err := doc.ImportEnv(input, policy)
		if err != nil || changes(ds) != want {
			t.Fatalf("%s: got %s err=%v", policy, changes(ds), err)
		}
		for _, d := range ds {
			if strings.Contains(d.Reason, "new") || strings.Contains(d.Reason, "line1") {
				t.Fatalf("decision reason leaked a value: %+v", d)
			}
		}
		if doc.ItemCount() != 5 {
			t.Fatalf("%s: item count %d", policy, doc.ItemCount())
		}
	}

	doc, _ := ParseDocument([]byte(samplePlain))
	ds, err := doc.ImportEnv(input, dotenv.PolicyFail)
	if !errors.Is(err, ErrConflict) || len(ds) != len(input) || doc.ItemCount() != 3 {
		t.Fatalf("fail policy: err=%v decisions=%s count=%d", err, changes(ds), doc.ItemCount())
	}
	ds, err = doc.ImportEnv(entries("FRESH", "1", "OPENAI", "old"), dotenv.PolicyFail)
	if err != nil || changes(ds) != "FRESH:add,OPENAI:unchanged" {
		t.Fatalf("fail policy without conflict: %s err=%v", changes(ds), err)
	}
}

func TestImportEnvPreservesUnknownFieldsAndPlacesValues(t *testing.T) {
	doc, _ := ParseDocument([]byte(samplePlain))
	if _, err := doc.ImportEnv(entries("OPENAI_API_KEY", "rotated", "PEM", "a\nb", "TOKEN", "t"), dotenv.PolicyOverwrite); err != nil {
		t.Fatal(err)
	}
	raw, err := doc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Items []struct {
			ID, Name, Secret, Note string
			Aliases                []string
			Future                 json.RawMessage `json:"future_field"`
		}
		VaultID  string `json:"vault_id"`
		ExtraTop bool   `json:"extra_top"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.VaultID != "vault-123" || !got.ExtraTop || len(got.Items) != 5 {
		t.Fatalf("top-level fields lost: %s", raw)
	}
	first := got.Items[0]
	if first.ID != "i1" || first.Secret != "rotated" || string(first.Future) != `{"x":1}` || first.Aliases[0] != "openai" {
		t.Fatalf("updated item lost fields: %+v", first)
	}
	pem, token := got.Items[3], got.Items[4]
	if pem.Name != "PEM" || pem.Note != "a\nb" || pem.Secret != "" || pem.Aliases == nil {
		t.Fatalf("multi-line value must land in note: %+v", pem)
	}
	if token.Secret != "t" || token.Note != "" || len(token.ID) != 36 || token.ID[14] != '4' {
		t.Fatalf("new single-line item: %+v", token)
	}
}

func TestParseDocumentRejectsGarbage(t *testing.T) {
	for _, plain := range []string{"", "[]", `{"items":"x"}`} {
		if _, err := ParseDocument([]byte(plain)); err == nil {
			t.Fatalf("%q must be rejected", plain)
		}
	}
	doc, err := ParseDocument([]byte(`{"vault_id":"v"}`))
	if err != nil || doc.ItemCount() != 0 {
		t.Fatalf("empty vault err=%v", err)
	}
}

func itemsOf(t *testing.T, doc *Document) map[string]map[string]any {
	t.Helper()
	raw, err := doc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, item := range parsed.Items {
		out[item["name"].(string)] = item
	}
	return out
}

func TestOverwriteSwitchingLineShapeClearsTheOtherField(t *testing.T) {
	doc, _ := ParseDocument([]byte(`{"items":[{"id":"a","name":"CERT","aliases":[],"secret":"one-line","note":"","origin":"dotenv"}]}`))
	ds, err := doc.ImportEnv(entries("CERT", "line1\nline2"), dotenv.PolicyOverwrite)
	if err != nil || changes(ds) != "CERT:update" {
		t.Fatalf("single->multi: %s err=%v", changes(ds), err)
	}
	if got := itemsOf(t, doc)["CERT"]; got["note"] != "line1\nline2" || got["secret"] != "" {
		t.Fatalf("single->multi must clear the stale secret, got secret=%q", got["secret"])
	}
	ds, err = doc.ImportEnv(entries("CERT", "back-to-one"), dotenv.PolicyOverwrite)
	if err != nil || changes(ds) != "CERT:update" {
		t.Fatalf("multi->single: %s err=%v", changes(ds), err)
	}
	if got := itemsOf(t, doc)["CERT"]; got["secret"] != "back-to-one" || got["note"] != "" {
		t.Fatalf("multi->single must clear the stale note, got note=%q", got["note"])
	}
}

func TestOverwriteNeverTouchesManualAliasOrTwoFieldItems(t *testing.T) {
	plain := `{"items":[` +
		`{"id":"m1","name":"Prod Admin Login","aliases":["GH_TOKEN"],"secret":"manual-secret","note":""},` +
		`{"id":"m2","name":"MANUAL_KEY","aliases":[],"secret":"manual-key","note":""},` +
		`{"id":"m3","name":"DUAL","aliases":[],"secret":"dual-secret","note":"dual-note","origin":"dotenv"}]}`
	doc, _ := ParseDocument([]byte(plain))
	ds, err := doc.ImportEnv(entries("GH_TOKEN", "env-gh", "MANUAL_KEY", "env-manual", "DUAL", "env-dual"), dotenv.PolicyOverwrite)
	if err != nil || changes(ds) != "GH_TOKEN:skip,MANUAL_KEY:skip,DUAL:skip" {
		t.Fatalf("got %s err=%v", changes(ds), err)
	}
	wantReason := []string{"「Prod Admin Login」的别名", "手工条目「MANUAL_KEY」的主名", "「DUAL」同时有密码和备注两栏"}
	for i, d := range ds {
		if !strings.Contains(d.Reason, wantReason[i]) || strings.Contains(d.Reason, "env-") || strings.Contains(d.Reason, "manual-") {
			t.Fatalf("reason %d = %q", i, d.Reason)
		}
	}
	items := itemsOf(t, doc)
	if items["Prod Admin Login"]["secret"] != "manual-secret" || items["MANUAL_KEY"]["secret"] != "manual-key" || items["DUAL"]["note"] != "dual-note" {
		t.Fatal("manual items must be left untouched")
	}
	ds, _ = doc.ImportEnv(entries("GH_TOKEN", "env-gh"), dotenv.PolicySkip)
	if !strings.Contains(ds[0].Reason, "Prod Admin Login") {
		t.Fatalf("skip reason must name the matched item: %q", ds[0].Reason)
	}
}

func TestImportStampsMonotonicUpdatedAtAndClearsTombstone(t *testing.T) {
	future := time.Now().Add(24 * time.Hour).UnixMilli()
	plain := fmt.Sprintf(`{"items":[{"id":"t1","name":"ROTATE","aliases":[],"secret":"a","note":"","origin":"dotenv","updated_at":%d}],"deleted":{"t1":5,"gone":7}}`, future)
	doc, _ := ParseDocument([]byte(plain))
	before := time.Now().UnixMilli()
	if _, err := doc.ImportEnv(entries("ROTATE", "b", "FRESH", "c"), dotenv.PolicyOverwrite); err != nil {
		t.Fatal(err)
	}
	raw, _ := doc.Marshal()
	var got struct {
		Items []struct {
			Name      string `json:"name"`
			Origin    string `json:"origin"`
			UpdatedAt int64  `json:"updated_at"`
		} `json:"items"`
		Deleted map[string]int64 `json:"deleted"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Items[0].UpdatedAt != future+1 {
		t.Fatalf("overwrite must stamp max(now, previous+1), got %d want %d", got.Items[0].UpdatedAt, future+1)
	}
	if got.Items[1].Name != "FRESH" || got.Items[1].Origin != "dotenv" || got.Items[1].UpdatedAt < before {
		t.Fatalf("new item must carry origin dotenv and a current updated_at: %+v", got.Items[1])
	}
	if _, still := got.Deleted["t1"]; still || got.Deleted["gone"] != 7 {
		t.Fatalf("tombstone for the written id must go, others stay: %v", got.Deleted)
	}

	failDoc, _ := ParseDocument([]byte(plain))
	if _, err := failDoc.ImportEnv(entries("ROTATE", "b"), dotenv.PolicyFail); !errors.Is(err, ErrConflict) {
		t.Fatalf("fail policy err=%v", err)
	}
	if raw, _ := failDoc.Marshal(); !strings.Contains(string(raw), `"t1":5`) {
		t.Fatal("a failed batch must not touch the tombstone table")
	}
}

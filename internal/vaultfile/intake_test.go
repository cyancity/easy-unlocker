package vaultfile

import (
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestDeriveIntakeKeyCrossPlatformVector(t *testing.T) {
	vaultKey := make([]byte, 32)
	for i := range vaultKey {
		vaultKey[i] = byte(i)
	}
	pair, err := DeriveIntakeKey(vaultKey, "vault-test")
	if err != nil {
		t.Fatal(err)
	}
	defer pair.Clear()
	wantPriv := "131db7d44990036d0e2df474b95659a4d3e6d198bbd46c92f7a937d3d20f1469"
	wantPub := "6ac6bf0d7f6008f23f2a0e05daa7555535580a12208c9a4e3cde65bb5ff89b0e"
	if got := hex.EncodeToString(pair.Private[:]); got != wantPriv {
		t.Fatalf("intake private vector mismatch: got %s", got)
	}
	if got := hex.EncodeToString(pair.Public[:]); got != wantPub {
		t.Fatalf("intake public vector mismatch: got %s", got)
	}
	if got := base64.RawURLEncoding.EncodeToString(pair.Public[:]); got != "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4" {
		t.Fatalf("intake public base64 mismatch: %s", got)
	}
}

func TestDeriveIntakeKeyRejectsBadInput(t *testing.T) {
	if _, err := DeriveIntakeKey([]byte("short"), "vault-test"); err == nil {
		t.Fatal("short vault key must be rejected")
	}
	key := make([]byte, 32)
	for _, id := range []string{"", "  ", "vault\nid", "vault\u200bid", string(make([]byte, 129))} {
		if _, err := DeriveIntakeKey(key, id); err == nil {
			t.Fatalf("bad vault_id %q must be rejected", id)
		}
	}
}

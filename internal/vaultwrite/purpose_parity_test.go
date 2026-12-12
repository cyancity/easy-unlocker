package vaultwrite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPurposeFirstSentenceParityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "protocol", "testdata", "purpose_first_sentence_parity.json"))
	if err != nil {
		t.Fatalf("read purpose parity fixture: %v", err)
	}
	var fixture struct {
		Cases []struct {
			Name  string `json:"name"`
			Input string `json:"input"`
			Short string `json:"short"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse purpose parity fixture: %v", err)
	}
	if len(fixture.Cases) < 10 {
		t.Fatalf("purpose parity fixture has only %d cases", len(fixture.Cases))
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			if got := PurposeFirstSentence(tc.Input); got != tc.Short {
				t.Fatalf("PurposeFirstSentence(%q) = %q, want %q", tc.Input, got, tc.Short)
			}
		})
	}
}

func TestTrimPurposeMatchesKotlinWhitespace(t *testing.T) {
	if got := TrimPurpose("\u001c用途\u00a0"); got != "用途" {
		t.Fatalf("TrimPurpose file separator/NBSP = %q", got)
	}
	if got := TrimPurpose("\u0085用途"); got != "\u0085用途" {
		t.Fatalf("TrimPurpose must retain leading NEL like Kotlin, got %q", got)
	}
}

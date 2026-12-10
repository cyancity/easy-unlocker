package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteEnvKeyUpdatesInPlacePreservesOtherLinesAndFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	initial := strings.Join([]string{
		"# service bridge env",
		"PORT=8080",
		"",
		"WEBHOOK_SECRET=old-secret",
		"export OTHER_TOKEN=keep-this-value",
		"# trailing comment",
		"WEBHOOK_SECRET=stale-duplicate",
		"AFTER_KEY=untouched=1",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := WriteEnvKey(path, "WEBHOOK_SECRET", []byte("new_secret_9911")); err != nil {
		t.Fatalf("WriteEnvKey: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"# service bridge env",
		"PORT=8080",
		"",
		"WEBHOOK_SECRET=new_secret_9911",
		"export OTHER_TOKEN=keep-this-value",
		"# trailing comment",
		"AFTER_KEY=untouched=1",
		"",
	}, "\n")
	if string(got) != want {
		t.Fatalf("updated .env mismatch:\ngot:\n%s\nwant:\n%s", string(got), want)
	}
	if runtime.GOOS != "windows" {
		if mode := fileMode(t, path).Perm(); mode != 0o600 {
			t.Fatalf("mode = %o, want 0600", mode)
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".easy-unlocker-env-*")); len(leftovers) != 0 {
		t.Fatalf("leftover temp files: %v", leftovers)
	}
}

func TestWriteEnvKeyPreservesExportBOMCRLFAndAppendsMissing(t *testing.T) {
	t.Run("preserves BOM, CRLF, and export prefix", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env")
		initial := utf8BOM + "export API_KEY = old\r\nOTHER=1\r\n"
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteEnvKey(path, "API_KEY", []byte("val with #hash and $var")); err != nil {
			t.Fatalf("WriteEnvKey: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := utf8BOM + "export API_KEY='val with #hash and $var'\r\nOTHER=1\r\n"
		if string(got) != want {
			t.Fatalf("got %q, want %q", string(got), want)
		}
	})

	t.Run("appends missing key without trailing newline", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env")
		if err := os.WriteFile(path, []byte("FIRST=one"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteEnvKey(path, "SECOND", []byte("line1\nline2\"q'")); err != nil {
			t.Fatalf("WriteEnvKey append: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "FIRST=one\nSECOND=\"line1\\nline2\\\"q'\"\n"
		if string(got) != want {
			t.Fatalf("got %q, want %q", string(got), want)
		}
	})

	t.Run("creates new file when missing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "new.env")
		if err := WriteEnvKey(path, "FRESH_KEY", []byte("fresh-val")); err != nil {
			t.Fatalf("WriteEnvKey create: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "FRESH_KEY=fresh-val\n" {
			t.Fatalf("got %q", string(got))
		}
		if runtime.GOOS != "windows" {
			if mode := fileMode(t, path).Perm(); mode != 0o600 {
				t.Fatalf("mode = %o, want 0600", mode)
			}
		}
	})
}

func TestWriteEnvKeyRejectsInvalidInputsWithoutTouchingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	orig := "KEEP=1\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteEnvKey("", "VALID_KEY", []byte("v")); err == nil {
		t.Fatal("accepted empty path")
	}
	if err := WriteEnvKey(path, "BAD-KEY", []byte("v")); err == nil {
		t.Fatal("accepted hyphenated env key")
	}
	if err := WriteEnvKey(path, "1STARTS_DIGIT", []byte("v")); err == nil {
		t.Fatal("accepted digit-prefixed env key")
	}
	if err := WriteEnvKey(path, "VALID_KEY", []byte("has\x00nul")); err == nil {
		t.Fatal("accepted NUL byte in value")
	}
	got, _ := os.ReadFile(path)
	if string(got) != orig {
		t.Fatalf("file modified after rejected WriteEnvKey: %q", string(got))
	}
}

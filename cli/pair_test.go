package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteConfigPreservesUnknownKeysCommentsAndOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := strings.Join([]string{
		"# easy-unlocker local config",
		"requester=dev@example-host",
		"broker_url=https://old.example.com",
		"# keep future lease and unknown keys",
		"lease=2h",
		"pairing_token=old-token-1",
		"custom_unknown_key=preserve-me=extra",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteConfig(path, "https://new.example.com/", "new-token-2=="); err != nil {
		t.Fatalf("WriteConfig failed: %v", err)
	}

	gotBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"# easy-unlocker local config",
		"requester=dev@example-host",
		"broker_url=https://new.example.com",
		"# keep future lease and unknown keys",
		"lease=2h",
		"pairing_token=new-token-2==",
		"custom_unknown_key=preserve-me=extra",
		"",
	}, "\n")
	if string(gotBytes) != want {
		t.Fatalf("config mismatch:\ngot:\n%s\nwant:\n%s", string(gotBytes), want)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkConfigPrivate(path, info); err != nil {
		t.Fatalf("checkConfigPrivate failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("config mode = %o, want 0600", mode)
		}
	}

	t.Setenv("EASY_UNLOCKER_BROKER_URL", "")
	t.Setenv("EASY_UNLOCKER_PAIRING_TOKEN", "")
	t.Setenv("EASY_UNLOCKER_REQUESTER", "")
	settings, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if settings.BrokerURL != "https://new.example.com" || settings.PairingToken != "new-token-2==" || settings.Requester != "dev@example-host" {
		t.Fatalf("loaded settings mismatch: %+v", settings)
	}
}

func TestWriteConfigCreatesNewAndAppendsMissingKeys(t *testing.T) {
	t.Run("new file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nested", "config")
		if err := WriteConfig(path, "https://broker.example.com/", "tok-new"); err != nil {
			t.Fatalf("WriteConfig new file: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "broker_url=https://broker.example.com\npairing_token=tok-new\n"
		if string(got) != want {
			t.Fatalf("got %q, want %q", string(got), want)
		}
		if runtime.GOOS != "windows" {
			if mode := fileMode(t, path).Perm(); mode != 0o600 {
				t.Fatalf("mode = %o, want 0600", mode)
			}
		}
	})

	t.Run("append missing keys preserves existing lines", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config")
		initial := "# header comment\nrequester=alice@example-host\nlease=2h\n"
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteConfig(path, "https://broker.example.com", "tok-append"); err != nil {
			t.Fatalf("WriteConfig append: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "# header comment\nrequester=alice@example-host\nlease=2h\nbroker_url=https://broker.example.com\npairing_token=tok-append\n"
		if string(got) != want {
			t.Fatalf("got %q, want %q", string(got), want)
		}
	})
}

func TestWriteConfigDeduplicatesAndTightensPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	initial := "# crlf and duplicate keys\r\nbroker_url = https://old1.example.com\r\nrequester=bob@example-host\r\npairing_token = old-tok-1\r\nbroker_url=https://old2.example.com\r\npairing_token=old-tok-2\r\n"
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := WriteConfig(path, "https://fresh.example.com", "fresh-tok"); err != nil {
		t.Fatalf("WriteConfig failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# crlf and duplicate keys\r\nbroker_url=https://fresh.example.com\r\nrequester=bob@example-host\r\npairing_token=fresh-tok\r\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", string(got), want)
	}
	if runtime.GOOS != "windows" {
		if mode := fileMode(t, path).Perm(); mode != 0o600 {
			t.Fatalf("mode = %o, want 0600", mode)
		}
	}
}

func TestWriteConfigRejectsInvalidInputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := WriteConfig("", "https://broker.example.com", "tok"); err == nil {
		t.Fatal("expected error for empty config path")
	}
	if err := WriteConfig(path, "", "tok"); err == nil {
		t.Fatal("expected error for empty broker URL")
	}
	if err := WriteConfig(path, "https://broker.example.com", ""); err == nil {
		t.Fatal("expected error for empty token")
	}
	if err := WriteConfig(path, "https://broker.example.com\nrequester=evil", "tok"); err == nil {
		t.Fatal("expected error for newline in broker URL")
	}
	if err := WriteConfig(path, "https://broker.example.com", "tok\nlease=8h"); err == nil {
		t.Fatal("expected error for newline in token")
	}
	if err := WriteConfig(path, "https://broker.example.com\rrequester=evil", "tok"); err == nil {
		t.Fatal("expected error for CR in broker URL")
	}
	if err := WriteConfig(path, "https://broker.example.com", "tok\rlease=8h"); err == nil {
		t.Fatal("expected error for CR in token")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid inputs should not create config file: %v", err)
	}
}

func TestWriteConfigF9PreservesStricterReadOnlyMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 0400 mode check")
	}
	path := filepath.Join(t.TempDir(), "config")
	initial := "# mine\nrequester=me\nbroker_url=https://old.example.com\npairing_token=old\n"
	if err := os.WriteFile(path, []byte(initial), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteConfig(path, "https://new.example.com", "newtok"); err != nil {
		t.Fatalf("WriteConfig: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("mode changed from %o to %o, want %o preserved", before.Mode().Perm(), after.Mode().Perm(), before.Mode().Perm())
	}
}

func TestWriteConfigF10RemovesInvalidLineSoConfigReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	initial := "# header\nrequester=dev@example\nbroker_url=https://old.example.com\npairing_token=old\nthis line is broken\nlease=2h\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EASY_UNLOCKER_BROKER_URL", "")
	t.Setenv("EASY_UNLOCKER_PAIRING_TOKEN", "")
	t.Setenv("EASY_UNLOCKER_REQUESTER", "")

	if _, err := LoadSettings(path); err == nil {
		t.Fatal("expected broken config to fail LoadSettings before re-pair")
	}
	if err := WriteConfig(path, "https://new.example.com", "newtok"); err != nil {
		t.Fatalf("WriteConfig: %v", err)
	}
	settings, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings after WriteConfig failed: %v", err)
	}
	if settings.BrokerURL != "https://new.example.com" || settings.PairingToken != "newtok" || settings.Requester != "dev@example" {
		t.Fatalf("unexpected settings after repair: %+v", settings)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "this line is broken") {
		t.Fatalf("invalid line was not removed: %s", raw)
	}
	if !strings.Contains(string(raw), "lease=2h") || !strings.Contains(string(raw), "# header") {
		t.Fatalf("valid keys/comments lost during repair: %s", raw)
	}
}

func TestWriteConfigF11RejectsQuotesAndControlChars(t *testing.T) {
	cases := []struct {
		name   string
		broker string
		token  string
	}{
		{"double-quoted-token", "https://broker.example.com", `"tok-with-quotes"`},
		{"single-quoted-token", "https://broker.example.com", `'abc'`},
		{"quoted-broker", `"https://broker.example.com"`, "tok"},
		{"nel-control-char", "https://broker.example.com", "tok\u0085"},
		{"space-in-token", "https://broker.example.com", "tok value"},
		{"null-byte", "https://broker.example.com", "tok\x00x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			if err := WriteConfig(path, tc.broker, tc.token); err == nil {
				t.Fatalf("expected WriteConfig to reject %s (%q, %q)", tc.name, tc.broker, tc.token)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("rejected input created config file")
			}
		})
	}
}

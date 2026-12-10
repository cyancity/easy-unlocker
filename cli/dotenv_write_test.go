package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	if err := WriteEnvKey(path, " VALID ", []byte("v")); err == nil {
		t.Fatal("accepted whitespace-padded env key")
	}
	if err := WriteEnvKey(path, "VALID\nINJECT", []byte("v")); err == nil {
		t.Fatal("accepted newline in env key")
	}
	if err := WriteEnvKey(path, "A=B", []byte("v")); err == nil {
		t.Fatal("accepted equals sign in env key")
	}
	if err := WriteEnvKey(path, "VALID_KEY", []byte("has\x00nul")); err == nil {
		t.Fatal("accepted NUL byte in value")
	}
	got, _ := os.ReadFile(path)
	if string(got) != orig {
		t.Fatalf("file modified after rejected WriteEnvKey: %q", string(got))
	}
}

func TestWriteEnvKeyShellMetacharsAndDoubleQuoteEscaping(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want string
	}{
		{"command substitution bare", "$(id)", "K='$(id)'\n"},
		{"backtick bare", "`id`", "K='`id`'\n"},
		{"single quote with dollar subshell", "p'a$(id)", "K=\"p'a\\$(id)\"\n"},
		{"single quote with backticks", "p'a`id`", "K=\"p'a\\`id\\`\"\n"},
		{"multiline with dollar and backtick", "line1\n$HOME\n`uname`", "K=\"line1\\n\\$HOME\\n\\`uname\\`\"\n"},
		{"semicolon", "abc;cmd", "K='abc;cmd'\n"},
		{"ampersand", "a&b", "K='a&b'\n"},
		{"pipe", "a|b", "K='a|b'\n"},
		{"parens", "a(b)", "K='a(b)'\n"},
		{"redirects", "a<b>c", "K='a<b>c'\n"},
		{"glob and tilde and bang", "~root/*?!", "K='~root/*?!'\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".env")
			if err := WriteEnvKey(path, "K", []byte(tc.val)); err != nil {
				t.Fatalf("WriteEnvKey(%s): %v", tc.name, err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", string(got), tc.want)
			}
		})
	}
}

func TestWriteEnvKeyRejectsSymlinkDirectoryAndSymlinkLock(t *testing.T) {
	dirTarget := filepath.Join(t.TempDir(), "subdir")
	if err := os.MkdirAll(dirTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteEnvKey(dirTarget, "K", []byte("v")); err == nil {
		t.Fatal("accepted directory as target")
	}

	if runtime.GOOS == "windows" {
		return
	}
	work := t.TempDir()
	secretFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretFile, []byte("PRIVATE_KEY_DATA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkEnv := filepath.Join(work, ".env")
	if err := os.Symlink(secretFile, linkEnv); err != nil {
		t.Fatal(err)
	}
	if err := WriteEnvKey(linkEnv, "K", []byte("v")); err == nil {
		t.Fatal("accepted symlink target")
	}
	if _, _, err := readDotEnvNoFollow(linkEnv); err == nil {
		t.Fatal("readDotEnvNoFollow accepted symlink directly")
	}
	linfo, err := os.Lstat(linkEnv)
	if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was altered: %v %v", linfo, err)
	}
	secAfter, _ := os.ReadFile(secretFile)
	if string(secAfter) != "PRIVATE_KEY_DATA\n" {
		t.Fatalf("symlink target modified: %q", string(secAfter))
	}

	// Symlink lock file must also be rejected.
	work2 := t.TempDir()
	env2 := filepath.Join(work2, ".env")
	if err := os.WriteFile(env2, []byte("KEEP=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(work2, "..env.lock")); err != nil {
		t.Fatal(err)
	}
	if err := WriteEnvKey(env2, "K", []byte("v")); err == nil {
		t.Fatal("accepted symlink lock file")
	}
}

func TestWriteEnvKeyMultilineQuotedValues(t *testing.T) {
	t.Run("replaces multiline double-quoted target and ignores inner matches of other keys", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env")
		initial := strings.Join([]string{
			`OTHER="line1`,
			`TARGET_KEY=not-a-top-level-key`,
			`escaped \" still inside`,
			`end"`,
			`TARGET_KEY="old1`,
			`old2 \" still old`,
			`old3"`,
			`AFTER=ok`,
			"",
		}, "\n")
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteEnvKey(path, "TARGET_KEY", []byte("replaced")); err != nil {
			t.Fatalf("WriteEnvKey: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Join([]string{
			`OTHER="line1`,
			`TARGET_KEY=not-a-top-level-key`,
			`escaped \" still inside`,
			`end"`,
			`TARGET_KEY=replaced`,
			`AFTER=ok`,
			"",
		}, "\n")
		if string(got) != want {
			t.Fatalf("multiline double-quote mismatch:\ngot:\n%s\nwant:\n%s", string(got), want)
		}
	})

	t.Run("replaces multiline single-quoted target", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env")
		initial := strings.Join([]string{
			"CERT='begin",
			"middle",
			"end'",
			"KEEP=yes",
			"",
		}, "\n")
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteEnvKey(path, "CERT", []byte("single-line")); err != nil {
			t.Fatalf("WriteEnvKey: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "CERT=single-line\nKEEP=yes\n"
		if string(got) != want {
			t.Fatalf("multiline single-quote mismatch:\ngot:\n%s\nwant:\n%s", string(got), want)
		}
	})
}

func TestWriteEnvKeyConcurrentUpdatesNoLostKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("BASE=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("KEY_%d", idx)
			val := fmt.Sprintf("val_%d", idx)
			if err := WriteEnvKey(path, key, []byte(val)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent WriteEnvKey failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "BASE=keep\n") {
		t.Fatalf("lost BASE key:\n%s", text)
	}
	for i := 0; i < workers; i++ {
		wantLine := fmt.Sprintf("KEY_%d=val_%d\n", i, i)
		if !strings.Contains(text, wantLine) {
			t.Fatalf("lost concurrent update %q:\n%s", wantLine, text)
		}
	}
}

func TestWriteEnvKeyFailureBranchesFailClosed(t *testing.T) {
	// 1) Missing parent directory fails cleanly.
	missingParent := filepath.Join(t.TempDir(), "no-such-dir", ".env")
	if err := WriteEnvKey(missingParent, "K", []byte("v")); err == nil {
		t.Fatal("expected error for missing parent directory")
	}

	// 2) ACL hardening failure preserves existing .env and leaves no temp files.
	origHarden := hardenDotEnvFileFn
	t.Cleanup(func() { hardenDotEnvFileFn = origHarden })

	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	orig := "EXISTING=safe\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	hardenDotEnvFileFn = func(string) error { return errors.New("simulated ACL deny") }
	if err := WriteEnvKey(path, "K", []byte("secret")); err == nil {
		t.Fatal("expected WriteEnvKey to fail when ACL hardening fails")
	}
	after, _ := os.ReadFile(path)
	if string(after) != orig {
		t.Fatalf("original .env altered on ACL failure: %q", string(after))
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".easy-unlocker-env-*")); len(leftovers) != 0 {
		t.Fatalf("leftover temp files after ACL failure: %v", leftovers)
	}
}

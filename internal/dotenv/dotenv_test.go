package dotenv

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type pair struct{ key, value string }

func parsePairs(t *testing.T, src string, policy Policy) []pair {
	t.Helper()
	entries, err := Parse([]byte(src), policy)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out := make([]pair, 0, len(entries))
	for _, e := range entries {
		out = append(out, pair{e.Key, string(e.Value)})
	}
	return out
}

func assertPairs(t *testing.T, got []pair, want ...pair) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d entries %q, want %d %q", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entry %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseCommonSyntax(t *testing.T) {
	src := strings.Join([]string{
		"# full-line comment",
		"",
		"PLAIN=value",
		"export EXPORTED=yes",
		"  SPACED  =  padded value   ",
		"WITH_EQ=a=b=c",
		"HASH_IN_VALUE=a#b",
		"TRAILING=kept # dropped comment",
		"EMPTY=",
		"EMPTY_COMMENT= # only a comment",
		`SINGLE='literal $HOME \n # not comment'`,
		`DOUBLE="tab\tnew\nquote\" slash\\ dollar\$ unknown\q" # comment`,
		"export=named export",
	}, "\n")
	assertPairs(t, parsePairs(t, src, PolicyFail),
		pair{"PLAIN", "value"},
		pair{"EXPORTED", "yes"},
		pair{"SPACED", "padded value"},
		pair{"WITH_EQ", "a=b=c"},
		pair{"HASH_IN_VALUE", "a#b"},
		pair{"TRAILING", "kept"},
		pair{"EMPTY", ""},
		pair{"EMPTY_COMMENT", ""},
		pair{"SINGLE", `literal $HOME \n # not comment`},
		pair{"DOUBLE", "tab\tnew\nquote\" slash\\ dollar$ unknown\\q"},
		pair{"export", "named export"},
	)
}

func TestParseMultilineQuotedValues(t *testing.T) {
	src := "PEM=\"-----BEGIN-----\r\nabc\r\n-----END-----\"\r\nNEXT='a\nb'\nAFTER=1"
	assertPairs(t, parsePairs(t, src, PolicyFail),
		pair{"PEM", "-----BEGIN-----\nabc\n-----END-----"},
		pair{"NEXT", "a\nb"},
		pair{"AFTER", "1"},
	)
	_, err := Parse([]byte("A=1\nB=\"open\nC=2\n"), PolicyFail)
	var lineErr *LineError
	if !errors.As(err, &lineErr) || lineErr.Line != 2 || !strings.Contains(err.Error(), "引号没有闭合") {
		t.Fatalf("unterminated quote err=%v", err)
	}
}

func TestParseBOMAndCRLF(t *testing.T) {
	src := "\xef\xbb\xbfFIRST=1\r\nSECOND=two \r\n\r\n# c\r\nTHIRD=\"3\"\r\n"
	assertPairs(t, parsePairs(t, src, PolicyFail),
		pair{"FIRST", "1"}, pair{"SECOND", "two"}, pair{"THIRD", "3"})
}

func TestParseRejectsInvalidKeys(t *testing.T) {
	for _, line := range []string{"1ABC=x", "BAD-KEY=x", "BAD.KEY=x", "=x", "NO_EQUALS", "KEY X=1", "ключ=x", "#items=x"} {
		_, err := Parse([]byte("OK=1\n"+line+"\n"), PolicyFail)
		if line == "#items=x" {
			if err != nil {
				t.Fatalf("%q is a comment line, err=%v", line, err)
			}
			continue
		}
		var lineErr *LineError
		if !errors.As(err, &lineErr) || lineErr.Line != 2 {
			t.Fatalf("%q: want line 2 error, got %v", line, err)
		}
	}
}

func TestParseRejectsControlCharactersAndBadUTF8(t *testing.T) {
	cases := map[string]string{
		"nul unquoted":   "K=a\x00b",
		"nul in quotes":  "K=\"a\x00b\"",
		"bell":           "K=a\x07b",
		"del":            "K=a\x7fb",
		"escape seq":     "K='\x1b[31m'",
		"lone CR":        "K=a\rB=2",
		"invalid utf8":   "K=\xff\xfe",
		"junk after quo": "K=\"a\" b",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src), PolicyFail); err == nil {
			t.Fatalf("%s: want error", name)
		}
	}
	if got := parsePairs(t, "K=a\tb", PolicyFail); got[0].value != "a\tb" {
		t.Fatalf("tab must be allowed, got %q", got[0].value)
	}
}

func TestParseDuplicatePolicies(t *testing.T) {
	src := "A=first\nB=b\nA=second\n"
	assertPairs(t, parsePairs(t, src, PolicySkip), pair{"A", "first"}, pair{"B", "b"})
	assertPairs(t, parsePairs(t, src, PolicyOverwrite), pair{"A", "second"}, pair{"B", "b"})
	_, err := Parse([]byte(src), PolicyFail)
	var lineErr *LineError
	if !errors.As(err, &lineErr) || lineErr.Line != 3 || !strings.Contains(err.Error(), "第 1 行") || !strings.Contains(err.Error(), "A") {
		t.Fatalf("fail policy err=%v", err)
	}
	if _, err := ParsePolicy("merge"); err == nil {
		t.Fatal("unknown policy must be rejected")
	}
}

func TestErrorsNeverContainValues(t *testing.T) {
	const secret = "sk-SENTINEL-do-not-print-9f3a"
	sources := []string{
		"A=1\n" + secret,
		"A=\"" + secret,
		"A=\"" + secret + "\" trailing",
		"A='" + secret + "\x01'",
		"A=" + secret + "\x07",
		"A=" + secret + "\nA=" + secret,
		secret + "=x",
		"BAD KEY=" + secret,
	}
	for _, src := range sources {
		_, err := Parse([]byte(src), PolicyFail)
		if err == nil {
			t.Fatalf("want error for %d-byte source", len(src))
		}
		if strings.Contains(err.Error(), "SENTINEL") || strings.Contains(err.Error(), "9f3a") {
			t.Fatalf("error leaked value: %v", err)
		}
	}
}

func TestReadFileLimitsAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := []byte("A=1\nB='two'\n")
	if err := os.WriteFile(path, content, 0o400); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	entries, err := ReadFile(path, PolicyFail)
	if err != nil || len(entries) != 2 || string(entries[1].Value) != "two" {
		t.Fatalf("ReadFile entries=%v err=%v", entries, err)
	}
	after, _ := os.Stat(path)
	if got, _ := os.ReadFile(path); string(got) != string(content) || !after.ModTime().Equal(before.ModTime()) || after.Mode() != before.Mode() {
		t.Fatal("ReadFile must leave the source file untouched")
	}

	big := filepath.Join(dir, "big.env")
	if err := os.WriteFile(big, []byte("A="+strings.Repeat("x", MaxFileBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(big, PolicyFail); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized file err=%v", err)
	}
	if _, err := Parse(make([]byte, MaxFileBytes+1), PolicyFail); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized buffer err=%v", err)
	}
	if _, err := ReadFile(dir, PolicyFail); err == nil {
		t.Fatal("directory must be rejected")
	}
	if _, err := ReadFile(filepath.Join(dir, "missing"), PolicyFail); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("missing file err=%v", err)
	}
}

func TestSuggestGroup(t *testing.T) {
	cases := map[string]Group{
		"GITHUB_TOTP_SECRET":   GroupTOTP,
		"MFA_SEED":             GroupTOTP,
		"SMTP_PASS":            GroupLogin,
		"ADMIN_USERNAME":       GroupLogin,
		"DATABASE_PASSWORD":    GroupLogin,
		"DATABASE_URL":         GroupDB,
		"REDIS_URL":            GroupDB,
		"POSTGRES_DSN":         GroupDB,
		"OPENAI_API_KEY":       GroupAPI,
		"CLOUDFLARE_API_TOKEN": GroupAPI,
		"AWS_ACCESS_KEY_ID":    GroupAPI,
		"GH_TOKEN":             GroupToken,
		"TELEGRAM_BOT_TOKEN":   GroupToken,
		"SLACK_WEBHOOK_URL":    GroupToken,
		"JWT_SECRET":           GroupToken,
		"DEPLOY_PRIVATE_KEY":   GroupKey,
		"SSH_KEY":              GroupKey,
		"STRIPE_SECRET":        GroupKey,
		"PORT":                 GroupKey,
	}
	for key, want := range cases {
		if got := SuggestGroup(key); got != want {
			t.Fatalf("SuggestGroup(%s)=%s want %s", key, got, want)
		}
	}
	want := []Group{"login", "totp", "api", "token", "db", "key"}
	if len(Groups) != len(want) {
		t.Fatalf("want 6 groups, got %v", Groups)
	}
	for i, g := range want {
		if Groups[i] != g {
			t.Fatalf("Groups[%d]=%s want %s (v2 DESIGN.md category keys)", i, Groups[i], g)
		}
	}
}

func TestParseDuplicateKeysAreCaseInsensitive(t *testing.T) {
	src := "api_key=val1\nOTHER=x\nAPI_KEY=val2\n"
	assertPairs(t, parsePairs(t, src, PolicySkip), pair{"api_key", "val1"}, pair{"OTHER", "x"})
	assertPairs(t, parsePairs(t, src, PolicyOverwrite), pair{"API_KEY", "val2"}, pair{"OTHER", "x"})
	_, err := Parse([]byte(src), PolicyFail)
	var lineErr *LineError
	if !errors.As(err, &lineErr) || lineErr.Line != 3 || !strings.Contains(err.Error(), "第 1 行") {
		t.Fatalf("fail policy must reject case-only duplicates at parse time, err=%v", err)
	}
	if strings.Contains(err.Error(), "val") {
		t.Fatalf("error leaked a value: %v", err)
	}
}

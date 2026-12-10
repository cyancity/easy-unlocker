package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestManifestUpwardLookupAndParsing(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "apps", "service")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, ".easyget")
	content := strings.Join([]string{
		"# workspace manifest",
		"OPENAI_API_KEY",
		"CLOUDFLARE_API_TOKEN = cf-token",
		"DEPLOY_KEY = deploy-ssh  field=note",
		"",
	}, "\n")
	if err := os.WriteFile(manifestPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	found, err := FindManifest(nested)
	if err != nil || found != manifestPath {
		t.Fatalf("FindManifest(%q) = (%q, %v), want %q", nested, found, err, manifestPath)
	}

	items, err := ParseManifest(found)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	if items[0].Env != "OPENAI_API_KEY" || items[0].Item != "OPENAI_API_KEY" || items[0].Field != "" {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].Env != "CLOUDFLARE_API_TOKEN" || items[1].Item != "cf-token" {
		t.Fatalf("item[1] = %+v", items[1])
	}
	if items[2].Env != "DEPLOY_KEY" || items[2].Item != "deploy-ssh" || items[2].Field != protocol.FieldNote {
		t.Fatalf("item[2] = %+v", items[2])
	}

	selected, err := SelectManifestItems(items, "OPENAI_API_KEY,cf-token")
	if err != nil || len(selected) != 2 {
		t.Fatalf("SelectManifestItems = (%+v, %v)", selected, err)
	}

	inline, err := ParseInlineItems("TOKEN=svc-tok,RAW_KEY")
	if err != nil || len(inline) != 2 || inline[0].Item != "svc-tok" || inline[1].Item != "RAW_KEY" {
		t.Fatalf("ParseInlineItems = (%+v, %v)", inline, err)
	}
}

func TestManifestParseErrorsIncludeLineNumbers(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		wantLine string
	}{
		{"invalid env", "# comment\n1BAD_VAR = item\n", ":2:"},
		{"reserved item", "OK_VAR = ok\nBAD = #bundle\n", ":2:"},
		{"invalid field", "A = a\nB = b field=secret\n", ":2:"},
		{"duplicate env", "A = a\nB = b\nA = c\n", ":3:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifestBytes([]byte(tc.content), ".easyget")
			if err == nil || !strings.Contains(err.Error(), tc.wantLine) {
				t.Fatalf("err = %v, want line %s", err, tc.wantLine)
			}
		})
	}

	// Over 16 items rejected with line number 17.
	var sb strings.Builder
	for i := 1; i <= 17; i++ {
		fmt.Fprintf(&sb, "VAR_%d = item-%d\n", i, i)
	}
	if _, err := ParseManifestBytes([]byte(sb.String()), ".easyget"); err == nil || !strings.Contains(err.Error(), ":17:") {
		t.Fatalf("expected 17-item error at line 17, got %v", err)
	}
}

func TestConfigLeaseKeyParsing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte("broker_url=https://broker.example.com\npairing_token=tok\nlease = 2h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EASY_UNLOCKER_BROKER_URL", "")
	t.Setenv("EASY_UNLOCKER_PAIRING_TOKEN", "")
	settings, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if settings.LeaseTTL != 7200 {
		t.Fatalf("LeaseTTL = %d, want 7200", settings.LeaseTTL)
	}
	if _, err := ParseLeaseDuration("9h"); err == nil {
		t.Fatal("expected error for lease > 8h")
	}
}

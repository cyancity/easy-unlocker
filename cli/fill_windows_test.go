//go:build windows

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestFillWindowsNonceFileACL(t *testing.T) {
	dir := t.TempDir()
	setWindowsTestDACL(t, dir, "D:P(A;OICI;FA;;;"+windowsTestSID(t).String()+")(A;OICI;FR;;;WD)")

	noncePath, err := WriteNonceFile(dir, strings.Repeat("a", 64))
	if err != nil {
		t.Fatalf("WriteNonceFile failed: %v", err)
	}
	info, err := os.Stat(noncePath)
	if err != nil {
		t.Fatalf("stat nonce file: %v", err)
	}
	if err := checkConfigPrivate(noncePath, info); err != nil {
		t.Fatalf("nonce file failed private ACL check: %v", err)
	}
	assertWindowsPrivate(t, noncePath)
	_ = os.Remove(noncePath)

	var seenNoncePath string
	opts := FillOptions{
		Item:          "win-demo",
		Purpose:       "windows acl test",
		TTL:           30,
		Requester:     "tester@example-host",
		Origin:        "https://example.com",
		Selector:      `input[type="password"]`,
		SpaceID:       "7",
		BridgeTimeout: 2 * time.Second,
		CommandRunner: func(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
			scriptPath := extractScriptPathFromArgs(t, args)
			raw, err := os.ReadFile(filepath.Join(filepath.Dir(scriptPath), "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			var cfg fillInjectConfig
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			seenNoncePath = cfg.NonceFile
			fi, err := os.Stat(seenNoncePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkConfigPrivate(seenNoncePath, fi); err != nil {
				t.Fatalf("Fill nonce file failed checkConfigPrivate: %v", err)
			}
			return []byte(`{"status":"error","error_code":"ERR_SPACE_UNAVAILABLE"}`), nil, nil
		},
	}
	_, _ = Fill(context.Background(), opts, func(_ context.Context, _ protocol.Request) ([]byte, error) {
		return []byte("win-sentinel"), nil
	})
	if seenNoncePath == "" {
		t.Fatal("command runner did not observe nonce path")
	}
	if _, err := os.Stat(seenNoncePath); !os.IsNotExist(err) {
		t.Fatalf("nonce file remains after Fill finished: %v", err)
	}
}

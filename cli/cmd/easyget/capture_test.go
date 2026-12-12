package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestCaptureHelpListsFlags(t *testing.T) {
	stdout := captureStdout(t)
	if err := run([]string{"capture", "--help"}); err != nil {
		t.Fatalf("easyGet capture --help returned error: %v", err)
	}
	out := stdout()
	for _, flagName := range []string{
		"--origin", "--selector", "--space-id", "--page",
		"--filename", "--content-type", "--field", "--category", "--aliases", "--on-conflict", "--expect-intake-fingerprint", "--ego-server-name",
	} {
		if !strings.Contains(out, flagName) {
			t.Fatalf("capture --help missing %s:\n%s", flagName, out)
		}
	}
}

func TestCaptureRejectsInvalidShapeBeforeBrowserOrStore(t *testing.T) {
	settings := cli.Settings{BrokerURL: "http://127.0.0.1:1", PairingToken: "pairing-token", Requester: "agent@test"}
	cases := [][]string{
		nil,
		{"--origin", "https://example.com", "--selector", "#token", "--space-id", "7", "--field", "bad", "--for", "x"},
		{"--origin", "https://*.example.com", "--selector", "#token", "--space-id", "7", "--for", "x"},
		{"--origin", "https://example.com", "--space-id", "7", "--for", "x"},
		{"--origin", "https://example.com", "--selector", "#token", "--for", "x"},
		{"--origin", "https://example.com", "--selector", "#token", "--space-id", "7", "--filename", "../x", "--for", "x"},
		{"--origin", "https://example.com", "--selector", "#token", "--space-id", "7", "--category", "secret", "--for", "x"},
		{"--origin", "https://example.com", "--selector", "#token", "--space-id", "7", "--ttl", "-1", "--for", "x"},
		{"--origin", "https://example.com", "--selector", "#token", "--space-id", "7", "--aliases", "a,b,c,d,e,f,g,h,i", "--for", "x"},
	}
	for i, args := range cases {
		if i == 0 {
			args = nil
		}
		runnerCalled := false
		submitterCalled := false
		err := runCaptureWithDeps(settings, filepath.Join(t.TempDir(), "config"), "CAPTURE_ITEM", args,
			func(context.Context, string, []string) ([]byte, []byte, error) {
				runnerCalled = true
				return nil, nil, nil
			},
			func(context.Context, cli.PutInput) (cli.PutResult, error) {
				submitterCalled = true
				return cli.PutResult{}, nil
			})
		if err == nil {
			t.Fatalf("case %d accepted invalid args %v", i, args)
		}
		if runnerCalled || submitterCalled {
			t.Fatalf("case %d reached browser/store before validation runner=%v submitter=%v", i, runnerCalled, submitterCalled)
		}
	}
}

func extractCaptureScriptPathForTest(t *testing.T, args []string) string {
	t.Helper()
	if len(args) < 3 {
		t.Fatalf("unexpected ego args: %v", args)
	}
	expr := args[len(args)-1]
	start := strings.Index(expr, `"file://`)
	end := strings.LastIndex(expr, `"`)
	if start < 0 || end <= start {
		t.Fatalf("cannot find file URL in expr: %q", expr)
	}
	var fileURL string
	if err := json.Unmarshal([]byte(expr[start:end+1]), &fileURL); err != nil {
		t.Fatalf("unmarshal file URL: %v", err)
	}
	u, err := url.Parse(fileURL)
	if err != nil || u.Scheme != "file" {
		t.Fatalf("invalid file URL %q", fileURL)
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func postCaptureForCmdTest(t *testing.T, bridgeURL, nonce string, meta cli.CaptureMetadata, body []byte) {
	t.Helper()
	encodedMeta, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, bridgeURL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-EasyGet-Nonce", nonce)
	req.Header.Set("X-EasyGet-Capture-Meta", base64.RawURLEncoding.EncodeToString(encodedMeta))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("capture upload status=%d", resp.StatusCode)
	}
}

func TestCaptureCommandEndToEndOutputsMetadataOnlyAndCleansWorkdir(t *testing.T) {
	const sentinel = "CAPTURE_CMD_SENTINEL_SECRET"
	configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	var submitted cli.PutInput
	var workDir string
	runner := func(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
		scriptPath := extractCaptureScriptPathForTest(t, args)
		workDir = filepath.Dir(scriptPath)
		cfgRaw, err := os.ReadFile(filepath.Join(workDir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			BridgeURL  string `json:"bridge_url"`
			NonceFile  string `json:"nonce_file"`
			Mode       string `json:"mode"`
			Origin     string `json:"expected_origin"`
			MaxBytes   int    `json:"max_bytes"`
			PageLabel  string `json:"page_label"`
			SpaceID    string `json:"space_id"`
			Selector   string `json:"selector"`
			TimeoutMS  int    `json:"timeout_ms"`
			ConfigName string `json:"filename"`
		}
		if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Mode != "selector" || cfg.Origin != "https://example.com" || cfg.Selector != "#token" || cfg.SpaceID != "7" || cfg.PageLabel != "p1" {
			t.Fatalf("unexpected capture config metadata: %+v", cfg)
		}
		if cfg.NonceFile == "" || filepath.Dir(cfg.NonceFile) != workDir {
			t.Fatalf("nonce file %q is not inside workdir %q", cfg.NonceFile, workDir)
		}
		nonceRaw, err := os.ReadFile(cfg.NonceFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(cfg.NonceFile); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(workDir, "browser_common.mjs")); err != nil {
			t.Fatalf("browser common script missing: %v", err)
		}
		postCaptureForCmdTest(t, cfg.BridgeURL, strings.TrimSpace(string(nonceRaw)), cli.CaptureMetadata{
			ObservedOrigin: "https://example.com", Mode: "selector", Filename: "token.txt", MatchCount: 1,
		}, []byte(sentinel))
		return []byte(`{"status":"captured"}`), nil, nil
	}
	submitter := func(_ context.Context, input cli.PutInput) (cli.PutResult, error) {
		submitted = input
		return cli.PutResult{Action: protocol.PutActionAdded, VaultRev: 9}, nil
	}
	stdout := captureStdout(t)
	err := runCaptureWithDeps(cli.Settings{BrokerURL: "http://127.0.0.1:1", PairingToken: "tok"}, configPath, "CAPTURE_ITEM", []string{
		"--origin", "https://example.com", "--selector", "#token",
		"--space-id", "7", "--filename", "token.txt", "--content-type", "text/plain",
		"--category", "key", "--aliases", "firebase,android", "--for", "capture token",
	}, runner, submitter)
	if err != nil {
		t.Fatalf("capture command: %v", err)
	}
	out := stdout()
	if strings.Contains(out, sentinel) {
		t.Fatalf("capture stdout leaked sentinel: %q", out)
	}
	var result cli.CaptureResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &result); err != nil {
		t.Fatalf("stdout is not capture result JSON: %q: %v", out, err)
	}
	if result.Status != "stored" || result.Bytes != len(sentinel) || result.Filename != "token.txt" || result.Action != protocol.PutActionAdded || result.VaultRev != 9 {
		t.Fatalf("unexpected capture result: %+v", result)
	}
	if submitted.Value != sentinel || submitted.Origin != "browser-capture:https://example.com" || submitted.Filename != "token.txt" || submitted.ContentType != "text/plain" ||
		submitted.Category != "key" || len(submitted.Aliases) != 2 || submitted.Aliases[0] != "firebase" || submitted.Aliases[1] != "android" {
		t.Fatalf("unexpected submitted input metadata/value len=%d", len(submitted.Value))
	}
	if workDir == "" {
		t.Fatal("runner did not observe workdir")
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("capture workdir was not removed, stat err=%v", err)
	}
	if _, err := os.Stat(cli.ItemsCachePath(configPath)); err != nil {
		t.Fatalf("items cache was not updated after capture: %v", err)
	}
}

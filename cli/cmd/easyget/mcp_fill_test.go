package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/cli"
)

// fakeFillRunner consumes the loopback bridge exactly like the real injector
// script would, then reports a filled status.
func fakeFillRunner(t *testing.T) cli.FillCommandRunner {
	t.Helper()
	return func(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
		var scriptPath string
		for _, arg := range args {
			if idx := strings.Index(arg, "inject.mjs"); idx >= 0 {
				start := strings.LastIndex(arg[:idx], "file://")
				if start < 0 {
					continue
				}
				p := arg[start+len("file://") : idx+len("inject.mjs")]
				// file:///path on unix, file:///C:/path on Windows.
				if len(p) > 2 && p[0] == '/' && p[2] == ':' {
					p = p[1:]
				}
				scriptPath = filepath.FromSlash(p)
				break
			}
		}
		if scriptPath == "" {
			t.Fatalf("fake runner could not find inject.mjs in args %q", args)
		}
		cfgRaw, err := os.ReadFile(filepath.Join(filepath.Dir(scriptPath), "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			BridgeURL        string `json:"bridge_url"`
			NonceFile        string `json:"nonce_file"`
			ExpectedOrigin   string `json:"expected_origin"`
			AllowNonPassword bool   `json:"allow_non_password"`
		}
		if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
			t.Fatal(err)
		}
		nonceRaw, err := os.ReadFile(cfg.NonceFile)
		if err != nil {
			t.Fatal(err)
		}
		body := []byte(`{"observed_origin":` + mcpFillJSONString(cfg.ExpectedOrigin) + `,"element_type":"password","match_count":1}`)
		if cfg.AllowNonPassword {
			body = []byte(`{"observed_origin":` + mcpFillJSONString(cfg.ExpectedOrigin) + `,"element_type":"text","match_count":1}`)
		}
		req, err := http.NewRequest(http.MethodPost, cfg.BridgeURL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-EasyGet-Nonce", strings.TrimSpace(string(nonceRaw)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bridge consume status=%d, want 200", resp.StatusCode)
		}
		return []byte(`{"status":"filled","submitted":false,"error_code":"","redaction_warning":false}`), nil, nil
	}
}

func mcpFillJSONString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func TestMCPFillFillsWithoutLeaking(t *testing.T) {
	const sentinel = "SENTINEL_MCP_FILL_SECRET"
	mb := newMockPhase3Broker(t, map[string]string{"demo-pass": sentinel})
	h := mcpTestHandler(t, mb.server.URL)
	h.fillRunner = fakeFillRunner(t)

	res, err := h.callCredentialsFill(context.Background(), json.RawMessage(
		`{"item":"demo-pass","origin":"https://example.com","selector":"#pass","space_id":"7","purpose":"mcp fill test"}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "filled" {
		t.Fatalf("fill status=%q result=%+v", res.Status, res)
	}
	encoded, _ := json.Marshal(res)
	if strings.Contains(string(encoded), sentinel) {
		t.Fatal("fill result leaked the secret")
	}
	mb.mu.Lock()
	requestCalls := len(mb.requestCalls)
	mb.mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("broker calls=%d, want 1 approval", requestCalls)
	}
}

func TestMCPFillStrictArgs(t *testing.T) {
	h := &easygetMCPHandler{}
	for _, raw := range []string{
		`{"item":"x","origin":"https://example.com","selector":"#p","space_id":"1"}`,
		`{"item":"x","origin":"https://example.com","selector":"#p","space_id":"1","purpose":"t","value":"sk-probe"}`,
		`{"item":"x","origin":"https://example.com","selector":"#p","purpose":"t"}`,
		`{"item":"x","origin":"https://example.com","selector":"#p","space_id":"1","purpose":"t","allow_otp":"yes"}`,
	} {
		if _, err := h.callCredentialsFill(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
}

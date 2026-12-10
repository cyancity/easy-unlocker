package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func extractScriptPathFromArgs(t *testing.T, args []string) string {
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
	path := strings.TrimPrefix(fileURL, "file://")
	return filepath.FromSlash(path)
}

func TestFillOutputRedaction(t *testing.T) {
	const sentinel = "SENTINEL_SECRET_9f8a7b"

	t.Run("subprocess crash echoing sentinel is redacted", func(t *testing.T) {
		var observedWorkDir string
		var observedNonceFile string
		opts := FillOptions{
			Item:          "demo-pass",
			Purpose:       "login console",
			TTL:           60,
			Requester:     "agent@example-host",
			Origin:        "https://example.com",
			Selector:      `input[type="password"]`,
			SpaceID:       "7",
			BridgeTimeout: 2 * time.Second,
			CommandRunner: func(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
				// Command line must never contain the secret or raw nonce.
				joined := strings.Join(args, " ")
				if strings.Contains(joined, sentinel) {
					t.Fatal("command args leaked secret")
				}
				scriptPath := extractScriptPathFromArgs(t, args)
				observedWorkDir = filepath.Dir(scriptPath)
				cfgRaw, err := os.ReadFile(filepath.Join(observedWorkDir, "config.json"))
				if err != nil {
					t.Fatalf("read config.json: %v", err)
				}
				var cfg fillInjectConfig
				if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
					t.Fatalf("parse config.json: %v", err)
				}
				observedNonceFile = cfg.NonceFile
				nonceRaw, err := os.ReadFile(cfg.NonceFile)
				if err != nil {
					t.Fatalf("read nonce file: %v", err)
				}
				if strings.Contains(joined, strings.TrimSpace(string(nonceRaw))) {
					t.Fatal("command args leaked nonce")
				}
				// Simulate a misbehaving child dumping sentinel into both stdout and stderr.
				stdout := []byte("debug dump: " + sentinel + "\n")
				stderr := []byte("TypeError: failed with value " + sentinel + "\n")
				return stdout, stderr, errors.New("exit status 1: " + sentinel)
			},
		}
		fetcher := func(_ context.Context, req protocol.Request) ([]byte, error) {
			if req.Target != "browser-fill:https://example.com" {
				t.Fatalf("req.Target = %q", req.Target)
			}
			if req.Delivery != protocol.DeliveryEphemeral {
				t.Fatalf("req.Delivery = %q", req.Delivery)
			}
			return []byte(sentinel), nil
		}

		res, err := Fill(context.Background(), opts, fetcher)
		if err == nil {
			t.Fatal("expected error from failing subprocess")
		}
		var outBuf bytes.Buffer
		if werr := WriteFillResult(&outBuf, res); werr != nil {
			t.Fatal(werr)
		}
		if strings.Contains(outBuf.String(), sentinel) {
			t.Fatalf("stdout leaked sentinel: %s", outBuf.String())
		}
		if strings.Contains(err.Error(), sentinel) {
			t.Fatalf("stderr/error leaked sentinel: %s", err.Error())
		}
		if res.ErrorCode != ErrCodeFillFailed {
			t.Fatalf("error_code = %q, want %q", res.ErrorCode, ErrCodeFillFailed)
		}
		if _, statErr := os.Stat(observedNonceFile); !os.IsNotExist(statErr) {
			t.Fatalf("nonce file was not removed: %v", statErr)
		}
		if _, statErr := os.Stat(observedWorkDir); !os.IsNotExist(statErr) {
			t.Fatalf("temp workDir was not removed: %v", statErr)
		}
	})

	t.Run("successful fill consumes bridge once and sets redaction_warning", func(t *testing.T) {
		var gotReq protocol.Request
		opts := FillOptions{
			Item:             "api-token",
			Purpose:          "paste token",
			TTL:              60,
			Requester:        "agent@example-host",
			Origin:           "https://example.com",
			Selector:         "#token",
			SpaceID:          "9",
			AllowNonPassword: true,
			BridgeTimeout:    2 * time.Second,
			CommandRunner: func(_ context.Context, _ string, args []string) ([]byte, []byte, error) {
				scriptPath := extractScriptPathFromArgs(t, args)
				cfgRaw, err := os.ReadFile(filepath.Join(filepath.Dir(scriptPath), "config.json"))
				if err != nil {
					t.Fatal(err)
				}
				var cfg fillInjectConfig
				if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
					t.Fatal(err)
				}
				nonce, err := os.ReadFile(cfg.NonceFile)
				if err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(cfg.NonceFile)
				req, err := http.NewRequest(http.MethodPost, cfg.BridgeURL, strings.NewReader(`{"observed_origin":"https://example.com","element_type":"text","match_count":1}`))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-EasyGet-Nonce", strings.TrimSpace(string(nonce)))
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var body struct {
					Value string `json:"value"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body.Value != sentinel {
					t.Fatal("consumed secret mismatch")
				}
				// Even if child tries to sneak sentinel into extra JSON fields, Go whitelist drops it.
				return []byte(`{"status":"filled","submitted":false,"redaction_warning":true,"leak":"` + sentinel + `"}` + "\n"), nil, nil
			},
		}
		fetcher := func(_ context.Context, req protocol.Request) ([]byte, error) {
			gotReq = req
			return []byte(sentinel), nil
		}

		res, err := Fill(context.Background(), opts, fetcher)
		if err != nil {
			t.Fatalf("Fill failed: %v", err)
		}
		if gotReq.Target != "browser-fill:https://example.com (non-password)" {
			t.Fatalf("req.Target = %q", gotReq.Target)
		}
		if !res.RedactionWarning || res.Status != "filled" || res.Submitted {
			t.Fatalf("unexpected FillResult: %+v", res)
		}
		var outBuf bytes.Buffer
		_ = WriteFillResult(&outBuf, res)
		if strings.Contains(outBuf.String(), sentinel) {
			t.Fatalf("FillResult JSON leaked sentinel: %s", outBuf.String())
		}
	})
}

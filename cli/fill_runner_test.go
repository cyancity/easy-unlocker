package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func fileURLToLocalPath(fileURL, goos string) (string, error) {
	u, err := url.Parse(fileURL)
	if err != nil || u.Scheme != "file" {
		return "", errors.New("invalid file URL")
	}
	p := u.Path
	if goos == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), nil
}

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
	path, err := fileURLToLocalPath(fileURL, runtime.GOOS)
	if err != nil {
		t.Fatalf("decode file URL %q: %v", fileURL, err)
	}
	return path
}

func TestExtractScriptPathFromArgsWindowsAndSpaces(t *testing.T) {
	winPath, err := fileURLToLocalPath("file:///C:/Temp%20Dir/easyget-fill/inject.mjs", "windows")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(winPath, `/`) || strings.HasPrefix(winPath, `\`) || !strings.Contains(winPath, "Temp Dir") {
		t.Fatalf("unexpected decoded windows path: %q", winPath)
	}
	unixPath, err := fileURLToLocalPath("file:///tmp/my%20space/inject.mjs", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if unixPath != filepath.FromSlash("/tmp/my space/inject.mjs") {
		t.Fatalf("unexpected decoded unix path: %q", unixPath)
	}
}

func TestFillRejectsMissingSpaceIDBeforeFetcher(t *testing.T) {
	called := false
	_, err := Fill(context.Background(), FillOptions{
		Item:     "demo",
		Purpose:  "login",
		Origin:   "https://example.com",
		Selector: "#pass",
	}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
		called = true
		return []byte("secret"), nil
	})
	if err == nil {
		t.Fatal("expected error for missing --space-id")
	}
	if called {
		t.Fatal("fetcher must not be called when --space-id is missing")
	}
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

func TestFillStderrFallbackParsingAndRedaction(t *testing.T) {
	const sentinel = "STDERR_FALLBACK_SENTINEL_42"

	t.Run("empty stdout with allow-listed filled JSON on stderr succeeds when bridge consumed", func(t *testing.T) {
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:           "win-item",
			Purpose:        "login",
			TTL:            60,
			Origin:         "https://example.com",
			Selector:       "#pass",
			SubmitSelector: "#submit",
			SpaceID:        "95",
			BridgeTimeout:  2 * time.Second,
			onBridge:       func(b *FillBridge) { bridgeRef = b },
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
				req, err := http.NewRequest(http.MethodPost, cfg.BridgeURL, strings.NewReader(`{"observed_origin":"https://example.com","element_type":"password","match_count":1}`))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-EasyGet-Nonce", strings.TrimSpace(string(nonce)))
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("bridge consume status = %d", resp.StatusCode)
				}
				stderr := []byte("ego-browser startup noise " + sentinel + "\n" +
					`{"status":"filled","origin":"https://example.com","selector":"#pass","submitted":true,"redaction_warning":false,"leak":"` + sentinel + `"}` + "\n" +
					"trailing debug line " + sentinel + "\n")
				return nil, stderr, nil
			},
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err != nil {
			t.Fatalf("Fill failed: %v (res=%+v)", err, res)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 1 {
			t.Fatalf("expected bridge consumed once, got %v", bridgeRef)
		}
		if res.Status != "filled" || !res.Submitted || res.RedactionWarning {
			t.Fatalf("unexpected FillResult: %+v", res)
		}
		var outBuf bytes.Buffer
		_ = WriteFillResult(&outBuf, res)
		if strings.Contains(outBuf.String(), sentinel) {
			t.Fatalf("stdout JSON leaked sentinel: %s", outBuf.String())
		}
	})

	t.Run("empty stdout with allow-listed error codes on stderr propagates code and redacts sentinel", func(t *testing.T) {
		codes := []string{
			ErrCodeAmbiguousTarget,
			ErrCodeNonPasswordTarget,
			ErrCodeOriginMismatch,
			ErrCodeSpaceUnavailable,
		}
		for _, wantCode := range codes {
			t.Run(wantCode, func(t *testing.T) {
				res, err := Fill(context.Background(), FillOptions{
					Item:          "win-err-item",
					Purpose:       "login",
					TTL:           60,
					Origin:        "https://example.com",
					Selector:      "#pass",
					SpaceID:       "95",
					BridgeTimeout: 2 * time.Second,
					CommandRunner: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
						stderr := []byte("trace " + sentinel + "\n" +
							`{"status":"error","error_code":"` + wantCode + `","extra":"` + sentinel + `"}` + "\n")
						return nil, stderr, errors.New("exit status 1: " + sentinel)
					},
				}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
					return []byte(sentinel), nil
				})
				if err == nil {
					t.Fatalf("expected error for %s", wantCode)
				}
				if res.Status != "error" || res.ErrorCode != wantCode {
					t.Fatalf("got status=%q error_code=%q, want error / %q", res.Status, res.ErrorCode, wantCode)
				}
				var outBuf bytes.Buffer
				_ = WriteFillResult(&outBuf, res)
				if strings.Contains(outBuf.String(), sentinel) || strings.Contains(err.Error(), sentinel) {
					t.Fatalf("output leaked sentinel: stdout=%q err=%q", outBuf.String(), err.Error())
				}
			})
		}
	})

	t.Run("stderr filled without consuming bridge is still rejected", func(t *testing.T) {
		res, err := Fill(context.Background(), FillOptions{
			Item:          "win-unconsumed",
			Purpose:       "login",
			TTL:           60,
			Origin:        "https://example.com",
			Selector:      "#pass",
			SpaceID:       "95",
			BridgeTimeout: 2 * time.Second,
			CommandRunner: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
				return nil, []byte(`{"status":"filled","submitted":true,"redaction_warning":false}` + "\n"), nil
			},
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.Status != "error" || res.ErrorCode != ErrCodeFillFailed {
			t.Fatalf("unconsumed bridge must not succeed via stderr filled JSON: err=%v res=%+v", err, res)
		}
	})

	t.Run("stderr non-allowlisted error code is replaced by ERR_FILL_FAILED without leaking", func(t *testing.T) {
		res, err := Fill(context.Background(), FillOptions{
			Item:          "win-badcode",
			Purpose:       "login",
			TTL:           60,
			Origin:        "https://example.com",
			Selector:      "#pass",
			SpaceID:       "95",
			BridgeTimeout: 2 * time.Second,
			CommandRunner: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
				return nil, []byte(`{"status":"error","error_code":"ERR_` + sentinel + `"}` + "\n"), errors.New("exit 1")
			},
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeFillFailed {
			t.Fatalf("expected ERR_FILL_FAILED, got err=%v res=%+v", err, res)
		}
		var outBuf bytes.Buffer
		_ = WriteFillResult(&outBuf, res)
		if strings.Contains(outBuf.String(), sentinel) || strings.Contains(err.Error(), sentinel) {
			t.Fatalf("non-allowlisted error_code leaked sentinel")
		}
	})
}

type nodeIntegrationState struct {
	FillCalls       int      `json:"fill_calls"`
	ClickCalls      int      `json:"click_calls"`
	ActiveListeners int      `json:"active_listeners"`
	FilledOrigins   []string `json:"filled_origins"`
	FilledValues    []string `json:"filled_values"`
	FilledPages     []string `json:"filled_pages"`
}

func makeNodeIntegrationRunner(t *testing.T, nodeBin, mockSetupJS, stateFile string) FillCommandRunner {
	t.Helper()
	return func(ctx context.Context, _ string, args []string) ([]byte, []byte, error) {
		scriptPath := extractScriptPathFromArgs(t, args)
		scriptURLLit, _ := json.Marshal(buildFileURL(scriptPath))
		statePathLit, _ := json.Marshal(stateFile)
		harness := `
import { writeFile } from 'node:fs/promises';
const __state = { fill_calls: 0, click_calls: 0, active_listeners: 0, filled_origins: [], filled_values: [], filled_pages: [] };
` + mockSetupJS + `
try {
  await import(` + string(scriptURLLit) + `);
} finally {
  await writeFile(` + string(statePathLit) + `, JSON.stringify(__state));
}
`
		cmd := exec.CommandContext(ctx, nodeBin, "--input-type=module", "-e", harness)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		return outBuf.Bytes(), errBuf.Bytes(), err
	}
}

func buildFileURL(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func readNodeState(t *testing.T, path string) nodeIntegrationState {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read node state: %v", err)
	}
	var st nodeIntegrationState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("parse node state: %v (%s)", err, raw)
	}
	return st
}

// TestFillInjectScriptIntegrationWithRealBridge runs the real embedded cli/fill_inject.mjs
// inside the host Node.js runtime against the real Go FillBridge and private nonce file,
// covering security review items 1-5 end to end.
func TestFillInjectScriptIntegrationWithRealBridge(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("EASYGET_SKIP_NODE_TESTS") == "1" {
			t.Skipf("skipping embedded fill_inject.mjs integration tests because EASYGET_SKIP_NODE_TESTS=1 (node not found: %v)", err)
		}
		t.Fatalf("node binary not found on PATH (%v); install Node.js to run embedded fill_inject.mjs integration tests (or set EASYGET_SKIP_NODE_TESTS=1 to explicitly skip)", err)
	}

	const sentinel = "NODE_REAL_BRIDGE_SENTINEL_77"
	pwdNodeJS := `const pwdNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'password', getAttribute: () => '', getClientRects: () => [{}] };`
	txtNodeJS := `const txtNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'text', getAttribute: () => '', getClientRects: () => [{}] };`

	t.Run("1_frame_origin_verified_on_approval_and_bridge", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := pwdNodeJS + `
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/host',
    frames: async () => [{
      url: async () => 'https://frame.example.com/embed',
      evaluate: async (fn, arg) => {
        globalThis.document = { querySelectorAll: () => [pwdNode] };
        globalThis.window = { location: { origin: 'https://frame.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
        return fn(arg);
      },
      fill: async (_sel, val) => { __state.fill_calls++; __state.filled_origins.push('https://frame.example.com'); __state.filled_values.push(val); },
    }],
  }),
});`
		var gotTarget string
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:          "frame-item",
			Purpose:       "frame login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			FrameOrigin:   "https://frame.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
			onBridge:      func(b *FillBridge) { bridgeRef = b },
		}, func(_ context.Context, req protocol.Request) ([]byte, error) {
			gotTarget = req.Target
			return []byte(sentinel), nil
		})
		if err != nil {
			t.Fatalf("frame fill failed: %v (res=%+v)", err, res)
		}
		if gotTarget != "browser-fill:https://trusted.example.com [frame:https://frame.example.com]" {
			t.Fatalf("approval Target = %q", gotTarget)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 1 {
			t.Fatalf("expected bridge consumed count 1, got %v", bridgeRef)
		}
		st := readNodeState(t, stateFile)
		if st.FillCalls != 1 || len(st.FilledValues) != 1 || st.FilledValues[0] != sentinel {
			t.Fatalf("unexpected state: %+v", st)
		}
	})

	t.Run("1b_evil_frame_rejected_without_filling", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := pwdNodeJS + `
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/host',
    frames: async () => [{
      url: async () => 'https://evil.example.com/embed',
      evaluate: async () => ({ ok: true, elementType: 'password', matchCount: 1 }),
      fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
    }],
  }),
});`
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:          "frame-item",
			Purpose:       "frame login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			FrameOrigin:   "https://frame.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
			onBridge:      func(b *FillBridge) { bridgeRef = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("expected ERR_ORIGIN_MISMATCH, got err=%v res=%+v", err, res)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 0 {
			t.Fatalf("evil frame must not consume bridge, count=%d", bridgeRef.ConsumedCount())
		}
		st := readNodeState(t, stateFile)
		if st.FillCalls != 0 {
			t.Fatalf("evil frame should never receive fill, got %+v", st)
		}
	})

	t.Run("1c_sandboxed_iframe_null_origin_rejected", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state-sandbox.json")
		mockJS := pwdNodeJS + `
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/host',
    frames: async () => [{
      url: async () => 'https://frame.example.com/sandboxed',
      evaluate: async (fn, arg) => {
        globalThis.document = { querySelectorAll: () => [pwdNode] };
        globalThis.window = { location: { origin: 'null' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
        return fn(arg);
      },
      fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
    }],
  }),
});`
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:          "sandbox-frame-item",
			Purpose:       "frame login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			FrameOrigin:   "https://frame.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
			onBridge:      func(b *FillBridge) { bridgeRef = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("sandboxed null-origin iframe must fail with ERR_ORIGIN_MISMATCH, got err=%v res=%+v", err, res)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 0 {
			t.Fatalf("sandboxed null-origin iframe must not consume bridge, count=%d", bridgeRef.ConsumedCount())
		}
		st := readNodeState(t, stateFile)
		if st.FillCalls != 0 {
			t.Fatalf("sandboxed null-origin iframe must never receive fill, got %+v", st)
		}
	})

	t.Run("2_toctou_navigation_after_consume_blocks_fill", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := pwdNodeJS + `
let urlReads = 0;
let currentOrigin = 'https://trusted.example.com';
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => {
      urlReads++;
      // After initial check and preflight check (first 2 reads), simulate redirect during /consume.
      if (urlReads >= 3) currentOrigin = 'https://evil.example.com';
      return currentOrigin + '/login';
    },
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [pwdNode] };
      globalThis.window = { location: { origin: currentOrigin }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_origins.push(currentOrigin); __state.filled_values.push(val); },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item:          "toctou-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("expected ERR_ORIGIN_MISMATCH on TOCTOU redirect, got err=%v res=%+v", err, res)
		}
		st := readNodeState(t, stateFile)
		if st.FillCalls != 0 {
			t.Fatalf("redirected page must never be filled, got %+v", st)
		}
	})

	t.Run("2b_navigation_event_and_pre_submit_redirect_abort", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state-nav.json")
		mockNavJS := pwdNodeJS + `
let listeners = [];
const mainFrameObj = { name: 'main' };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    mainFrame: () => mainFrameObj,
    on: (ev, fn) => { listeners.push({ ev, fn }); __state.active_listeners = listeners.length; },
    off: (ev, fn) => { listeners = listeners.filter((x) => !(x.ev === ev && x.fn === fn)); __state.active_listeners = listeners.length; },
    url: async () => 'https://trusted.example.com/login',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [pwdNode] };
      globalThis.window = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      const res = fn(arg);
      for (const l of [...listeners]) {
        if (l.ev === 'framenavigated') l.fn(mainFrameObj);
      }
      return res;
    },
    fill: async () => { __state.fill_calls++; },
  }),
});`
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:          "nav-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockNavJS, stateFile),
			onBridge:      func(b *FillBridge) { bridgeRef = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("navigation event must abort with ERR_ORIGIN_MISMATCH, got err=%v res=%+v", err, res)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 0 {
			t.Fatalf("navigation before consume must not consume bridge, count=%d", bridgeRef.ConsumedCount())
		}
		if st := readNodeState(t, stateFile); st.FillCalls != 0 || st.ActiveListeners != 0 {
			t.Fatalf("navigation abort must not fill and must detach all listeners: %+v", st)
		}

		// Unrelated ad/captcha subframe navigation must not cause a false positive abort,
		// and all listeners must be detached on normal exit.
		stateFileSub := filepath.Join(t.TempDir(), "state-subframe-nav.json")
		mockSubframeNavJS := pwdNodeJS + `
let listeners = [];
const mainFrameObj = { name: 'main' };
const adFrameObj = { name: 'ad-subframe' };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    mainFrame: () => mainFrameObj,
    on: (ev, fn) => { listeners.push({ ev, fn }); __state.active_listeners = listeners.length; },
    off: (ev, fn) => { listeners = listeners.filter((x) => !(x.ev === ev && x.fn === fn)); __state.active_listeners = listeners.length; },
    url: async () => 'https://trusted.example.com/login',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [pwdNode] };
      globalThis.window = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      const res = fn(arg);
      for (const l of [...listeners]) {
        if (l.ev === 'framenavigated') l.fn(adFrameObj);
      }
      return res;
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
  }),
});`
		resSub, errSub := Fill(context.Background(), FillOptions{
			Item:          "subframe-nav-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockSubframeNavJS, stateFileSub),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if errSub != nil || resSub.Status != "filled" {
			t.Fatalf("unrelated subframe navigation must not abort fill: err=%v res=%+v", errSub, resSub)
		}
		if st := readNodeState(t, stateFileSub); st.FillCalls != 1 || st.ActiveListeners != 0 {
			t.Fatalf("expected 1 fill and 0 remaining listeners: %+v", st)
		}

		// Partial listener registration failure must detach already-registered listeners.
		stateFileErr := filepath.Join(t.TempDir(), "state-nav-regerr.json")
		mockRegErrJS := pwdNodeJS + `
let listeners = [];
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    on: (ev, fn) => {
      if (ev === 'navigated') throw new Error('unsupported event');
      listeners.push({ ev, fn });
      __state.active_listeners = listeners.length;
    },
    off: (ev, fn) => { listeners = listeners.filter((x) => !(x.ev === ev && x.fn === fn)); __state.active_listeners = listeners.length; },
    url: async () => 'https://trusted.example.com/login',
    evaluate: async () => ({ ok: true, elementType: 'password', matchCount: 1 }),
    fill: async () => { __state.fill_calls++; },
  }),
});`
		resErr, errErr := Fill(context.Background(), FillOptions{
			Item:          "nav-regerr-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockRegErrJS, stateFileErr),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if errErr == nil || resErr.ErrorCode != ErrCodeFillFailed {
			t.Fatalf("partial nav listener registration error should fail cleanly, got err=%v res=%+v", errErr, resErr)
		}
		if st := readNodeState(t, stateFileErr); st.FillCalls != 0 || st.ActiveListeners != 0 {
			t.Fatalf("partial registration failure must clean up prior listeners: %+v", st)
		}

		// Redirect between fill and submit must not click submit.
		stateFile2 := filepath.Join(t.TempDir(), "state-presubmit.json")
		mockSubmitNavJS := pwdNodeJS + `
let originNow = 'https://trusted.example.com';
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => originNow + '/login',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [pwdNode] };
      globalThis.window = { location: { origin: originNow }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async () => { __state.fill_calls++; originNow = 'https://evil.example.com'; },
    click: async () => { __state.click_calls++; },
  }),
});`
		res2, err2 := Fill(context.Background(), FillOptions{
			Item:           "submit-nav-item",
			Purpose:        "login",
			TTL:            30,
			Origin:         "https://trusted.example.com",
			Selector:       "#pass",
			SubmitSelector: "#submit",
			SpaceID:        "7",
			BridgeTimeout:  5 * time.Second,
			CommandRunner:  makeNodeIntegrationRunner(t, nodeBin, mockSubmitNavJS, stateFile2),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err2 == nil || res2.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("pre-submit redirect must return ERR_ORIGIN_MISMATCH, got err=%v res=%+v", err2, res2)
		}
		if st := readNodeState(t, stateFile2); st.FillCalls != 1 || st.ClickCalls != 0 {
			t.Fatalf("pre-submit redirect must skip click, got %+v", st)
		}
	})

	t.Run("2c_no_page_on_method_still_blocks_redirect_after_consume_and_before_submit", func(t *testing.T) {
		// Ego Lite 0.6.4.33 Page objects do not expose page.on; verify the post-consume,
		// pre-fill, and pre-submit origin rechecks still block redirects without event listeners.
		stateFile := filepath.Join(t.TempDir(), "state-no-on-fill.json")
		mockNoOnFillJS := pwdNodeJS + `
let urlReads = 0;
let currentOrigin = 'https://trusted.example.com';
globalThis.listTaskSpaces = async () => [{ id: '95', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: (label) => {
    if (label !== 'p1') throw new Error('page label not found: ' + label);
    return {
      // Intentionally no .on / .off method.
      url: async () => {
        urlReads++;
        // Reads 1 (initial) and 2 (after preflight) see trusted origin; read 3 (after /consume, before fill) sees redirect.
        if (urlReads >= 3) currentOrigin = 'https://evil.example.com';
        return currentOrigin + '/login';
      },
      evaluate: async (fn, arg) => {
        globalThis.document = { querySelectorAll: () => [pwdNode] };
        globalThis.window = { location: { origin: currentOrigin }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
        return fn(arg);
      },
      fill: async (_sel, val) => { __state.fill_calls++; __state.filled_origins.push(currentOrigin); __state.filled_values.push(val); },
      click: async () => { __state.click_calls++; },
    };
  },
});`
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:           "no-on-item",
			Purpose:        "login",
			TTL:            30,
			Origin:         "https://trusted.example.com",
			Selector:       "#pass",
			SubmitSelector: "#submit",
			SpaceID:        "95",
			PageLabel:      "p1",
			BridgeTimeout:  5 * time.Second,
			CommandRunner:  makeNodeIntegrationRunner(t, nodeBin, mockNoOnFillJS, stateFile),
			onBridge:       func(b *FillBridge) { bridgeRef = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("redirect without page.on must fail with ERR_ORIGIN_MISMATCH, got err=%v res=%+v", err, res)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 1 {
			t.Fatalf("expected bridge consumed once before post-consume recheck, got %v", bridgeRef)
		}
		if st := readNodeState(t, stateFile); st.FillCalls != 0 || st.ClickCalls != 0 {
			t.Fatalf("redirected page without page.on must not be filled or clicked: %+v", st)
		}

		// Also verify missing page label throwing (Ego Lite 0.6.4.33 behavior) returns ERR_SPACE_UNAVAILABLE cleanly.
		stateFileMissing := filepath.Join(t.TempDir(), "state-no-on-missing.json")
		var bridgeRefMissing *FillBridge
		resMissing, errMissing := Fill(context.Background(), FillOptions{
			Item:          "no-on-missing-page",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "95",
			PageLabel:     "p2",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockNoOnFillJS, stateFileMissing),
			onBridge:      func(b *FillBridge) { bridgeRefMissing = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if errMissing == nil || resMissing.ErrorCode != ErrCodeSpaceUnavailable {
			t.Fatalf("throwing space.page(p2) must fail with ERR_SPACE_UNAVAILABLE, got err=%v res=%+v", errMissing, resMissing)
		}
		if bridgeRefMissing == nil || bridgeRefMissing.ConsumedCount() != 0 {
			t.Fatalf("missing page must not consume bridge, count=%d", bridgeRefMissing.ConsumedCount())
		}
	})

	t.Run("3_missing_page_no_fallback_and_fail_closed_ownership", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state-page.json")
		mockPageJS := pwdNodeJS + `
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  pages: async () => [{
    label: 'p1',
    url: async () => 'https://trusted.example.com/admin',
    evaluate: async () => ({ ok: true, elementType: 'password', matchCount: 1 }),
    fill: async () => { __state.fill_calls++; __state.filled_pages.push('p1'); },
  }],
});`
		var bridgeRef *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item:          "page-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			PageLabel:     "p2",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockPageJS, stateFile),
			onBridge:      func(b *FillBridge) { bridgeRef = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeSpaceUnavailable {
			t.Fatalf("missing page p2 should return ERR_SPACE_UNAVAILABLE, got err=%v res=%+v", err, res)
		}
		if bridgeRef == nil || bridgeRef.ConsumedCount() != 0 {
			t.Fatalf("missing page must not consume bridge, count=%d", bridgeRef.ConsumedCount())
		}
		if st := readNodeState(t, stateFile); st.FillCalls != 0 {
			t.Fatalf("p1 must not be filled when p2 is missing: %+v", st)
		}

		// Ownership undefined without listTaskSpaces must fail closed.
		stateFile2 := filepath.Join(t.TempDir(), "state-own.json")
		mockOwnJS := pwdNodeJS + `
globalThis.taskSpace = async () => ({
  page: async () => ({
    url: async () => 'https://trusted.example.com/login',
    evaluate: async () => ({ ok: true, elementType: 'password', matchCount: 1 }),
    fill: async () => { __state.fill_calls++; },
  }),
});`
		var bridgeRef2 *FillBridge
		res2, err2 := Fill(context.Background(), FillOptions{
			Item:          "own-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockOwnJS, stateFile2),
			onBridge:      func(b *FillBridge) { bridgeRef2 = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err2 == nil || res2.ErrorCode != ErrCodeSpaceUnavailable {
			t.Fatalf("unverified ownership should return ERR_SPACE_UNAVAILABLE, got err=%v res=%+v", err2, res2)
		}
		if bridgeRef2 == nil || bridgeRef2.ConsumedCount() != 0 {
			t.Fatalf("unverified ownership must not consume bridge, count=%d", bridgeRef2.ConsumedCount())
		}
		if st := readNodeState(t, stateFile2); st.FillCalls != 0 {
			t.Fatalf("unverified ownership space must not be filled: %+v", st)
		}
	})

	t.Run("4_no_blind_retry_on_fill_or_click_error", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state-retry.json")
		mockJS := pwdNodeJS + `
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/login',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [pwdNode] };
      globalThis.window = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async () => {
      __state.fill_calls++;
      throw new Error('Execution context was destroyed');
    },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item:          "retry-item",
			Purpose:       "login",
			TTL:           30,
			Origin:        "https://trusted.example.com",
			Selector:      "#pass",
			SpaceID:       "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeFillFailed {
			t.Fatalf("expected ERR_FILL_FAILED, got err=%v res=%+v", err, res)
		}
		if st := readNodeState(t, stateFile); st.FillCalls != 1 {
			t.Fatalf("fill must not retry blindly on arbitrary error, got fill_calls=%d", st.FillCalls)
		}
	})

	t.Run("5_non_password_fill_ok_but_submit_fails_sets_redaction_warning", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state-warn.json")
		mockJS := txtNodeJS + `
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/token',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [txtNode] };
      globalThis.window = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
    click: async () => { __state.click_calls++; throw new Error('submit button disabled'); },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item:             "tok-item",
			Purpose:          "paste token",
			TTL:              30,
			Origin:           "https://trusted.example.com",
			Selector:         "#token",
			SubmitSelector:   "#submit",
			SpaceID:          "7",
			AllowNonPassword: true,
			BridgeTimeout:    5 * time.Second,
			CommandRunner:    makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil {
			t.Fatal("expected error when submit click throws")
		}
		if !res.RedactionWarning {
			t.Fatalf("expected redaction_warning=true when non-password fill succeeded but submit failed, got %+v", res)
		}
		var outBuf bytes.Buffer
		_ = WriteFillResult(&outBuf, res)
		if strings.Contains(outBuf.String(), sentinel) || strings.Contains(err.Error(), sentinel) {
			t.Fatal("output leaked sentinel")
		}
		st := readNodeState(t, stateFile)
		if st.FillCalls != 1 || st.ClickCalls != 1 {
			t.Fatalf("expected exactly 1 fill and 1 click (no retry), got %+v", st)
		}
	})
}

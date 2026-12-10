package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func requireNodeForIntegration(t *testing.T) string {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("EASYGET_SKIP_NODE_TESTS") == "1" {
			t.Skip("skipping Node injector integration tests because EASYGET_SKIP_NODE_TESTS=1 and node is not in PATH")
		}
		t.Fatalf("node binary required for injector integration tests (set EASYGET_SKIP_NODE_TESTS=1 to skip explicitly): %v", err)
	}
	return nodeBin
}

func TestFillF1OTPTextInputWarnsAndMarksApprovalTarget(t *testing.T) {
	nodeBin := requireNodeForIntegration(t)
	const sentinel = "F1_OTP_SENTINEL_SECRET_99"

	t.Run("otp type=text marks approval target and sets redaction_warning when not navigated", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := `
const otpNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'text', getAttribute: (k) => k === 'autocomplete' ? 'one-time-code' : '', getClientRects: () => [{}] };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/login',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [otpNode] };
      globalThis.window = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
  }),
});`
		var gotTarget string
		var bridge *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item: "acct", Purpose: "login", TTL: 30,
			Origin: "https://trusted.example.com", Selector: "#code", SpaceID: "7",
			AllowOTP: true, BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
			onBridge:      func(b *FillBridge) { bridge = b },
		}, func(_ context.Context, req protocol.Request) ([]byte, error) {
			gotTarget = req.Target
			return []byte(sentinel), nil
		})
		if err != nil {
			t.Fatalf("Fill failed: %v (res=%+v)", err, res)
		}
		if !strings.Contains(gotTarget, "(otp)") && !strings.Contains(gotTarget, "(non-password)") {
			t.Fatalf("approval target %q missing (otp)/(non-password) warning", gotTarget)
		}
		if res.Status != "filled" || !res.RedactionWarning {
			t.Fatalf("expected filled with redaction_warning=true for type=text OTP, got %+v", res)
		}
		if bridge.ConsumedCount() != 1 || bridge.ConsumedElementType() != "otp" {
			t.Fatalf("unexpected bridge state: count=%d type=%q", bridge.ConsumedCount(), bridge.ConsumedElementType())
		}
	})

	t.Run("otp rejects unsupported input type like checkbox", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := `
const badNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'checkbox', getAttribute: (k) => k === 'autocomplete' ? 'one-time-code' : '', getClientRects: () => [{}] };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/login',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [badNode] };
      globalThis.window = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
  }),
});`
		var bridge *FillBridge
		res, err := Fill(context.Background(), FillOptions{
			Item: "acct", Purpose: "login", TTL: 30,
			Origin: "https://trusted.example.com", Selector: "#code", SpaceID: "7",
			AllowOTP: true, BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
			onBridge:      func(b *FillBridge) { bridge = b },
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.ErrorCode != ErrCodeNonPasswordTarget {
			t.Fatalf("expected ERR_NON_PASSWORD_TARGET, got res=%+v err=%v", res, err)
		}
		if bridge.ConsumedCount() != 0 {
			t.Fatalf("bridge consumed=%d, want 0", bridge.ConsumedCount())
		}
	})
}

func TestFillF2SubmitWithoutNavigationSetsRedactionWarning(t *testing.T) {
	nodeBin := requireNodeForIntegration(t)
	const sentinel = "F2_SUBMIT_SENTINEL_88"

	t.Run("click without navigation keeps submitted=false and redaction_warning=true", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := `
const txtNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'text', getAttribute: () => '', getClientRects: () => [{}] };
const win = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => 'https://trusted.example.com/token',
    mainFrame: () => ({}),
    on: () => {}, off: () => {},
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [txtNode] };
      globalThis.window = win;
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
    click: async () => { __state.click_calls++; },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item: "tok", Purpose: "paste token", TTL: 30,
			Origin: "https://trusted.example.com", Selector: "#token", SubmitSelector: "#submit", SpaceID: "7",
			AllowNonPassword: true, BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err != nil {
			t.Fatalf("Fill failed: %v (res=%+v)", err, res)
		}
		if res.Status != "filled" || res.Submitted || !res.RedactionWarning {
			t.Fatalf("expected filled with submitted=false redaction_warning=true when click did not navigate, got %+v", res)
		}
	})

	t.Run("click that navigates away sets submitted=true and clears redaction_warning", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := `
const txtNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'text', getAttribute: () => '', getClientRects: () => [{}] };
let currentUrl = 'https://trusted.example.com/token';
let win = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => currentUrl,
    mainFrame: () => ({}),
    on: () => {}, off: () => {},
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [txtNode] };
      globalThis.window = win;
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
    click: async () => {
      __state.click_calls++;
      currentUrl = 'https://trusted.example.com/done';
      win = { location: { origin: 'https://trusted.example.com' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
    },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item: "tok", Purpose: "paste token", TTL: 30,
			Origin: "https://trusted.example.com", Selector: "#token", SubmitSelector: "#submit", SpaceID: "7",
			AllowNonPassword: true, BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err != nil {
			t.Fatalf("Fill failed: %v (res=%+v)", err, res)
		}
		if res.Status != "filled" || !res.Submitted || res.RedactionWarning {
			t.Fatalf("expected filled with submitted=true redaction_warning=false after navigation, got %+v", res)
		}
	})
}

func TestFillF3NavigationDuringFillReportsOriginMismatch(t *testing.T) {
	nodeBin := requireNodeForIntegration(t)
	const sentinel = "F3_NAV_DURING_FILL_77"

	t.Run("navigation during fill fails with ERR_ORIGIN_MISMATCH and redaction_warning for non-password", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := `
const txtNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'text', getAttribute: () => '', getClientRects: () => [{}] };
let currentUrl = 'https://trusted.example.com/login';
const handlers = [];
const mainFrame = { name: 'main' };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => currentUrl,
    mainFrame: () => mainFrame,
    on: (_ev, fn) => { handlers.push(fn); },
    off: () => {},
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [txtNode] };
      globalThis.window = { location: { origin: new URL(currentUrl).origin }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async (_sel, val) => {
      currentUrl = 'https://sso.other-origin.example/login';
      for (const h of handlers) h(mainFrame);
      __state.fill_calls++;
      __state.filled_values.push(val);
    },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item: "acct", Purpose: "login", TTL: 30,
			Origin: "https://trusted.example.com", Selector: "#pass", SpaceID: "7",
			AllowNonPassword: true, BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.Status != "error" || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("expected ERR_ORIGIN_MISMATCH, got res=%+v err=%v", res, err)
		}
		if !res.RedactionWarning {
			t.Fatalf("expected redaction_warning=true after non-password fill navigation, got %+v", res)
		}
	})

	t.Run("fill throwing context-destroyed maps to ERR_ORIGIN_MISMATCH", func(t *testing.T) {
		stateFile := filepath.Join(t.TempDir(), "state.json")
		mockJS := `
const pwdNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'password', getAttribute: () => '', getClientRects: () => [{}] };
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
    fill: async () => { throw new Error('Cannot find context with specified id'); },
  }),
});`
		res, err := Fill(context.Background(), FillOptions{
			Item: "acct", Purpose: "login", TTL: 30,
			Origin: "https://trusted.example.com", Selector: "#pass", SpaceID: "7",
			BridgeTimeout: 5 * time.Second,
			CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
		}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
			return []byte(sentinel), nil
		})
		if err == nil || res.Status != "error" || res.ErrorCode != ErrCodeOriginMismatch {
			t.Fatalf("expected ERR_ORIGIN_MISMATCH on context destroyed, got res=%+v err=%v", res, err)
		}
	})
}

func TestFillF5GrandchildProcessKilledWithinDeadlineAndCleansTempDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell grandchild test")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	ego := filepath.Join(dir, "fake-ego")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nsleep 25\necho done\n"
	if err := os.WriteFile(ego, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := Fill(ctx, FillOptions{
		Item: "x", Purpose: "p", TTL: 30,
		Origin: "https://example.com", Selector: "#pass", SpaceID: "7",
		EgoBinary: ego, BridgeTimeout: 200 * time.Millisecond,
	}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
		return []byte("F5_SENTINEL_" + strconv.Itoa(os.Getpid())), nil
	})
	elapsed := time.Since(start)
	if err == nil || res.Status != "error" {
		t.Fatalf("expected error on timeout, got res=%+v err=%v", res, err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("Fill blocked by grandchild beyond deadline: elapsed=%v", elapsed)
	}
	raw, _ := os.ReadFile(argsFile)
	for _, line := range strings.Split(string(raw), "\n") {
		if i := strings.Index(line, "file://"); i >= 0 {
			p := strings.TrimSuffix(strings.TrimSuffix(line[i+len("file://"):], `")`), `"`)
			wd := filepath.Dir(p)
			if _, statErr := os.Stat(wd); !os.IsNotExist(statErr) {
				t.Fatalf("temp workdir %s still exists after timeout", wd)
			}
		}
	}
}

func TestFillF7OriginCanonicalizationAndConfusableRejection(t *testing.T) {
	nodeBin := requireNodeForIntegration(t)

	goodCases := []struct {
		raw       string
		wantNorm  string
		pageURL   string
		domOrigin string
	}{
		{"https://example.com:443", "https://example.com", "https://example.com:443/login", "https://example.com"},
		{"https://example.com:", "https://example.com", "https://example.com/login", "https://example.com"},
		{"http://127.0.0.1:80", "http://127.0.0.1", "http://127.0.0.1/login", "http://127.0.0.1"},
		{"https://bücher.de", "https://xn--bcher-kva.de", "https://xn--bcher-kva.de/login", "https://xn--bcher-kva.de"},
		{"https://[0:0:0:0:0:0:0:1]:8443", "https://[::1]:8443", "https://[::1]:8443/login", "https://[::1]:8443"},
	}
	for _, tc := range goodCases {
		t.Run("canonical_"+tc.raw, func(t *testing.T) {
			gotNorm, err := ValidateFillOrigin(tc.raw)
			if err != nil || gotNorm != tc.wantNorm {
				t.Fatalf("ValidateFillOrigin(%q) = (%q, %v), want (%q, nil)", tc.raw, gotNorm, err, tc.wantNorm)
			}
			stateFile := filepath.Join(t.TempDir(), "state.json")
			mockJS := `
const pwdNode = { isConnected: true, disabled: false, readOnly: false, tagName: 'INPUT', type: 'password', getAttribute: () => '', getClientRects: () => [{}] };
globalThis.listTaskSpaces = async () => [{ id: '7', ownership: 'agent' }];
globalThis.taskSpace = async () => ({
  ownership: 'agent',
  page: async () => ({
    url: async () => '` + tc.pageURL + `',
    evaluate: async (fn, arg) => {
      globalThis.document = { querySelectorAll: () => [pwdNode] };
      globalThis.window = { location: { origin: '` + tc.domOrigin + `' }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }) };
      return fn(arg);
    },
    fill: async (_sel, val) => { __state.fill_calls++; __state.filled_values.push(val); },
  }),
});`
			var gotTarget string
			res, ferr := Fill(context.Background(), FillOptions{
				Item: "acct", Purpose: "login", TTL: 30,
				Origin: tc.raw, Selector: "#pass", SpaceID: "7",
				BridgeTimeout: 5 * time.Second,
				CommandRunner: makeNodeIntegrationRunner(t, nodeBin, mockJS, stateFile),
			}, func(_ context.Context, req protocol.Request) ([]byte, error) {
				gotTarget = req.Target
				return []byte("F7_SECRET"), nil
			})
			if ferr != nil || res.Status != "filled" {
				t.Fatalf("Fill(%q) failed: res=%+v err=%v", tc.raw, res, ferr)
			}
			if gotTarget != "browser-fill:"+tc.wantNorm {
				t.Fatalf("approval target = %q, want %q", gotTarget, "browser-fill:"+tc.wantNorm)
			}
		})
	}

	badOrigins := []struct {
		name string
		raw  string
	}{
		{"leading-zero-port", "https://example.com:0443"},
		{"zero-port", "https://example.com:0"},
		{"overflow-port", "https://example.com:65536"},
		{"cyrillic-homograph", "https://\u0430pple.com"},
		{"rtl-override", "https://example.com\u202e"},
		{"fullwidth-confusable", "https://\uff45xample.com"},
	}
	for _, tc := range badOrigins {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if norm, err := ValidateFillOrigin(tc.raw); err == nil {
				t.Fatalf("expected ValidateFillOrigin(%q) to reject, got %q", tc.raw, norm)
			}
		})
	}
}

func TestFillF8PostApprovalFailureReturnsAllowListedErrorCode(t *testing.T) {
	notDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", notDir)
	t.Setenv("TEMP", notDir)
	t.Setenv("TMP", notDir)

	approved := false
	res, err := Fill(context.Background(), FillOptions{
		Item: "acct", Purpose: "login", TTL: 30,
		Origin: "https://trusted.example.com", Selector: "#pass", SpaceID: "7",
		CommandRunner: func(context.Context, string, []string) ([]byte, []byte, error) { return nil, nil, nil },
	}, func(_ context.Context, _ protocol.Request) ([]byte, error) {
		approved = true
		return []byte("F8_SENTINEL"), nil
	})
	if !approved {
		t.Fatal("expected fetcher to have approved")
	}
	if err == nil || !allowedFillErrorCodes[err.Error()] {
		t.Fatalf("expected allow-listed error code, got err=%v", err)
	}
	if res.Status != "error" || res.ErrorCode != ErrCodeFillFailed || res.Origin != "https://trusted.example.com" {
		t.Fatalf("unexpected FillResult after post-approval failure: %+v", res)
	}
}

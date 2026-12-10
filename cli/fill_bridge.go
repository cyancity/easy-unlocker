package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	ErrCodeOriginMismatch    = "ERR_ORIGIN_MISMATCH"
	ErrCodeTargetNotFound    = "ERR_TARGET_NOT_FOUND"
	ErrCodeAmbiguousTarget   = "ERR_AMBIGUOUS_TARGET"
	ErrCodeNonPasswordTarget = "ERR_NON_PASSWORD_TARGET"
	ErrCodeTargetNotEditable = "ERR_TARGET_NOT_EDITABLE"
	ErrCodeSpaceUnavailable  = "ERR_SPACE_UNAVAILABLE"
	ErrCodeBridgeTimeout     = "ERR_BRIDGE_TIMEOUT"
	ErrCodeBridgeRejected    = "ERR_BRIDGE_REJECTED"
	ErrCodeFillFailed        = "ERR_FILL_FAILED"

	defaultFillBridgeTimeout = 15 * time.Second
	maxFillBridgeFailures    = 3
	maxConsumeBodyBytes      = 4096
)

var allowedFillErrorCodes = map[string]bool{
	ErrCodeOriginMismatch:    true,
	ErrCodeTargetNotFound:    true,
	ErrCodeAmbiguousTarget:   true,
	ErrCodeNonPasswordTarget: true,
	ErrCodeTargetNotEditable: true,
	ErrCodeSpaceUnavailable:  true,
	ErrCodeBridgeTimeout:     true,
	ErrCodeBridgeRejected:    true,
	ErrCodeFillFailed:        true,
}

// ValidateFillOrigin enforces an exact scheme://host[:port] origin without wildcards,
// path, query, fragment, or userinfo. Plain http is allowed only for loopback hosts.
func ValidateFillOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("--origin 是必需的（精确到 scheme://host[:port]）")
	}
	if strings.Contains(trimmed, "*") {
		return "", errors.New("--origin 禁止使用通配符")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("--origin 必须是合法的 scheme://host[:port]")
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" ||
		strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "#") {
		return "", errors.New("--origin 只能包含 scheme://host[:port]，不能包含路径、查询参数或用户信息")
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", errors.New("--origin 缺少主机名")
	}
	switch scheme {
	case "https":
	case "http":
		if host != "localhost" {
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				return "", errors.New("非 loopback 地址禁止使用 http://，请改用 https://")
			}
		}
	default:
		return "", errors.New("--origin 仅支持 https://（本机 loopback 允许 http://）")
	}
	return scheme + "://" + strings.ToLower(parsed.Host), nil
}

// FillTarget builds the approval target string displayed on the approver device.
func FillTarget(origin, frameOrigin string, allowNonPassword bool) string {
	target := "browser-fill:" + origin
	if strings.TrimSpace(frameOrigin) != "" {
		target += " [frame:" + strings.TrimSpace(frameOrigin) + "]"
	}
	if allowNonPassword {
		target += " (non-password)"
	}
	return target
}

// FillBridgePolicy configures origin and target element enforcement on the loopback bridge.
type FillBridgePolicy struct {
	ExpectedOrigin      string
	ExpectedFrameOrigin string
	AllowNonPassword    bool
	AllowOTP            bool
}

type consumeRequest struct {
	ObservedOrigin      string `json:"observed_origin"`
	ObservedFrameOrigin string `json:"observed_frame_origin"`
	ElementType         string `json:"element_type"`
	MatchCount          int    `json:"match_count"`
}

// FillBridge is a short-lived, single-use loopback HTTP server bound strictly to 127.0.0.1.
type FillBridge struct {
	expectedOrigin      string
	expectedFrameOrigin string
	allowNonPassword    bool
	allowOTP            bool
	nonce               string
	addr                string
	listener            net.Listener
	server              *http.Server

	mu            sync.Mutex
	timer         *time.Timer
	secret        []byte
	consumed      bool
	consumedCount int
	failedAuth    int
	closed        bool
	errCode       string
	closeOnce     sync.Once
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	defer ClearBytes(buf)
	return hex.EncodeToString(buf), nil
}

func NewFillBridge(expectedOrigin string, secret []byte, timeout time.Duration) (*FillBridge, error) {
	return NewFillBridgeWithPolicy(FillBridgePolicy{ExpectedOrigin: expectedOrigin}, secret, timeout)
}

func NewFillBridgeWithPolicy(policy FillBridgePolicy, secret []byte, timeout time.Duration) (*FillBridge, error) {
	normOrigin, err := ValidateFillOrigin(policy.ExpectedOrigin)
	if err != nil {
		return nil, err
	}
	var normFrame string
	if strings.TrimSpace(policy.ExpectedFrameOrigin) != "" {
		normFrame, err = ValidateFillOrigin(policy.ExpectedFrameOrigin)
		if err != nil {
			return nil, fmt.Errorf("--frame-origin 无效：%w", err)
		}
	}
	if len(secret) == 0 {
		return nil, errors.New("fill bridge secret cannot be empty")
	}
	if timeout <= 0 {
		timeout = defaultFillBridgeTimeout
	}
	nonce, err := randomHex(32)
	if err != nil {
		return nil, errors.New("无法生成一次性 nonce")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法启动本机一次性桥")
	}
	b := &FillBridge{
		expectedOrigin:      normOrigin,
		expectedFrameOrigin: normFrame,
		allowNonPassword:    policy.AllowNonPassword,
		allowOTP:            policy.AllowOTP,
		nonce:               nonce,
		addr:                listener.Addr().String(),
		listener:            listener,
		secret:              append([]byte(nil), secret...),
	}
	mux := http.NewServeMux()
	mux.Handle("/consume", b)
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	b.server.SetKeepAlivesEnabled(false)

	b.mu.Lock()
	b.timer = time.AfterFunc(timeout, b.onTimeout)
	b.mu.Unlock()

	go func() { _ = b.server.Serve(listener) }()
	return b, nil
}

func (b *FillBridge) URL() string   { return "http://" + b.addr + "/consume" }
func (b *FillBridge) Addr() string  { return b.addr }
func (b *FillBridge) Nonce() string { return b.nonce }

func (b *FillBridge) ConsumedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.consumedCount
}

func (b *FillBridge) ErrorCode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.errCode
}

func (b *FillBridge) detachTimerLocked() *time.Timer {
	t := b.timer
	b.timer = nil
	return t
}

func (b *FillBridge) onTimeout() {
	b.mu.Lock()
	if !b.consumed && !b.closed {
		b.closed = true
		b.errCode = ErrCodeBridgeTimeout
		ClearBytes(b.secret)
		t := b.detachTimerLocked()
		b.mu.Unlock()
		if t != nil {
			t.Stop()
		}
		b.shutdownListener()
		return
	}
	b.mu.Unlock()
}

func (b *FillBridge) Close() {
	b.mu.Lock()
	b.closed = true
	ClearBytes(b.secret)
	t := b.detachTimerLocked()
	b.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	b.shutdownListener()
}

func (b *FillBridge) shutdownListener() {
	b.mu.Lock()
	t := b.detachTimerLocked()
	b.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	b.closeOnce.Do(func() {
		if b.listener != nil {
			_ = b.listener.Close()
		}
		if b.server != nil {
			_ = b.server.Close()
		}
	})
}

func (b *FillBridge) writeAndShutdown(w http.ResponseWriter, status int, body []byte) {
	b.mu.Lock()
	t := b.detachTimerLocked()
	b.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	if b.listener != nil {
		_ = b.listener.Close()
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if b.server != nil {
			_ = b.server.Shutdown(ctx)
		}
		b.shutdownListener()
	}()
}

func writeJSONError(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error_code":%q}`, code)
}

func (b *FillBridge) validateElementType(elType string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(elType))
	if trimmed == "" || len(trimmed) > 32 {
		return false
	}
	if trimmed == "password" {
		return true
	}
	if trimmed == "otp" && b.allowOTP {
		return true
	}
	return b.allowNonPassword
}

// marshalSecretJSONBytes encodes {"value":"..."} directly into a zeroizable []byte
// without converting the secret slice into an immutable Go string on the heap.
func marshalSecretJSONBytes(secret []byte) []byte {
	buf := bytes.NewBuffer(make([]byte, 0, len(secret)*6+16))
	buf.WriteString(`{"value":"`)
	for i := 0; i < len(secret); {
		if secret[i] < utf8.RuneSelf {
			c := secret[i]
			i++
			switch c {
			case '"', '\\':
				buf.WriteByte('\\')
				buf.WriteByte(c)
			case '\b':
				buf.WriteString(`\b`)
			case '\f':
				buf.WriteString(`\f`)
			case '\n':
				buf.WriteString(`\n`)
			case '\r':
				buf.WriteString(`\r`)
			case '\t':
				buf.WriteString(`\t`)
			default:
				if c < 0x20 || c == '<' || c == '>' || c == '&' {
					fmt.Fprintf(buf, `\u%04x`, c)
				} else {
					buf.WriteByte(c)
				}
			}
			continue
		}
		r, size := utf8.DecodeRune(secret[i:])
		if r == utf8.RuneError && size == 1 {
			buf.WriteString(`\ufffd`)
		} else if r == '\u2028' || r == '\u2029' {
			fmt.Fprintf(buf, `\u%04x`, r)
		} else {
			buf.Write(secret[i : i+size])
		}
		i += size
	}
	buf.WriteString(`"}`)
	return buf.Bytes()
}

func (b *FillBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	// Reject Host mismatch (DNS rebinding) and any Origin header (even empty, including preflight) first.
	if r.Host != b.addr || len(r.Header.Values("Origin")) > 0 {
		b.mu.Lock()
		if !b.consumed && !b.closed {
			b.closed = true
			b.errCode = ErrCodeBridgeRejected
			ClearBytes(b.secret)
		}
		b.mu.Unlock()
		b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_BRIDGE_REJECTED"}`))
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxConsumeBodyBytes))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	b.mu.Lock()
	if b.consumed || b.closed {
		code := b.errCode
		if code == "" {
			code = ErrCodeBridgeRejected
		}
		b.mu.Unlock()
		writeJSONError(w, http.StatusGone, code)
		return
	}
	providedNonce := r.Header.Get("X-EasyGet-Nonce")
	if len(providedNonce) != len(b.nonce) || subtle.ConstantTimeCompare([]byte(providedNonce), []byte(b.nonce)) != 1 {
		b.failedAuth++
		tripped := b.failedAuth >= maxFillBridgeFailures
		if tripped {
			b.closed = true
			b.errCode = ErrCodeBridgeRejected
			ClearBytes(b.secret)
		}
		b.mu.Unlock()
		if tripped {
			b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_BRIDGE_REJECTED"}`))
			return
		}
		writeJSONError(w, http.StatusForbidden, ErrCodeBridgeRejected)
		return
	}
	var req consumeRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		b.mu.Unlock()
		writeJSONError(w, http.StatusBadRequest, ErrCodeBridgeRejected)
		return
	}
	observed, err := ValidateFillOrigin(req.ObservedOrigin)
	if err != nil || observed != b.expectedOrigin {
		b.closed = true
		b.errCode = ErrCodeOriginMismatch
		ClearBytes(b.secret)
		b.mu.Unlock()
		b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_ORIGIN_MISMATCH"}`))
		return
	}
	// Enforce frame origin on both sides: must match when configured, must be empty otherwise.
	if b.expectedFrameOrigin != "" {
		observedFrame, frameErr := ValidateFillOrigin(req.ObservedFrameOrigin)
		if frameErr != nil || observedFrame != b.expectedFrameOrigin {
			b.closed = true
			b.errCode = ErrCodeOriginMismatch
			ClearBytes(b.secret)
			b.mu.Unlock()
			b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_ORIGIN_MISMATCH"}`))
			return
		}
	} else if strings.TrimSpace(req.ObservedFrameOrigin) != "" {
		b.closed = true
		b.errCode = ErrCodeOriginMismatch
		ClearBytes(b.secret)
		b.mu.Unlock()
		b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_ORIGIN_MISMATCH"}`))
		return
	}
	if req.MatchCount != 1 {
		b.closed = true
		b.errCode = ErrCodeBridgeRejected
		ClearBytes(b.secret)
		b.mu.Unlock()
		b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_BRIDGE_REJECTED"}`))
		return
	}
	if !b.validateElementType(req.ElementType) {
		b.closed = true
		b.errCode = ErrCodeNonPasswordTarget
		ClearBytes(b.secret)
		b.mu.Unlock()
		b.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_NON_PASSWORD_TARGET"}`))
		return
	}

	secretCopy := append([]byte(nil), b.secret...)
	ClearBytes(b.secret)
	b.consumed = true
	b.consumedCount++
	b.closed = true
	b.mu.Unlock()

	defer ClearBytes(secretCopy)
	payload := marshalSecretJSONBytes(secretCopy)
	defer ClearBytes(payload)
	b.writeAndShutdown(w, http.StatusOK, payload)
}

// WriteNonceFile writes the one-time nonce to a create-once private file (0600 / Windows private ACL).
func WriteNonceFile(dir, nonce string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = os.TempDir()
	}
	suffix, err := randomHex(8)
	if err != nil {
		return "", errors.New("无法创建 nonce 临时文件")
	}
	name := filepath.Join(dir, ".easyget-fill-nonce-"+suffix)
	if err := WriteProtectedFile(name, []byte(nonce), 0o600); err != nil {
		return "", errors.New("无法保护 nonce 临时文件")
	}
	return name, nil
}

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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

// FillTarget builds the approval target string displayed on the approver device.
func FillTarget(origin, frameOrigin string, allowNonPassword bool, allowOTP ...bool) string {
	target := "browser-fill:" + origin
	if strings.TrimSpace(frameOrigin) != "" {
		target += " [frame:" + strings.TrimSpace(frameOrigin) + "]"
	}
	if allowNonPassword {
		target += " (non-password)"
	} else if len(allowOTP) > 0 && allowOTP[0] {
		target += " (otp)"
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
	core *browserBridgeCore
	// mu aliases core.mu for package-internal zeroization tests.
	mu *sync.Mutex

	expectedOrigin      string
	expectedFrameOrigin string
	allowNonPassword    bool
	allowOTP            bool
	secret              []byte
	consumedCount       int
	consumedElementType string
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
	b := &FillBridge{
		expectedOrigin:      normOrigin,
		expectedFrameOrigin: normFrame,
		allowNonPassword:    policy.AllowNonPassword,
		allowOTP:            policy.AllowOTP,
		secret:              append([]byte(nil), secret...),
	}
	core, err := newBrowserBridgeCore("/consume", b, timeout, defaultFillBridgeTimeout, ErrCodeBridgeTimeout, b.clearSecret)
	if err != nil {
		ClearBytes(b.secret)
		return nil, err
	}
	b.core = core
	b.mu = &core.mu
	return b, nil
}

func (b *FillBridge) clearSecret() {
	ClearBytes(b.secret)
	b.secret = nil
}

func (b *FillBridge) URL() string   { return b.core.URL() }
func (b *FillBridge) Addr() string  { return b.core.addr }
func (b *FillBridge) Nonce() string { return b.core.Nonce() }

func (b *FillBridge) ConsumedCount() int {
	b.core.mu.Lock()
	defer b.core.mu.Unlock()
	return b.consumedCount
}

func (b *FillBridge) ConsumedElementType() string {
	b.core.mu.Lock()
	defer b.core.mu.Unlock()
	return b.consumedElementType
}

func (b *FillBridge) ErrorCode() string { return b.core.ErrorCode() }
func (b *FillBridge) Close()            { b.core.Close() }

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

func (b *FillBridge) rejectValidated(w http.ResponseWriter, status int, code string) {
	b.core.mu.Lock()
	b.core.closeForErrorLocked(code)
	b.core.mu.Unlock()
	b.core.writeAndShutdown(w, status, []byte(fmt.Sprintf(`{"error_code":%q}`, code)))
}

func (b *FillBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if !b.core.validateTransport(w, r) {
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxConsumeBodyBytes))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !b.core.checkNonce(w, r, maxFillBridgeFailures, ErrCodeBridgeRejected) {
		return
	}
	var req consumeRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, ErrCodeBridgeRejected)
		return
	}
	observed, err := ValidateFillOrigin(req.ObservedOrigin)
	if err != nil || observed != b.expectedOrigin {
		b.rejectValidated(w, http.StatusForbidden, ErrCodeOriginMismatch)
		return
	}
	// Enforce frame origin on both sides: must match when configured, must be empty otherwise.
	if b.expectedFrameOrigin != "" {
		observedFrame, frameErr := ValidateFillOrigin(req.ObservedFrameOrigin)
		if frameErr != nil || observedFrame != b.expectedFrameOrigin {
			b.rejectValidated(w, http.StatusForbidden, ErrCodeOriginMismatch)
			return
		}
	} else if strings.TrimSpace(req.ObservedFrameOrigin) != "" {
		b.rejectValidated(w, http.StatusForbidden, ErrCodeOriginMismatch)
		return
	}
	if req.MatchCount != 1 {
		b.rejectValidated(w, http.StatusForbidden, ErrCodeBridgeRejected)
		return
	}
	if !b.validateElementType(req.ElementType) {
		b.rejectValidated(w, http.StatusForbidden, ErrCodeNonPasswordTarget)
		return
	}

	b.core.mu.Lock()
	if b.core.consumed || b.core.closed {
		code := b.core.errCode
		if code == "" {
			code = ErrCodeBridgeRejected
		}
		b.core.mu.Unlock()
		writeJSONError(w, http.StatusGone, code)
		return
	}
	secretCopy := append([]byte(nil), b.secret...)
	ClearBytes(b.secret)
	b.secret = nil
	b.core.consumed = true
	b.consumedCount++
	b.consumedElementType = strings.ToLower(strings.TrimSpace(req.ElementType))
	b.core.closed = true
	b.core.mu.Unlock()

	defer ClearBytes(secretCopy)
	payload := marshalSecretJSONBytes(secretCopy)
	defer ClearBytes(payload)
	b.core.writeAndShutdown(w, http.StatusOK, payload)
}

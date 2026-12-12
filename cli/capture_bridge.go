package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const (
	CaptureModeSelector = "selector"

	ErrCodeCaptureRejected   = "ERR_CAPTURE_REJECTED"
	ErrCodeTargetNotReadable = "ERR_TARGET_NOT_READABLE"
	ErrCodeCaptureTooLarge   = "ERR_CAPTURE_TOO_LARGE"
	ErrCodeCaptureFailed     = "ERR_CAPTURE_FAILED"
	ErrCodeStoreFailed       = "ERR_STORE_FAILED"

	defaultCaptureBridgeTimeout = 15 * time.Second
	maxCaptureMetaBytes         = 4096
	maxCaptureAuthFailures      = 3
)

// CaptureMetadata is non-secret metadata sent in the capture metadata header.
type CaptureMetadata struct {
	ObservedOrigin string `json:"observed_origin"`
	Mode           string `json:"mode"`
	Filename       string `json:"filename,omitempty"`
	MatchCount     int    `json:"match_count"`
}

// CaptureBridge receives exactly one captured credential body over the shared
// single-use loopback transport. Plaintext stays in a zeroizable byte slice and
// is moved out exactly once with Take.
type CaptureBridge struct {
	core *browserBridgeCore

	expectedOrigin string
	mode           string
	data           []byte
	meta           CaptureMetadata
}

func NewCaptureBridge(expectedOrigin, mode string, timeout time.Duration) (*CaptureBridge, error) {
	normOrigin, err := ValidateFillOrigin(expectedOrigin)
	if err != nil {
		return nil, err
	}
	if mode != CaptureModeSelector {
		return nil, errors.New("capture mode must be selector")
	}
	b := &CaptureBridge{expectedOrigin: normOrigin, mode: mode}
	core, err := newBrowserBridgeCore("/capture", b, timeout, defaultCaptureBridgeTimeout, ErrCodeBridgeTimeout, b.clearData)
	if err != nil {
		return nil, err
	}
	b.core = core
	return b, nil
}

func (b *CaptureBridge) URL() string       { return b.core.URL() }
func (b *CaptureBridge) Nonce() string     { return b.core.Nonce() }
func (b *CaptureBridge) Consumed() bool    { return b.core.Consumed() }
func (b *CaptureBridge) ErrorCode() string { return b.core.ErrorCode() }
func (b *CaptureBridge) Close()            { b.core.Close() }

func (b *CaptureBridge) clearData() {
	if len(b.data) > 0 {
		ClearBytes(b.data)
	}
	b.data = nil
}

// Take moves the captured bytes out of the bridge without copying them.
func (b *CaptureBridge) Take() ([]byte, CaptureMetadata) {
	b.core.mu.Lock()
	defer b.core.mu.Unlock()
	data := b.data
	b.data = nil
	return data, b.meta
}

func strictMetadataString(fields map[string]json.RawMessage, key string, dst *string) error {
	raw, ok := fields[key]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' || json.Unmarshal(raw, dst) != nil {
		return errors.New("invalid metadata")
	}
	return nil
}

func decodeCaptureMetadata(raw string) (CaptureMetadata, error) {
	if len(raw) == 0 || len(raw) > maxCaptureMetaBytes {
		return CaptureMetadata{}, errors.New("missing or oversized metadata")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(decoded) > maxCaptureMetaBytes {
		return CaptureMetadata{}, errors.New("invalid metadata encoding")
	}
	fields, err := protocol.ParseStrictJSONObject(decoded, map[string]bool{
		"observed_origin": true, "mode": true, "filename": true, "match_count": true,
	})
	if err != nil {
		return CaptureMetadata{}, errors.New("invalid metadata")
	}
	var meta CaptureMetadata
	for key, dst := range map[string]*string{
		"observed_origin": &meta.ObservedOrigin, "mode": &meta.Mode, "filename": &meta.Filename,
	} {
		if err := strictMetadataString(fields, key, dst); err != nil {
			return CaptureMetadata{}, err
		}
	}
	countRaw, ok := fields["match_count"]
	if !ok || string(bytes.TrimSpace(countRaw)) != "1" {
		return CaptureMetadata{}, errors.New("invalid metadata")
	}
	meta.MatchCount = 1
	return meta, nil
}

func validCaptureBody(body []byte) bool {
	return len(body) > 0 && len(body) <= protocol.MaxPutPlaintextBytes && len(bytes.TrimSpace(body)) > 0 &&
		utf8.Valid(body) && bytes.IndexByte(body, 0) < 0
}

func (b *CaptureBridge) reject(w http.ResponseWriter, status int, code string) {
	b.core.mu.Lock()
	b.core.closeForErrorLocked(code)
	b.core.mu.Unlock()
	b.core.writeAndShutdown(w, status, []byte(fmt.Sprintf(`{"error_code":%q}`, code)))
}

func (b *CaptureBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if !b.core.validateTransport(w, r) {
		return
	}
	if !b.core.checkNonce(w, r, maxCaptureAuthFailures, ErrCodeCaptureRejected) {
		return
	}
	if r.ContentLength > protocol.MaxPutPlaintextBytes {
		b.reject(w, http.StatusRequestEntityTooLarge, ErrCodeCaptureTooLarge)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, protocol.MaxPutPlaintextBytes+1))
	if err != nil {
		ClearBytes(body)
		b.reject(w, http.StatusBadRequest, ErrCodeCaptureRejected)
		return
	}
	if len(body) > protocol.MaxPutPlaintextBytes {
		ClearBytes(body)
		b.reject(w, http.StatusRequestEntityTooLarge, ErrCodeCaptureTooLarge)
		return
	}

	meta, err := decodeCaptureMetadata(r.Header.Get("X-EasyGet-Capture-Meta"))
	if err != nil || meta.Mode != b.mode || meta.MatchCount != 1 {
		ClearBytes(body)
		b.reject(w, http.StatusForbidden, ErrCodeCaptureRejected)
		return
	}
	observed, err := ValidateFillOrigin(meta.ObservedOrigin)
	if err != nil || observed != b.expectedOrigin {
		ClearBytes(body)
		b.reject(w, http.StatusForbidden, ErrCodeOriginMismatch)
		return
	}
	if meta.Filename != "" && ValidateMountFilename(meta.Filename) != nil {
		ClearBytes(body)
		b.reject(w, http.StatusForbidden, ErrCodeCaptureRejected)
		return
	}
	if !validCaptureBody(body) {
		ClearBytes(body)
		b.reject(w, http.StatusForbidden, ErrCodeCaptureRejected)
		return
	}

	b.core.mu.Lock()
	if b.core.consumed || b.core.closed {
		code := b.core.errCode
		if code == "" {
			code = ErrCodeCaptureRejected
		}
		b.core.mu.Unlock()
		ClearBytes(body)
		writeJSONError(w, http.StatusGone, code)
		return
	}
	b.data = body
	b.meta = meta
	b.core.consumed = true
	b.core.closed = true
	b.core.mu.Unlock()
	b.core.writeAndShutdown(w, http.StatusOK, []byte(`{"status":"captured"}`))
}

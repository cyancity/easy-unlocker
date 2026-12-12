package cli

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"mime"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

//go:embed capture_extract.mjs
var captureExtractScript []byte

// CaptureSubmitter stores the captured plaintext through the existing end-to-end
// encrypted put flow. Capture itself never prints or logs the value.
type CaptureSubmitter func(ctx context.Context, input PutInput) (PutResult, error)

type CaptureOptions struct {
	Item, Purpose, Requester, Field   string
	Category                          string
	Aliases                           []string
	OnConflict, Filename, ContentType string
	ExpectIntakeFingerprint           string
	TTL                               int
	Origin, Mode, Selector            string
	SpaceID, PageLabel                string
	EgoServerName, EgoBinary          string
	BridgeTimeout                     time.Duration
	CommandRunner                     FillCommandRunner
	Submitter                         CaptureSubmitter
	onBridge                          func(*CaptureBridge)
}

// CaptureResult is the strict stdout whitelist returned by easyGet capture.
type CaptureResult struct {
	Status    string `json:"status"`
	Item      string `json:"item"`
	Mode      string `json:"mode"`
	Filename  string `json:"filename,omitempty"`
	Bytes     int    `json:"bytes"`
	Field     string `json:"field,omitempty"`
	Action    string `json:"action,omitempty"`
	VaultRev  int64  `json:"vault_rev,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

type captureError struct{ code string }

func (e captureError) Error() string { return e.code }

type captureInjectConfig struct {
	BridgeURL      string `json:"bridge_url"`
	NonceFile      string `json:"nonce_file"`
	ExpectedOrigin string `json:"expected_origin"`
	Mode           string `json:"mode"`
	Selector       string `json:"selector,omitempty"`
	Filename       string `json:"filename,omitempty"`
	SpaceID        string `json:"space_id"`
	PageLabel      string `json:"page_label"`
	TimeoutMS      int    `json:"timeout_ms"`
	MaxBytes       int    `json:"max_bytes"`
}

var allowedCaptureErrorCodes = map[string]bool{
	ErrCodeOriginMismatch:    true,
	ErrCodeTargetNotFound:    true,
	ErrCodeAmbiguousTarget:   true,
	ErrCodeSpaceUnavailable:  true,
	ErrCodeBridgeTimeout:     true,
	ErrCodeBridgeRejected:    true,
	ErrCodeCaptureRejected:   true,
	ErrCodeCaptureTooLarge:   true,
	ErrCodeCaptureFailed:     true,
	ErrCodeStoreFailed:       true,
	ErrCodeTargetNotReadable: true,
}

func captureAutoField(value []byte) string {
	if len(value) > 256 || bytes.IndexAny(value, "\r\n") >= 0 {
		return protocol.FieldNote
	}
	trimmed := bytes.TrimSpace(value)
	if (bytes.HasPrefix(trimmed, []byte("{")) || bytes.HasPrefix(trimmed, []byte("["))) && json.Valid(value) {
		return protocol.FieldNote
	}
	return protocol.FieldPassword
}

func validCaptureCategory(category string) bool {
	switch category {
	case "", protocol.PutCategoryLogin, protocol.PutCategoryTOTP, protocol.PutCategoryAPI,
		protocol.PutCategoryToken, protocol.PutCategoryDB, protocol.PutCategoryKey:
		return true
	}
	return false
}

func captureCategory(item, category string) string {
	category = strings.ToLower(strings.TrimSpace(category))
	if category != "" {
		return category
	}
	return string(dotenv.SuggestGroup(strings.ReplaceAll(item, "-", "_")))
}

func validateCaptureOptions(opts CaptureOptions) (string, error) {
	if strings.TrimSpace(opts.Item) == "" {
		return "", errors.New("缺少条目名")
	}
	if strings.TrimSpace(opts.Purpose) == "" {
		return "", errors.New("--for 是必需的")
	}
	if opts.TTL < 0 || opts.TTL > 3600 {
		return "", errors.New("--ttl 必须在 0 到 3600 秒之间（0 使用默认值）")
	}
	normOrigin, err := ValidateFillOrigin(opts.Origin)
	if err != nil {
		return "", err
	}
	if opts.Mode != CaptureModeSelector {
		return "", errors.New("--mode 必须是 selector")
	}
	if opts.Mode == CaptureModeSelector && strings.TrimSpace(opts.Selector) == "" {
		return "", errors.New("selector 模式需要 --selector")
	}
	if strings.TrimSpace(opts.SpaceID) == "" {
		return "", errors.New("--space-id 是必需的")
	}
	if opts.Filename != "" && ValidateMountFilename(opts.Filename) != nil {
		return "", errors.New("--filename 必须是可移植的文件 basename")
	}
	field := strings.ToLower(strings.TrimSpace(opts.Field))
	if field != "" && field != "auto" && field != protocol.FieldPassword && field != protocol.FieldNote {
		return "", errors.New("--field 必须是 auto、password 或 note")
	}
	if !validCaptureCategory(strings.ToLower(strings.TrimSpace(opts.Category))) {
		return "", errors.New("--category 必须是 login、totp、api、token、db 或 key")
	}
	onConflict := strings.ToLower(strings.TrimSpace(opts.OnConflict))
	if onConflict == "" {
		onConflict = protocol.PutConflictFail
	}
	if onConflict != protocol.PutConflictFail && onConflict != protocol.PutConflictSkip && onConflict != protocol.PutConflictOverwrite {
		return "", errors.New("--on-conflict 必须是 fail、skip 或 overwrite")
	}
	if opts.Submitter == nil {
		return "", errors.New("capture submitter is required")
	}
	category := captureCategory(opts.Item, opts.Category)
	shape := protocol.PutPayload{
		Item: strings.TrimSpace(opts.Item), Aliases: append([]string(nil), opts.Aliases...), Category: category,
		Field: protocol.FieldPassword, Value: "x", Filename: strings.TrimSpace(opts.Filename),
		ContentType: strings.TrimSpace(opts.ContentType), OnConflict: onConflict,
		Origin: "browser-capture:" + normOrigin,
	}
	encoded, err := protocol.EncodePutPayload(shape)
	ClearBytes(encoded)
	if err != nil {
		return "", errors.New("capture metadata does not fit the put protocol")
	}
	return normOrigin, nil
}

// Capture extracts exactly one browser-held credential, uploads it to the
// single-use loopback bridge, validates its origin and shape, and submits it
// through PutInput without exposing plaintext to stdout, stderr, argv, or logs.
func Capture(ctx context.Context, opts CaptureOptions) (CaptureResult, error) {
	normOrigin, err := validateCaptureOptions(opts)
	if err != nil {
		return CaptureResult{}, err
	}
	result := CaptureResult{Status: "error", Item: strings.TrimSpace(opts.Item), Mode: opts.Mode, Filename: opts.Filename}
	failWith := func(code string) (CaptureResult, error) {
		if !allowedCaptureErrorCodes[code] {
			code = ErrCodeCaptureFailed
		}
		result.ErrorCode = code
		return result, captureError{code: code}
	}

	timeout := opts.BridgeTimeout
	if timeout <= 0 {
		timeout = defaultCaptureBridgeTimeout
	}
	bridge, err := NewCaptureBridge(normOrigin, opts.Mode, timeout)
	if err != nil {
		return failWith(ErrCodeCaptureFailed)
	}
	if opts.onBridge != nil {
		opts.onBridge(bridge)
	}
	defer bridge.Close()

	workDir, err := os.MkdirTemp("", "easyget-capture-*")
	if err != nil {
		return failWith(ErrCodeCaptureFailed)
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	if runtime.GOOS != "windows" {
		_ = os.Chmod(workDir, 0o700)
	}
	noncePath, err := WriteNonceFile(workDir, bridge.Nonce())
	if err != nil {
		return failWith(ErrCodeCaptureFailed)
	}
	defer func() { _ = os.Remove(noncePath) }()

	pageLabel := strings.TrimSpace(opts.PageLabel)
	if pageLabel == "" {
		pageLabel = "p1"
	}
	cfgBytes, err := json.Marshal(captureInjectConfig{
		BridgeURL: bridge.URL(), NonceFile: noncePath, ExpectedOrigin: normOrigin,
		Mode: opts.Mode, Selector: strings.TrimSpace(opts.Selector),
		Filename: strings.TrimSpace(opts.Filename),
		SpaceID:  strings.TrimSpace(opts.SpaceID), PageLabel: pageLabel,
		TimeoutMS: int(timeout / time.Millisecond), MaxBytes: protocol.MaxPutPlaintextBytes,
	})
	if err != nil {
		return failWith(ErrCodeCaptureFailed)
	}
	scriptPath, err := writeBrowserScriptBundle(workDir, "capture.mjs", captureExtractScript, cfgBytes)
	if err != nil {
		return failWith(ErrCodeCaptureFailed)
	}

	stdout, stderr, runErr := runBrowserScript(ctx, timeout, opts.EgoServerName, opts.EgoBinary, scriptPath, opts.CommandRunner)
	defer ClearBytes(stdout)
	defer ClearBytes(stderr)
	parsed, hasParsed := parseBrowserOutput(stdout, "captured")
	if !hasParsed {
		parsed, hasParsed = parseBrowserOutput(stderr, "captured")
	}
	if runErr != nil || !hasParsed || parsed.Status != "captured" || !bridge.Consumed() {
		code := bridge.ErrorCode()
		if !allowedCaptureErrorCodes[code] && hasParsed {
			code = parsed.ErrorCode
		}
		return failWith(code)
	}

	plaintext, meta := bridge.Take()
	defer ClearBytes(plaintext)
	if !validCaptureBody(plaintext) || meta.MatchCount != 1 || meta.ObservedOrigin == "" {
		return failWith(ErrCodeCaptureRejected)
	}
	observed, obsErr := ValidateFillOrigin(meta.ObservedOrigin)
	if obsErr != nil || observed != normOrigin || meta.Mode != opts.Mode {
		return failWith(ErrCodeOriginMismatch)
	}
	filename := meta.Filename
	if filename == "" {
		filename = strings.TrimSpace(opts.Filename)
	}
	if filename != "" && ValidateMountFilename(filename) != nil {
		return failWith(ErrCodeCaptureRejected)
	}
	contentType := strings.TrimSpace(opts.ContentType)
	if contentType == "" && filename != "" {
		contentType = mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	}
	field := strings.ToLower(strings.TrimSpace(opts.Field))
	if field == "" || field == "auto" {
		field = captureAutoField(plaintext)
	}
	putResult, err := opts.Submitter(ctx, PutInput{
		Item: strings.TrimSpace(opts.Item), Aliases: append([]string(nil), opts.Aliases...),
		Category: captureCategory(opts.Item, opts.Category), Field: field, Value: string(plaintext),
		Filename: filename, ContentType: contentType,
		OnConflict: strings.ToLower(strings.TrimSpace(opts.OnConflict)), Origin: "browser-capture:" + normOrigin,
		Purpose: strings.TrimSpace(opts.Purpose), Requester: strings.TrimSpace(opts.Requester), TTL: opts.TTL,
		ExpectIntakeFingerprint: strings.TrimSpace(opts.ExpectIntakeFingerprint),
	})
	result.Filename = filename
	result.Bytes = len(plaintext)
	result.Field = field
	if err != nil {
		return failWith(ErrCodeStoreFailed)
	}
	result.Status = "stored"
	if putResult.Action == protocol.PutActionSkipped {
		result.Status = "skipped"
	}
	result.Action = putResult.Action
	result.VaultRev = putResult.VaultRev
	result.ErrorCode = ""
	return result, nil
}

package cli

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

//go:embed fill_inject.mjs
var fillInjectScript []byte

const maxSubprocessCaptureBytes = 64 << 10

// SecretFetcher obtains plaintext for a protocol.Request (extension point for Batch 2 leases).
type SecretFetcher func(ctx context.Context, req protocol.Request) ([]byte, error)

// FillCommandRunner runs the browser injector process; nil uses default ego-browser execution.
type FillCommandRunner func(ctx context.Context, bin string, args []string) (stdout, stderr []byte, err error)

type FillOptions struct {
	Item, Purpose, Requester, Field    string
	TTL                                int
	Origin, FrameOrigin, Selector      string
	SubmitSelector, SpaceID, PageLabel string
	EgoServerName, EgoBinary           string
	AllowNonPassword, AllowOTP         bool
	BridgeTimeout                      time.Duration
	CommandRunner                      FillCommandRunner
	onBridge                           func(*FillBridge)
}

// FillResult is the strict stdout whitelist returned by easyGet fill.
type FillResult struct {
	Status           string `json:"status"`
	Origin           string `json:"origin"`
	Selector         string `json:"selector"`
	Submitted        bool   `json:"submitted"`
	ErrorCode        string `json:"error_code,omitempty"`
	RedactionWarning bool   `json:"redaction_warning"`
}

type fillInjectConfig struct {
	BridgeURL        string `json:"bridge_url"`
	NonceFile        string `json:"nonce_file"`
	ExpectedOrigin   string `json:"expected_origin"`
	FrameOrigin      string `json:"frame_origin,omitempty"`
	Selector         string `json:"selector"`
	SubmitSelector   string `json:"submit_selector,omitempty"`
	SpaceID          string `json:"space_id"`
	PageLabel        string `json:"page_label"`
	AllowNonPassword bool   `json:"allow_non_password"`
	AllowOTP         bool   `json:"allow_otp"`
}

type fillError struct{ code string }

func (e fillError) Error() string { return e.code }

// Fill validates parameters, obtains the secret via fetcher, opens a single-use loopback
// bridge after approval, invokes the embedded injector via ego-browser, and returns a
// strictly allow-listed result without leaking raw subprocess output.
func Fill(ctx context.Context, opts FillOptions, fetcher SecretFetcher) (FillResult, error) {
	if strings.TrimSpace(opts.Item) == "" {
		return FillResult{}, errors.New("缺少条目名")
	}
	if strings.TrimSpace(opts.Purpose) == "" {
		return FillResult{}, errors.New("--for 是必需的")
	}
	normOrigin, err := ValidateFillOrigin(opts.Origin)
	if err != nil {
		return FillResult{}, err
	}
	var normFrameOrigin string
	if strings.TrimSpace(opts.FrameOrigin) != "" {
		normFrameOrigin, err = ValidateFillOrigin(opts.FrameOrigin)
		if err != nil {
			return FillResult{}, fmt.Errorf("--frame-origin 无效：%w", err)
		}
	}
	selector := strings.TrimSpace(opts.Selector)
	if selector == "" {
		return FillResult{}, errors.New("--selector 是必需的")
	}
	if strings.TrimSpace(opts.SpaceID) == "" {
		return FillResult{}, errors.New("--space-id 是必需的")
	}
	if fetcher == nil {
		return FillResult{}, errors.New("secret fetcher is required")
	}

	req := protocol.Request{
		Item:      strings.TrimSpace(opts.Item),
		Mode:      protocol.ModeWrite,
		Purpose:   strings.TrimSpace(opts.Purpose),
		TTL:       opts.TTL,
		Target:    FillTarget(normOrigin, normFrameOrigin, opts.AllowNonPassword, opts.AllowOTP),
		Requester: opts.Requester,
		Delivery:  protocol.DeliveryEphemeral,
		Field:     opts.Field,
	}
	secret, err := fetcher(ctx, req)
	if err != nil {
		return FillResult{}, err
	}
	defer ClearBytes(secret)

	postApprovalFail := func() (FillResult, error) {
		return FillResult{
			Status:    "error",
			Origin:    normOrigin,
			Selector:  selector,
			ErrorCode: ErrCodeFillFailed,
		}, fillError{code: ErrCodeFillFailed}
	}

	timeout := opts.BridgeTimeout
	if timeout <= 0 {
		timeout = defaultFillBridgeTimeout
	}
	bridge, err := NewFillBridgeWithPolicy(FillBridgePolicy{
		ExpectedOrigin:      normOrigin,
		ExpectedFrameOrigin: normFrameOrigin,
		AllowNonPassword:    opts.AllowNonPassword,
		AllowOTP:            opts.AllowOTP,
	}, secret, timeout)
	if err != nil {
		return postApprovalFail()
	}
	if opts.onBridge != nil {
		opts.onBridge(bridge)
	}
	defer bridge.Close()

	workDir, err := os.MkdirTemp("", "easyget-fill-*")
	if err != nil {
		return postApprovalFail()
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	if runtime.GOOS != "windows" {
		_ = os.Chmod(workDir, 0o700)
	}

	noncePath, err := WriteNonceFile(workDir, bridge.Nonce())
	if err != nil {
		return postApprovalFail()
	}
	defer func() { _ = os.Remove(noncePath) }()

	pageLabel := strings.TrimSpace(opts.PageLabel)
	if pageLabel == "" {
		pageLabel = "p1"
	}
	cfgBytes, err := json.Marshal(fillInjectConfig{
		BridgeURL:        bridge.URL(),
		NonceFile:        noncePath,
		ExpectedOrigin:   normOrigin,
		FrameOrigin:      normFrameOrigin,
		Selector:         selector,
		SubmitSelector:   strings.TrimSpace(opts.SubmitSelector),
		SpaceID:          strings.TrimSpace(opts.SpaceID),
		PageLabel:        pageLabel,
		AllowNonPassword: opts.AllowNonPassword,
		AllowOTP:         opts.AllowOTP,
	})
	if err != nil {
		return postApprovalFail()
	}
	if err := WriteProtectedFile(filepath.Join(workDir, "config.json"), cfgBytes, 0o600); err != nil {
		return postApprovalFail()
	}
	scriptPath := filepath.Join(workDir, "inject.mjs")
	if err := WriteProtectedFile(scriptPath, fillInjectScript, 0o600); err != nil {
		return postApprovalFail()
	}

	bin := strings.TrimSpace(opts.EgoBinary)
	if bin == "" {
		bin = "ego-browser"
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	runner := opts.CommandRunner
	if runner == nil {
		runner = defaultFillCommandRunner
	}
	stdout, stderr, runErr := runner(runCtx, bin, buildEgoNodeArgs(opts.EgoServerName, scriptPath))
	defer ClearBytes(stdout)
	defer ClearBytes(stderr)

	parsed, hasParsed := parseInjectorOutput(stdout)
	if !hasParsed {
		// Windows ego-browser routes cliLog/stdout to stderr; parse strictly via allow-listed JSON only.
		parsed, hasParsed = parseInjectorOutput(stderr)
	}
	confirmedFilled := runErr == nil && hasParsed && parsed.Status == "filled" && bridge.ConsumedCount() == 1
	confirmedSubmitted := confirmedFilled && parsed.Submitted
	consumedNonPassword := opts.AllowNonPassword || (bridge.ConsumedCount() > 0 && bridge.ConsumedElementType() != "password")
	redactionWarning := consumedNonPassword && bridge.ConsumedCount() > 0 && !confirmedSubmitted
	if hasParsed && parsed.RedactionWarning {
		redactionWarning = true
	}
	if confirmedFilled {
		return FillResult{
			Status:           "filled",
			Origin:           normOrigin,
			Selector:         selector,
			Submitted:        parsed.Submitted,
			RedactionWarning: redactionWarning,
		}, nil
	}
	errCode := selectSafeFillErrorCode(bridge.ErrorCode(), parsed.ErrorCode, hasParsed)
	return FillResult{
		Status:           "error",
		Origin:           normOrigin,
		Selector:         selector,
		ErrorCode:        errCode,
		RedactionWarning: redactionWarning,
	}, fillError{code: errCode}
}

func selectSafeFillErrorCode(bridgeCode, childCode string, hasChild bool) string {
	if allowedFillErrorCodes[bridgeCode] {
		return bridgeCode
	}
	if hasChild && allowedFillErrorCodes[childCode] {
		return childCode
	}
	return ErrCodeFillFailed
}

type injectorRawOutput struct {
	Status           string `json:"status"`
	Submitted        bool   `json:"submitted"`
	ErrorCode        string `json:"error_code"`
	RedactionWarning bool   `json:"redaction_warning"`
}

func parseInjectorOutput(raw []byte) (injectorRawOutput, bool) {
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var out injectorRawOutput
		if err := json.Unmarshal(line, &out); err == nil && (out.Status == "filled" || out.Status == "error") {
			return out, true
		}
	}
	return injectorRawOutput{}, false
}

func buildEgoNodeArgs(serverName, scriptPath string) []string {
	var args []string
	if name := strings.TrimSpace(serverName); name != "" {
		args = append(args, "--ego-server-name="+name)
	}
	abs, err := filepath.Abs(scriptPath)
	if err == nil {
		scriptPath = abs
	}
	slashed := filepath.ToSlash(scriptPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	urlLit, _ := json.Marshal((&url.URL{Scheme: "file", Path: slashed}).String())
	return append(args, "nodejs", "-e", "await import("+string(urlLit)+")")
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if remain := l.max - l.buf.Len(); remain > 0 {
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = l.buf.Write(p)
	}
	return len(p), nil
}

func defaultFillCommandRunner(ctx context.Context, bin string, args []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	configureFillCmd(cmd)
	stdout := &limitedBuffer{max: maxSubprocessCaptureBytes}
	stderr := &limitedBuffer{max: maxSubprocessCaptureBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

func WriteFillResult(w io.Writer, res FillResult) error {
	encoded, err := json.Marshal(res)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(encoded))
	return err
}

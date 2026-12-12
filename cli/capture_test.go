package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func postCaptureForTest(t *testing.T, bridge *CaptureBridge, meta CaptureMetadata, body []byte) *http.Response {
	t.Helper()
	encodedMeta := base64.RawURLEncoding.EncodeToString(mustJSONForTest(t, meta))
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	req.Header.Set("X-EasyGet-Capture-Meta", encodedMeta)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func mustJSONForTest(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestCaptureBridgeAcceptsOneValidCaptureAndCloses(t *testing.T) {
	bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	const sentinel = "CAPTURE_SENTINEL_SECRET"
	resp := postCaptureForTest(t, bridge, CaptureMetadata{
		ObservedOrigin: "https://example.com",
		Mode:           CaptureModeSelector,
		Filename:       "token.txt",
		MatchCount:     1,
	}, []byte(sentinel))
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid capture status=%d body=%s", resp.StatusCode, body)
	}
	if !bridge.Consumed() {
		t.Fatal("bridge did not record consumed capture")
	}
	data, meta := bridge.Take()
	if string(data) != sentinel || meta.Filename != "token.txt" || meta.MatchCount != 1 {
		t.Fatalf("unexpected capture data/meta: len=%d meta=%+v", len(data), meta)
	}
	ClearBytes(data)

	req, err := http.NewRequest(http.MethodPost, bridge.URL(), bytes.NewReader([]byte("second")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := http.DefaultClient.Do(req); err == nil {
		t.Fatal("second capture unexpectedly connected after single-use shutdown")
	}
}

func TestCaptureBridgeRejectsOriginMismatchAndOversizedBody(t *testing.T) {
	bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	resp := postCaptureForTest(t, bridge, CaptureMetadata{
		ObservedOrigin: "https://evil.example.com",
		Mode:           CaptureModeSelector,
		MatchCount:     1,
	}, []byte("x"))
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || bridge.ErrorCode() != ErrCodeOriginMismatch {
		t.Fatalf("origin mismatch status=%d err=%q", resp.StatusCode, bridge.ErrorCode())
	}

	bridge, err = NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	resp = postCaptureForTest(t, bridge, CaptureMetadata{
		ObservedOrigin: "https://example.com",
		Mode:           CaptureModeSelector,
		MatchCount:     1,
	}, bytes.Repeat([]byte("x"), protocol.MaxPutPlaintextBytes+1))
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || bridge.ErrorCode() != ErrCodeCaptureTooLarge {
		t.Fatalf("oversize status=%d err=%q", resp.StatusCode, bridge.ErrorCode())
	}
}

func TestCaptureBridgeTimeoutClosesWithoutCapture(t *testing.T) {
	bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && bridge.ErrorCode() != ErrCodeBridgeTimeout {
		time.Sleep(10 * time.Millisecond)
	}
	if bridge.ErrorCode() != ErrCodeBridgeTimeout {
		t.Fatalf("error code = %q, want %q", bridge.ErrorCode(), ErrCodeBridgeTimeout)
	}
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), bytes.NewReader([]byte("x")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatal("timed-out capture bridge accepted body")
		}
	}
	if bridge.Consumed() {
		t.Fatal("timed-out capture bridge became consumed")
	}
}

func TestCaptureBridgeTakeMovesOwnershipExactlyOnce(t *testing.T) {
	bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	resp := postCaptureForTest(t, bridge, CaptureMetadata{ObservedOrigin: "https://example.com", Mode: CaptureModeSelector, MatchCount: 1}, []byte("owned"))
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("capture status=%d", resp.StatusCode)
	}
	first, meta := bridge.Take()
	second, _ := bridge.Take()
	if string(first) != "owned" || len(second) != 0 || meta.MatchCount != 1 {
		t.Fatalf("Take did not move ownership exactly once")
	}
	ClearBytes(first)
}

func TestCaptureEndToEndUsesBridgeAndSubmitsMetadataOnly(t *testing.T) {
	const sentinel = "CAPTURE_SENTINEL_SECRET_E2E"
	var bridge *CaptureBridge
	runner := func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		if bridge == nil {
			return nil, nil, errors.New("bridge missing")
		}
		resp := postCaptureForTest(t, bridge, CaptureMetadata{
			ObservedOrigin: "https://example.com",
			Mode:           CaptureModeSelector,
			Filename:       "token.txt",
			MatchCount:     1,
		}, []byte(sentinel))
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, nil, errors.New("capture upload rejected")
		}
		return []byte(`{"status":"captured"}`), nil, nil
	}
	var submitted PutInput
	submitter := func(_ context.Context, input PutInput) (PutResult, error) {
		submitted = input
		return PutResult{Action: protocol.PutActionAdded, VaultRev: 7}, nil
	}
	result, err := Capture(context.Background(), CaptureOptions{
		Item:          "OPENAI_API_KEY",
		Purpose:       "store token",
		Requester:     "agent@test",
		Origin:        "https://example.com",
		Mode:          CaptureModeSelector,
		Selector:      "#token",
		SpaceID:       "space-1",
		Field:         protocol.FieldPassword,
		OnConflict:    protocol.PutConflictFail,
		ContentType:   "text/plain",
		Submitter:     submitter,
		CommandRunner: runner,
		onBridge: func(b *CaptureBridge) {
			bridge = b
		},
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if result.Status != "stored" || result.Bytes != len(sentinel) || result.Filename != "token.txt" || result.VaultRev != 7 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if submitted.Value != sentinel || submitted.Origin != "browser-capture:https://example.com" || submitted.Filename != "token.txt" {
		t.Fatalf("unexpected submitted input metadata/value len=%d", len(submitted.Value))
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), sentinel) {
		t.Fatalf("result leaked sentinel: %s", encoded)
	}
}

func TestCaptureNeverEchoesSubprocessOutput(t *testing.T) {
	const sentinel = "CAPTURE_SENTINEL_CHILD_OUTPUT"
	runner := func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return []byte("stdout " + sentinel), []byte("stderr " + sentinel), errors.New("boom " + sentinel)
	}
	_, err := Capture(context.Background(), CaptureOptions{
		Item:          "OPENAI_API_KEY",
		Purpose:       "store token",
		Origin:        "https://example.com",
		Mode:          CaptureModeSelector,
		Selector:      "#token",
		SpaceID:       "space-1",
		Submitter:     func(context.Context, PutInput) (PutResult, error) { return PutResult{}, nil },
		CommandRunner: runner,
	})
	if err == nil {
		t.Fatal("failing child accepted")
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("capture error echoed subprocess output: %v", err)
	}
}

func postRawCaptureMetaForTest(t *testing.T, bridge *CaptureBridge, metaJSON string, body []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	req.Header.Set("X-EasyGet-Capture-Meta", base64.RawURLEncoding.EncodeToString([]byte(metaJSON)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestCaptureBridgeRejectsNonStrictMetadata(t *testing.T) {
	for name, metaJSON := range map[string]string{
		"unknown field": `{"observed_origin":"https://example.com","mode":"selector","match_count":1,"unexpected":"x"}`,
		"case folded":   `{"OBSERVED_ORIGIN":"https://example.com","mode":"selector","match_count":1}`,
		"trailing json": `{"observed_origin":"https://example.com","mode":"selector","match_count":1} {}`,
		"float count":   `{"observed_origin":"https://example.com","mode":"selector","match_count":1.0}`,
		"null filename": `{"observed_origin":"https://example.com","mode":"selector","filename":null,"match_count":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer bridge.Close()
			resp := postRawCaptureMetaForTest(t, bridge, metaJSON, []byte("x"))
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || bridge.Consumed() || bridge.ErrorCode() != ErrCodeCaptureRejected {
				t.Fatalf("status=%d consumed=%v err=%q, want strict rejection", resp.StatusCode, bridge.Consumed(), bridge.ErrorCode())
			}
		})
	}
}

func TestCaptureBridgeRejectsBadBodies(t *testing.T) {
	for name, body := range map[string][]byte{
		"empty":        {},
		"whitespace":   []byte(" \r\n\t"),
		"nul":          []byte{'x', 0, 'y'},
		"invalid utf8": {0xff, 0xfe},
	} {
		t.Run(name, func(t *testing.T) {
			bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer bridge.Close()
			resp := postCaptureForTest(t, bridge, CaptureMetadata{ObservedOrigin: "https://example.com", Mode: CaptureModeSelector, MatchCount: 1}, body)
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || bridge.Consumed() || bridge.ErrorCode() != ErrCodeCaptureRejected {
				t.Fatalf("status=%d consumed=%v err=%q, want body rejection", resp.StatusCode, bridge.Consumed(), bridge.ErrorCode())
			}
		})
	}
}

func TestCaptureBridgeRejectsBrowserHeadersAndBadNonce(t *testing.T) {
	bridge, err := NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), bytes.NewReader([]byte("x")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || bridge.ErrorCode() != ErrCodeBridgeRejected {
		t.Fatalf("Origin header status=%d err=%q", resp.StatusCode, bridge.ErrorCode())
	}

	bridge, err = NewCaptureBridge("https://example.com", CaptureModeSelector, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	for i := 0; i < maxCaptureAuthFailures; i++ {
		req, err := http.NewRequest(http.MethodPost, bridge.URL(), bytes.NewReader([]byte("x")))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-EasyGet-Nonce", strings.Repeat("0", len(bridge.Nonce())))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("bad nonce attempt %d status=%d", i+1, resp.StatusCode)
		}
	}
	if bridge.ErrorCode() != ErrCodeCaptureRejected {
		t.Fatalf("nonce circuit breaker err=%q", bridge.ErrorCode())
	}
}

func TestCaptureRejectsInvalidPutMetadataBeforeBrowser(t *testing.T) {
	for name, mutate := range map[string]func(*CaptureOptions){
		"control item": func(o *CaptureOptions) { o.Item = "bad\nitem" },
		"long origin": func(o *CaptureOptions) {
			o.Origin = "https://" + strings.Repeat("a", 120) + ".example.com"
		},
		"bad content type": func(o *CaptureOptions) { o.ContentType = "text/plain\ninjected" },
	} {
		t.Run(name, func(t *testing.T) {
			runnerCalled := false
			opts := CaptureOptions{
				Item: "CAPTURE_ITEM", Purpose: "store token", Origin: "https://example.com",
				Mode: CaptureModeSelector, Selector: "#token", SpaceID: "space-1",
				Submitter: func(context.Context, PutInput) (PutResult, error) { return PutResult{}, nil },
				CommandRunner: func(context.Context, string, []string) ([]byte, []byte, error) {
					runnerCalled = true
					return nil, nil, nil
				},
			}
			mutate(&opts)
			if _, err := Capture(context.Background(), opts); err == nil {
				t.Fatal("invalid put metadata accepted")
			} else if strings.Contains(err.Error(), "bad\nitem") || strings.Contains(err.Error(), "injected") {
				t.Fatalf("validation error echoes control input: %q", err.Error())
			}
			if runnerCalled {
				t.Fatal("browser runner reached before metadata validation")
			}
		})
	}
}

func TestCaptureSubmitsThroughEncryptedPut(t *testing.T) {
	rig := newPutTestRig(t)
	const sentinel = "CAPTURE_PUT_SENTINEL_SECRET"
	var bridge *CaptureBridge
	runner := func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		if bridge == nil {
			return nil, nil, errors.New("bridge missing")
		}
		resp := postCaptureForTest(t, bridge, CaptureMetadata{
			ObservedOrigin: "https://example.com", Mode: CaptureModeSelector, Filename: "token.txt", MatchCount: 1,
		}, []byte(sentinel))
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, nil, errors.New("capture upload rejected")
		}
		return []byte(`{"status":"captured"}`), nil, nil
	}
	type outcome struct {
		result CaptureResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := Capture(context.Background(), CaptureOptions{
			Item: "CAPTURED_TOKEN", Purpose: "browser capture test", Requester: "agent@test", TTL: 30,
			Origin: "https://example.com", Mode: CaptureModeSelector, Selector: "#token", SpaceID: "space-1",
			Aliases: []string{"captured-alias"}, Filename: "token.txt", ContentType: "text/plain",
			Submitter: func(ctx context.Context, input PutInput) (PutResult, error) {
				return SubmitPut(ctx, rig.settings, rig.configPath, input)
			},
			CommandRunner: runner,
			onBridge:      func(b *CaptureBridge) { bridge = b },
		})
		done <- outcome{result, err}
	}()

	view := waitPutTestPending(t, rig.server.URL)
	if strings.Contains(view.PutPayload, sentinel) {
		t.Fatal("broker-visible put payload contains capture sentinel")
	}
	payload := approvePutTestPending(t, rig, view, protocol.PutActionAdded, 11, 0)
	if payload.Value != sentinel || payload.Origin != "browser-capture:https://example.com" || payload.Filename != "token.txt" ||
		payload.Category != protocol.PutCategoryToken || len(payload.Aliases) != 1 || payload.Aliases[0] != "captured-alias" {
		t.Fatalf("approval-side capture payload mismatch: %+v", payload)
	}
	out := <-done
	if out.err != nil {
		t.Fatalf("Capture through real put: %v", out.err)
	}
	if out.result.Status != "stored" || out.result.Action != protocol.PutActionAdded || out.result.VaultRev != 11 || out.result.Bytes != len(sentinel) {
		t.Fatalf("unexpected capture result: %+v", out.result)
	}
}

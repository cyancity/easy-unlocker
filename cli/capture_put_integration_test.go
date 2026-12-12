package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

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

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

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

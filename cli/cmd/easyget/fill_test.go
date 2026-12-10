package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/broker"
	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func captureStderr(t *testing.T) func() string {
	t.Helper()
	original := os.Stderr
	file, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = file
	t.Cleanup(func() {
		os.Stderr = original
		_ = file.Close()
	})
	return func() string {
		material, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(material)
	}
}

func TestFillHelpListsFlags(t *testing.T) {
	stdout := captureStdout(t)
	if err := run([]string{"fill", "--help"}); err != nil {
		t.Fatalf("easyGet fill --help returned error: %v", err)
	}
	out := stdout()
	for _, flagName := range []string{
		"--origin",
		"--selector",
		"--for",
		"--space-id",
		"--page",
		"--submit",
		"--frame-origin",
		"--ego-server-name",
		"--allow-non-password",
		"--allow-otp",
	} {
		if !strings.Contains(out, flagName) {
			t.Fatalf("fill --help missing %s:\n%s", flagName, out)
		}
	}
}

func TestFillRejectsInvalidOriginBeforeBrokerRequest(t *testing.T) {
	httpServer, notifications := listBroker(t)
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	cases := [][]string{
		{"--selector", "#pass", "--space-id", "7", "--for", "missing origin"},
		{"--origin", "https://*.example.com", "--selector", "#pass", "--space-id", "7", "--for", "wildcard origin"},
		{"--origin", "http://example.com", "--selector", "#pass", "--space-id", "7", "--for", "plain http non-loopback"},
		{"--origin", "https://example.com/login", "--selector", "#pass", "--space-id", "7", "--for", "path not allowed"},
		{"--origin", "https://example.com", "--selector", "#pass", "--for", "missing space-id"},
	}
	for _, args := range cases {
		if err := runFillWithRunner(settings, "demo-pass", args, nil); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
	select {
	case <-notifications:
		t.Fatal("invalid --origin must not trigger a broker approval request")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestFillRequestTargetAndSentinelRedaction(t *testing.T) {
	const sentinel = "SENTINEL_SECRET_9f8a7b"
	httpServer, notifications := listBroker(t)
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	stdout := captureStdout(t)
	stderr := captureStderr(t)

	runner := func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return []byte("leaked " + sentinel), []byte("err " + sentinel), errors.New("boom " + sentinel)
	}

	done := make(chan error, 1)
	go func() {
		done <- runFillWithRunner(settings, "demo-pass", []string{
			"--origin", "https://example.com",
			"--frame-origin", "https://frame.example.com",
			"--selector", "#pass",
			"--space-id", "7",
			"--for", "console login",
			"--ttl", "10",
		}, runner)
	}()

	var notification broker.Notification
	select {
	case notification = <-notifications:
	case <-time.After(10 * time.Second):
		t.Fatal("broker did not emit approval notification")
	}
	view := pendingViewFor(t, httpServer.URL, notification.RequestID)
	if view.Target != "browser-fill:https://example.com [frame:https://frame.example.com]" {
		t.Fatalf("pending Target = %q, want browser-fill:https://example.com [frame:https://frame.example.com]", view.Target)
	}
	if view.Delivery != protocol.DeliveryEphemeral {
		t.Fatalf("pending Delivery = %q, want ephemeral", view.Delivery)
	}

	approveWith(t, httpServer.URL, view.RequestID, notification.ApproveSig,
		sealAsPhone(t, view.SealPublicKey, view.RequestID, sentinel))

	err := <-done
	if err == nil {
		t.Fatal("expected fill error from failing subprocess")
	}
	outText := stdout()
	errText := stderr()
	if strings.Contains(outText, sentinel) {
		t.Fatalf("CLI stdout leaked sentinel: %s", outText)
	}
	if strings.Contains(errText, sentinel) || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("CLI stderr/error leaked sentinel")
	}

	var parsed cli.FillResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(outText)), &parsed); err != nil {
		t.Fatalf("stdout is not valid FillResult JSON: %v (%q)", err, outText)
	}
	if parsed.Status != "error" || parsed.ErrorCode != cli.ErrCodeFillFailed {
		t.Fatalf("unexpected FillResult: %+v", parsed)
	}
}

func TestFillFixtureServerRoutes(t *testing.T) {
	primary, redirectTarget := newFillFixtureServers(t)

	resp, err := http.PostForm(primary.URL+"/login", url.Values{
		"user": {"demo"},
		"pass": {fillE2ESentinelPassword},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "LOGIN_OK") || strings.Contains(string(body), fillE2ESentinelPassword) {
		t.Fatalf("unexpected /login POST response: %s", body)
	}

	respFail, err := http.PostForm(primary.URL+"/login", url.Values{"pass": {"wrong"}})
	if err != nil {
		t.Fatal(err)
	}
	failBody, _ := io.ReadAll(respFail.Body)
	respFail.Body.Close()
	if !strings.Contains(string(failBody), "LOGIN_FAIL") {
		t.Fatalf("unexpected /login fail response: %s", failBody)
	}

	for _, path := range []string{"/ambiguous", "/redirect", "/text-token"} {
		r, err := http.Get(primary.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("GET %s status=%d", path, r.StatusCode)
		}
		if path == "/redirect" && !strings.Contains(string(b), redirectTarget.URL) {
			t.Fatalf("/redirect missing redirect target URL")
		}
	}
	_ = filepath.Base(primary.URL)
}

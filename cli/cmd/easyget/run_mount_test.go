package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/broker"
	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestApplySecretMountsReplacesOnlyMountedEnvAndCleansUp(t *testing.T) {
	resolved := map[string]string{
		"GOOGLE_SERVICES_FILE": "fixture-json-secret",
		"PLAIN_TOKEN":          "plain-fixture",
	}
	items := []protocol.BundleItem{
		{Env: "GOOGLE_SERVICES_FILE", Item: "android-google-services", Field: protocol.FieldNote, Mount: "google-services.json"},
		{Env: "PLAIN_TOKEN", Item: "plain-token"},
	}
	unmount, err := applySecretMounts(resolved, items)
	if err != nil {
		t.Fatalf("applySecretMounts: %v", err)
	}
	mountedPath := resolved["GOOGLE_SERVICES_FILE"]
	if filepath.Base(mountedPath) != "google-services.json" {
		t.Fatalf("mounted basename = %q", filepath.Base(mountedPath))
	}
	if resolved["PLAIN_TOKEN"] != "plain-fixture" {
		t.Fatal("unmounted env value was replaced")
	}
	got, err := os.ReadFile(mountedPath)
	if err != nil || string(got) != "fixture-json-secret" {
		t.Fatalf("mounted content length=%d err=%v", len(got), err)
	}
	unmount()
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("mounted secret file remains after cleanup: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(mountedPath)); !os.IsNotExist(err) {
		t.Fatalf("mount directory remains after cleanup: err=%v", err)
	}
}

func TestApplySecretMountsRejectsUnsafeFilenameBeforeExecution(t *testing.T) {
	resolved := map[string]string{"A_FILE": "fixture"}
	_, err := applySecretMounts(resolved, []protocol.BundleItem{{Env: "A_FILE", Item: "item", Mount: "../secret.json"}})
	if err == nil {
		t.Fatal("unsafe mount filename accepted")
	}
}

func TestRunEnvRejectsInvalidMountBeforeRelease(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"traversal", []string{"--exec", "true", "--mount-as", "../secret.json", "--for", "test"}},
		{"empty", []string{"--exec", "true", "--mount-as", " ", "--for", "test"}},
		{"file delivery", []string{"--write-to", filepath.Join(t.TempDir(), "out"), "--mount-as", "secret.json", "--for", "test"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runEnv(cli.Settings{}, "", "item", tc.args, "easyGet env"); err == nil {
				t.Fatal("invalid --mount-as accepted")
			}
		})
	}
}

func TestRunEnvMountAsEndToEndUsesNamedTemporaryFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh to probe the child environment")
	}
	const sentinel = "MOUNT_E2E_SENTINEL_5521"
	httpServer, notifications := listBroker(t)
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}
	outFile := filepath.Join(t.TempDir(), "mounted-path.txt")

	done := make(chan error, 1)
	go func() {
		_, err := runEnv(settings, "", "google-services", []string{
			"--exec", `test "$(cat "$EASYGET_SECRET")" = '` + sentinel + `' && printf '%s' "$EASYGET_SECRET" > "` + outFile + `"`,
			"--mount-as", "google-services.json",
			"--for", "mount end to end test",
			"--ttl", "10",
		}, "easyGet env")
		done <- err
	}()
	note := <-notifications
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, sentinel))
	if err := <-done; err != nil {
		t.Fatalf("runEnv --mount-as failed: %v", err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	mountedPath := string(raw)
	if filepath.Base(mountedPath) != "google-services.json" {
		t.Fatalf("mounted basename = %q", filepath.Base(mountedPath))
	}
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("mounted secret file remains after CLI exit: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(mountedPath)); !os.IsNotExist(err) {
		t.Fatalf("private mount directory remains after CLI exit: err=%v", err)
	}
}

func TestRunBatchMountAsEndToEndAndMountStaysOffWire(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh to probe the child environment")
	}
	const sentinel = "BATCH_MOUNT_SENTINEL_6631"
	httpServer, notifications := listBroker(t)
	approver := pairApprover(t, httpServer.URL)
	settings := cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "agent@example-host"}

	workDir := t.TempDir()
	manifest := "GOOGLE_SERVICES_FILE = google-services field=note mount=google-services.json\nPLAIN_TOKEN = plain-token\n"
	if err := os.WriteFile(filepath.Join(workDir, ".easyget"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	outFile := filepath.Join(workDir, "mounted-path.txt")

	done := make(chan error, 1)
	go func() {
		_, err := runBatch(settings, "", []string{
			"--for", "batch mount test",
			"--ttl", "10",
			"--",
			"sh", "-c", `test "$(cat "$GOOGLE_SERVICES_FILE")" = '` + sentinel + `' && test "$PLAIN_TOKEN" = 'plain-fixture' && printf '%s' "$GOOGLE_SERVICES_FILE" > "` + outFile + `"`,
		})
		done <- err
	}()
	var note broker.Notification
	select {
	case note = <-notifications:
	case <-time.After(5 * time.Second):
		t.Fatal("broker did not notify for #bundle")
	}
	view := pendingViewFor(t, httpServer.URL, note.RequestID)
	if len(view.Items) != 2 {
		t.Fatalf("bundle view items = %+v", view.Items)
	}
	for _, item := range view.Items {
		if item.Mount != "" {
			t.Fatalf("requester-local mount metadata reached broker view: %+v", item)
		}
	}
	bundleRaw, err := protocol.EncodeBundlePayload(protocol.BundlePayload{
		Items: []protocol.BundlePayloadItem{
			{Env: "GOOGLE_SERVICES_FILE", Item: "google-services", Field: protocol.FieldNote, Value: sentinel},
			{Env: "PLAIN_TOKEN", Item: "plain-token", Value: "plain-fixture"},
		},
		LeaseTTL: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	approveAsApprover(t, httpServer.URL, approver, view.RequestID, sealAsPhone(t, view.SealPublicKey, view.RequestID, string(bundleRaw)))
	if err := <-done; err != nil {
		t.Fatalf("runBatch with mount failed: %v", err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	mountedPath := string(raw)
	if filepath.Base(mountedPath) != "google-services.json" {
		t.Fatalf("mounted basename = %q", filepath.Base(mountedPath))
	}
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("mounted secret file remains after batch exit: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(mountedPath)); !os.IsNotExist(err) {
		t.Fatalf("private mount directory remains after batch exit: err=%v", err)
	}
}

func approveAsApprover(t *testing.T, baseURL, approverToken, requestID, envelope string) {
	t.Helper()
	body, err := json.Marshal(protocol.Decision{Decision: "approve", Payload: envelope})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, baseURL+"/v1/decision/"+requestID, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+approverToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("approver decision status=%d", response.StatusCode)
	}
}

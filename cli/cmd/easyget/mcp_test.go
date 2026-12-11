package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func writeMCPItemsCache(t *testing.T, configPath, fetchedAt string) {
	t.Helper()
	if err := cli.SaveItems(cli.ItemsCachePath(configPath), cli.ItemList{
		Version:   1,
		FetchedAt: fetchedAt,
		Items: []cli.ItemEntry{
			{Name: "OPENAI_API_KEY", Aliases: []string{"openai"}},
			{Name: "android-google-services"},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func seedMCPLease(t *testing.T, configPath, brokerURL, token, secret string) {
	t.Helper()
	store := cli.NewLeaseStore(configPath)
	scope := cli.LeaseScopeID(brokerURL, token)
	if err := store.Put(cli.RevocableLeasePutInput{
		Delivery:       protocol.DeliveryEphemeral,
		BrokerScope:    scope,
		LeaseID:        "0123456789abcdef0123456789abcdef",
		Item:           "OPENAI_API_KEY",
		RequestedField: protocol.FieldPassword,
		Field:          protocol.FieldPassword,
		ScopeDir:       t.TempDir(),
		BrokerShare:    strings.Repeat("A", 43),
		ExpiresAt:      time.Now().Add(2 * time.Hour),
		Secret:         []byte(secret),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMCPCredentialsListReturnsItemsAndLeaseMetadataOnly(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	writeMCPItemsCache(t, configPath, time.Now().UTC().Format(time.RFC3339))
	const sentinel = "MCP_SENTINEL_SECRET_MUST_NOT_APPEAR"
	seedMCPLease(t, configPath, "https://broker.example.com", "dev-token-mcp", sentinel)

	handler := &easygetMCPHandler{settings: cli.Settings{BrokerURL: "https://broker.example.com", PairingToken: "dev-token-mcp"}, configPath: configPath}
	result, err := handler.callCredentialsList(context.Background(), json.RawMessage(`{"refresh":false}`))
	if err != nil {
		t.Fatalf("credentials_list: %v", err)
	}
	if result.CacheMissing || result.Stale || result.Refreshed {
		t.Fatalf("unexpected cache state: %+v", result)
	}
	if len(result.Items) != 2 || result.Items[0].Name != "OPENAI_API_KEY" || len(result.Items[0].Aliases) != 1 {
		t.Fatalf("unexpected items: %+v", result.Items)
	}
	if len(result.ActiveLeases) != 1 {
		t.Fatalf("active leases=%+v, want one", result.ActiveLeases)
	}
	lease := result.ActiveLeases[0]
	if lease.ID != "0123456789abcdef0123456789abcdef" || lease.Item != "OPENAI_API_KEY" || lease.Field != protocol.FieldPassword || lease.RemainingSeconds <= 0 {
		t.Fatalf("unexpected lease metadata: %+v", lease)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), sentinel) || strings.Contains(string(encoded), strings.Repeat("A", 43)) {
		t.Fatalf("credentials_list leaked secret or broker share: %s", encoded)
	}
}

func TestMCPCredentialsListCacheMissingAndStaleStates(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	handler := &easygetMCPHandler{settings: cli.Settings{BrokerURL: "https://broker.example.com", PairingToken: "tok"}, configPath: configPath}
	missing, err := handler.callCredentialsList(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("missing cache credentials_list: %v", err)
	}
	if !missing.CacheMissing || !missing.Stale {
		t.Fatalf("missing cache state=%+v, want cache_missing and stale", missing)
	}

	writeMCPItemsCache(t, configPath, time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339))
	stale, err := handler.callCredentialsList(context.Background(), json.RawMessage(`{"refresh":false,"purpose":"unused"}`))
	if err != nil {
		t.Fatalf("stale cache credentials_list: %v", err)
	}
	if stale.CacheMissing || !stale.Stale || stale.CacheAgeSeconds < 47*3600 {
		t.Fatalf("stale cache state=%+v", stale)
	}
}

func TestMCPListArgumentsRejectUnknownFieldsAndTypeConfusion(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown field":     `{"wat":true}`,
		"refresh string":    `{"refresh":"false"}`,
		"purpose null":      `{"purpose":null}`,
		"purpose number":    `{"purpose":1}`,
		"oversized purpose": `{"purpose":"` + strings.Repeat("x", 1025) + `"}`,
		"array arguments":   `[]`,
	} {
		if _, _, err := parseMCPListArguments(json.RawMessage(raw)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	for name, raw := range map[string]string{
		"absent":       ``,
		"empty object": `{}`,
		"valid":        `{"refresh":true,"purpose":"refresh item names"}`,
	} {
		if _, _, err := parseMCPListArguments(json.RawMessage(raw)); err != nil {
			t.Fatalf("%s rejected: %v", name, err)
		}
	}
}

func runMCPWithStdio(t *testing.T, settings cli.Settings, configPath string, args []string, input string) (string, error) {
	t.Helper()
	oldIn, oldOut := os.Stdin, os.Stdout
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = inR
	os.Stdout = outW
	defer func() {
		os.Stdin = oldIn
		os.Stdout = oldOut
		_ = inR.Close()
		_ = outR.Close()
	}()
	if _, err := io.WriteString(inW, input); err != nil {
		t.Fatal(err)
	}
	if err := inW.Close(); err != nil {
		t.Fatal(err)
	}
	runErr := runMCP(settings, configPath, args)
	_ = outW.Close()
	output, err := io.ReadAll(outR)
	if err != nil {
		t.Fatal(err)
	}
	return string(output), runErr
}

func TestRunMCPRejectsPositionalArguments(t *testing.T) {
	if err := runMCP(cli.Settings{BrokerURL: "http://127.0.0.1:1", PairingToken: "tok"}, "", []string{"unexpected"}); err == nil {
		t.Fatal("positional argument accepted")
	}
}

func TestRunMCPStdoutCarriesOnlyJSONRPCFrames(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	writeMCPItemsCache(t, configPath, time.Now().UTC().Format(time.RFC3339))
	input := "{\"jsonrpc\":\"2.0\",\"id\":\"init\",\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"test\",\"version\":\"0\"}}}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":\"call\",\"method\":\"tools/call\",\"params\":{\"name\":\"credentials_list\",\"arguments\":{\"refresh\":false}}}\n"
	output, err := runMCPWithStdio(t, cli.Settings{BrokerURL: "http://127.0.0.1:1", PairingToken: "tok"}, configPath, nil, input)
	if err != nil {
		t.Fatalf("runMCP: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout frame count=%d, want 2: %q", len(lines), output)
	}
	for _, line := range lines {
		var frame struct {
			JSONRPC string          `json:"jsonrpc"`
			Error   json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &frame); err != nil || frame.JSONRPC != "2.0" {
			t.Fatalf("stdout contains non-JSON-RPC text %q err=%v", line, err)
		}
		if len(frame.Error) != 0 && string(frame.Error) != "null" {
			t.Fatalf("stdout frame is a protocol error: %q", line)
		}
	}
	if strings.Contains(output, "这份名单") || strings.Contains(output, "easyGet:") {
		t.Fatalf("stdout contains diagnostics: %q", output)
	}
}

func TestMCPCredentialsListRefreshWritesCacheAndNeverEchoesWrongPayload(t *testing.T) {
	t.Run("valid refresh", func(t *testing.T) {
		httpServer, notifications := listBroker(t)
		configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
		handler := &easygetMCPHandler{
			settings:   cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "mcp-test"},
			configPath: configPath,
			requester:  "mcp-test",
			ttl:        10,
		}
		done := make(chan error, 1)
		var result mcpListResult
		go func() {
			var err error
			result, err = handler.callCredentialsList(context.Background(), json.RawMessage(`{"refresh":true,"purpose":"refresh names for test"}`))
			done <- err
		}()
		note := <-notifications
		view := pendingViewFor(t, httpServer.URL, note.RequestID)
		if view.Item != cli.ReservedListItem || view.Purpose != "refresh names for test" {
			t.Fatalf("unexpected refresh pending view: %+v", view)
		}
		payload := `{"v":1,"items":[{"name":"OPENAI_API_KEY","aliases":["openai"]}]}`
		approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, payload))
		if err := <-done; err != nil {
			t.Fatalf("refresh credentials_list: %v", err)
		}
		if !result.Refreshed || len(result.Items) != 1 || result.Items[0].Name != "OPENAI_API_KEY" {
			t.Fatalf("unexpected refresh result: %+v", result)
		}
		cached, err := cli.LoadItems(cli.ItemsCachePath(configPath))
		if err != nil || len(cached.Items) != 1 {
			t.Fatalf("cache not written: items=%+v err=%v", cached, err)
		}
	})

	t.Run("wrong payload is discarded without echo", func(t *testing.T) {
		httpServer, notifications := listBroker(t)
		configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
		handler := &easygetMCPHandler{
			settings:   cli.Settings{BrokerURL: httpServer.URL, PairingToken: "pairing-token", Requester: "mcp-test"},
			configPath: configPath,
			requester:  "mcp-test",
			ttl:        10,
		}
		done := make(chan error, 1)
		go func() {
			_, err := handler.callCredentialsList(context.Background(), json.RawMessage(`{"refresh":true}`))
			done <- err
		}()
		note := <-notifications
		view := pendingViewFor(t, httpServer.URL, note.RequestID)
		const sentinel = "MCP_WRONG_PAYLOAD_SENTINEL_SECRET"
		approveWith(t, httpServer.URL, view.RequestID, note.ApproveSig, sealAsPhone(t, view.SealPublicKey, view.RequestID, sentinel))
		err := <-done
		if err == nil {
			t.Fatal("wrong payload accepted as an item list")
		}
		if strings.Contains(err.Error(), sentinel) {
			t.Fatalf("wrong payload plaintext echoed in error: %v", err)
		}
		if _, statErr := os.Stat(cli.ItemsCachePath(configPath)); !os.IsNotExist(statErr) {
			t.Fatalf("wrong payload wrote cache file, stat err=%v", statErr)
		}
	})
}

func TestMCPCallToolUnknownNameUsesFixedError(t *testing.T) {
	handler := &easygetMCPHandler{}
	_, err := handler.CallTool(context.Background(), "SECRET_TOOL_NAME_777", json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("unknown tool accepted")
	}
	if err.Error() != "unknown tool" || strings.Contains(err.Error(), "SECRET_TOOL_NAME_777") {
		t.Fatalf("unknown tool error is not fixed/static: %v", err)
	}
}

func TestMCPCredentialsListCacheFilesystemErrorIsStatic(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	cachePath := cli.ItemsCachePath(configPath)
	if err := os.MkdirAll(cachePath, 0o700); err != nil {
		t.Fatal(err)
	}
	handler := &easygetMCPHandler{settings: cli.Settings{BrokerURL: "https://broker.example.com", PairingToken: "tok"}, configPath: configPath}
	_, err := handler.callCredentialsList(context.Background(), json.RawMessage(`{"refresh":false}`))
	if err == nil {
		t.Fatal("directory-shaped items cache accepted")
	}
	if strings.Contains(err.Error(), cachePath) || strings.Contains(err.Error(), configPath) {
		t.Fatalf("cache filesystem error leaked local path: %v", err)
	}
	if err.Error() != "读取本机条目名缓存失败" {
		t.Fatalf("unexpected cache filesystem error: %v", err)
	}
}

func TestMCPCredentialsListRefreshHonorsContextCancellation(t *testing.T) {
	releaseServer := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-releaseServer:
		}
	}))
	defer func() {
		close(releaseServer)
		hanging.Close()
	}()
	configPath := filepath.Join(t.TempDir(), "easy-unlocker", "config")
	handler := &easygetMCPHandler{
		settings:   cli.Settings{BrokerURL: hanging.URL, PairingToken: "pairing-token", Requester: "mcp-test"},
		configPath: configPath,
		requester:  "mcp-test",
		ttl:        300,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := handler.callCredentialsList(ctx, json.RawMessage(`{"refresh":true}`))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled refresh unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("refresh ignored context cancellation")
	}
}

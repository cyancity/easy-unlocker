package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestMCPWriteFileWritesAndReportsAudit(t *testing.T) {
	const secret = "sk-mcp-write-file-test"
	mb := newMockPhase3Broker(t, map[string]string{"WRITE_ITEM": secret})
	h := mcpTestHandler(t, mb.server.URL)
	target := filepath.Join(t.TempDir(), "out.env")

	args := json.RawMessage(`{"item":"WRITE_ITEM","target_path":` + mcpJSONString(target) + `,"env_key":"WRITE_ITEM","purpose":"mcp write test"}`)
	res, err := h.callCredentialsWriteFile(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "written" || !res.AuditReported {
		t.Fatalf("unexpected result: %+v", res)
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), secret) {
		t.Fatal("written file does not contain the approved value")
	}
	encoded, _ := json.Marshal(res)
	if strings.Contains(string(encoded), secret) {
		t.Fatal("write_file result leaked the secret")
	}
	mb.mu.Lock()
	audits := len(mb.diskWriteAudits)
	mb.mu.Unlock()
	if audits != 1 {
		t.Fatalf("disk-write audits=%d, want 1", audits)
	}
}

func TestMCPWriteFileStrictArgs(t *testing.T) {
	h := &easygetMCPHandler{}
	for _, raw := range []string{
		`{"item":"x","target_path":"/tmp/x","purpose":"t","value":"sk-probe"}`,
		`{"item":"x","target_path":"/tmp/x"}`,
		`{"item":"x","target_path":"/tmp/x","purpose":"t","env_key":"1BAD"}`,
	} {
		if _, err := h.callCredentialsWriteFile(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
}

func mcpJSONString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// mcpPutFakeBroker serves just enough of the broker surface for SubmitPut:
// intake-key fetch and an auto-approved receipt, decrypting the payload with
// the test intake key so it can echo a consistent receipt.
type mcpPutFakeBroker struct {
	intake   boxpayload.KeyPair
	requests []protocol.Request
	payloads []protocol.PutPayload
	server   *httptest.Server
}

func newMCPPutFakeBroker(t *testing.T) *mcpPutFakeBroker {
	t.Helper()
	key, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	f := &mcpPutFakeBroker{intake: key}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/vault/intake-key" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(protocol.IntakeKeyResponse{IntakePub: f.intake.PublicBase64()})
		case r.URL.Path == "/v1/request" && r.Method == http.MethodPost:
			var req protocol.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.requests = append(f.requests, req)
			raw, err := boxpayload.Open(f.intake, protocol.PutBinding(req.RequestKey), req.PutPayload)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			payload, err := protocol.DecodePutPayload(raw)
			cli.ClearBytes(raw)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.payloads = append(f.payloads, payload)
			receiptRaw, err := protocol.EncodePutReceipt(protocol.PutReceipt{
				Item: payload.Item, Field: payload.Field, Action: protocol.PutActionAdded, VaultRev: 2,
			})
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			defer cli.ClearBytes(receiptRaw)
			pub, err := boxpayload.ParsePublic(req.SealPublicKey)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			envelope, err := boxpayload.Seal(pub, "req-mcp-put-1", receiptRaw)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.Response{
				Status: protocol.StatusApproved, Mode: protocol.ModePut,
				RequestID: "req-mcp-put-1", Payload: envelope,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	t.Cleanup(func() { f.intake.Clear() })
	return f
}

func TestMCPutFileSourceStoresWithinWorkspace(t *testing.T) {
	const secret = `{"project_id":"mcp-put-test"}`
	fb := newMCPPutFakeBroker(t)
	h := mcpTestHandler(t, fb.server.URL)
	// MCP file sources are confined to the working directory.
	wsDir, err := os.MkdirTemp(".", "mcpputtest-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(wsDir) })
	source := filepath.Join(wsDir, "google-services.json")
	if err := os.WriteFile(source, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"item":"android-google-services","source":{"kind":"file","path":` + mcpJSONString(source) + `},"purpose":"mcp put test"}`)
	res, err := h.callCredentialsPut(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "stored" || res.SourceDeleted {
		t.Fatalf("unexpected put result: %+v", res)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("MCP put must never delete the source file: %v", err)
	}
	encoded, _ := json.Marshal(res)
	if strings.Contains(string(encoded), secret) {
		t.Fatal("put result leaked the secret")
	}
	if len(fb.payloads) != 1 || fb.payloads[0].Value != secret {
		t.Fatalf("broker received payloads=%+v", fb.payloads)
	}
	// The sealed payload's receipt-key binding is applied inside
	// cli.SubmitPut (protocol change lands with the desktop put stack);
	// here we can at least require the outer seal key to be present.
	if fb.requests[0].SealPublicKey == "" {
		t.Fatal("put request must carry a receipt seal public key")
	}
	if fb.payloads[0].Field != protocol.FieldNote {
		t.Fatalf("multi-line JSON must auto-route to note, got %q", fb.payloads[0].Field)
	}
}

func TestMCPutEnvSource(t *testing.T) {
	const secret = "sk-mcp-put-env-source"
	t.Setenv("EU_MCP_PUT_SECRET", secret)
	fb := newMCPPutFakeBroker(t)
	h := mcpTestHandler(t, fb.server.URL)
	args := json.RawMessage(`{"item":"env-put-item","source":{"kind":"env","env_name":"EU_MCP_PUT_SECRET"},"purpose":"mcp put test"}`)
	res, err := h.callCredentialsPut(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "stored" || res.SourceDeleted {
		t.Fatalf("unexpected put result: %+v", res)
	}
	if len(fb.payloads) != 1 || fb.payloads[0].Value != secret {
		t.Fatalf("broker received payloads=%+v", fb.payloads)
	}
}

func TestMCPutStrictArgs(t *testing.T) {
	h := &easygetMCPHandler{}
	outside := filepath.Join(t.TempDir(), "outside.json")
	for _, raw := range []string{
		`{"item":"x","value":"sk-probe","source":{"kind":"env","env_name":"EU_MCP_PUT_SECRET"},"purpose":"t"}`,
		`{"item":"x","source":{"kind":"env","env_name":"EU_MCP_PUT_SECRET","value":"sk-probe"},"purpose":"t"}`,
		`{"item":"x","source":{"kind":"stdin"},"purpose":"t"}`,
		`{"item":"x","source":{"kind":"file","path":"/tmp/x","env_name":"EU_MCP_PUT_SECRET"},"purpose":"t"}`,
		`{"item":"x","source":{"kind":"env","env_name":"EU_MCP_PUT_SECRET"}}`,
		`{"item":"x","source":{"kind":"env","env_name":"OPENAI_API_KEY"},"purpose":"t"}`,
		`{"item":"x","source":{"kind":"file","path":` + mcpJSONString(outside) + `},"delete_source":true,"purpose":"t"}`,
		`{"item":"x","source":{"kind":"file","path":` + mcpJSONString(outside) + `},"purpose":"t"}`,
	} {
		if _, err := h.callCredentialsPut(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
}

func TestMCPResolveWritePathIsAbsoluteAndFollowsParentLinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	got, err := mcpResolveWritePath(filepath.Join(real, "sub", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(want, "sub", ".env") {
		t.Fatalf("resolved=%q, want %q", got, filepath.Join(want, "sub", ".env"))
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err = mcpResolveWritePath(filepath.Join(link, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(want, ".env") {
		t.Fatalf("symlinked parent not resolved: %q, want %q", got, filepath.Join(want, ".env"))
	}
}

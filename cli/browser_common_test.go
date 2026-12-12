package cli

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func nodeFileURL(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func TestPostLoopbackSensitiveBodyContract(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("EASYGET_SKIP_NODE_TESTS") == "1" {
			t.Skip("node not found")
		}
		t.Fatalf("node binary not found on PATH (%v)", err)
	}
	dir := t.TempDir()
	commonPath := filepath.Join(dir, "browser_common.mjs")
	if err := os.WriteFile(commonPath, browserCommonScript, 0o600); err != nil {
		t.Fatal(err)
	}
	importURL, _ := json.Marshal(nodeFileURL(t, commonPath))
	script := `
import http from 'node:http';
import { postLoopback } from ` + string(importURL) + `;

const server = http.createServer((req, res) => {
  const chunks = [];
  req.on('data', (c) => chunks.push(c));
  req.on('end', () => {
    const received = Buffer.concat(chunks).toString('utf8');
    res.statusCode = 200;
    res.setHeader('content-type', 'application/json');
    res.end(JSON.stringify({ received }));
  });
});
await new Promise((resolve, reject) => {
  server.once('error', reject);
  server.listen(0, '127.0.0.1', resolve);
});
try {
  const port = server.address().port;
  const bridgeUrl = 'http://127.0.0.1:' + port + '/capture';
  let rejectedString = false;
  try {
    await postLoopback({ bridgeUrl, nonce: 'n', body: 'immutable-string-body', contentType: 'application/octet-stream', sensitiveBody: true });
  } catch {
    rejectedString = true;
  }
  if (!rejectedString) throw new Error('sensitive string body was accepted');

  const original = Buffer.from('sensitive-body-contract', 'utf8');
  const pending = postLoopback({ bridgeUrl, nonce: 'n', body: original, contentType: 'application/octet-stream', sensitiveBody: true });
  original.fill(0);
  const resp = await pending;
  const echo = JSON.parse(resp.text);
  if (resp.status !== 200 || echo.received !== 'sensitive-body-contract') throw new Error('sensitive body was not copied before return');
  original.fill(0);
  console.log(JSON.stringify({ status: 'ok' }));
} finally {
  server.close();
  if (typeof server.closeAllConnections === 'function') server.closeAllConnections();
}
`
	scriptPath := filepath.Join(dir, "post_loopback_test.mjs")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath).CombinedOutput()
	if err != nil {
		t.Fatalf("postLoopback contract probe failed: %v", err)
	}
	if !strings.Contains(string(out), `"status":"ok"`) {
		t.Fatalf("postLoopback contract probe did not complete")
	}
}

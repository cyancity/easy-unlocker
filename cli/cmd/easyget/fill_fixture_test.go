package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

const fillE2ESentinelPassword = "E2E_SENTINEL_PASS_42"
const fillE2ESentinelCaptureToken = "E2E_CAPTURE_SENTINEL_73"

// newFillFixtureServers starts two loopback-only HTTP servers matching the MVP E2E fixture spec:
// primary serves /login, /ambiguous, /redirect, and /text-token; secondary serves the redirect target
// on a distinct port/origin.
func newFillFixtureServers(t *testing.T) (primary *httptest.Server, redirectTarget *httptest.Server) {
	t.Helper()

	redirectTarget = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><body><form><input id="pass" type="password"></form></body></html>`)
	}))
	t.Cleanup(redirectTarget.Close)

	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.FormValue("pass") == fillE2ESentinelPassword {
				_, _ = fmt.Fprint(w, `<!doctype html><html><body><div id="result">LOGIN_OK</div></body></html>`)
				return
			}
			_, _ = fmt.Fprint(w, `<!doctype html><html><body><div id="result">LOGIN_FAIL</div></body></html>`)
			return
		}
		_, _ = fmt.Fprint(w, `<!doctype html><html><body>
<form method="POST" action="/login">
  <input id="user" name="user" type="text" value="demo">
  <input id="pass" name="pass" type="password">
  <button id="submit" type="submit">Sign in</button>
</form>
</body></html>`)
	})
	mux.HandleFunc("/ambiguous", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><body>
<form>
  <input id="pass1" type="password">
  <input id="pass2" type="password">
</form>
</body></html>`)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body>
<script>setTimeout(function(){ window.location.href = %q; }, 250);</script>
<input id="pass" type="password">
</body></html>`, redirectTarget.URL)
	})
	mux.HandleFunc("/text-token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><body>
<form>
  <input id="token" name="token" type="text">
</form>
</body></html>`)
	})
	mux.HandleFunc("/capture-token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body>
<input id="token" type="text" readonly value=%q>
</body></html>`, fillE2ESentinelCaptureToken)
	})
	mux.HandleFunc("/capture-redirect", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body>
<script>setTimeout(function(){ window.location.href = %q; }, 250);</script>
<input id="token" type="text" readonly value=%q>
</body></html>`, redirectTarget.URL, fillE2ESentinelCaptureToken)
	})

	primary = httptest.NewServer(mux)
	t.Cleanup(primary.Close)
	return primary, redirectTarget
}

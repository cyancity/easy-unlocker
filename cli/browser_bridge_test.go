package cli

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type trackingListener struct {
	net.Listener
	closes atomic.Int32
}

func (l *trackingListener) Close() error {
	l.closes.Add(1)
	return l.Listener.Close()
}

func TestBrowserBridgeCoreStartsOnlyAfterExplicitStart(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	core, err := newBrowserBridgeCore("/probe", handler, time.Second, time.Second, ErrCodeBridgeTimeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	core.mu.Lock()
	timerBeforeStart := core.timer
	core.mu.Unlock()
	if timerBeforeStart != nil {
		t.Fatal("core timer started before direction wiring was complete")
	}
	core.start()
	core.mu.Lock()
	timerAfterStart := core.timer
	core.mu.Unlock()
	if timerAfterStart == nil {
		t.Fatal("core timer missing after explicit start")
	}
	core.Close()
}

func TestFillBridgePostCommitTimeoutDoesNotCloseActiveResponse(t *testing.T) {
	if testing.Short() {
		t.Skip("large loopback response regression test")
	}
	secret := strings.Repeat("a7", 4<<20) // 8 MiB: large enough that the write is still active before the client reads.
	bridge, err := NewFillBridge("https://example.com", []byte(secret), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	conn, err := net.DialTimeout("tcp4", bridge.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"observed_origin":"https://example.com","element_type":"password","match_count":1}`
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !bridge.core.Consumed() {
		if time.Now().After(deadline) {
			t.Fatal("consume did not commit")
		}
		time.Sleep(time.Millisecond)
	}
	// Simulate the worst legal AfterFunc interleaving: the timeout callback was
	// already started, but only runs after the successful consume committed.
	bridge.core.onTimeout()

	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatalf("post-commit timeout cut the response: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		t.Fatalf("response body truncated: %v", err)
	}
	wantPayload := marshalSecretJSONBytes([]byte(secret))
	wantSum := sha256.Sum256(wantPayload)
	ClearBytes(wantPayload)
	if got := h.Sum(nil); !strings.EqualFold(fmt.Sprintf("%x", got), fmt.Sprintf("%x", wantSum)) {
		t.Fatal("response body hash mismatch")
	}
}

// TestFillBridgePostCommitCloseDoesNotCloseActiveResponse mirrors the
// timeout regression test for the other post-commit shutdown path: a Close
// racing the committed success write must not cut the response.
func TestFillBridgePostCommitCloseDoesNotCloseActiveResponse(t *testing.T) {
	if testing.Short() {
		t.Skip("large loopback response regression test")
	}
	secret := strings.Repeat("b8", 4<<20)
	bridge, err := NewFillBridge("https://example.com", []byte(secret), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	conn, err := net.DialTimeout("tcp4", bridge.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"observed_origin":"https://example.com","element_type":"password","match_count":1}`
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !bridge.core.Consumed() {
		if time.Now().After(deadline) {
			t.Fatal("consume did not commit")
		}
		time.Sleep(time.Millisecond)
	}
	bridge.Close()

	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatalf("post-commit Close cut the response: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		t.Fatalf("response body truncated: %v", err)
	}
	wantPayload := marshalSecretJSONBytes([]byte(secret))
	wantSum := sha256.Sum256(wantPayload)
	ClearBytes(wantPayload)
	if got := h.Sum(nil); !strings.EqualFold(fmt.Sprintf("%x", got), fmt.Sprintf("%x", wantSum)) {
		t.Fatal("response body hash mismatch")
	}
}

// TestBrowserBridgeTransportRejectAfterConsumeDoesNotShutdown checks that a
// late bad-Host request arriving after a commit gets 410 without shutting
// down the listener/server that the committed response still owns.
func TestBrowserBridgeTransportRejectAfterConsumeDoesNotShutdown(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	core, err := newBrowserBridgeCore("/probe", handler, time.Second, time.Second, ErrCodeBridgeTimeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer core.shutdownListener()
	core.start()
	core.mu.Lock()
	core.consumed = true
	core.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "http://"+core.addr+"/probe", strings.NewReader("{}"))
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	if core.validateTransport(rec, req) {
		t.Fatal("bad-Host request passed transport validation after consume")
	}
	if rec.Code != http.StatusGone {
		t.Fatalf("status=%d, want 410", rec.Code)
	}
	conn, err := net.DialTimeout("tcp4", core.addr, time.Second)
	if err != nil {
		t.Fatalf("listener shut down by post-commit transport rejection: %v", err)
	}
	_ = conn.Close()
}

func TestBrowserBridgeValidationAndConsumeAreSerialized(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstOnce sync.Once
	var secondValidateRan atomic.Bool
	var core *browserBridgeCore

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !core.validateTransport(w, r) {
			return
		}
		first := r.Header.Get("X-Test-First") == "1"
		consumed := core.validateAndConsume(w, r, 3, ErrCodeBridgeRejected, func() bridgeValidationResult {
			if first {
				firstOnce.Do(func() { close(firstStarted) })
				<-releaseFirst
				return bridgeValidationError(http.StatusForbidden, ErrCodeOriginMismatch, true)
			}
			secondValidateRan.Store(true)
			return bridgeValidationOK()
		})
		if consumed {
			w.WriteHeader(http.StatusOK)
		}
	})
	var err error
	core, err = newBrowserBridgeCore("/probe", handler, time.Second, time.Second, ErrCodeBridgeTimeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()

	newReq := func(first bool) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "http://"+core.addr+"/probe", nil)
		req.Host = core.addr
		req.Header.Set("X-EasyGet-Nonce", core.Nonce())
		if first {
			req.Header.Set("X-Test-First", "1")
		}
		return req
	}

	type outcome struct{ code int }
	firstCh := make(chan outcome, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newReq(true))
		firstCh <- outcome{code: rec.Code}
	}()
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first validation did not start")
	}

	secondCh := make(chan outcome, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newReq(false))
		secondCh <- outcome{code: rec.Code}
	}()
	// Give the second request a chance to arrive. It must block behind the first
	// request's validation rather than entering validation concurrently.
	time.Sleep(20 * time.Millisecond)
	close(releaseFirst)

	first := <-firstCh
	second := <-secondCh
	if first.code != http.StatusForbidden {
		t.Fatalf("first status=%d, want 403", first.code)
	}
	if second.code != http.StatusGone {
		t.Fatalf("second status=%d, want 410", second.code)
	}
	if secondValidateRan.Load() {
		t.Fatal("second request entered direction validation after bridge was already closed")
	}
}

func TestPostCommitTimeoutListenerProbe(t *testing.T) {
	bridge, err := NewFillBridge("https://example.com", []byte("probe-secret"), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tracked := &trackingListener{Listener: bridge.core.listener}
	bridge.core.mu.Lock()
	bridge.core.listener = tracked
	bridge.core.consumed = true
	bridge.core.closed = true
	bridge.core.mu.Unlock()
	bridge.core.onTimeout()
	if got := tracked.closes.Load(); got != 0 {
		t.Fatalf("post-commit timeout closed listener %d times", got)
	}
	bridge.Close()
}

func TestFillBridgeMalformedJSONDoesNotConsumeOrClose(t *testing.T) {
	bridge, err := NewFillBridge("https://example.com", []byte("json-probe-secret"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, bridge.URL(), strings.NewReader(`{"observed_origin":`))
	req.Host = bridge.Addr()
	req.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed status=%d, want 400", rec.Code)
	}
	if bridge.ErrorCode() != "" || bridge.core.Consumed() {
		t.Fatalf("malformed JSON changed bridge state: code=%q consumed=%v", bridge.ErrorCode(), bridge.core.Consumed())
	}
	var body struct {
		ErrorCode string `json:"error_code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.ErrorCode != ErrCodeBridgeRejected {
		t.Fatalf("malformed response mismatch err=%v", err)
	}
}

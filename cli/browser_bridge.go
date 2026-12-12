package cli

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// browserBridgeCore is the shared single-use loopback transport used by fill
// (secret leaves the CLI) and capture (secret enters the CLI). It enforces the
// loopback listener, one-time nonce, Host/Origin rejection, timeout, auth-failure
// circuit breaker, and exactly-once shutdown semantics; direction-specific code
// validates and zeroizes the payload.
type browserBridgeCore struct {
	nonce       string
	addr        string
	path        string
	listener    net.Listener
	server      *http.Server
	timeoutCode string
	rejectCode  string
	cleanup     func()
	timeout     time.Duration

	mu         sync.Mutex
	startOnce  sync.Once
	timer      *time.Timer
	consumed   bool
	closed     bool
	errCode    string
	failedAuth int
	closeOnce  sync.Once
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	defer ClearBytes(buf)
	return hex.EncodeToString(buf), nil
}

func newBrowserBridgeCore(path string, handler http.Handler, timeout, fallback time.Duration, timeoutCode, rejectCode string, cleanup func()) (*browserBridgeCore, error) {
	if timeout <= 0 {
		timeout = fallback
	}
	nonce, err := randomHex(32)
	if err != nil {
		return nil, errors.New("无法生成一次性 nonce")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法启动本机一次性桥")
	}
	core := &browserBridgeCore{
		nonce: nonce, addr: listener.Addr().String(), path: path, listener: listener,
		timeoutCode: timeoutCode, rejectCode: rejectCode, cleanup: cleanup, timeout: timeout,
	}
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	core.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	core.server.SetKeepAlivesEnabled(false)
	return core, nil
}

// start begins the timeout and accepts requests only after the caller has
// finished wiring the direction-specific handler wrapper. Construction and
// start are deliberately separate: a request must never be able to reach a
// half-initialized fill/capture bridge.
func (c *browserBridgeCore) start() {
	c.startOnce.Do(func() {
		c.mu.Lock()
		if !c.closed {
			c.timer = time.AfterFunc(c.timeout, c.onTimeout)
		}
		// Capture under the lock: the Serve goroutine must not read c.listener
		// unlocked (tests may swap the field under c.mu to instrument closes).
		listener, server := c.listener, c.server
		c.mu.Unlock()
		go func() { _ = server.Serve(listener) }()
	})
}

func (c *browserBridgeCore) URL() string   { return "http://" + c.addr + c.path }
func (c *browserBridgeCore) Nonce() string { return c.nonce }

func (c *browserBridgeCore) Consumed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.consumed
}

func (c *browserBridgeCore) ErrorCode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.errCode
}

func (c *browserBridgeCore) cleanupLocked() {
	if c.cleanup != nil {
		c.cleanup()
	}
}

func (c *browserBridgeCore) detachTimerLocked() *time.Timer {
	t := c.timer
	c.timer = nil
	return t
}

func (c *browserBridgeCore) closeForErrorLocked(code string) {
	if c.consumed || c.closed {
		return
	}
	c.closed = true
	c.errCode = code
	c.cleanupLocked()
}

func (c *browserBridgeCore) onTimeout() {
	c.mu.Lock()
	if c.consumed || c.closed {
		// A committed consume owns the response now. AfterFunc callbacks can already
		// be running when Timer.Stop succeeds elsewhere, so a late timeout must be a
		// no-op rather than server.Close() the active success connection.
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.errCode = c.timeoutCode
	c.cleanupLocked()
	t := c.detachTimerLocked()
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	c.shutdownListener()
}

func (c *browserBridgeCore) Close() {
	c.mu.Lock()
	c.closed = true
	c.cleanupLocked()
	t := c.detachTimerLocked()
	consumed := c.consumed
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	if consumed {
		// The committed success response owns shutdown: writeAndShutdown
		// closes the listener before writing and finishes server shutdown
		// afterwards. Closing here could cut that response mid-write, the
		// same post-commit hazard onTimeout guards against.
		return
	}
	c.shutdownListener()
}

func (c *browserBridgeCore) shutdownListener() {
	c.mu.Lock()
	t := c.detachTimerLocked()
	listener, server := c.listener, c.server
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	c.closeOnce.Do(func() {
		if listener != nil {
			_ = listener.Close()
		}
		if server != nil {
			_ = server.Close()
		}
	})
}

func (c *browserBridgeCore) writeAndShutdown(w http.ResponseWriter, status int, body []byte) {
	c.mu.Lock()
	t := c.detachTimerLocked()
	listener, server := c.listener, c.server
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	if listener != nil {
		_ = listener.Close()
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		// The listener is already closed, so no new work can arrive. Give a
		// committed response a bounded but generous window to drain instead
		// of force-closing it after 200ms: under -race the handler-side
		// zeroization of a large payload plus the transfer can exceed that,
		// and server.Close() would truncate the chunked tail of a response
		// that already committed. A stalled client delays only this
		// goroutine (bounded by the deadline), never the caller.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server != nil {
			_ = server.Shutdown(ctx)
		}
		c.shutdownListener()
	}()
}

func writeJSONError(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error_code":%q}`, code)
}

// validateTransport rejects DNS-rebinding-shaped Hosts and every browser Origin
// header before any body or direction-specific data is trusted.
func (c *browserBridgeCore) validateTransport(w http.ResponseWriter, r *http.Request) bool {
	if r.Host != c.addr || len(r.Header.Values("Origin")) > 0 {
		c.mu.Lock()
		if c.consumed {
			// A committed consume on another connection owns the response and
			// its shutdown; this late rejection must not close the server.
			code := c.errCode
			if code == "" {
				// Match the replay branch in validateAndConsume: a healthy
				// committed consume is not a timeout. The fallback is this
				// direction's configured reject code, not a hardcoded one.
				code = c.rejectCode
				if code == "" {
					code = ErrCodeBridgeRejected
				}
			}
			c.mu.Unlock()
			writeJSONError(w, http.StatusGone, code)
			return false
		}
		rejectCode := c.rejectCode
		if rejectCode == "" {
			rejectCode = ErrCodeBridgeRejected
		}
		c.closeForErrorLocked(rejectCode)
		c.mu.Unlock()
		c.writeAndShutdown(w, http.StatusForbidden, []byte(fmt.Sprintf(`{"error_code":%q}`, rejectCode)))
		return false
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}

type bridgeValidationResult struct {
	status       int
	code         string
	ok           bool
	closeOnError bool
}

func bridgeValidationOK() bridgeValidationResult {
	return bridgeValidationResult{ok: true}
}

func bridgeValidationError(status int, code string, closeOnError bool) bridgeValidationResult {
	return bridgeValidationResult{status: status, code: code, closeOnError: closeOnError}
}

// validateAndConsume serializes bridge state, nonce verification, and the
// direction-specific validation/commit decision in one critical section. The
// validate callback runs with c.mu held and must be limited to in-memory parse
// and validation work. On success this function marks the bridge consumed and
// closed; the caller then writes the success response outside the lock.
func (c *browserBridgeCore) validateAndConsume(w http.ResponseWriter, r *http.Request, maxFailures int, rejectCode string, validate func() bridgeValidationResult) bool {
	c.mu.Lock()
	if c.consumed || c.closed {
		code := c.errCode
		if code == "" {
			code = rejectCode
		}
		c.mu.Unlock()
		writeJSONError(w, http.StatusGone, code)
		return false
	}
	providedNonce := r.Header.Get("X-EasyGet-Nonce")
	if len(providedNonce) != len(c.nonce) || subtle.ConstantTimeCompare([]byte(providedNonce), []byte(c.nonce)) != 1 {
		c.failedAuth++
		tripped := c.failedAuth >= maxFailures
		if tripped {
			c.closed = true
			c.errCode = rejectCode
			c.cleanupLocked()
		}
		c.mu.Unlock()
		if tripped {
			c.writeAndShutdown(w, http.StatusForbidden, []byte(fmt.Sprintf(`{"error_code":%q}`, rejectCode)))
			return false
		}
		writeJSONError(w, http.StatusForbidden, rejectCode)
		return false
	}
	result := validate()
	if !result.ok {
		if result.status == 0 {
			result.status = http.StatusForbidden
		}
		if result.code == "" {
			result.code = rejectCode
		}
		if result.closeOnError {
			c.closeForErrorLocked(result.code)
		}
		c.mu.Unlock()
		body := []byte(fmt.Sprintf(`{"error_code":%q}`, result.code))
		if result.closeOnError {
			c.writeAndShutdown(w, result.status, body)
		} else {
			writeJSONError(w, result.status, result.code)
		}
		return false
	}
	c.consumed = true
	c.closed = true
	c.mu.Unlock()
	return true
}

// WriteNonceFile writes the one-time nonce to a create-once private file (0600 / Windows private ACL).
func WriteNonceFile(dir, nonce string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = os.TempDir()
	}
	suffix, err := randomHex(8)
	if err != nil {
		return "", errors.New("无法创建 nonce 临时文件")
	}
	name := filepath.Join(dir, ".easyget-fill-nonce-"+suffix)
	if err := WriteProtectedFile(name, []byte(nonce), 0o600); err != nil {
		return "", errors.New("无法保护 nonce 临时文件")
	}
	return name, nil
}

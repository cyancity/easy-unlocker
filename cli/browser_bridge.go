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
	cleanup     func()

	mu         sync.Mutex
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

func newBrowserBridgeCore(path string, handler http.Handler, timeout, fallback time.Duration, timeoutCode string, cleanup func()) (*browserBridgeCore, error) {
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
		timeoutCode: timeoutCode, cleanup: cleanup,
	}
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	core.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	core.server.SetKeepAlivesEnabled(false)
	core.mu.Lock()
	core.timer = time.AfterFunc(timeout, core.onTimeout)
	core.mu.Unlock()
	go func() { _ = core.server.Serve(listener) }()
	return core, nil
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
	if !c.consumed && !c.closed {
		c.closed = true
		c.errCode = c.timeoutCode
		c.cleanupLocked()
	}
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
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	c.shutdownListener()
}

func (c *browserBridgeCore) shutdownListener() {
	c.mu.Lock()
	t := c.detachTimerLocked()
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	c.closeOnce.Do(func() {
		if c.listener != nil {
			_ = c.listener.Close()
		}
		if c.server != nil {
			_ = c.server.Close()
		}
	})
}

func (c *browserBridgeCore) writeAndShutdown(w http.ResponseWriter, status int, body []byte) {
	c.mu.Lock()
	t := c.detachTimerLocked()
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	if c.listener != nil {
		_ = c.listener.Close()
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if c.server != nil {
			_ = c.server.Shutdown(ctx)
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
		c.closeForErrorLocked(ErrCodeBridgeRejected)
		c.mu.Unlock()
		c.writeAndShutdown(w, http.StatusForbidden, []byte(`{"error_code":"ERR_BRIDGE_REJECTED"}`))
		return false
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}

// checkNonce enforces the one-time nonce and closes the bridge after the
// direction-specific authentication failure budget is exhausted.
func (c *browserBridgeCore) checkNonce(w http.ResponseWriter, r *http.Request, maxFailures int, rejectCode string) bool {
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

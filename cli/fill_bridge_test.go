package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func assertAllZero(t *testing.T, buf []byte) {
	t.Helper()
	for i, b := range buf {
		if b != 0 {
			t.Fatalf("secret buffer not zeroized at index %d: 0x%02x", i, b)
		}
	}
}

func postConsume(t *testing.T, bridge *FillBridge, hostHeader, originHeader, nonceHeader, body string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, bridge.URL(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if hostHeader != "" {
		req.Host = hostHeader
	}
	if originHeader != "" {
		req.Header.Set("Origin", originHeader)
	}
	if nonceHeader != "" {
		req.Header.Set("X-EasyGet-Nonce", nonceHeader)
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
	return client.Do(req)
}

func TestFillBridgeOneShotAndZeroize(t *testing.T) {
	const secret = "bridge-oneshot-secret-99"
	bridge, err := NewFillBridge("https://example.com", []byte(secret), 5*time.Second)
	if err != nil {
		t.Fatalf("NewFillBridge: %v", err)
	}
	defer bridge.Close()

	body := `{"observed_origin":"https://example.com","element_type":"password","match_count":1}`
	resp, err := postConsume(t, bridge, "", "", bridge.Nonce(), body)
	if err != nil {
		t.Fatalf("first consume failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first consume status = %d, want 200", resp.StatusCode)
	}
	var got struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Value != secret {
		t.Fatalf("consumed value mismatch")
	}
	if bridge.ConsumedCount() != 1 {
		t.Fatalf("consumed count = %d, want 1", bridge.ConsumedCount())
	}

	// Verify in-memory secret buffer has been zeroized immediately after consumption.
	bridge.mu.Lock()
	secretBuf := append([]byte(nil), bridge.secret...)
	bridge.mu.Unlock()
	assertAllZero(t, secretBuf)

	// Direct replay against handler must return 410 Gone.
	rec := httptest.NewRecorder()
	replayReq := httptest.NewRequest(http.MethodPost, bridge.URL(), strings.NewReader(body))
	replayReq.Host = bridge.Addr()
	replayReq.Header.Set("X-EasyGet-Nonce", bridge.Nonce())
	bridge.ServeHTTP(rec, replayReq)
	if rec.Code != http.StatusGone {
		t.Fatalf("handler replay status = %d, want 410", rec.Code)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("replay response leaked secret")
	}

	// Network replay must return 410 or connection refused.
	resp2, err2 := postConsume(t, bridge, "", "", bridge.Nonce(), body)
	if err2 == nil {
		defer resp2.Body.Close()
		raw2, _ := io.ReadAll(resp2.Body)
		if resp2.StatusCode != http.StatusGone {
			t.Fatalf("second consume status = %d, want 410", resp2.StatusCode)
		}
		if bytes.Contains(raw2, []byte(secret)) {
			t.Fatal("second consume leaked secret")
		}
	}
}

func TestFillBridgeOriginMismatchReject(t *testing.T) {
	cases := []struct {
		name     string
		expected string
		observed string
	}{
		{"different subdomain", "https://app.example.com", "https://evil.example.com"},
		{"different port", "https://example.com:8443", "https://example.com:9443"},
		{"scheme downgrade", "https://localhost:8443", "http://localhost:8443"},
		{"loopback port mismatch", "http://127.0.0.1:4100", "http://127.0.0.1:4101"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const secret = "origin-mismatch-secret"
			bridge, err := NewFillBridge(tc.expected, []byte(secret), 5*time.Second)
			if err != nil {
				t.Fatalf("NewFillBridge: %v", err)
			}
			defer bridge.Close()

			body, _ := json.Marshal(consumeRequest{
				ObservedOrigin: tc.observed,
				ElementType:    "password",
				MatchCount:     1,
			})
			resp, err := postConsume(t, bridge, "", "", bridge.Nonce(), string(body))
			if err != nil {
				t.Fatalf("consume request error: %v", err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("403 response leaked secret")
			}
			if bridge.ConsumedCount() != 0 {
				t.Fatalf("consumed count = %d, want 0", bridge.ConsumedCount())
			}
			if bridge.ErrorCode() != ErrCodeOriginMismatch {
				t.Fatalf("error code = %q, want %q", bridge.ErrorCode(), ErrCodeOriginMismatch)
			}

			bridge.mu.Lock()
			secretBuf := append([]byte(nil), bridge.secret...)
			bridge.mu.Unlock()
			assertAllZero(t, secretBuf)

			// Bridge must be destroyed; subsequent valid request must fail.
			validBody, _ := json.Marshal(consumeRequest{
				ObservedOrigin: tc.expected,
				ElementType:    "password",
				MatchCount:     1,
			})
			resp2, err2 := postConsume(t, bridge, "", "", bridge.Nonce(), string(validBody))
			if err2 == nil {
				resp2.Body.Close()
				if resp2.StatusCode == http.StatusOK {
					t.Fatal("destroyed bridge still served secret")
				}
			}
		})
	}
}

func TestFillBridgeNonceBruteForceCircuitBreak(t *testing.T) {
	const secret = "circuit-break-secret"
	validBody := `{"observed_origin":"https://example.com","element_type":"password","match_count":1}`

	t.Run("wrong host header trips immediately", func(t *testing.T) {
		bridge, err := NewFillBridge("https://example.com", []byte(secret), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer bridge.Close()

		resp, err := postConsume(t, bridge, "rebind.example.com", "", bridge.Nonce(), validBody)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("unexpected response status=%d", resp.StatusCode)
		}
		if resp2, err2 := postConsume(t, bridge, "", "", bridge.Nonce(), validBody); err2 == nil {
			resp2.Body.Close()
			if resp2.StatusCode == http.StatusOK {
				t.Fatal("bridge stayed open after bad Host header")
			}
		}
	})

	t.Run("browser Origin header trips immediately", func(t *testing.T) {
		bridge, err := NewFillBridge("https://example.com", []byte(secret), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer bridge.Close()

		resp, err := postConsume(t, bridge, "", "https://evil.example.com", bridge.Nonce(), validBody)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("unexpected response status=%d", resp.StatusCode)
		}
		if resp2, err2 := postConsume(t, bridge, "", "", bridge.Nonce(), validBody); err2 == nil {
			resp2.Body.Close()
			if resp2.StatusCode == http.StatusOK {
				t.Fatal("bridge stayed open after browser Origin header")
			}
		}
	})

	t.Run("three wrong nonces trip circuit breaker", func(t *testing.T) {
		bridge, err := NewFillBridge("https://example.com", []byte(secret), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer bridge.Close()

		for i := range maxFillBridgeFailures {
			resp, err := postConsume(t, bridge, "", "", strings.Repeat("0", 64), validBody)
			if err != nil {
				t.Fatalf("attempt %d error: %v", i+1, err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("attempt %d unexpected status=%d", i+1, resp.StatusCode)
			}
		}

		bridge.mu.Lock()
		secretBuf := append([]byte(nil), bridge.secret...)
		bridge.mu.Unlock()
		assertAllZero(t, secretBuf)

		// Even with the real nonce, the bridge must be closed.
		if resp, err := postConsume(t, bridge, "", "", bridge.Nonce(), validBody); err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK || bytes.Contains(raw, []byte(secret)) {
				t.Fatal("bridge served secret after circuit breaker tripped")
			}
		}
	})
}

func TestFillBridgeTimeout(t *testing.T) {
	const secret = "timeout-secret-value"
	bridge, err := NewFillBridge("https://example.com", []byte(secret), 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bridge.ErrorCode() == ErrCodeBridgeTimeout {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if bridge.ErrorCode() != ErrCodeBridgeTimeout {
		t.Fatalf("error code = %q, want %q", bridge.ErrorCode(), ErrCodeBridgeTimeout)
	}

	bridge.mu.Lock()
	secretBuf := append([]byte(nil), bridge.secret...)
	bridge.mu.Unlock()
	assertAllZero(t, secretBuf)

	validBody := `{"observed_origin":"https://example.com","element_type":"password","match_count":1}`
	if resp, err := postConsume(t, bridge, "", "", bridge.Nonce(), validBody); err == nil {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK || bytes.Contains(raw, []byte(secret)) {
			t.Fatal("timed-out bridge still served secret")
		}
	}
}

func TestFillOriginValidation(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"https://example.com", "https://example.com", false},
		{"https://Example.COM:8443", "https://example.com:8443", false},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"http://localhost:3000", "http://localhost:3000", false},
		{"http://[::1]:8080", "http://[::1]:8080", false},
		{"", "", true},
		{"https://*.example.com", "", true},
		{"http://example.com", "", true},
		{"http://192.168.1.10:8080", "", true},
		{"https://example.com/login", "", true},
		{"https://example.com?a=1", "", true},
		{"https://user:pass@example.com", "", true},
		{"javascript:alert(1)", "", true},
	}
	for _, tc := range cases {
		got, err := ValidateFillOrigin(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ValidateFillOrigin(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
		}
		if !tc.wantErr && got != tc.want {
			t.Fatalf("ValidateFillOrigin(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestFillBridgeTimerRace(t *testing.T) {
	for i := 0; i < 200; i++ {
		b, err := NewFillBridge("https://example.com", []byte("race-secret"), time.Nanosecond)
		if err != nil {
			t.Fatal(err)
		}
		b.Close()
	}
}

func TestFillBridgeFrameOriginAndPolicyValidation(t *testing.T) {
	t.Run("frame origin required when configured", func(t *testing.T) {
		const secret = "frame-secret\"\\\n\t<>&\u2028ok"
		b, err := NewFillBridgeWithPolicy(FillBridgePolicy{
			ExpectedOrigin:      "https://trusted.example.com",
			ExpectedFrameOrigin: "https://frame.example.com",
		}, []byte(secret), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()

		resp, err := postConsume(t, b, "", "", b.Nonce(), `{"observed_origin":"https://trusted.example.com","observed_frame_origin":"https://frame.example.com","element_type":"password","match_count":1}`)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d, want 200", resp.StatusCode)
		}
		var out struct {
			Value string `json:"value"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Value != secret {
			t.Fatalf("decoded secret mismatch: got=%q err=%v", out.Value, err)
		}
	})

	t.Run("mismatched or unexpected frame origin rejected", func(t *testing.T) {
		b1, err := NewFillBridgeWithPolicy(FillBridgePolicy{
			ExpectedOrigin:      "https://trusted.example.com",
			ExpectedFrameOrigin: "https://frame.example.com",
		}, []byte("s1"), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer b1.Close()
		r1, err := postConsume(t, b1, "", "", b1.Nonce(), `{"observed_origin":"https://trusted.example.com","observed_frame_origin":"https://evil.example.com","element_type":"password","match_count":1}`)
		if err != nil {
			t.Fatal(err)
		}
		r1.Body.Close()
		if r1.StatusCode != http.StatusForbidden || b1.ErrorCode() != ErrCodeOriginMismatch {
			t.Fatalf("b1 status=%d code=%q", r1.StatusCode, b1.ErrorCode())
		}

		b2, err := NewFillBridge("https://trusted.example.com", []byte("s2"), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer b2.Close()
		r2, err := postConsume(t, b2, "", "", b2.Nonce(), `{"observed_origin":"https://trusted.example.com","observed_frame_origin":"https://unexpected.example.com","element_type":"password","match_count":1}`)
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		if r2.StatusCode != http.StatusForbidden || b2.ErrorCode() != ErrCodeOriginMismatch {
			t.Fatalf("b2 status=%d code=%q", r2.StatusCode, b2.ErrorCode())
		}
	})

	t.Run("empty Origin header and OPTIONS preflight trip breaker", func(t *testing.T) {
		b, err := NewFillBridge("https://example.com", []byte("s3"), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		req, _ := http.NewRequest(http.MethodOptions, b.URL(), nil)
		req.Header["Origin"] = []string{""}
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || b.ErrorCode() != ErrCodeBridgeRejected {
			t.Fatalf("preflight status=%d code=%q", resp.StatusCode, b.ErrorCode())
		}
	})

	t.Run("match_count and element_type enforced on Go bridge", func(t *testing.T) {
		b1, _ := NewFillBridge("https://example.com", []byte("s4"), 5*time.Second)
		defer b1.Close()
		r1, err := postConsume(t, b1, "", "", b1.Nonce(), `{"observed_origin":"https://example.com","element_type":"password","match_count":2}`)
		if err != nil {
			t.Fatal(err)
		}
		r1.Body.Close()
		if r1.StatusCode != http.StatusForbidden || b1.ErrorCode() != ErrCodeBridgeRejected {
			t.Fatalf("match_count=2 status=%d code=%q", r1.StatusCode, b1.ErrorCode())
		}

		b2, _ := NewFillBridge("https://example.com", []byte("s5"), 5*time.Second)
		defer b2.Close()
		r2, err := postConsume(t, b2, "", "", b2.Nonce(), `{"observed_origin":"https://example.com","element_type":"text","match_count":1}`)
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		if r2.StatusCode != http.StatusForbidden || b2.ErrorCode() != ErrCodeNonPasswordTarget {
			t.Fatalf("text without allowNonPassword status=%d code=%q", r2.StatusCode, b2.ErrorCode())
		}
	})

	t.Run("timeout error code not overwritten by late bad host", func(t *testing.T) {
		b, _ := NewFillBridge("https://example.com", []byte("s6"), 50*time.Millisecond)
		defer b.Close()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) && b.ErrorCode() == "" {
			time.Sleep(10 * time.Millisecond)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, b.URL(), nil)
		req.Host = "evil.example.com"
		b.ServeHTTP(rec, req)
		if b.ErrorCode() != ErrCodeBridgeTimeout {
			t.Fatalf("error code overwritten: got %q, want %q", b.ErrorCode(), ErrCodeBridgeTimeout)
		}
	})
}

func TestMarshalSecretJSONBytesNoRealloc(t *testing.T) {
	cases := [][]byte{
		[]byte("Pass&Word<123>\"\\\t\r\n\b\f\x00\x01\x1f"),
		[]byte("&&&&<<<<>>>>\x00\x02\x03\x1b\u2028\u2029中文"),
		append([]byte("bad-utf8-&<>"), 0xff, 0xfe, 0x00),
	}
	for _, secret := range cases {
		wantCap := len(secret)*6 + 16
		payload := marshalSecretJSONBytes(secret)
		if cap(payload) != wantCap {
			t.Fatalf("marshalSecretJSONBytes reallocated: cap=%d, want %d (len=%d)", cap(payload), wantCap, len(payload))
		}
		var out struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(payload, &out); err != nil {
			t.Fatalf("json.Unmarshal failed: %v (%q)", err, string(payload))
		}
		stdJSON, err := json.Marshal(struct {
			Value string `json:"value"`
		}{Value: string(secret)})
		if err != nil {
			t.Fatalf("std json.Marshal failed: %v", err)
		}
		var wantOut struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(stdJSON, &wantOut); err != nil {
			t.Fatalf("unmarshal stdJSON: %v", err)
		}
		if out.Value != wantOut.Value {
			t.Fatalf("decoded value = %q, want %q", out.Value, wantOut.Value)
		}
		ClearBytes(payload)
		assertAllZero(t, payload)
	}
}

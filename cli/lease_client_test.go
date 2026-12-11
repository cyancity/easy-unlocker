package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestClientRequestDowngradesOnOldBroker400(t *testing.T) {
	var attempts atomic.Int32
	var seen []protocol.Request

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/request" {
			http.NotFound(w, r)
			return
		}
		var req protocol.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		seen = append(seen, req)
		n := attempts.Add(1)
		if n == 1 {
			// Simulate old broker rejecting unknown field lease_mode with HTTP 400.
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(protocol.Response{Status: "invalid_request", Message: "invalid request body"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(protocol.Response{
			Status:    protocol.StatusApproved,
			Mode:      protocol.ModeWrite,
			RequestID: "req-downgraded",
			Payload:   "v2.dummy",
		})
	}))
	defer srv.Close()

	client := Client{BrokerURL: srv.URL, PairingToken: "dev-tok"}
	resp, err := client.Request(context.Background(), protocol.Request{
		Item:      "openai",
		Mode:      protocol.ModeWrite,
		Purpose:   "downgrade test",
		TTL:       30,
		Delivery:  protocol.DeliveryEphemeral,
		LeaseTTL:  protocol.MaxRevocableLeaseTTLSeconds,
		LeaseMode: protocol.LeaseModeRevocable,
	})
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if resp.Status != protocol.StatusApproved || resp.RequestID != "req-downgraded" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if attempts.Load() != 2 || len(seen) != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
	if seen[0].LeaseMode != protocol.LeaseModeRevocable || seen[0].LeaseTTL != protocol.MaxRevocableLeaseTTLSeconds {
		t.Fatalf("first attempt = %+v, want revocable 30d", seen[0])
	}
	if seen[1].LeaseMode != "" || seen[1].LeaseTTL != protocol.MaxLeaseTTLSeconds {
		t.Fatalf("second attempt = %+v, want stripped lease_mode and ttl clamped to 28800", seen[1])
	}
}

func TestLeaseClientUnlockSelfRevokeAndDiskWriteAudit(t *testing.T) {
	const leaseID = "88888888888888888888888888888888"
	share := randomTestShare(t)
	exp := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)

	var gotAudit protocol.DiskWriteAuditRequest
	var statusMode atomic.Int32 // 0=200, 1=404, 2=429, 3=500

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer dev-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/leases/" + leaseID + "/unlock":
			switch statusMode.Load() {
			case 1:
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"status":"lease_invalid"}`))
			case 2:
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"status":"rate_limited"}`))
			case 3:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"status":"failed"}`))
			default:
				_ = json.NewEncoder(w).Encode(protocol.LeaseUnlockResponse{
					LeaseID:     leaseID,
					BrokerShare: share,
					ExpiresAt:   exp,
					Mode:        protocol.LeaseModeNoDisk,
				})
			}
		case "/v1/leases/" + leaseID + "/self-revoke":
			_ = json.NewEncoder(w).Encode(protocol.LeaseRevokeResponse{Status: "ok", Revoked: 1})
		case "/v1/audit/disk-write":
			if err := json.NewDecoder(r.Body).Decode(&gotAudit); err != nil {
				http.Error(w, "bad", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","event_id":"evt-123"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := Client{BrokerURL: srv.URL, PairingToken: "dev-token"}
	ctx := context.Background()

	// Non-ephemeral unlock must be rejected client-side before network.
	if _, err := client.UnlockLease(ctx, leaseID, protocol.LeaseUnlockRequest{
		Item: "openai", Delivery: protocol.DeliveryFile,
	}); !errors.Is(err, ErrLeaseOnlyEphemeral) {
		t.Fatalf("UnlockLease(file) err=%v, want ErrLeaseOnlyEphemeral", err)
	}

	// 200 OK
	res, err := client.UnlockLease(ctx, leaseID, protocol.LeaseUnlockRequest{
		Item: "openai", Field: protocol.FieldPassword, Delivery: protocol.DeliveryEphemeral, Purpose: "unit",
	})
	if err != nil || res.BrokerShare != share || res.Mode != protocol.LeaseModeNoDisk {
		t.Fatalf("UnlockLease 200 = (%+v, %v)", res, err)
	}

	// 404 -> ErrLeaseRevoked
	statusMode.Store(1)
	if _, err := client.UnlockLease(ctx, leaseID, protocol.LeaseUnlockRequest{
		Item: "openai", Delivery: protocol.DeliveryEphemeral,
	}); !errors.Is(err, ErrLeaseRevoked) {
		t.Fatalf("UnlockLease 404 err=%v, want ErrLeaseRevoked", err)
	}

	// 429 -> ErrLeaseRateLimited
	statusMode.Store(2)
	if _, err := client.UnlockLease(ctx, leaseID, protocol.LeaseUnlockRequest{
		Item: "openai", Delivery: protocol.DeliveryEphemeral,
	}); !errors.Is(err, ErrLeaseRateLimited) {
		t.Fatalf("UnlockLease 429 err=%v, want ErrLeaseRateLimited", err)
	}

	// 500 -> generic fail-closed error
	statusMode.Store(3)
	if _, err := client.UnlockLease(ctx, leaseID, protocol.LeaseUnlockRequest{
		Item: "openai", Delivery: protocol.DeliveryEphemeral,
	}); err == nil || errors.Is(err, ErrLeaseRevoked) {
		t.Fatalf("UnlockLease 500 err=%v, want non-revoked error", err)
	}

	// SelfRevokeLease
	revoked, err := client.SelfRevokeLease(ctx, leaseID)
	if err != nil || revoked != 1 {
		t.Fatalf("SelfRevokeLease = (%d, %v)", revoked, err)
	}

	// ReportDiskWrite
	writtenAt := time.Now().UTC().Format(time.RFC3339)
	evID, err := client.ReportDiskWrite(ctx, protocol.DiskWriteAuditRequest{
		RequestID: "req-dw-1",
		Path:      "/tmp/app/.env",
		EnvKey:    "OPENAI_API_KEY",
		WrittenAt: writtenAt,
	})
	if err != nil || evID != "evt-123" {
		t.Fatalf("ReportDiskWrite = (%q, %v)", evID, err)
	}
	if gotAudit.RequestID != "req-dw-1" || gotAudit.Path != "/tmp/app/.env" || gotAudit.EnvKey != "OPENAI_API_KEY" || gotAudit.WrittenAt != writtenAt {
		t.Fatalf("server received audit = %+v", gotAudit)
	}
}

func TestClientRequestStrict400DowngradeAndNoFalseDowngrade(t *testing.T) {
	t.Run("non-lease_mode 400 ttl error must not retry or clamp lease_ttl", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(protocol.Response{Status: "invalid_request", Message: "ttl is too large"})
		}))
		defer srv.Close()

		client := Client{BrokerURL: srv.URL, PairingToken: "dev-tok"}
		resp, err := client.Request(context.Background(), protocol.Request{
			Item:      "openai",
			Mode:      protocol.ModeWrite,
			Purpose:   "ttl error",
			TTL:       99999,
			Delivery:  protocol.DeliveryEphemeral,
			LeaseTTL:  protocol.MaxRevocableLeaseTTLSeconds,
			LeaseMode: protocol.LeaseModeRevocable,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1 (must not downgrade on ttl error)", attempts.Load())
		}
		if resp.Status != "invalid_request" || resp.Message != "ttl is too large" {
			t.Fatalf("unexpected resp: %+v", resp)
		}
	})

	t.Run("non-JSON proxy 400 must not retry or clamp lease_ttl", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<html>400 Bad Request</html>"))
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		client := Client{BrokerURL: srv.URL, PairingToken: "dev-tok"}
		_, err := client.Request(ctx, protocol.Request{
			Item:      "openai",
			Mode:      protocol.ModeWrite,
			Purpose:   "proxy 400",
			TTL:       30,
			Delivery:  protocol.DeliveryEphemeral,
			LeaseTTL:  protocol.MaxRevocableLeaseTTLSeconds,
			LeaseMode: protocol.LeaseModeRevocable,
		})
		if err == nil {
			t.Fatal("expected error for non-JSON 400")
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1 (must not retry/downgrade non-JSON 400)", attempts.Load())
		}
	})

	t.Run("old broker invalid_request body downgrades once and prints stderr notice", func(t *testing.T) {
		origStderr := os.Stderr
		f, err := os.CreateTemp(t.TempDir(), "stderr-*")
		if err != nil {
			t.Fatal(err)
		}
		os.Stderr = f
		t.Cleanup(func() {
			os.Stderr = origStderr
			_ = f.Close()
		})

		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(protocol.Response{Status: "invalid_request", Message: "invalid request body"})
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.Response{Status: protocol.StatusApproved, RequestID: "ok-1", Payload: "v2.ok"})
		}))
		defer srv.Close()

		client := Client{BrokerURL: srv.URL, PairingToken: "dev-tok"}
		resp, err := client.Request(context.Background(), protocol.Request{
			Item:      "openai",
			Mode:      protocol.ModeWrite,
			Purpose:   "old broker notice",
			TTL:       30,
			Delivery:  protocol.DeliveryEphemeral,
			LeaseTTL:  protocol.MaxRevocableLeaseTTLSeconds,
			LeaseMode: protocol.LeaseModeRevocable,
		})
		if err != nil || resp.Status != protocol.StatusApproved {
			t.Fatalf("downgraded Request = (%+v, %v)", resp, err)
		}
		stderrRaw, _ := os.ReadFile(f.Name())
		if !strings.Contains(string(stderrRaw), "降级") {
			t.Fatalf("expected downgrade notice on stderr, got: %q", string(stderrRaw))
		}
	})
}

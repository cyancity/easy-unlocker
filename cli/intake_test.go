package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

const testIntakePub = "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"
const testIntakePubOther = "ZCD1sVfFRP8OOW1uQc1Gm1Bw2nqB0v3i8cDg8aVIeQs"

func TestIntakePinSaveLoadAndMismatchFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "intake.json")
	if err := SaveIntakePin(path, "scope-a", testIntakePub); err != nil {
		t.Fatal(err)
	}
	pin, err := FindIntakePin(path, "scope-a")
	if err != nil {
		t.Fatal(err)
	}
	if pin.IntakePub != testIntakePub || pin.PinnedAt == "" {
		t.Fatalf("unexpected pin: %+v", pin)
	}
	if err := SaveIntakePin(path, "scope-a", testIntakePub); err != nil {
		t.Fatalf("same key must be idempotent: %v", err)
	}
	if err := SaveIntakePin(path, "scope-a", testIntakePubOther); !errors.Is(err, ErrIntakePinMismatch) {
		t.Fatalf("different key must fail closed, got %v", err)
	}
	pin, err = FindIntakePin(path, "scope-a")
	if err != nil || pin.IntakePub != testIntakePub {
		t.Fatalf("mismatch overwrote pin: %+v err=%v", pin, err)
	}
	if _, err := FindIntakePin(path, "scope-b"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("other scope must not see pin: %v", err)
	}
}

func TestPinIntakeKeyFromGrantUsesBrokerTokenScope(t *testing.T) {
	configDir := t.TempDir()
	if err := os.Chmod(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config")
	if err := PinIntakeKeyFromGrant(configPath, "https://broker.example.com/", "device-token-1", testIntakePub); err != nil {
		t.Fatal(err)
	}
	scope := LeaseScopeID("https://broker.example.com/", "device-token-1")
	pin, err := FindIntakePin(IntakePinPath(configPath), scope)
	if err != nil || pin.IntakePub != testIntakePub {
		t.Fatalf("grant pin missing: %+v err=%v", pin, err)
	}
	otherScope := LeaseScopeID("https://broker.example.com/", "device-token-2")
	if _, err := FindIntakePin(IntakePinPath(configPath), otherScope); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pin leaked across device scopes: %v", err)
	}
}

func TestFetchIntakeKeyValidatesAndUsesDeviceToken(t *testing.T) {
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/vault/intake-key" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]string{"intake_pub": testIntakePub, "updated_at": "2026-01-02T03:04:05Z"})
	}))
	defer server.Close()
	out, err := (Client{BrokerURL: server.URL, PairingToken: "device-token", NoProxy: true}).FetchIntakeKey(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out.IntakePub != testIntakePub || gotAuth != "Bearer device-token" {
		t.Fatalf("unexpected response/auth: %+v %q", out, gotAuth)
	}
}

func TestFetchIntakeKeyRejectsInvalidKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"intake_pub": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"})
	}))
	defer server.Close()
	if _, err := (Client{BrokerURL: server.URL, PairingToken: "device-token", NoProxy: true}).FetchIntakeKey(context.Background()); err == nil {
		t.Fatal("low-order intake key accepted")
	}
}

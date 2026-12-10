package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func shortSocketDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "eu-a-*")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestLeaseAgentLifecycleExpiryRevokeScopeAndSentinelRedaction(t *testing.T) {
	const sentinel = "LEASE_SENTINEL_VALUE_994422"
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")
	logPath := filepath.Join(dir, "lease.log")

	var mu sync.Mutex
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	agent, err := StartLeaseAgent(LeaseAgentConfig{
		SocketPath:  sockPath,
		LogPath:     logPath,
		IdleTimeout: 5 * time.Second,
		Now:         nowFn,
	})
	if err != nil {
		t.Fatalf("StartLeaseAgent: %v", err)
	}
	defer agent.Close()

	client := AgentClient{SocketPath: sockPath}
	if err := client.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	scopeDir := filepath.Join(dir, "project-a")
	subDir := filepath.Join(scopeDir, "sub")
	otherDir := filepath.Join(dir, "project-b")
	_ = os.MkdirAll(subDir, 0o700)
	_ = os.MkdirAll(otherDir, 0o700)

	leaseID, _, err := client.Put([]LeaseEntryInput{
		{Env: "API_TOKEN", Item: "api-item", Value: sentinel},
	}, 60, "example-host", scopeDir)
	if err != nil || leaseID == "" {
		t.Fatalf("Put: id=%q err=%v", leaseID, err)
	}

	// Hit inside scopeDir and subdirectory.
	vals, err := client.Get([]string{"API_TOKEN"}, subDir)
	if err != nil || vals["API_TOKEN"] != sentinel {
		t.Fatalf("Get inside scope = (%v, %v)", vals, err)
	}

	// Miss outside scopeDir.
	valsOut, err := client.Get([]string{"API_TOKEN"}, otherDir)
	if err != nil || len(valsOut) != 0 {
		t.Fatalf("Get outside scope should miss, got (%v, %v)", valsOut, err)
	}

	// List must never expose secret values.
	leases, err := client.List()
	if err != nil || len(leases) != 1 || leases[0].ID != leaseID {
		t.Fatalf("List = (%+v, %v)", leases, err)
	}
	listJSON, _ := json.Marshal(leases)
	if strings.Contains(string(listJSON), sentinel) {
		t.Fatalf("lease list leaked sentinel: %s", listJSON)
	}

	// lease.log must record hit metadata and NEVER contain sentinel value.
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read lease.log: %v", err)
	}
	if !strings.Contains(string(logBytes), leaseID) || !strings.Contains(string(logBytes), "API_TOKEN") {
		t.Fatalf("lease.log missing expected metadata: %s", logBytes)
	}
	if strings.Contains(string(logBytes), sentinel) {
		t.Fatalf("lease.log leaked sentinel value: %s", logBytes)
	}

	// Expiry causes miss.
	mu.Lock()
	now = now.Add(61 * time.Second)
	mu.Unlock()
	valsExp, err := client.Get([]string{"API_TOKEN"}, subDir)
	if err == nil && len(valsExp) != 0 {
		t.Fatalf("expired lease should not hit: %v", valsExp)
	}

	// Agent auto-exits after last lease expires.
	select {
	case <-agent.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("agent did not auto-exit after all leases expired")
	}
}

func TestLeaseAgentRevokeClearsAndStopsHitting(t *testing.T) {
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")
	agent, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	client := AgentClient{SocketPath: sockPath}
	id, _, err := client.Put([]LeaseEntryInput{{Env: "K", Item: "k", Value: "v1"}}, 300, "host", "")
	if err != nil {
		t.Fatal(err)
	}
	removed, err := client.Revoke(id, false)
	if err != nil || removed != 1 {
		t.Fatalf("Revoke = (%d, %v)", removed, err)
	}
	vals, err := client.Get([]string{"K"}, dir)
	if err == nil && len(vals) != 0 {
		t.Fatalf("revoked lease still hit: %v", vals)
	}
}

func TestLeaseAgentRefusesToStartWhenDirProtectionFails(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "agent.sock")
	_, err := StartLeaseAgent(LeaseAgentConfig{
		SocketPath: sockPath,
		CheckDirFn: func(string) error {
			return errors.New("simulated permission protection failure")
		},
	})
	if err == nil {
		t.Fatal("expected StartLeaseAgent to fail closed when directory protection fails")
	}
	if _, statErr := os.Stat(sockPath); !os.IsNotExist(statErr) {
		t.Fatalf("socket should not exist after failed start: %v", statErr)
	}
}

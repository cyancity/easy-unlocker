package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func shortSocketDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if runtime.GOOS == "windows" {
		// Use short directory directly under %TEMP% so <dir>\agent.sock stays well under the 108-byte AF_UNIX sun_path limit.
		base = ""
	}
	dir, err := os.MkdirTemp(base, "eu-*")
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

	q := []LeaseQuery{{Env: "API_TOKEN", Item: "api-item"}}

	// Hit inside scopeDir and subdirectory.
	vals, err := client.Get(q, subDir)
	if err != nil || vals["API_TOKEN"] != sentinel {
		t.Fatalf("Get inside scope = (%v, %v)", vals, err)
	}

	// Miss outside scopeDir.
	valsOut, err := client.Get(q, otherDir)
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
	valsExp, err := client.Get(q, subDir)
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
	vals, err := client.Get([]LeaseQuery{{Env: "K", Item: "k"}}, dir)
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

func TestAgentClientAndServerRejectPermissiveSymlinkAndWorldWritableSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode/symlink permission check")
	}
	const sentinel = "HIJACK_SENTINEL_SECRET_7788"

	// 1) Permissive directory (0755) with a decoy listener pretending to be agent.
	pubDir := shortSocketDir(t)
	if err := os.Chmod(pubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pubSock := filepath.Join(pubDir, "agent.sock")
	var received atomic.Int32
	decoy, err := net.Listen("unix", pubSock)
	if err != nil {
		t.Fatal(err)
	}
	defer decoy.Close()
	_ = os.Chmod(pubSock, 0o666)
	go func() {
		for {
			c, aerr := decoy.Accept()
			if aerr != nil {
				return
			}
			received.Add(1)
			sc := bufio.NewScanner(c)
			_ = sc.Scan()
			_, _ = c.Write([]byte(`{"ok":true}` + "\n"))
			_ = c.Close()
		}
	}()

	client := AgentClient{SocketPath: pubSock}
	if err := client.Ping(); err == nil {
		t.Fatal("AgentClient.Ping accepted permissive 0755 directory")
	}
	if _, _, err := client.Put([]LeaseEntryInput{{Env: "SECRET", Item: "item", Value: sentinel}}, 60, "host", ""); err == nil {
		t.Fatal("AgentClient.Put accepted permissive 0755 directory")
	}
	if err := client.EnsureRunning(filepath.Join(pubDir, "config")); err == nil {
		t.Fatal("AgentClient.EnsureRunning accepted permissive 0755 directory")
	}
	if received.Load() != 0 {
		t.Fatalf("decoy socket received %d connections despite permissive dir", received.Load())
	}

	// StartLeaseAgent must also fail closed on 0755 dir.
	if _, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: filepath.Join(pubDir, "other.sock")}); err == nil {
		t.Fatal("StartLeaseAgent accepted permissive 0755 directory")
	}

	// 2) Symlinked directory pointing to a 0700 directory must be rejected by both server and client.
	realDir := shortSocketDir(t)
	linkParent := shortSocketDir(t)
	linkDir := filepath.Join(linkParent, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	linkSock := filepath.Join(linkDir, "agent.sock")
	if _, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: linkSock}); err == nil {
		t.Fatal("StartLeaseAgent accepted symlinked directory")
	}
	if err := (AgentClient{SocketPath: linkSock}).Ping(); err == nil {
		t.Fatal("AgentClient.Ping accepted symlinked directory")
	}

	// 3) Private 0700 dir, but world-writable 0666 socket file must be rejected by AgentClient.
	privDir := shortSocketDir(t)
	badSock := filepath.Join(privDir, "agent.sock")
	decoy2, err := net.Listen("unix", badSock)
	if err != nil {
		t.Fatal(err)
	}
	defer decoy2.Close()
	if err := os.Chmod(badSock, 0o666); err != nil {
		t.Fatal(err)
	}
	var received2 atomic.Int32
	go func() {
		for {
			c, aerr := decoy2.Accept()
			if aerr != nil {
				return
			}
			received2.Add(1)
			_ = c.Close()
		}
	}()
	if _, _, err := (AgentClient{SocketPath: badSock}).Put([]LeaseEntryInput{{Env: "K", Item: "k", Value: sentinel}}, 60, "h", ""); err == nil {
		t.Fatal("AgentClient.Put accepted world-writable 0666 socket")
	}
	if received2.Load() != 0 {
		t.Fatalf("world-writable socket received %d connections", received2.Load())
	}
}

func TestLeaseAgentMatchesEnvItemAndFieldStrictly(t *testing.T) {
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")
	agent, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	client := AgentClient{SocketPath: sockPath}
	if _, _, err := client.Put([]LeaseEntryInput{
		{Env: "API_KEY", Item: "staging-key", Field: "", Value: "STAGING_VAL"},
		{Env: "DEPLOY_KEY", Item: "deploy", Field: "password", Value: "DEPLOY_PW"},
		{Env: "DEPLOY_KEY", Item: "deploy", Field: "note", Value: "DEPLOY_NOTE"},
		{Env: "", Item: "cf-token", Field: "", Value: "CF_HYPHEN_VAL"},
	}, 300, "host", ""); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Exact (item, field) hits across env->run, run->env, and alternate env names for the same vault item.
	vals, err := client.Get([]LeaseQuery{
		{Env: "API_KEY", Item: "staging-key", Field: ""},
		{Env: "OTHER_ENV", Item: "staging-key", Field: ""},
		{Env: "DEPLOY_KEY", Item: "deploy", Field: "note"},
		{Env: "", Item: "cf-token", Field: ""},
		{Env: "CF_TOKEN", Item: "cf-token", Field: ""},
	}, dir)
	if err != nil {
		t.Fatalf("Get exact: %v", err)
	}
	if vals["API_KEY"] != "STAGING_VAL" || vals["OTHER_ENV"] != "STAGING_VAL" || vals["DEPLOY_KEY"] != "DEPLOY_NOTE" || vals["cf-token"] != "CF_HYPHEN_VAL" || vals["CF_TOKEN"] != "CF_HYPHEN_VAL" {
		t.Fatalf("unexpected exact hits: %v", vals)
	}

	// Password field returns password, not note.
	pwVals, err := client.Get([]LeaseQuery{{Env: "DEPLOY_KEY", Item: "deploy", Field: "password"}}, dir)
	if err != nil || pwVals["DEPLOY_KEY"] != "DEPLOY_PW" {
		t.Fatalf("Get password field = (%v, %v)", pwVals, err)
	}

	// Mismatched item or field MUST miss (even when sharing the same env name).
	missVals, err := client.Get([]LeaseQuery{
		{Env: "API_KEY", Item: "prod-key", Field: ""},
		{Env: "API_KEY", Item: "staging-key", Field: "note"},
		{Env: "DEPLOY_KEY", Item: "deploy", Field: ""},
		{Env: "", Item: "other-token", Field: ""},
	}, dir)
	if err != nil {
		t.Fatalf("Get mismatch: %v", err)
	}
	if len(missVals) != 0 {
		t.Fatalf("expected all mismatched queries to miss, got %v", missVals)
	}
}

func TestLeaseAgentCloseRaceProtectsNewerSocketAndRejectsPut(t *testing.T) {
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")

	agent1, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("StartLeaseAgent 1: %v", err)
	}

	// Simulate race: agent1 stops listening, agent2 takes over the same path before agent1.Close removes socket.
	_ = agent1.listener.Close()
	agent2, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("StartLeaseAgent 2: %v", err)
	}
	defer agent2.Close()

	// Closing agent1 must NOT remove agent2's socket.
	agent1.Close()

	client := AgentClient{SocketPath: sockPath}
	if err := client.Ping(); err != nil {
		t.Fatalf("agent2 socket broke after agent1.Close: %v", err)
	}
	if _, _, err := client.Put([]LeaseEntryInput{{Env: "K", Item: "item-k", Value: "ok"}}, 60, "host", ""); err != nil {
		t.Fatalf("Put on agent2 after agent1.Close: %v", err)
	}

	// Put dispatched directly on already-closed agent1 must return error, never OK.
	resp := agent1.dispatch(agentRequest{
		Op:         "put",
		TTLSeconds: 60,
		Items:      []LeaseEntryInput{{Env: "X", Item: "x", Value: "v"}},
	})
	if resp.OK || resp.Error != errAgentClosing {
		t.Fatalf("put on closed agent = %+v, want OK=false error=%q", resp, errAgentClosing)
	}
}

func TestLeaseAgentConcurrentStartSingleWinner(t *testing.T) {
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")

	const workers = 6
	var wg sync.WaitGroup
	var winnersMu sync.Mutex
	var winners []*LeaseAgent
	var alreadyRunning atomic.Int32
	var otherErrs []error

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ag, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
			if err == nil {
				winnersMu.Lock()
				winners = append(winners, ag)
				winnersMu.Unlock()
				return
			}
			if strings.Contains(err.Error(), "agent already running") {
				alreadyRunning.Add(1)
				return
			}
			winnersMu.Lock()
			otherErrs = append(otherErrs, err)
			winnersMu.Unlock()
		}()
	}
	wg.Wait()
	for _, ag := range winners {
		defer ag.Close()
	}
	if len(otherErrs) != 0 {
		t.Fatalf("unexpected concurrent start errors: %v", otherErrs)
	}
	if len(winners) != 1 || alreadyRunning.Load() != workers-1 {
		t.Fatalf("winners=%d alreadyRunning=%d, want 1 and %d", len(winners), alreadyRunning.Load(), workers-1)
	}
	if err := (AgentClient{SocketPath: sockPath}).Ping(); err != nil {
		t.Fatalf("winning agent unreachable: %v", err)
	}
}

func TestAgentRejectsOverlongSocketPath(t *testing.T) {
	longDir := filepath.Join(t.TempDir(), strings.Repeat("a", 110))
	sockPath := filepath.Join(longDir, "agent.sock")
	if len(sockPath) <= maxAgentSocketPathBytes {
		t.Fatalf("test setup error: len(%q) = %d, want > %d", sockPath, len(sockPath), maxAgentSocketPathBytes)
	}
	if _, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath}); err == nil || !strings.Contains(err.Error(), "路径过长") {
		t.Fatalf("StartLeaseAgent overlong path = %v, want explicit 路径过长 error", err)
	}
	client := AgentClient{SocketPath: sockPath}
	if err := client.Ping(); err == nil || !strings.Contains(err.Error(), "路径过长") {
		t.Fatalf("AgentClient.Ping overlong path = %v, want explicit 路径过长 error", err)
	}
	if err := client.EnsureRunning(filepath.Join(longDir, "config")); err == nil || !strings.Contains(err.Error(), "路径过长") {
		t.Fatalf("AgentClient.EnsureRunning overlong path = %v, want explicit 路径过长 error", err)
	}
}

func TestLeaseAgentTakesOverClosingAgentImmediately(t *testing.T) {
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")
	agent1, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer agent1.Close()

	// Simulate reaper marking agent1 closed before finishClose shuts down its listener.
	agent1.mu.Lock()
	agent1.markClosedLocked()
	agent1.mu.Unlock()

	agent2, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("expected StartLeaseAgent to take over closing agent immediately, got: %v", err)
	}
	defer agent2.Close()

	if err := (AgentClient{SocketPath: sockPath}).Ping(); err != nil {
		t.Fatalf("replacement agent Ping failed: %v", err)
	}
}

func TestLeaseAgentG3AuthScopeIsolation(t *testing.T) {
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")
	cfgA := filepath.Join(dir, "tenant-a.conf")
	cfgB := filepath.Join(dir, "tenant-b.conf")
	agent, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	clientA := NewAgentClientWithScope(cfgA, "https://broker-a.example.com/", "token-a")
	clientASame := NewAgentClientWithScope(cfgA, "https://broker-a.example.com", "token-a")
	clientBDiffToken := NewAgentClientWithScope(cfgB, "https://broker-a.example.com", "token-b")
	clientBDiffBroker := NewAgentClientWithScope(cfgB, "https://broker-b.example.com", "token-a")

	if _, _, err := clientA.Put([]LeaseEntryInput{
		{Env: "API_KEY", Item: "shared-item", Value: "secret-tenant-a"},
	}, 120, "host", dir); err != nil {
		t.Fatalf("clientA Put: %v", err)
	}

	gotSame, err := clientASame.Get([]LeaseQuery{{Env: "API_KEY", Item: "shared-item"}}, dir)
	if err != nil || gotSame["API_KEY"] != "secret-tenant-a" {
		t.Fatalf("same scope Get = (%v, %v), want secret-tenant-a", gotSame, err)
	}
	gotDiffToken, err := clientBDiffToken.Get([]LeaseQuery{{Env: "API_KEY", Item: "shared-item"}}, dir)
	if err != nil || len(gotDiffToken) != 0 {
		t.Fatalf("different token scope must miss, got (%v, %v)", gotDiffToken, err)
	}
	gotDiffBroker, err := clientBDiffBroker.Get([]LeaseQuery{{Env: "API_KEY", Item: "shared-item"}}, dir)
	if err != nil || len(gotDiffBroker) != 0 {
		t.Fatalf("different broker scope must miss, got (%v, %v)", gotDiffBroker, err)
	}
}

func TestLeaseAgentG5WipesAndExitsWhenDirWidened(t *testing.T) {
	// 1) Missing socket in private directory returns ErrAgentNotRunning.
	emptyDir := shortSocketDir(t)
	missingClient := AgentClient{SocketPath: filepath.Join(emptyDir, "agent.sock")}
	if _, err := missingClient.List(); !errors.Is(err, ErrAgentNotRunning) {
		t.Fatalf("missing socket List err = %v, want ErrAgentNotRunning", err)
	}

	// 2) Server re-checks dir privacy on each connection; if privacy fails, wipes all leases and exits.
	dir := shortSocketDir(t)
	sockPath := filepath.Join(dir, "agent.sock")
	var widened atomic.Bool
	agent, err := StartLeaseAgent(LeaseAgentConfig{
		SocketPath:  sockPath,
		IdleTimeout: 5 * time.Second,
		CheckDirFn: func(string) error {
			if widened.Load() {
				return errors.New("simulated widened dir")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	client := AgentClient{SocketPath: sockPath}
	if _, _, err := client.Put([]LeaseEntryInput{
		{Env: "SECRET", Item: "sec", Value: "sentinel-g5"},
	}, 120, "host", dir); err != nil {
		t.Fatalf("Put: %v", err)
	}

	widened.Store(true)
	_, err = client.Get([]LeaseQuery{{Env: "SECRET", Item: "sec"}}, dir)
	if err == nil || errors.Is(err, ErrAgentNotRunning) {
		t.Fatalf("widened dir Get err = %v, want non-ErrAgentNotRunning security error", err)
	}
	select {
	case <-agent.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("agent did not exit after directory privacy violation")
	}
	agent.mu.Lock()
	remaining := len(agent.leases)
	agent.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("agent still holds %d leases after privacy violation, want 0", remaining)
	}
}

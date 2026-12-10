package cli

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const (
	defaultAgentIdleTimeout = 30 * time.Second
	maxAgentLineBytes       = 1 << 20
)

// AgentSocketPath returns the AF_UNIX socket path alongside the config file.
func AgentSocketPath(configPath string) string {
	resolved := DefaultConfigPath(configPath)
	if resolved == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(resolved), "agent.sock")
}

// LeaseLogPath returns the lease hit audit log path alongside the config file.
func LeaseLogPath(configPath string) string {
	resolved := DefaultConfigPath(configPath)
	if resolved == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(resolved), "lease.log")
}

type LeaseEntryInput struct {
	Env   string `json:"env"`
	Item  string `json:"item"`
	Value string `json:"value"`
}

type LeaseSummary struct {
	ID               string   `json:"id"`
	Envs             []string `json:"envs"`
	Items            []string `json:"items"`
	ExpiresAt        string   `json:"expires_at"`
	RemainingSeconds int      `json:"remaining_seconds"`
	Host             string   `json:"host,omitempty"`
	ScopeDir         string   `json:"scope_dir,omitempty"`
}

type agentRequest struct {
	Op         string            `json:"op"`
	Items      []LeaseEntryInput `json:"items,omitempty"`
	TTLSeconds int               `json:"ttl_seconds,omitempty"`
	Host       string            `json:"host,omitempty"`
	ScopeDir   string            `json:"scope_dir,omitempty"`
	Envs       []string          `json:"envs,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	ID         string            `json:"id,omitempty"`
	All        bool              `json:"all,omitempty"`
}

type agentResponse struct {
	OK        bool              `json:"ok"`
	Error     string            `json:"error,omitempty"`
	LeaseID   string            `json:"lease_id,omitempty"`
	ExpiresAt string            `json:"expires_at,omitempty"`
	Values    map[string]string `json:"values,omitempty"`
	Leases    []LeaseSummary    `json:"leases,omitempty"`
	Removed   int               `json:"removed,omitempty"`
}

type storedLease struct {
	id        string
	values    map[string][]byte
	items     map[string]string
	expiresAt time.Time
	host      string
	scopeDir  string
}

func (l *storedLease) clear() {
	for k, v := range l.values {
		ClearBytes(v)
		delete(l.values, k)
	}
}

// LeaseAgent holds short-lived credential leases strictly in process memory over AF_UNIX IPC.
type LeaseAgent struct {
	sockPath    string
	logPath     string
	idleTimeout time.Duration
	nowFn       func() time.Time

	listener net.Listener
	mu       sync.Mutex
	leases   map[string]*storedLease
	hadLease bool
	closed   bool
	doneCh   chan struct{}
}

type LeaseAgentConfig struct {
	SocketPath  string
	LogPath     string
	IdleTimeout time.Duration
	Now         func() time.Time
	// EnforceDirCheck allows tests to verify fail-closed directory permission checks.
	CheckDirFn func(string) error
}

func StartLeaseAgent(cfg LeaseAgentConfig) (*LeaseAgent, error) {
	if strings.TrimSpace(cfg.SocketPath) == "" {
		return nil, errors.New("agent socket path is required")
	}
	dir := filepath.Dir(cfg.SocketPath)
	checkDir := cfg.CheckDirFn
	if checkDir == nil {
		checkDir = ensurePrivateAgentDir
	}
	if err := checkDir(dir); err != nil {
		return nil, fmt.Errorf("agent 目录权限保护失败（拒绝启动）: %w", err)
	}
	// If another live agent is already listening, refuse to clobber its socket.
	if conn, err := net.DialTimeout("unix", cfg.SocketPath, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		return nil, errors.New("agent already running")
	}
	_ = os.Remove(cfg.SocketPath)

	listener, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		return nil, fmt.Errorf("无法监听 agent socket: %w", err)
	}
	if err := hardenAgentSocket(cfg.SocketPath); err != nil {
		_ = listener.Close()
		_ = os.Remove(cfg.SocketPath)
		return nil, fmt.Errorf("无法保护 agent socket: %w", err)
	}
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = defaultAgentIdleTimeout
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	agent := &LeaseAgent{
		sockPath:    cfg.SocketPath,
		logPath:     cfg.LogPath,
		idleTimeout: idle,
		nowFn:       nowFn,
		listener:    listener,
		leases:      make(map[string]*storedLease),
		doneCh:      make(chan struct{}),
	}
	go agent.serve()
	go agent.reaper()
	return agent, nil
}

func (a *LeaseAgent) Done() <-chan struct{} {
	return a.doneCh
}

func (a *LeaseAgent) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	for id, lease := range a.leases {
		lease.clear()
		delete(a.leases, id)
	}
	a.mu.Unlock()
	_ = a.listener.Close()
	_ = os.Remove(a.sockPath)
	close(a.doneCh)
}

func (a *LeaseAgent) serve() {
	for {
		conn, err := a.listener.Accept()
		if err != nil {
			return
		}
		go a.handleConn(conn)
	}
}

func (a *LeaseAgent) reaper() {
	started := a.nowFn()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-a.doneCh:
			return
		case <-ticker.C:
			now := a.nowFn()
			shouldStop := false
			a.mu.Lock()
			for id, lease := range a.leases {
				if !lease.expiresAt.After(now) {
					lease.clear()
					delete(a.leases, id)
				}
			}
			if len(a.leases) == 0 && (a.hadLease || now.Sub(started) >= a.idleTimeout) {
				shouldStop = true
			}
			a.mu.Unlock()
			if shouldStop {
				a.Close()
				return
			}
		}
	}
}

func (a *LeaseAgent) handleConn(conn net.Conn) {
	defer conn.Close()
	if err := verifyAgentPeer(conn); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), maxAgentLineBytes)
	if !scanner.Scan() {
		return
	}
	var req agentRequest
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		writeAgentResp(conn, agentResponse{OK: false, Error: "invalid request"})
		return
	}
	resp := a.dispatch(req)
	writeAgentResp(conn, resp)
}

func writeAgentResp(conn net.Conn, resp agentResponse) {
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	defer ClearBytes(raw)
	_, _ = conn.Write(append(raw, '\n'))
}

func (a *LeaseAgent) dispatch(req agentRequest) agentResponse {
	now := a.nowFn()
	switch req.Op {
	case "ping":
		return agentResponse{OK: true}
	case "put":
		if req.TTLSeconds < 1 || req.TTLSeconds > protocol.MaxLeaseTTLSeconds || len(req.Items) == 0 {
			return agentResponse{OK: false, Error: "invalid lease put"}
		}
		idBytes := make([]byte, 6)
		if _, err := rand.Read(idBytes); err != nil {
			return agentResponse{OK: false, Error: "cannot allocate lease id"}
		}
		id := hex.EncodeToString(idBytes)
		values := make(map[string][]byte, len(req.Items))
		items := make(map[string]string, len(req.Items))
		for _, it := range req.Items {
			if err := protocol.ValidateEnvName(it.Env); err != nil {
				return agentResponse{OK: false, Error: "invalid env name"}
			}
			values[it.Env] = []byte(it.Value)
			items[it.Env] = it.Item
		}
		scopeDir := cleanScopeDir(req.ScopeDir)
		expires := now.Add(time.Duration(req.TTLSeconds) * time.Second)
		a.mu.Lock()
		a.leases[id] = &storedLease{
			id:        id,
			values:    values,
			items:     items,
			expiresAt: expires,
			host:      req.Host,
			scopeDir:  scopeDir,
		}
		a.hadLease = true
		a.mu.Unlock()
		return agentResponse{OK: true, LeaseID: id, ExpiresAt: expires.Format(time.RFC3339)}
	case "get":
		cwd := cleanScopeDir(req.Cwd)
		found := make(map[string]string)
		hits := make(map[string][]string) // leaseID -> envs
		a.mu.Lock()
		// Prefer leases expiring latest when multiple cover the same env.
		active := make([]*storedLease, 0, len(a.leases))
		for id, lease := range a.leases {
			if !lease.expiresAt.After(now) {
				lease.clear()
				delete(a.leases, id)
				continue
			}
			active = append(active, lease)
		}
		sort.Slice(active, func(i, j int) bool { return active[i].expiresAt.After(active[j].expiresAt) })
		for _, env := range req.Envs {
			for _, lease := range active {
				if !withinScopeDir(lease.scopeDir, cwd) {
					continue
				}
				if val, ok := lease.values[env]; ok {
					found[env] = string(val)
					hits[lease.id] = append(hits[lease.id], env)
					break
				}
			}
		}
		a.mu.Unlock()
		for leaseID, envs := range hits {
			a.appendLeaseLog(now, leaseID, envs, cwd)
		}
		return agentResponse{OK: true, Values: found}
	case "list":
		a.mu.Lock()
		out := make([]LeaseSummary, 0, len(a.leases))
		for id, lease := range a.leases {
			if !lease.expiresAt.After(now) {
				lease.clear()
				delete(a.leases, id)
				continue
			}
			envs := make([]string, 0, len(lease.values))
			items := make([]string, 0, len(lease.items))
			for k := range lease.values {
				envs = append(envs, k)
			}
			sort.Strings(envs)
			for _, k := range envs {
				items = append(items, lease.items[k])
			}
			rem := int(lease.expiresAt.Sub(now).Seconds())
			if rem < 0 {
				rem = 0
			}
			out = append(out, LeaseSummary{
				ID:               lease.id,
				Envs:             envs,
				Items:            items,
				ExpiresAt:        lease.expiresAt.Format(time.RFC3339),
				RemainingSeconds: rem,
				Host:             lease.host,
				ScopeDir:         lease.scopeDir,
			})
		}
		a.mu.Unlock()
		sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt < out[j].ExpiresAt })
		return agentResponse{OK: true, Leases: out}
	case "revoke":
		removed := 0
		a.mu.Lock()
		if req.All {
			for id, lease := range a.leases {
				lease.clear()
				delete(a.leases, id)
				removed++
			}
		} else if lease, ok := a.leases[strings.TrimSpace(req.ID)]; ok {
			lease.clear()
			delete(a.leases, lease.id)
			removed = 1
		}
		a.mu.Unlock()
		return agentResponse{OK: true, Removed: removed}
	default:
		return agentResponse{OK: false, Error: "unknown operation"}
	}
}

func (a *LeaseAgent) appendLeaseLog(now time.Time, leaseID string, envs []string, cwd string) {
	if strings.TrimSpace(a.logPath) == "" {
		return
	}
	f, err := os.OpenFile(a.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	_ = hardenPrivateFile(a.logPath)
	sort.Strings(envs)
	line, err := json.Marshal(struct {
		Time    string   `json:"time"`
		LeaseID string   `json:"lease_id"`
		Envs    []string `json:"envs"`
		Cwd     string   `json:"cwd,omitempty"`
	}{
		Time:    now.Format(time.RFC3339),
		LeaseID: leaseID,
		Envs:    envs,
		Cwd:     cwd,
	})
	if err == nil {
		_, _ = f.Write(append(line, '\n'))
	}
}

func cleanScopeDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(trimmed)
}

func withinScopeDir(scopeDir, cwd string) bool {
	if scopeDir == "" {
		return true
	}
	if cwd == "" {
		return false
	}
	rel, err := filepath.Rel(scopeDir, cwd)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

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
	errAgentClosing         = "agent closing"
)

// LeaseAgent holds short-lived credential leases strictly in process memory over AF_UNIX IPC.
type LeaseAgent struct {
	sockPath    string
	sockInfo    os.FileInfo
	logPath     string
	idleTimeout time.Duration
	nowFn       func() time.Time

	listener  net.Listener
	mu        sync.Mutex
	leases    map[string]*storedLease
	hadLease  bool
	closed    bool
	closeOnce sync.Once
	doneCh    chan struct{}
}

type LeaseAgentConfig struct {
	SocketPath  string
	LogPath     string
	IdleTimeout time.Duration
	Now         func() time.Time
	// CheckDirFn allows tests to inject directory protection checks.
	CheckDirFn func(string) error
}

func StartLeaseAgent(cfg LeaseAgentConfig) (*LeaseAgent, error) {
	if err := validateAgentSocketPathLength(cfg.SocketPath); err != nil {
		return nil, err
	}
	dir := filepath.Dir(cfg.SocketPath)
	checkDir := cfg.CheckDirFn
	if checkDir == nil {
		checkDir = ensurePrivateAgentDir
	}
	if err := checkDir(dir); err != nil {
		return nil, fmt.Errorf("agent 目录权限保护失败（拒绝启动）: %w", err)
	}
	if cfg.CheckDirFn == nil {
		unlock, err := lockAgentStart(dir)
		if err != nil {
			return nil, fmt.Errorf("无法锁定 agent 启动目录: %w", err)
		}
		defer unlock()
	}
	if conn, err := net.DialTimeout("unix", cfg.SocketPath, 200*time.Millisecond); err == nil {
		peerErr := verifyAgentPeer(conn)
		if peerErr != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("agent socket 对端身份校验失败: %w", peerErr)
		}
		alive := probeExistingAgentAlive(conn)
		_ = conn.Close()
		if alive {
			return nil, errors.New("agent already running")
		}
	}
	if info, err := os.Lstat(cfg.SocketPath); err == nil {
		if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("agent socket path is unsafe")
		}
		_ = os.Remove(cfg.SocketPath)
	}

	listener, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		return nil, fmt.Errorf("无法监听 agent socket: %w", err)
	}
	if ul, ok := listener.(*net.UnixListener); ok {
		// Prevent stdlib Close from unlinking the path unconditionally if a newer agent replaced it.
		ul.SetUnlinkOnClose(false)
	}
	if err := hardenAgentSocket(cfg.SocketPath); err != nil {
		_ = listener.Close()
		_ = os.Remove(cfg.SocketPath)
		return nil, fmt.Errorf("无法保护 agent socket: %w", err)
	}
	sockInfo, err := os.Lstat(cfg.SocketPath)
	if err != nil {
		_ = listener.Close()
		_ = os.Remove(cfg.SocketPath)
		return nil, fmt.Errorf("无法校验 agent socket 状态: %w", err)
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
		sockInfo:    sockInfo,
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
	if !a.closed {
		a.markClosedLocked()
	}
	a.mu.Unlock()
	a.finishClose()
}

func (a *LeaseAgent) markClosedLocked() {
	a.closed = true
	for id, lease := range a.leases {
		lease.clear()
		delete(a.leases, id)
	}
}

func (a *LeaseAgent) finishClose() {
	a.closeOnce.Do(func() {
		unlock, lockErr := lockAgentStart(filepath.Dir(a.sockPath))
		if lockErr == nil {
			defer unlock()
		}
		_ = a.listener.Close()
		a.removeOwnedSocketLocked()
		close(a.doneCh)
	})
}

func (a *LeaseAgent) removeOwnedSocketLocked() {
	if a.sockInfo == nil {
		return
	}
	// If another live agent is already accepting connections at this path, never unlink it.
	if conn, err := net.DialTimeout("unix", a.sockPath, 100*time.Millisecond); err == nil {
		_ = conn.Close()
		return
	}
	cur, err := os.Lstat(a.sockPath)
	if err != nil {
		return
	}
	if os.SameFile(a.sockInfo, cur) && a.sockInfo.ModTime().Equal(cur.ModTime()) {
		_ = os.Remove(a.sockPath)
	}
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
			if !a.closed {
				for id, lease := range a.leases {
					if !lease.expiresAt.After(now) {
						lease.clear()
						delete(a.leases, id)
					}
				}
				if len(a.leases) == 0 && (a.hadLease || now.Sub(started) >= a.idleTimeout) {
					a.markClosedLocked()
					shouldStop = true
				}
			}
			a.mu.Unlock()
			if shouldStop {
				a.finishClose()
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

func probeExistingAgentAlive(conn net.Conn) bool {
	_ = conn.SetDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err := conn.Write([]byte(`{"op":"ping"}` + "\n")); err != nil {
		return false
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 1024), maxAgentLineBytes)
	if !scanner.Scan() {
		return false
	}
	var resp agentResponse
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return false
	}
	return resp.OK
}

func (a *LeaseAgent) dispatch(req agentRequest) agentResponse {
	now := a.nowFn()
	switch req.Op {
	case "ping":
		a.mu.Lock()
		closed := a.closed
		a.mu.Unlock()
		if closed {
			return agentResponse{OK: false, Error: errAgentClosing}
		}
		return agentResponse{OK: true}
	case "put":
		return a.handlePut(now, req)
	case "get":
		return a.handleGet(now, req)
	case "list":
		return a.handleList(now)
	case "revoke":
		return a.handleRevoke(req)
	default:
		return agentResponse{OK: false, Error: "unknown operation"}
	}
}

func (a *LeaseAgent) handlePut(now time.Time, req agentRequest) agentResponse {
	if req.TTLSeconds < 1 || req.TTLSeconds > protocol.MaxLeaseTTLSeconds || len(req.Items) == 0 {
		return agentResponse{OK: false, Error: "invalid lease put"}
	}
	idBytes := make([]byte, 6)
	if _, err := rand.Read(idBytes); err != nil {
		return agentResponse{OK: false, Error: "cannot allocate lease id"}
	}
	id := hex.EncodeToString(idBytes)
	entries := make([]storedLeaseEntry, 0, len(req.Items))
	clearEntries := func() {
		for i := range entries {
			ClearBytes(entries[i].value)
		}
	}
	for _, it := range req.Items {
		item := strings.TrimSpace(it.Item)
		if item == "" {
			clearEntries()
			return agentResponse{OK: false, Error: "invalid lease item"}
		}
		env := strings.TrimSpace(it.Env)
		if env != "" {
			if err := protocol.ValidateEnvName(env); err != nil {
				clearEntries()
				return agentResponse{OK: false, Error: "invalid env name"}
			}
		}
		field, err := normalizeLeaseField(it.Field)
		if err != nil {
			clearEntries()
			return agentResponse{OK: false, Error: err.Error()}
		}
		entries = append(entries, storedLeaseEntry{
			env:   env,
			item:  item,
			field: field,
			value: []byte(it.Value),
		})
	}
	scopeDir := cleanScopeDir(req.ScopeDir)
	expires := now.Add(time.Duration(req.TTLSeconds) * time.Second)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		clearEntries()
		return agentResponse{OK: false, Error: errAgentClosing}
	}
	a.leases[id] = &storedLease{
		id:        id,
		entries:   entries,
		expiresAt: expires,
		host:      req.Host,
		scopeDir:  scopeDir,
	}
	a.hadLease = true
	a.mu.Unlock()
	return agentResponse{OK: true, LeaseID: id, ExpiresAt: expires.Format(time.RFC3339)}
}

func (a *LeaseAgent) handleGet(now time.Time, req agentRequest) agentResponse {
	cwd := cleanScopeDir(req.Cwd)
	found := make(map[string]string)
	hits := make(map[string][]string)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return agentResponse{OK: false, Error: errAgentClosing}
	}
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
	for _, rawQ := range req.Queries {
		q := LeaseQuery{
			Env:   strings.TrimSpace(rawQ.Env),
			Item:  strings.TrimSpace(rawQ.Item),
			Field: rawQ.Field,
		}
		if q.Item == "" {
			continue
		}
		qField, err := normalizeLeaseField(q.Field)
		if err != nil {
			continue
		}
		matched := false
		for _, lease := range active {
			if !withinScopeDir(lease.scopeDir, cwd) {
				continue
			}
			for _, entry := range lease.entries {
				if leaseEntryMatches(entry, q, qField) {
					key := q.ResultKey()
					found[key] = string(entry.value)
					hits[lease.id] = append(hits[lease.id], key)
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
	}
	a.mu.Unlock()
	for leaseID, keys := range hits {
		a.appendLeaseLog(now, leaseID, keys, cwd)
	}
	return agentResponse{OK: true, Values: found}
}

func (a *LeaseAgent) handleList(now time.Time) agentResponse {
	a.mu.Lock()
	out := make([]LeaseSummary, 0, len(a.leases))
	for id, lease := range a.leases {
		if !lease.expiresAt.After(now) {
			lease.clear()
			delete(a.leases, id)
			continue
		}
		envs := make([]string, 0, len(lease.entries))
		items := make([]string, 0, len(lease.entries))
		for _, e := range lease.entries {
			if e.env != "" {
				envs = append(envs, e.env)
			}
			items = append(items, e.item)
		}
		sort.Strings(envs)
		sort.Strings(items)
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
}

func (a *LeaseAgent) handleRevoke(req agentRequest) agentResponse {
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

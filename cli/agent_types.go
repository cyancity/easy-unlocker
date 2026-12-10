package cli

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrAgentNotRunning indicates that the agent socket directory is trusted (or absent)
// and no lease agent process is currently listening.
var ErrAgentNotRunning = errors.New("lease agent is not running")

// LeaseScopeID derives an opaque auth scope identifier from broker URL and token so leases
// are isolated across different config files, tenants, and --broker/--token overrides.
func LeaseScopeID(brokerURL, pairingToken string) string {
	u := strings.TrimRight(strings.TrimSpace(brokerURL), "/")
	tok := strings.TrimSpace(pairingToken)
	if u == "" && tok == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("eu-lease-scope/v1|" + u + "|" + tok))
	return hex.EncodeToString(sum[:16])
}

func validateAgentSocketPathLength(sockPath string) error {
	if strings.TrimSpace(sockPath) == "" {
		return errors.New("agent socket path is required")
	}
	if len(sockPath) > maxAgentSocketPathBytes {
		return fmt.Errorf("agent socket 路径过长（%d 字节，上限 %d 字节），跳过本机租约", len(sockPath), maxAgentSocketPathBytes)
	}
	return nil
}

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
	Env   string `json:"env,omitempty"`
	Item  string `json:"item"`
	Field string `json:"field,omitempty"`
	Value string `json:"value"`
}

type LeaseQuery struct {
	Env   string `json:"env,omitempty"`
	Item  string `json:"item"`
	Field string `json:"field,omitempty"`
}

func (q LeaseQuery) ResultKey() string {
	if q.Env != "" {
		return q.Env
	}
	return q.Item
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
	AuthScope  string            `json:"auth_scope,omitempty"`
	Items      []LeaseEntryInput `json:"items,omitempty"`
	TTLSeconds int               `json:"ttl_seconds,omitempty"`
	Host       string            `json:"host,omitempty"`
	ScopeDir   string            `json:"scope_dir,omitempty"`
	Queries    []LeaseQuery      `json:"queries,omitempty"`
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

func normalizeLeaseField(raw string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	switch f {
	case "", "password", "note":
		return f, nil
	default:
		return "", errors.New("invalid lease field")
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

type storedLeaseEntry struct {
	env   string
	item  string
	field string
	value []byte
}

type storedLease struct {
	id        string
	authScope string
	entries   []storedLeaseEntry
	expiresAt time.Time
	host      string
	scopeDir  string
}

func (l *storedLease) clear() {
	for i := range l.entries {
		ClearBytes(l.entries[i].value)
		l.entries[i].value = nil
	}
	l.entries = nil
}

// leaseEntryMatches matches strictly on (item, field). Env name is display/injection metadata
// only so `easyGet env` and `easyGet run` (or two manifests mapping the same vault item to
// different env variable names) share leases consistently without cross-item contamination.
func leaseEntryMatches(e storedLeaseEntry, q LeaseQuery, qField string) bool {
	if q.Item == "" || e.item != q.Item {
		return false
	}
	return e.field == qField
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

func appendAgentLeaseLog(logPath string, now time.Time, leaseID string, envs []string, cwd string) {
	if strings.TrimSpace(logPath) == "" {
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	_ = hardenPrivateFile(logPath)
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

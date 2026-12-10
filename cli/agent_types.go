package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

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

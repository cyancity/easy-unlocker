package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

// AgentClient speaks single-line JSON over the local AF_UNIX lease agent socket.
type AgentClient struct {
	SocketPath string
	AuthScope  string
}

func NewAgentClient(configPath string) AgentClient {
	return AgentClient{SocketPath: AgentSocketPath(configPath)}
}

func NewAgentClientWithScope(configPath, brokerURL, pairingToken string) AgentClient {
	return AgentClient{
		SocketPath: AgentSocketPath(configPath),
		AuthScope:  LeaseScopeID(brokerURL, pairingToken),
	}
}

func (c AgentClient) call(req agentRequest) (agentResponse, error) {
	if err := validateAgentSocketPathLength(c.SocketPath); err != nil {
		return agentResponse{}, err
	}
	if err := verifyAgentSocketPath(c.SocketPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agentResponse{}, fmt.Errorf("%w: %v", ErrAgentNotRunning, err)
		}
		return agentResponse{}, err
	}
	if _, err := os.Lstat(c.SocketPath); errors.Is(err, os.ErrNotExist) {
		return agentResponse{}, fmt.Errorf("%w: %v", ErrAgentNotRunning, err)
	}
	conn, err := net.DialTimeout("unix", c.SocketPath, 500*time.Millisecond)
	if err != nil {
		if isAgentNotRunningDialErr(err) {
			return agentResponse{}, fmt.Errorf("%w: %v", ErrAgentNotRunning, err)
		}
		return agentResponse{}, err
	}
	defer conn.Close()
	if err := verifyAgentPeer(conn); err != nil {
		return agentResponse{}, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	encoded, err := json.Marshal(req)
	if err != nil {
		return agentResponse{}, err
	}
	defer ClearBytes(encoded)
	if _, err := conn.Write(append(encoded, '\n')); err != nil {
		return agentResponse{}, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), maxAgentLineBytes)
	if !scanner.Scan() {
		return agentResponse{}, errors.New("empty agent response")
	}
	var resp agentResponse
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return agentResponse{}, err
	}
	if !resp.OK {
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, errors.New("agent error")
	}
	return resp, nil
}

func (c AgentClient) Ping() error {
	_, err := c.call(agentRequest{Op: "ping"})
	return err
}

func (c AgentClient) Put(items []LeaseEntryInput, ttlSeconds int, host, scopeDir string) (string, string, error) {
	resp, err := c.call(agentRequest{
		Op:         "put",
		AuthScope:  c.AuthScope,
		Items:      items,
		TTLSeconds: ttlSeconds,
		Host:       host,
		ScopeDir:   scopeDir,
	})
	if err != nil {
		return "", "", err
	}
	return resp.LeaseID, resp.ExpiresAt, nil
}

// EnsureAndPut stores lease entries, restarting the agent once if it raced with idle exit.
func (c AgentClient) EnsureAndPut(configPath string, items []LeaseEntryInput, ttlSeconds int, host, scopeDir string) (string, string, error) {
	if err := c.EnsureRunning(configPath); err != nil {
		return "", "", err
	}
	id, exp, err := c.Put(items, ttlSeconds, host, scopeDir)
	if err == nil {
		return id, exp, nil
	}
	if err := c.EnsureRunning(configPath); err != nil {
		return "", "", err
	}
	return c.Put(items, ttlSeconds, host, scopeDir)
}

func (c AgentClient) Get(queries []LeaseQuery, cwd string) (map[string]string, error) {
	resp, err := c.call(agentRequest{Op: "get", AuthScope: c.AuthScope, Queries: queries, Cwd: cwd})
	if err != nil {
		return nil, err
	}
	return resp.Values, nil
}

func (c AgentClient) List() ([]LeaseSummary, error) {
	resp, err := c.call(agentRequest{Op: "list"})
	if err != nil {
		return nil, err
	}
	return resp.Leases, nil
}

func (c AgentClient) Revoke(id string, all bool) (int, error) {
	resp, err := c.call(agentRequest{Op: "revoke", ID: id, All: all})
	if err != nil {
		return 0, err
	}
	return resp.Removed, nil
}

// EnsureRunning spawns a detached `easyGet agent` background process when none is listening.
func (c AgentClient) EnsureRunning(configPath string) error {
	if err := validateAgentSocketPathLength(c.SocketPath); err != nil {
		return err
	}
	if err := verifyAgentSocketPath(c.SocketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if c.Ping() == nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"agent"}
	if strings.TrimSpace(configPath) != "" {
		args = append(args, "--config", configPath)
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = detachAgentSysProcAttr()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c.Ping() == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("租约 agent 启动超时")
}

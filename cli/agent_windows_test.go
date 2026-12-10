//go:build windows

package cli

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsAgentRejectsReparsePointDir(t *testing.T) {
	realDir := shortSocketDir(t)
	if err := hardenPrivateDir(realDir); err != nil {
		t.Fatalf("hardenPrivateDir(realDir): %v", err)
	}
	parent := shortSocketDir(t)
	junctionDir := filepath.Join(parent, "j")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", junctionDir, realDir).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junctionDir) })

	sockPath := filepath.Join(junctionDir, "agent.sock")
	if _, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath}); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("StartLeaseAgent on junction = %v, want reparse point rejection", err)
	}
	client := AgentClient{SocketPath: sockPath}
	if err := client.Ping(); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("AgentClient.Ping on junction = %v, want reparse point rejection", err)
	}
	if err := client.EnsureRunning(filepath.Join(junctionDir, "config")); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("AgentClient.EnsureRunning on junction = %v, want reparse point rejection", err)
	}
}

func TestWindowsAgentRejectsBroadInheritedACL(t *testing.T) {
	parent := shortSocketDir(t)
	// Grant Everyone (WD) inherited read access on the parent directory.
	setWindowsTestDACL(t, parent, "D:P(A;OICI;FA;;;"+windowsTestSID(t).String()+")(A;OICI;FR;;;WD)")
	child := filepath.Join(parent, "sub")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}

	sockPath := filepath.Join(child, "agent.sock")
	if _, err := StartLeaseAgent(LeaseAgentConfig{SocketPath: sockPath}); err == nil {
		t.Fatal("StartLeaseAgent accepted directory with broad inherited Everyone ACL")
	}
	client := AgentClient{SocketPath: sockPath}
	if err := client.Ping(); err == nil {
		t.Fatal("AgentClient.Ping accepted directory with broad inherited Everyone ACL")
	}
	if _, _, err := client.Put([]LeaseEntryInput{{Env: "K", Item: "k", Value: "WIN_SENTINEL"}}, 60, "host", ""); err == nil {
		t.Fatal("AgentClient.Put accepted directory with broad inherited Everyone ACL")
	}
	if err := client.EnsureRunning(filepath.Join(child, "config")); err == nil {
		t.Fatal("AgentClient.EnsureRunning accepted directory with broad inherited Everyone ACL")
	}
}

func TestWindowsAgentAcceptsPrivateDirAndHardensSocket(t *testing.T) {
	dir := shortSocketDir(t)
	if err := hardenPrivateDir(dir); err != nil {
		t.Fatalf("hardenPrivateDir: %v", err)
	}
	sockPath := filepath.Join(dir, "agent.sock")
	agent, err := StartLeaseAgent(LeaseAgentConfig{
		SocketPath:  sockPath,
		LogPath:     filepath.Join(dir, "lease.log"),
		IdleTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartLeaseAgent on private dir failed: %v", err)
	}
	defer agent.Close()

	assertWindowsPrivate(t, dir)
	assertWindowsPrivate(t, sockPath)

	client := AgentClient{SocketPath: sockPath}
	if err := client.Ping(); err != nil {
		t.Fatalf("Ping on private Windows socket failed: %v", err)
	}
	if _, _, err := client.Put([]LeaseEntryInput{{Env: "WIN_KEY", Item: "win-item", Value: "WIN_VAL"}}, 60, "host", ""); err != nil {
		t.Fatalf("Put on private Windows socket failed: %v", err)
	}
	vals, err := client.Get([]LeaseQuery{{Env: "WIN_KEY", Item: "win-item"}}, dir)
	if err != nil || vals["WIN_KEY"] != "WIN_VAL" {
		t.Fatalf("Get on private Windows socket = (%v, %v)", vals, err)
	}
}

func TestWindowsVerifyAgentPeerRejectsInvalidAndAcceptsCurrentProcess(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	if err := verifyAgentPeer(c1); err == nil {
		t.Fatal("verifyAgentPeer accepted non-unix connection")
	}
	if err := verifyWindowsPeerPID(0); err == nil {
		t.Fatal("verifyWindowsPeerPID accepted pid 0")
	}
	if err := verifyWindowsPeerPID(4); err == nil {
		t.Fatal("verifyWindowsPeerPID accepted System pid 4")
	}
	if err := verifyWindowsPeerPID(0xFFFFFFFC); err == nil {
		t.Fatal("verifyWindowsPeerPID accepted non-existent pid")
	}
	if err := verifyWindowsPeerPID(uint32(os.Getpid())); err != nil {
		t.Fatalf("verifyWindowsPeerPID(self) failed: %v", err)
	}
}

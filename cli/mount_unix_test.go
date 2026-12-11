//go:build !windows

package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMountSecretsUnixPermissions(t *testing.T) {
	mounts, err := MountSecrets([]MountedSecret{{Env: "SERVICE_FILE", Filename: "service.json", Value: []byte("fixture")}})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	defer mounts.Cleanup()
	dirInfo, err := os.Stat(mounts.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("mount dir mode=%o, want 700", dirInfo.Mode().Perm())
	}
	fileInfo, err := os.Stat(mounts.Paths["SERVICE_FILE"])
	if err != nil {
		t.Fatal(err)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("mount file mode=%o, want 600", fileInfo.Mode().Perm())
	}
}

func TestMountCleanupDoesNotFollowReplacedSymlink(t *testing.T) {
	mounts, err := MountSecrets([]MountedSecret{{Env: "SERVICE_FILE", Filename: "service.json", Value: []byte("fixture")}})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	mountedPath := mounts.Paths["SERVICE_FILE"]
	target := t.TempDir() + "/outside.txt"
	if err := os.WriteFile(target, []byte("outside-keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mountedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, mountedPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	mounts.Cleanup()
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "outside-keep" {
		t.Fatalf("symlink target changed: length=%d err=%v", len(got), err)
	}
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("replaced symlink remains after cleanup: err=%v", err)
	}
}

func TestMountCleanupDoesNotBlockOnFIFOAndRemovesRemainingFiles(t *testing.T) {
	mounts, err := MountSecrets([]MountedSecret{
		{Env: "FIRST_FILE", Filename: "first.json", Value: []byte("first-fixture")},
		{Env: "SECOND_FILE", Filename: "second.json", Value: []byte("second-fixture")},
	})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	first := mounts.Paths["FIRST_FILE"]
	second := mounts.Paths["SECOND_FILE"]
	dir := mounts.Dir
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(first, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	done := make(chan struct{})
	go func() {
		mounts.Cleanup()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("Cleanup blocked on child-replaced FIFO")
	}
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Fatalf("second mounted file remains after FIFO cleanup: err=%v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("mount directory remains after FIFO cleanup: err=%v", err)
	}
}

func TestMountCleanupRestoresPermissionsBeforeRemovingTree(t *testing.T) {
	mounts, err := MountSecrets([]MountedSecret{{Env: "SERVICE_FILE", Filename: "service.json", Value: []byte("fixture")}})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	dir := mounts.Dir
	path := mounts.Paths["SERVICE_FILE"]
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	mounts.Cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("permission-tightened mount directory remains: err=%v", err)
	}
}

func TestSweepOrphanMountDirsRemovesDeadPIDAndKeepsActivePID(t *testing.T) {
	root := t.TempDir()
	child := exec.Command("sh", "-c", "exit 0")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	deadPID := child.Process.Pid
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(root, mountDirPrefix+strconv.Itoa(deadPID)+"-abc123")
	if err := os.Mkdir(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "secret.json"), []byte("orphan-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(root, mountDirPrefix+strconv.Itoa(os.Getpid())+"-abc123")
	if err := os.Mkdir(active, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "secret.json"), []byte("active-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	sweepOrphanMountDirs(root)
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("dead-PID orphan mount remains: err=%v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(active, "secret.json")); err != nil || string(raw) != "active-fixture" {
		t.Fatalf("active-PID mount damaged: %q err=%v", raw, err)
	}
}

func TestRunCommandWithEnvSigtermKillsProcessGroupGrandchild(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "grandchild.pid")
	done := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		code, err := RunCommandWithEnv([]string{"sh", "-c", "sleep 30 & echo $! > \"$GRANDCHILD_PROBE\"; wait"}, map[string]string{"GRANDCHILD_PROBE": probe})
		done <- struct {
			code int
			err  error
		}{code, err}
	}()
	var pidText string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(probe); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			pidText = strings.TrimSpace(string(raw))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pidText == "" {
		t.Fatal("grandchild pid probe was not written")
	}
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("RunCommandWithEnv: %v", got.err)
		}
		if got.code != 143 {
			t.Fatalf("exit code = %d, want 143", got.code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("command did not return after SIGTERM")
	}
	deadline = time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !processStillRunningForTest(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d survived process-group termination", pid)
}

func TestRunCommandWithEnvSigtermKillsGrandchildThatIgnoresTerm(t *testing.T) {
	if os.Getenv("EU_TRAP_TERM_HELPER") == "1" {
		cmd := exec.Command("sh", "-c", "trap \"\" TERM; echo $$ > \"$TRAP_PROBE\"; while :; do sleep 1; done")
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			os.Exit(2)
		}
		select {}
	}

	probe := filepath.Join(t.TempDir(), "trapping-grandchild.pid")
	done := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		code, err := RunCommandWithEnv([]string{os.Args[0], "-test.run=^TestRunCommandWithEnvSigtermKillsGrandchildThatIgnoresTerm$", "-test.count=1"}, map[string]string{
			"EU_TRAP_TERM_HELPER": "1",
			"TRAP_PROBE":          probe,
		})
		done <- struct {
			code int
			err  error
		}{code, err}
	}()
	var pidText string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(probe); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			pidText = strings.TrimSpace(string(raw))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pidText == "" {
		t.Fatal("trapping grandchild pid probe was not written")
	}
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("RunCommandWithEnv: %v", got.err)
		}
		if got.code != 143 {
			t.Fatalf("exit code = %d, want 143", got.code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("command did not return after SIGTERM")
	}
	deadline = time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !processStillRunningForTest(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d that ignores SIGTERM survived process-group containment", pid)
}

func processStillRunningForTest(pid int) bool {
	if !processAlive(pid) {
		return false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	end := strings.LastIndexByte(string(raw), ')')
	if end >= 0 && len(raw) > end+2 {
		state := raw[end+2]
		return state != 'Z' && state != 'X'
	}
	return true
}

func TestTerminationSignalsIncludeHangupAndQuit(t *testing.T) {
	seen := make(map[os.Signal]bool)
	for _, sig := range terminationSignals() {
		seen[sig] = true
	}
	if !seen[syscall.SIGHUP] || !seen[syscall.SIGQUIT] || !seen[syscall.SIGTERM] {
		t.Fatalf("termination signals missing HUP/QUIT/TERM: %+v", seen)
	}
}

func TestRunWithSecretFileMountUsesPathAndCleansDirectory(t *testing.T) {
	out := t.TempDir() + "/probe.txt"
	t.Setenv("PROBE_OUT", out)
	code, err := RunWithSecretFileMount(
		`test "$(cat "$EASYGET_SECRET")" = 'fixture-secret' && test "$(cat "$EASYGET_SECRET_FD")" = 'fixture-secret' && printf '%s' "$EASYGET_SECRET" > "$PROBE_OUT"`,
		[]byte("fixture-secret"), "fixture", "", "google-services.json",
	)
	if err != nil || code != 0 {
		t.Fatalf("RunWithSecretFileMount exit=%d err=%v", code, err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	mountedPath := string(raw)
	if filepath.Base(mountedPath) != "google-services.json" {
		t.Fatalf("mounted basename = %q", filepath.Base(mountedPath))
	}
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("mounted secret file remains after child exit: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(mountedPath)); !os.IsNotExist(err) {
		t.Fatalf("mount directory remains after child exit: err=%v", err)
	}
}

func TestRunWithSecretFileMountSigtermStillCleansDirectory(t *testing.T) {
	probe := t.TempDir() + "/mounted-path.txt"
	t.Setenv("PROBE_OUT", probe)
	done := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		code, err := RunWithSecretFileMount(
			`printf '%s' "$EASYGET_SECRET" > "$PROBE_OUT"; sleep 30 </dev/null >/dev/null 2>&1`,
			[]byte("fixture-secret"), "fixture", "", "service.json",
		)
		done <- struct {
			code int
			err  error
		}{code, err}
	}()
	var mountedPath string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(probe); err == nil && len(raw) > 0 {
			mountedPath = string(raw)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if mountedPath == "" {
		t.Fatal("child did not write mounted path probe")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("RunWithSecretFileMount: %v", got.err)
		}
		if got.code != 143 {
			t.Fatalf("exit code = %d, want 143", got.code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("mounted command did not return after SIGTERM")
	}
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("mounted secret file remains after SIGTERM cleanup: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(mountedPath)); !os.IsNotExist(err) {
		t.Fatalf("mount directory remains after SIGTERM cleanup: err=%v", err)
	}
}

func TestRunWithSecretFileMountSIGHUPStillCleansDirectory(t *testing.T) {
	probe := t.TempDir() + "/mounted-path.txt"
	t.Setenv("PROBE_OUT", probe)
	done := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		code, err := RunWithSecretFileMount(
			`printf '%s' "$EASYGET_SECRET" > "$PROBE_OUT"; sleep 30 </dev/null >/dev/null 2>&1`,
			[]byte("fixture-secret"), "fixture", "", "service.json",
		)
		done <- struct {
			code int
			err  error
		}{code, err}
	}()
	var mountedPath string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(probe); err == nil && len(raw) > 0 {
			mountedPath = string(raw)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if mountedPath == "" {
		t.Fatal("child did not write mounted path probe")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatalf("send SIGHUP: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("RunWithSecretFileMount: %v", got.err)
		}
		if got.code != 129 {
			t.Fatalf("exit code = %d, want 129", got.code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("mounted command did not return after SIGHUP")
	}
	if _, err := os.Stat(mountedPath); !os.IsNotExist(err) {
		t.Fatalf("mounted secret file remains after SIGHUP cleanup: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(mountedPath)); !os.IsNotExist(err) {
		t.Fatalf("mount directory remains after SIGHUP cleanup: err=%v", err)
	}
}

func TestRunCommandWithEnvSigtermStillReturnsForCleanup(t *testing.T) {
	done := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		code, err := RunCommandWithEnv([]string{"sleep", "30"}, nil)
		done <- struct {
			code int
			err  error
		}{code, err}
	}()
	time.Sleep(150 * time.Millisecond)
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("RunCommandWithEnv: %v", got.err)
		}
		if got.code != 143 {
			t.Fatalf("exit code = %d, want 143", got.code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("command did not return after SIGTERM")
	}
}

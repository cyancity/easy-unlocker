//go:build !windows

package cli

import (
	"os"
	"path/filepath"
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

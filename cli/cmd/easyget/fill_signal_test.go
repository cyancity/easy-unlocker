package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func TestFillF6SignalChildHelper(t *testing.T) {
	if os.Getenv("EASYGET_F6_SIGNAL_CHILD") != "1" {
		t.Skip("signal child helper")
	}
	ego := os.Getenv("EASYGET_F6_EGO")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/request" {
			http.NotFound(w, r)
			return
		}
		var req protocol.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		pub, err := boxpayload.ParsePublic(req.SealPublicKey)
		if err != nil {
			http.Error(w, "bad pub", http.StatusBadRequest)
			return
		}
		sealed, err := boxpayload.Seal(pub, "req-f6-1", []byte("F6_SIGNAL_SECRET_VALUE"))
		if err != nil {
			http.Error(w, "seal", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.Response{
			Status:    protocol.StatusApproved,
			RequestID: "req-f6-1",
			Payload:   sealed,
		})
	}))
	defer srv.Close()

	// Point ego-browser lookup to our fake script via PATH.
	_ = os.Setenv("PATH", filepath.Dir(ego)+string(os.PathListSeparator)+os.Getenv("PATH"))
	settings := cli.Settings{
		BrokerURL:    srv.URL,
		PairingToken: "tok-f6",
		NoProxy:      true,
	}
	_ = runFillWithRunner(settings, "acct", []string{
		"--origin", "https://example.com",
		"--selector", "#pass",
		"--space-id", "7",
		"--for", "signal cleanup test",
	}, nil)
}

func TestFillF6SignalCleansTempFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGINT/SIGTERM cleanup test")
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := t.TempDir()
			argsFile := filepath.Join(dir, "args.txt")
			ego := filepath.Join(dir, "ego-browser")
			script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nsleep 20\n"
			if err := os.WriteFile(ego, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestFillF6SignalChildHelper$", "-test.count=1")
			cmd.Env = append(os.Environ(), "EASYGET_F6_SIGNAL_CHILD=1", "EASYGET_F6_EGO="+ego)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			var wd string
			for time.Now().Before(deadline) && wd == "" {
				time.Sleep(50 * time.Millisecond)
				f, err := os.Open(argsFile)
				if err != nil {
					continue
				}
				sc := bufio.NewScanner(f)
				for sc.Scan() {
					if i := strings.Index(sc.Text(), "file://"); i >= 0 {
						p := strings.TrimSuffix(strings.TrimSuffix(sc.Text()[i+len("file://"):], `")`), `"`)
						wd = filepath.Dir(p)
					}
				}
				_ = f.Close()
			}
			if wd == "" {
				_ = cmd.Process.Kill()
				t.Fatal("did not observe temp workdir from fake ego-browser")
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatalf("signal %v: %v", sig, err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("process did not exit promptly after %v", sig)
			}
			if ents, rerr := os.ReadDir(wd); rerr == nil {
				t.Fatalf("temp workdir %s still exists after %v with %d files", wd, sig, len(ents))
			}
		})
	}
}

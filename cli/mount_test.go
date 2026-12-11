package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateMountFilename(t *testing.T) {
	valid := []string{"google-services.json", "service account.json", "配置-密钥.json", ".env", "cert.pem"}
	for _, name := range valid {
		if err := ValidateMountFilename(name); err != nil {
			t.Fatalf("valid filename %q rejected: %v", name, err)
		}
	}
	invalid := []string{"", " ../x", "../x", "a/b", `a\\b`, ".", "..", "CON", "nul.txt", "con..txt", "trail.", "trail ", "bad\nname", `colon:name`, `star*name`}
	for _, name := range invalid {
		if err := ValidateMountFilename(name); err == nil {
			t.Fatalf("invalid filename %q accepted", name)
		}
	}
}

func TestMountSecretsWritesNamedFilesAndCleanupRemovesTree(t *testing.T) {
	first := []byte("{\"client\":\"fixture\",\"key\":\"line1\\nline2\"}")
	second := []byte("second-fixture")
	mounts, err := MountSecrets([]MountedSecret{
		{Env: "GOOGLE_SERVICES_FILE", Filename: "google-services.json", Value: first},
		{Env: "SECOND_FILE", Filename: "second.pem", Value: second},
	})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	dir := mounts.Dir
	if filepath.Base(mounts.Paths["GOOGLE_SERVICES_FILE"]) != "google-services.json" {
		t.Fatalf("mounted path does not keep basename: %q", mounts.Paths["GOOGLE_SERVICES_FILE"])
	}
	got, err := os.ReadFile(mounts.Paths["GOOGLE_SERVICES_FILE"])
	if err != nil || string(got) != string(first) {
		t.Fatalf("mounted content length=%d err=%v", len(got), err)
	}
	if err := os.WriteFile(filepath.Join(dir, "child-artifact.txt"), []byte("artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	mounts.Cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("mount directory remains after cleanup: err=%v", err)
	}
	mounts.Cleanup() // idempotent
}

func TestMountSecretsRejectsDuplicateFilenameAndUnsafeInput(t *testing.T) {
	secret := []byte("fixture")
	if _, err := MountSecrets([]MountedSecret{
		{Env: "A_FILE", Filename: "same.json", Value: secret},
		{Env: "B_FILE", Filename: "SAME.json", Value: secret},
	}); err == nil {
		t.Fatal("case-insensitive duplicate mount filename accepted")
	}
	if _, err := MountSecrets([]MountedSecret{{Env: "A_FILE", Filename: "../same.json", Value: secret}}); err == nil {
		t.Fatal("path traversal mount filename accepted")
	}
	if _, err := MountSecrets([]MountedSecret{{Env: "A-FILE", Filename: "same.json", Value: secret}}); err == nil {
		t.Fatal("invalid env name accepted")
	}
}

func TestMountSecretsIgnoresEnvironmentControlledTempDirs(t *testing.T) {
	hijack := filepath.Join(t.TempDir(), "project-or-downloads")
	if err := os.Mkdir(hijack, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", hijack)
	t.Setenv("TMP", hijack)
	t.Setenv("TEMP", hijack)
	mounts, err := MountSecrets([]MountedSecret{{Env: "SERVICE_FILE", Filename: "service.json", Value: []byte("fixture")}})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	defer mounts.Cleanup()
	if sameOrWithinPath(hijack, mounts.Dir) {
		t.Fatalf("mount directory followed environment-controlled temp dir: %q", mounts.Dir)
	}
}

func TestPrivateTempRootRejectsCurrentWorkspace(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "tmp")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workspace); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldwd) }()
	if _, err := validatePrivateTempRootSafety(root); err == nil {
		t.Fatal("temporary root inside the current workspace accepted")
	}
}

func TestMountedPathDoesNotContainSecretBytes(t *testing.T) {
	secret := []byte("mount-path-fixture-secret")
	mounts, err := MountSecrets([]MountedSecret{{Env: "SERVICE_FILE", Filename: "service.json", Value: secret}})
	if err != nil {
		t.Fatalf("MountSecrets: %v", err)
	}
	defer mounts.Cleanup()
	if strings.Contains(mounts.Paths["SERVICE_FILE"], string(secret)) {
		t.Fatal("mounted path unexpectedly contains secret bytes")
	}
}

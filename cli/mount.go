package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// MountedSecret is one file-shaped credential that must appear as a named file
// for the duration of one child process. Value stays in memory; the only disk
// copy is inside the private temporary mount directory.
type MountedSecret struct {
	Env      string
	Filename string
	Value    []byte
}

// SecretMountSet is the private directory and env-to-path mapping created by MountSecrets.
type SecretMountSet struct {
	Dir   string
	Paths map[string]string

	files []string
}

// ValidateMountFilename requires one portable basename. It intentionally does
// not allow path separators, Windows device names, trailing dot/space, or
// control/format characters, so the same manifest is safe on every supported OS.
func ValidateMountFilename(name string) error {
	if strings.TrimSpace(name) != name || name == "" {
		return errors.New("mount filename must not be empty or padded")
	}
	if len(name) > 255 || !utf8.ValidString(name) {
		return errors.New("mount filename must be valid UTF-8 within 255 bytes")
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\\<>:"|?*`) {
		return errors.New("mount filename must be a portable basename")
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return errors.New("mount filename must not end in dot or space")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return errors.New("mount filename contains control or format characters")
		}
	}
	upper := strings.ToUpper(name)
	base := strings.TrimRight(strings.SplitN(upper, ".", 2)[0], ". ")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return errors.New("mount filename is a reserved Windows device name")
	}
	return nil
}

// MountSecrets creates one private temporary directory and writes every input as
// a 0600 file with its requested basename. Paths replaces the secret value in the
// child environment for mounted entries. Cleanup zeroes the files and removes the directory.
func MountSecrets(inputs []MountedSecret) (*SecretMountSet, error) {
	if len(inputs) == 0 {
		return nil, errors.New("mount inputs are empty")
	}
	seenEnv := make(map[string]bool, len(inputs))
	var filenames []string
	for i, input := range inputs {
		if err := protocol.ValidateEnvName(input.Env); err != nil {
			return nil, fmt.Errorf("mount input %d has invalid env name", i)
		}
		if seenEnv[input.Env] {
			return nil, fmt.Errorf("duplicate mount env %q", input.Env)
		}
		seenEnv[input.Env] = true
		if err := ValidateMountFilename(input.Filename); err != nil {
			return nil, err
		}
		duplicate := false
		for _, prior := range filenames {
			if strings.EqualFold(prior, input.Filename) {
				duplicate = true
				break
			}
		}
		if duplicate {
			return nil, fmt.Errorf("duplicate mount filename %q", input.Filename)
		}
		filenames = append(filenames, input.Filename)
		if len(input.Value) == 0 {
			return nil, errors.New("mounted secret value is empty")
		}
	}

	root, err := privateTempRoot()
	if err != nil {
		return nil, err
	}
	sweepOrphanMountDirs(root)
	dir, err := os.MkdirTemp(root, mountDirPrefix+strconv.Itoa(os.Getpid())+"-*")
	if err != nil {
		return nil, errors.New("无法创建私有挂载目录")
	}
	if dir, err = filepath.Abs(dir); err != nil {
		_ = os.RemoveAll(dir)
		return nil, errors.New("无法解析私有挂载目录")
	}
	set := &SecretMountSet{Dir: dir, Paths: make(map[string]string, len(inputs))}
	cleanupOnError := func() {
		_ = secureRemoveTreeBestEffort(dir)
	}
	if err := hardenMountDir(dir); err != nil {
		cleanupOnError()
		return nil, errors.New("无法保护私有挂载目录")
	}
	for _, input := range inputs {
		path := filepath.Join(dir, input.Filename)
		if err := writeMountedSecret(path, input.Value); err != nil {
			cleanupOnError()
			return nil, err
		}
		set.Paths[input.Env] = path
		set.files = append(set.files, path)
	}
	return set, nil
}

func writeMountedSecret(path string, value []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("无法创建挂载文件")
	}
	if err := hardenPrivateFile(path); err != nil {
		_ = file.Close()
		return errors.New("无法保护挂载文件")
	}
	if _, err := file.Write(value); err != nil {
		_ = file.Close()
		return errors.New("无法写入挂载文件")
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return errors.New("无法持久化挂载文件")
	}
	if err := file.Close(); err != nil {
		return errors.New("无法关闭挂载文件")
	}
	return nil
}

// Cleanup is deliberately idempotent and best-effort. It restores permissions
// changed by the child, zeroes regular files without following symlinks or
// blocking on FIFOs, then removes the whole tree even if one file failed.
func (s *SecretMountSet) Cleanup() {
	if s == nil || s.Dir == "" {
		return
	}
	dir := s.Dir
	if err := secureRemoveTreeBestEffort(dir); err != nil {
		fmt.Fprintf(os.Stderr, "easyGet: 私有挂载目录清理未完成（%v）：%s\n", err, dir)
	}
	s.Dir = ""
	s.files = nil
	for key := range s.Paths {
		delete(s.Paths, key)
	}
}

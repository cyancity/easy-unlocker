package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// privateTempRoot returns the OS-controlled per-user temporary root used for
// credential carriers. It intentionally ignores TMPDIR/TMP/TEMP: those are
// process-controlled and can point at a project directory or Downloads.
func privateTempRoot() (string, error) {
	root, err := platformPrivateTempRoot()
	if err != nil {
		return "", err
	}
	return validatePrivateTempRootSafety(root)
}

func validatePrivateTempRootSafety(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("系统私有临时目录为空")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("无法解析系统私有临时目录：%w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errors.New("系统私有临时目录不存在或不是目录")
	}
	if cwd, err := os.Getwd(); err == nil {
		if sameOrWithinPath(resolvePathForCompare(cwd), resolved) {
			return "", errors.New("系统私有临时目录不能位于当前工作目录内")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		downloads := resolvePathForCompare(filepath.Join(home, "Downloads"))
		if sameOrWithinPath(downloads, resolved) {
			return "", errors.New("系统私有临时目录不能位于 Downloads 内")
		}
	}
	return resolved, nil
}

func resolvePathForCompare(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func sameOrWithinPath(parent, child string) bool {
	parent = canonicalPathForCompare(parent)
	child = canonicalPathForCompare(child)
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

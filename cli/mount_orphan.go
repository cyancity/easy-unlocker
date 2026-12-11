package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const mountDirPrefix = ".easyget-mount-"

func sweepOrphanMountDirs(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		pid, ok := mountDirPID(entry.Name())
		if !ok || processAlive(pid) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !orphanMountDirSafe(path, info) {
			continue
		}
		if err := secureRemoveTreeBestEffort(path); err != nil {
			fmt.Fprintf(os.Stderr, "easyGet: 上次异常退出的私有挂载目录清理未完成（%v）：%s\n", err, path)
		}
	}
}

func mountDirPID(name string) (int, bool) {
	if !strings.HasPrefix(name, mountDirPrefix) {
		return 0, false
	}
	rest := strings.TrimPrefix(name, mountDirPrefix)
	end := strings.IndexByte(rest, '-')
	if end <= 0 {
		return 0, false
	}
	pid, err := strconv.Atoi(rest[:end])
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

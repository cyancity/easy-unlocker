//go:build windows

package cli

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func platformPrivateTempRoot() (string, error) {
	localAppData, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", err
	}
	root := filepath.Join(localAppData, "Temp")
	reparse, err := isWindowsReparsePoint(root)
	if err != nil {
		return "", err
	}
	if reparse {
		return "", errors.New("system temporary directory must not be a reparse point")
	}
	return root, nil
}

func canonicalPathForCompare(path string) string {
	return strings.ToUpper(filepath.Clean(path))
}

//go:build windows

package cli

func hardenMountDir(path string) error {
	return hardenPrivateDir(path)
}

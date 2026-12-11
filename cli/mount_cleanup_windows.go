//go:build windows

package cli

func prepareMountDirForRemoval(path string) error {
	return hardenPrivateDir(path)
}

func prepareMountFileForRemoval(path string) error {
	return hardenPrivateFile(path)
}

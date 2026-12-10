//go:build windows

package dotenv

import (
	"errors"
	"os"
)

// openRegular checks the path is a regular file before opening it read-only,
// then checks the opened handle again in case the path was swapped in between.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	if info, err := os.Stat(path); err != nil {
		return nil, nil, errors.New("无法只读打开 .env 文件")
	} else if !info.Mode().IsRegular() {
		return nil, nil, errNotRegular
	}
	file, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, errors.New("无法只读打开 .env 文件")
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, errNotRegular
	}
	return file, info, nil
}

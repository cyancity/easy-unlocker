//go:build windows

package broker

import (
	"errors"
	"io"
	"os"
)

const maxLeaseFileBytes = 16 << 20

// readRegularFileSafe 安全读取本地普通文件：Lstat 拒绝符号链接/非普通文件，打开后以 SameFile 复核防 TOCTOU，并限制最大字节数。
func readRegularFileSafe(path string, maxBytes int64) ([]byte, error) {
	lfi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !lfi.Mode().IsRegular() {
		return nil, errors.New("lease file is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ffi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) {
		return nil, errors.New("lease file changed or not regular")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		clearBytes(raw)
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		clearBytes(raw)
		return nil, errors.New("lease file exceeds size limit")
	}
	return raw, nil
}

//go:build windows

package cli

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	leaseMasterKeyBytes    = 32
	windowsLeaseKeyFile    = "lease-key.dpapi"
	maxLeaseStoreFileBytes = 4 << 20
)

var windowsDPAPIEntropy = []byte("easy-unlocker/v3/lease-master-key")

func checkPrivateLeaseDir(dir string, create bool) error {
	if create {
		return ensurePrivateAgentDir(dir)
	}
	err := checkPrivateAgentDir(dir)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return os.ErrNotExist
	}
	return err
}

func checkLeaseDirNotReparse(dir string) error {
	reparse, err := isWindowsReparsePoint(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return os.ErrNotExist
		}
		return err
	}
	if reparse {
		return errors.New("agent directory must not be a reparse point")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("agent directory path is not a directory")
	}
	return nil
}

func checkWindowsHandlePrivate(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(
		h,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return err
	}
	current, err := currentUserSID()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("private lease file has no verifiable owner")
	}
	if !owner.Equals(current) && !owner.IsWellKnown(windows.WinLocalSystemSid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return errors.New("private lease file owner is not private")
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if acl == nil {
		return errors.New("private lease file has no private ACL")
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("private lease file has an unsupported ACL entry")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Mask != 0 && !sid.Equals(current) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return errors.New("private lease file is not private")
		}
	}
	return nil
}

func readPrivateNoFollow(path string) ([]byte, error) {
	dir := filepath.Dir(path)
	// Always reject a reparse-point parent directory even when target file does not exist.
	if err := checkLeaseDirNotReparse(dir); err != nil {
		return nil, err
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Single-handle open with FILE_FLAG_OPEN_REPARSE_POINT eliminates TOCTOU between stat and read.
	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()

	var fileInfo windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fileInfo); err != nil {
		return nil, err
	}
	if fileInfo.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errors.New("private lease file must not be a reparse point")
	}
	if fileInfo.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return nil, errors.New("private lease file must be a regular file")
	}
	fileType, err := windows.GetFileType(h)
	if err != nil || fileType != windows.FILE_TYPE_DISK {
		return nil, errors.New("private lease file must be a regular disk file")
	}
	// Target file actually exists: strictly enforce private parent directory ACL and file handle ACL.
	if err := checkPrivateLeaseDir(dir, false); err != nil {
		return nil, err
	}
	if err := checkWindowsHandlePrivate(h); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLeaseStoreFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLeaseStoreFileBytes {
		return nil, errors.New("private lease file exceeds size limit")
	}
	return data, nil
}

func writePrivateAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivateAgentDir(dir); err != nil {
		return err
	}
	if reparse, err := isWindowsReparsePoint(path); err == nil && reparse {
		return errors.New("private lease target must not be a reparse point")
	}
	tmp, err := os.CreateTemp(dir, ".easyget-lease-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	removeTmp := true
	defer func() {
		_ = tmp.Close()
		if removeTmp {
			_ = os.Remove(tmpName)
		}
	}()
	if err := hardenPrivateFile(tmpName); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := atomicReplaceFile(tmpName, path); err != nil {
		return err
	}
	removeTmp = false
	return nil
}

func lockLeaseStore(dir string) (func(), error) {
	if err := ensurePrivateAgentDir(dir); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, "leases.lock")
	if reparse, err := isWindowsReparsePoint(lockPath); err == nil && reparse {
		return nil, errors.New("lease lock path must not be a reparse point")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = hardenPrivateFile(lockPath)
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}, nil
}

// loadOrCreateLocalMasterKey protects local_master_key via Windows DPAPI
// CurrentUser scope (CRYPTPROTECT_UI_FORBIDDEN, never LOCAL_MACHINE) and
// stores the protected blob in lease-key.dpapi with a private NTFS ACL.
func loadOrCreateLocalMasterKey(dir string, create bool) ([]byte, error) {
	if err := checkPrivateLeaseDir(dir, create); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, windowsLeaseKeyFile)
	blob, err := readPrivateNoFollow(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, os.ErrNotExist
		}
		key := make([]byte, leaseMasterKeyBytes)
		if _, rerr := rand.Read(key); rerr != nil {
			ClearBytes(key)
			return nil, errors.New("failed to generate local lease key")
		}
		protected, perr := dpapiProtect(key)
		if perr != nil {
			ClearBytes(key)
			return nil, perr
		}
		if werr := writePrivateAtomic(keyPath, protected); werr != nil {
			ClearBytes(key)
			return nil, werr
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	key, err := dpapiUnprotect(blob)
	if err != nil {
		return nil, err
	}
	if len(key) != leaseMasterKeyBytes {
		ClearBytes(key)
		return nil, errors.New("corrupted local lease key length")
	}
	return key, nil
}

func dpapiProtect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("empty dpapi input")
	}
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	entropy := windows.DataBlob{Size: uint32(len(windowsDPAPIEntropy)), Data: &windowsDPAPIEntropy[0]}
	var out windows.DataBlob
	// CurrentUser scope: CRYPTPROTECT_LOCAL_MACHINE is intentionally omitted.
	if err := windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, errors.New("dpapi protect failed")
	}
	defer func() {
		if out.Data != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()
	copied := make([]byte, out.Size)
	if out.Size > 0 {
		copy(copied, unsafe.Slice(out.Data, out.Size))
	}
	return copied, nil
}

func dpapiUnprotect(protected []byte) ([]byte, error) {
	if len(protected) == 0 {
		return nil, errors.New("empty dpapi blob")
	}
	in := windows.DataBlob{Size: uint32(len(protected)), Data: &protected[0]}
	entropy := windows.DataBlob{Size: uint32(len(windowsDPAPIEntropy)), Data: &windowsDPAPIEntropy[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, errors.New("dpapi unprotect failed")
	}
	defer func() {
		if out.Data != nil {
			if out.Size > 0 {
				ClearBytes(unsafe.Slice(out.Data, out.Size))
			}
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()
	copied := make([]byte, out.Size)
	if out.Size > 0 {
		copy(copied, unsafe.Slice(out.Data, out.Size))
	}
	return copied, nil
}

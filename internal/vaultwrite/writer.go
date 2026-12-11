package vaultwrite

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/vaultfile"
)

// FetchState classifies a remote /v1/vault GET response.
type FetchState int

const (
	FetchMissing FetchState = iota
	FetchUnchanged
	FetchOK
)

// RemoteVault is the encrypted vault payload returned by the broker.
type RemoteVault struct {
	Blob, Wrap, UpdatedAt string
	Rev                   int64
}

// PutResult is the metadata returned by a successful POST /v1/vault.
type PutResult struct {
	UpdatedAt string
	Rev       int64
}

// Remote abstracts the broker /v1/vault endpoints so Desktop, CLI, and MCP share Commit.
type Remote interface {
	Fetch(ctx context.Context, sinceRev int64) (RemoteVault, FetchState, error)
	Put(ctx context.Context, blob, wrap string, expectedRev int64) (PutResult, error)
}

// Session carries an unlocked vault snapshot into Commit.
type Session struct {
	Key           []byte
	Blob, Wrap    string
	Rev           int64
	StillUnlocked func() bool
}

// CommitResult is the newly encrypted, broker-accepted vault state.
type CommitResult struct {
	Blob, Wrap, UpdatedAt string
	Rev                   int64
	Plaintext             Plaintext
}

// Commit applies mutate on an unlocked local vault, re-encrypts the whole vault with a fresh nonce,
// and pushes it with expected_rev optimistic locking. On a 409 ErrConflict it fetches the latest
// remote blob, performs Android-compatible item-level Merge, and retries once; a second conflict
// fails with ErrConflict without overwriting.
func Commit(ctx context.Context, remote Remote, sess Session, mutate func(*Plaintext) error) (CommitResult, error) {
	if remote == nil || mutate == nil {
		return CommitResult{}, ErrInvalidInput
	}
	if len(sess.Key) == 0 || !isUnlocked(sess) {
		return CommitResult{}, ErrLocked
	}
	if strings.TrimSpace(sess.Blob) == "" {
		return CommitResult{}, errors.New("本地还没有同步到 vault")
	}
	key := append([]byte(nil), sess.Key...)
	defer clear(key)

	working, err := openBlob(sess.Blob, key, false)
	if err != nil {
		return CommitResult{}, err
	}
	baseBlob, baseWrap, baseRev := sess.Blob, sess.Wrap, sess.Rev
	if baseRev <= 0 {
		rem, state, ferr := remote.Fetch(ctx, 0)
		if ferr != nil {
			ClearPlaintext(&working)
			return CommitResult{}, ferr
		}
		if !isUnlocked(sess) {
			ClearPlaintext(&working)
			return CommitResult{}, ErrLocked
		}
		if state == FetchOK {
			if rem.Blob != sess.Blob {
				remPlain, oerr := openRemoteBlob(rem.Blob, key, working.VaultID)
				if oerr != nil {
					ClearPlaintext(&working)
					return CommitResult{}, oerr
				}
				merged := Merge(remPlain, working).Plaintext
				ClearPlaintext(&remPlain)
				ClearPlaintext(&working)
				working = merged
			}
			baseBlob, baseRev = rem.Blob, rem.Rev
			if rem.Wrap != "" {
				baseWrap = rem.Wrap
			}
		}
	}
	if err := mutate(&working); err != nil {
		ClearPlaintext(&working)
		return CommitResult{}, err
	}
	if res, err := sealAndPush(ctx, remote, sess, key, baseBlob, baseWrap, baseRev, working); err == nil {
		return res, nil
	} else if !errors.Is(err, ErrConflict) {
		ClearPlaintext(&working)
		return CommitResult{}, err
	}

	// Conflict on first push: pull latest remote, item-level merge, and retry once.
	merged, rem, state, ferr := fetchAndMerge(ctx, remote, sess, key, working)
	ClearPlaintext(&working)
	if ferr != nil {
		return CommitResult{}, ferr
	}
	if state != FetchOK {
		return CommitResult{}, ErrConflict
	}
	retryWrap := baseWrap
	if rem.Wrap != "" {
		retryWrap = rem.Wrap
	}
	res, err := sealAndPush(ctx, remote, sess, key, rem.Blob, retryWrap, rem.Rev, merged)
	if err != nil {
		ClearPlaintext(&merged)
		return CommitResult{}, err
	}
	return res, nil
}

func fetchAndMerge(ctx context.Context, remote Remote, sess Session, key []byte, local Plaintext) (Plaintext, RemoteVault, FetchState, error) {
	rem, state, err := remote.Fetch(ctx, 0)
	if err != nil {
		return Plaintext{}, RemoteVault{}, state, err
	}
	if !isUnlocked(sess) {
		return Plaintext{}, RemoteVault{}, state, ErrLocked
	}
	if state != FetchOK {
		return Plaintext{}, rem, state, nil
	}
	remPlain, err := openRemoteBlob(rem.Blob, key, local.VaultID)
	if err != nil {
		return Plaintext{}, RemoteVault{}, state, err
	}
	merged := Merge(remPlain, local).Plaintext
	ClearPlaintext(&remPlain)
	return merged, rem, state, nil
}

func sealAndPush(ctx context.Context, remote Remote, sess Session, key []byte, templateBlob, wrap string, expectedRev int64, p Plaintext) (CommitResult, error) {
	outBlob, err := sealBlob(templateBlob, key, p)
	if err != nil {
		return CommitResult{}, err
	}
	if !isUnlocked(sess) {
		return CommitResult{}, ErrLocked
	}
	putRes, err := remote.Put(ctx, outBlob, wrap, expectedRev)
	if err != nil {
		return CommitResult{}, err
	}
	return CommitResult{Blob: outBlob, Wrap: wrap, UpdatedAt: putRes.UpdatedAt, Rev: putRes.Rev, Plaintext: p}, nil
}

func isUnlocked(sess Session) bool { return sess.StillUnlocked == nil || sess.StillUnlocked() }

func openBlob(blob string, key []byte, strict bool) (Plaintext, error) {
	sealed, err := vaultfile.ParseSealed(blob)
	if err != nil {
		return Plaintext{}, err
	}
	plain, err := sealed.Open(key)
	if err != nil {
		return Plaintext{}, err
	}
	defer clear(plain)
	return DecodePlaintext(plain, strict)
}

func openRemoteBlob(blob string, key []byte, localVaultID string) (Plaintext, error) {
	sealed, err := vaultfile.ParseSealed(blob)
	if err != nil {
		return Plaintext{}, err
	}
	plain, err := sealed.Open(key)
	if err != nil {
		return Plaintext{}, ErrKeyChanged
	}
	defer clear(plain)
	decoded, err := DecodePlaintext(plain, true)
	if err != nil {
		return Plaintext{}, err
	}
	if strings.TrimSpace(decoded.VaultID) != "" && strings.TrimSpace(localVaultID) != "" && decoded.VaultID != localVaultID {
		ClearPlaintext(&decoded)
		return Plaintext{}, ErrVaultMismatch
	}
	return decoded, nil
}

func sealBlob(templateBlob string, key []byte, p Plaintext) (string, error) {
	var header struct {
		Salt string `json:"salt"`
	}
	if err := json.Unmarshal([]byte(templateBlob), &header); err != nil || strings.TrimSpace(header.Salt) == "" {
		return "", errors.New("vault 密文格式不对")
	}
	sealed, err := vaultfile.ParseSealed(templateBlob)
	if err != nil {
		return "", err
	}
	raw, err := EncodePlaintext(p)
	if err != nil {
		return "", errors.New("无法编码 vault")
	}
	defer clear(raw)
	return sealed.Seal(key, raw)
}

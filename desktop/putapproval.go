package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
)

var (
	errPutInvalid       = errors.New("put payload is invalid")
	errPutNeedsPhone    = errors.New("overwriting an existing vault item requires phone biometric approval")
	errPutConflictFail  = errors.New("put target already exists and on_conflict is fail")
	errPutSkipped       = errors.New("put target already exists and on_conflict is skip")
	errPutTransientSend = errors.New("put receipt could not be sent yet")
	errPutReceiptRejected = errors.New("put receipt permanently rejected by broker")
)

// ensureIntakeKey publishes the deterministic tenant write-intake public key for
// the currently unlocked vault. Requester machines pin this public key; the
// private half never leaves approver memory.
func (a *App) ensureIntakeKey() error {
	a.mu.Lock()
	if a.cfg.Role != "approver" || a.cfg.Token == "" || a.vault == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	key := append([]byte(nil), a.vault.key...)
	vaultID := a.vault.plain.VaultID
	client := newBrokerClient(a.cfg.BrokerURL, a.cfg.Token)
	a.mu.Unlock()
	defer cli.ClearBytes(key)

	pair, err := vaultfile.DeriveIntakeKey(key, vaultID)
	if err != nil {
		return err
	}
	defer pair.Clear()
	pub := pair.PublicBase64()
	current, status, err := client.intakeKey()
	switch {
	case status == http.StatusNotFound:
		return client.putIntakeKey(pub, false)
	case err != nil:
		return err
	case current.IntakePub == pub:
		return nil
	default:
		// 重新生成 vault key 后必须换入口公钥。replace 只由已解锁 approver 发出；
		// requester 本地 pin 会 fail-closed，等待人工核对新指纹。
		// 但本地缓存可能落后于远端：若别处刚换过钥而本机仍是旧库，直接 replace
		// 会用旧钥派生的公钥覆盖新登记。先拉最新库（顺带用会话 key 重解或锁库），
		// 再用刷新后的库派生并与网关现值复核，仍不一致才 replace。
		if _, pullErr := a.pullVault(); pullErr != nil {
			return pullErr
		}
		a.mu.Lock()
		if a.vault == nil {
			a.mu.Unlock()
			return errVaultLocked
		}
		freshKey := append([]byte(nil), a.vault.key...)
		freshVaultID := a.vault.plain.VaultID
		a.mu.Unlock()
		defer cli.ClearBytes(freshKey)
		freshPair, err := vaultfile.DeriveIntakeKey(freshKey, freshVaultID)
		if err != nil {
			return err
		}
		defer freshPair.Clear()
		freshPub := freshPair.PublicBase64()
		latest, _, err := client.intakeKey()
		if err != nil {
			return err
		}
		if latest.IntakePub == freshPub {
			return nil
		}
		return client.putIntakeKey(freshPub, true)
	}
}

func (a *App) syncIntakeKeyAsync() {
	go func() {
		if err := a.ensureIntakeKey(); err != nil && !errors.Is(err, errVaultLocked) {
			log.Println("vault intake key sync failed")
		}
	}()
}

func isPutPendingView(p pendingView) bool {
	return p.State == "waiting" && strings.EqualFold(strings.TrimSpace(p.Mode), protocol.ModePut)
}

func (a *App) markPutInflight(requestID string) bool {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	if a.putInflight == nil {
		a.putInflight = map[string]bool{}
	}
	if a.putInflight[requestID] {
		return false
	}
	a.putInflight[requestID] = true
	return true
}

func (a *App) unmarkPutInflight(requestID string) {
	a.putMu.Lock()
	delete(a.putInflight, requestID)
	a.putMu.Unlock()
}

// putCompletion is the idempotency record for the narrow window after a vault
// commit succeeds but before audit/receipt confirmation. It binds the exact
// request (request_key, sealed payload digest, vault, item/field) so a retry
// can only resume with the identical request; it is metadata-only and never
// contains the put value. Records persist in a private sidecar journal so a
// crash/restart in that window resumes instead of re-deciding by conflict
// policy against an already-written item.
type putCompletion struct {
	RequestKey    string `json:"request_key"`
	PayloadSHA256 string `json:"payload_sha256"`
	VaultID       string `json:"vault_id"`
	Item          string `json:"item"`
	Field         string `json:"field"`
	VaultItemID   string `json:"vault_item_id"`
	VaultRev      int64  `json:"vault_rev"`
	WrittenAt     string `json:"written_at"`
	AuditReported bool   `json:"audit_reported"`
}

const (
	putJournalMaxRecords    = 128
	putCompletionMaxAge     = 24 * time.Hour
	putConsumedKeyRetention = 24 * time.Hour
)

// putPayloadDigest binds a completion to the exact sealed envelope bytes.
func putPayloadDigest(sealedPut string) string {
	sum := sha256.Sum256([]byte(sealedPut))
	return hex.EncodeToString(sum[:])
}

func putJournalPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "put-completions.json"), nil
}

// ensurePutJournalLockedLocked loads persisted completions once. Caller holds putMu.
func (a *App) ensurePutJournalLoadedLocked() {
	if a.putJournalLoaded {
		return
	}
	a.putJournalLoaded = true
	path, err := putJournalPath()
	if err != nil {
		return
	}
	// A leftover .corrupt file from a previous run keeps automatic put
	// processing disabled across restarts until a human removes/repairs it;
	// otherwise the fail-closed state would silently lapse on restart.
	if _, serr := os.Stat(path + ".corrupt"); serr == nil {
		a.putJournalBroken = true
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	defer cli.ClearBytes(raw)
	// Current format wraps completions + consumed keys; a bare completions
	// map is the legacy format and is still readable.
	var wrapped struct {
		Completions   map[string]putCompletion `json:"completions"`
		ConsumedKeys  map[string]int64         `json:"consumed_keys"`
	}
	stored := map[string]putCompletion{}
	var consumedStored map[string]int64
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Completions != nil {
		stored = wrapped.Completions
		consumedStored = wrapped.ConsumedKeys
	} else if err := json.Unmarshal(raw, &stored); err != nil {
		// Fail closed: a journal we cannot read may hide committed writes.
		// Preserve the bad file for diagnosis and refuse automatic put
		// processing (requests stay for the phone) instead of starting empty.
		a.putJournalBroken = true
		_ = os.Rename(path, path+".corrupt")
		log.Println("put completion journal unreadable; automatic put processing disabled until repaired")
		return
	}
	if a.putCompleted == nil {
		a.putCompleted = map[string]putCompletion{}
	}
	now := time.Now()
	for id, completion := range stored {
		if _, exists := a.putCompleted[id]; exists {
			continue
		}
		if putCompletionExpired(completion, now) {
			continue
		}
		a.putCompleted[id] = completion
	}
	if len(consumedStored) > 0 {
		if a.putConsumedKeys == nil {
			a.putConsumedKeys = map[string]time.Time{}
		}
		for key, epochSec := range consumedStored {
			seenAt := time.Unix(epochSec, 0)
			if now.Sub(seenAt) <= putConsumedKeyRetention {
				a.putConsumedKeys[key] = seenAt
			}
		}
	}
}

// putJournalIsBroken reports whether an existing journal could not be parsed.
func (a *App) putJournalIsBroken() bool {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	a.ensurePutJournalLoadedLocked()
	return a.putJournalBroken
}

func putCompletionExpired(completion putCompletion, now time.Time) bool {
	writtenAt, err := time.Parse(time.RFC3339, completion.WrittenAt)
	return err != nil || now.Sub(writtenAt) > putCompletionMaxAge
}

// savePutJournalLockedLocked prunes and persists completions. Caller holds putMu.
func (a *App) savePutJournalLocked() {
	now := time.Now()
	for id, completion := range a.putCompleted {
		if putCompletionExpired(completion, now) {
			delete(a.putCompleted, id)
		}
	}
	if len(a.putCompleted) > putJournalMaxRecords {
		ids := make([]string, 0, len(a.putCompleted))
		for id := range a.putCompleted {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool {
			return a.putCompleted[ids[i]].WrittenAt < a.putCompleted[ids[j]].WrittenAt
		})
		for len(a.putCompleted) > putJournalMaxRecords {
			delete(a.putCompleted, ids[0])
			ids = ids[1:]
		}
	}
	for key, seenAt := range a.putConsumedKeys {
		if now.Sub(seenAt) > putConsumedKeyRetention {
			delete(a.putConsumedKeys, key)
		}
	}
	path, err := putJournalPath()
	if err != nil {
		log.Println("put completion journal path unavailable")
		return
	}
	if len(a.putCompleted) == 0 && len(a.putConsumedKeys) == 0 {
		_ = os.Remove(path)
		return
	}
	consumed := make(map[string]int64, len(a.putConsumedKeys))
	for key, seenAt := range a.putConsumedKeys {
		consumed[key] = seenAt.Unix()
	}
	raw, err := json.Marshal(map[string]any{
		"completions":   a.putCompleted,
		"consumed_keys": consumed,
	})
	if err != nil {
		log.Println("put completion journal encode failed")
		return
	}
	defer cli.ClearBytes(raw)
	if err := writePrivateFile(path, raw, 0o600); err != nil {
		log.Println("put completion journal save failed")
	}
}

func (a *App) putCompletionFor(requestID string) (putCompletion, bool) {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	a.ensurePutJournalLoadedLocked()
	completion, ok := a.putCompleted[requestID]
	return completion, ok
}

func (a *App) storePutCompletion(requestID string, completion putCompletion) {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	a.ensurePutJournalLoadedLocked()
	if a.putCompleted == nil {
		a.putCompleted = map[string]putCompletion{}
	}
	a.putCompleted[requestID] = completion
	a.notePutRequestKeyConsumedLocked(completion.RequestKey)
	a.savePutJournalLocked()
}

func (a *App) markPutAuditReported(requestID string) {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	a.ensurePutJournalLoadedLocked()
	if completion, ok := a.putCompleted[requestID]; ok {
		completion.AuditReported = true
		a.putCompleted[requestID] = completion
		a.savePutJournalLocked()
	}
}

func (a *App) clearPutCompletion(requestID string) {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	a.ensurePutJournalLoadedLocked()
	delete(a.putCompleted, requestID)
	a.savePutJournalLocked()
}

// notePutRequestKeyConsumedLocked remembers a committed request_key briefly so
// a different request reusing the same key cannot start a second write.
// Caller holds putMu.
func (a *App) notePutRequestKeyConsumedLocked(requestKey string) {
	if strings.TrimSpace(requestKey) == "" {
		return
	}
	if a.putConsumedKeys == nil {
		a.putConsumedKeys = map[string]time.Time{}
	}
	now := time.Now()
	for key, seenAt := range a.putConsumedKeys {
		if now.Sub(seenAt) > putConsumedKeyRetention {
			delete(a.putConsumedKeys, key)
		}
	}
	a.putConsumedKeys[requestKey] = now
}

// putRequestKeyWasConsumed reports whether this request_key already committed
// under some request. The matching request itself resumes via its completion;
// any other request_id reusing the key is a replay.
func (a *App) putRequestKeyWasConsumed(requestKey string) bool {
	if strings.TrimSpace(requestKey) == "" {
		return false
	}
	a.putMu.Lock()
	defer a.putMu.Unlock()
	a.ensurePutJournalLoadedLocked()
	seenAt, ok := a.putConsumedKeys[requestKey]
	if ok && time.Since(seenAt) <= putConsumedKeyRetention {
		return true
	}
	for _, completion := range a.putCompleted {
		if completion.RequestKey == requestKey {
			return true
		}
	}
	return false
}

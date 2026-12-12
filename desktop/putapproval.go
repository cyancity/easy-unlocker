package main

import (
	"errors"
	"log"
	"net/http"
	"strings"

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
		return client.putIntakeKey(pub, true)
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

// putCompletion is the in-memory idempotency record for the narrow window
// after a vault commit succeeds but before audit/receipt confirmation. It is
// intentionally metadata-only and never contains the put value.
type putCompletion struct {
	VaultItemID   string
	VaultRev      int64
	WrittenAt     string
	AuditReported bool
}

func (a *App) putCompletionFor(requestID string) (putCompletion, bool) {
	a.putMu.Lock()
	defer a.putMu.Unlock()
	completion, ok := a.putCompleted[requestID]
	return completion, ok
}

func (a *App) storePutCompletion(requestID string, completion putCompletion) {
	a.putMu.Lock()
	if a.putCompleted == nil {
		a.putCompleted = map[string]putCompletion{}
	}
	a.putCompleted[requestID] = completion
	a.putMu.Unlock()
}

func (a *App) markPutAuditReported(requestID string) {
	a.putMu.Lock()
	if completion, ok := a.putCompleted[requestID]; ok {
		completion.AuditReported = true
		a.putCompleted[requestID] = completion
	}
	a.putMu.Unlock()
}

func (a *App) clearPutCompletion(requestID string) {
	a.putMu.Lock()
	delete(a.putCompleted, requestID)
	a.putMu.Unlock()
}

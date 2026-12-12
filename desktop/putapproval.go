package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
	"github.com/cyancity/easy-unlocker/internal/vaultwrite"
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

// processPutRequests starts independent workers for put requests. Normal read
// approvals keep their existing manual card flow; put is the only mode that can
// be automatic because a brand-new item does not release or overwrite a secret.
func (a *App) processPutRequests(client *brokerClient, list []pendingView) {
	for _, p := range list {
		if !isPutPendingView(p) || strings.TrimSpace(p.RequestID) == "" {
			continue
		}
		if !a.markPutInflight(p.RequestID) {
			continue
		}
		go func(view pendingView) {
			defer a.unmarkPutInflight(view.RequestID)
			_ = a.handlePutRequest(client, view)
		}(p)
	}
}

type putExecution struct {
	payload     protocol.PutPayload
	action      string
	vaultItemID string
	vaultRev    int64
}

// openPutPayload decrypts and validates the intake-sealed payload. The opened
// bytes are zeroed before return; only the typed payload (whose Value stays in
// process memory) is passed to the vault mutation.
func openPutPayload(key []byte, vaultID string, view pendingView, requireFresh bool) (protocol.PutPayload, error) {
	if strings.TrimSpace(view.RequestKey) == "" || strings.TrimSpace(view.PutPayload) == "" {
		return protocol.PutPayload{}, errPutInvalid
	}
	pair, err := vaultfile.DeriveIntakeKey(key, vaultID)
	if err != nil {
		return protocol.PutPayload{}, err
	}
	defer pair.Clear()
	raw, err := boxpayload.Open(pair, protocol.PutBinding(view.RequestKey), view.PutPayload)
	if err != nil {
		return protocol.PutPayload{}, fmt.Errorf("%w: sealed payload cannot be opened", errPutInvalid)
	}
	defer cli.ClearBytes(raw)
	payload, err := protocol.DecodePutPayload(raw)
	if err != nil {
		return protocol.PutPayload{}, fmt.Errorf("%w: %v", errPutInvalid, err)
	}
	if requireFresh {
		if err := protocol.ValidatePutPayloadFreshness(payload, time.Now().Unix()); err != nil {
			return protocol.PutPayload{}, fmt.Errorf("%w: %v", errPutInvalid, err)
		}
	}
	req := protocol.Request{Mode: protocol.ModePut, Item: view.Item}
	if err := protocol.ValidatePutPayloadForRequest(req, payload); err != nil {
		return protocol.PutPayload{}, fmt.Errorf("%w: %v", errPutInvalid, err)
	}
	return payload, nil
}

func putValueFields(payload protocol.PutPayload) map[string]string {
	if payload.Field == protocol.FieldNote {
		return map[string]string{"note": payload.Value}
	}
	return map[string]string{"secret": payload.Value}
}

func setItemExtraString(item *vaultwrite.Item, key, value string) {
	if item.Extra == nil {
		item.Extra = map[string]json.RawMessage{}
	}
	if value == "" {
		delete(item.Extra, key)
		return
	}
	raw, _ := json.Marshal(value)
	item.Extra[key] = raw
}

// putItemExists treats primary names and aliases as the same credential identity,
// matching normal vault lookup. This keeps on_conflict=skip/fail fail-closed when
// a requester uses an alias rather than the primary item name.
func putItemExists(items []vaultwrite.Item, name string) bool {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Name), strings.TrimSpace(name)) {
			return true
		}
		for _, alias := range item.Aliases {
			if strings.EqualFold(strings.TrimSpace(alias), strings.TrimSpace(name)) {
				return true
			}
		}
	}
	return false
}

// applyPutAddMutation adds a brand-new item in the shared vaultwrite shape.
// Existing items are never modified here: skip/fail are no-write outcomes and
// overwrite must be approved on Android with fresh biometric confirmation.
func applyPutAddMutation(p *vaultwrite.Plaintext, payload protocol.PutPayload) (vaultwrite.Item, error) {
	if putItemExists(p.Items, payload.Item) {
		switch payload.OnConflict {
		case protocol.PutConflictSkip:
			return vaultwrite.Item{}, errPutSkipped
		case protocol.PutConflictOverwrite:
			return vaultwrite.Item{}, errPutNeedsPhone
		default:
			return vaultwrite.Item{}, errPutConflictFail
		}
	}
	input := vaultwrite.ItemInput{
		Name:     payload.Item,
		Category: payload.Category,
		Aliases:  payload.Aliases,
		Fields:   putValueFields(payload),
	}
	item, err := vaultwrite.AddItem(p, input, 0)
	if err != nil {
		return vaultwrite.Item{}, err
	}
	idx := vaultwrite.NameIndex(p.Items, item.Name)
	if idx < 0 {
		return vaultwrite.Item{}, errors.New("newly added vault item missing")
	}
	setItemExtraString(&p.Items[idx], "filename", payload.Filename)
	setItemExtraString(&p.Items[idx], "content_type", payload.ContentType)
	setItemExtraString(&p.Items[idx], "origin", payload.Origin)
	return p.Items[idx], nil
}

// executePutRequest validates, writes, and audits one automatic put. It returns
// without a decision for overwrite/locked/transient cases so the pending request
// remains available to the phone or to a later retry.
func (a *App) executePutRequest(client *brokerClient, view pendingView) (putExecution, error) {
	if !isPutPendingView(view) {
		return putExecution{}, errPutInvalid
	}
	if a.putJournalIsBroken() {
		// A journal we cannot read may hide committed writes; automatic
		// processing fails closed and the request stays for the phone.
		return putExecution{}, errPutNeedsPhone
	}
	a.mu.Lock()
	if a.vault == nil {
		a.mu.Unlock()
		return putExecution{}, errVaultLocked
	}
	key := append([]byte(nil), a.vault.key...)
	vaultID := a.vault.plain.VaultID
	a.mu.Unlock()
	defer cli.ClearBytes(key)

	completion, hasCompletion := a.putCompletionFor(view.RequestID)
	// Freshness is an acceptance-time anti-replay check. Once this device has
	// committed the write, its bound completion record is the idempotency proof;
	// a long audit/receipt network outage must not turn that committed write into a denial.
	payload, err := openPutPayload(key, vaultID, view, !hasCompletion)
	if err != nil {
		return putExecution{}, err
	}
	// The receipt public key is bound into the sealed payload: a broker that
	// swaps view.SealPublicKey must not redirect the receipt (and the write
	// must not happen under a swapped key). Fail closed before any mutation.
	if strings.TrimSpace(payload.SealPublicKey) == "" || payload.SealPublicKey != strings.TrimSpace(view.SealPublicKey) {
		return putExecution{}, errPutInvalid
	}
	digest := putPayloadDigest(view.PutPayload)
	out := putExecution{payload: payload}
	if hasCompletion {
		// Resume only the exact request that committed: same request_key,
		// same sealed payload, same vault, same item/field. Anything else is
		// a swapped payload under this request_id: drop the record and deny
		// rather than issuing a receipt for a write that never happened.
		if completion.RequestKey != view.RequestKey || completion.PayloadSHA256 != digest ||
			completion.VaultID != vaultID || completion.Item != payload.Item || completion.Field != payload.Field {
			a.clearPutCompletion(view.RequestID)
			return putExecution{}, errPutInvalid
		}
		// A previous attempt committed the vault write but may have failed before
		// audit/receipt confirmation. Do not treat the now-existing item as a
		// conflict: reuse the exact committed metadata and finish the protocol.
		// Audit and receipt use the completion's recorded item/field.
		out.action = protocol.PutActionAdded
		out.vaultItemID = completion.VaultItemID
		out.vaultRev = completion.VaultRev
		out.payload.Item = completion.Item
		out.payload.Field = completion.Field
		out.payload.Value = ""
		if err := a.reportPutAudit(client, view, payload, completion); err != nil {
			return putExecution{}, err
		}
		return out, nil
	}
	if a.putRequestKeyWasConsumed(view.RequestKey) {
		// This request_key already committed under another request: replay.
		return putExecution{}, errPutInvalid
	}

	// Existence/conflict judgment happens inside the commit mutation, which the
	// shared vaultwrite core replays on the freshest remote plaintext after a
	// 409. Judging from the possibly stale local plain could skip/deny an item
	// another device just deleted (or wait for the phone on a phantom conflict).
	var written vaultwrite.Item
	res, err := a.commitVaultEditResult(func(p *vaultPlaintext) error {
		var mutateErr error
		written, mutateErr = applyPutAddMutation(p, payload)
		return mutateErr
	})
	if err != nil {
		if errors.Is(err, errPutSkipped) {
			out.action = protocol.PutActionSkipped
			out.payload.Value = ""
			return out, nil
		}
		return putExecution{}, err
	}
	defer vaultwrite.ClearPlaintext(&res.Plaintext)
	out.action = protocol.PutActionAdded
	out.vaultItemID = written.ID
	out.vaultRev = res.Rev
	completion = putCompletion{
		RequestKey:    view.RequestKey,
		PayloadSHA256: digest,
		VaultID:       vaultID,
		Item:          payload.Item,
		Field:         payload.Field,
		VaultItemID:   written.ID,
		VaultRev:      res.Rev,
		WrittenAt:     time.Now().UTC().Format(time.RFC3339),
	}
	a.storePutCompletion(view.RequestID, completion)
	// The mutation is committed; the payload string copy is no longer needed.
	out.payload.Value = ""
	payload.Value = ""
	if err := a.reportPutAudit(client, view, payload, completion); err != nil {
		return putExecution{}, err
	}
	return out, nil
}

// reportPutAudit makes the phone-visible audit at-least-once before the put
// receipt is sent. Broker request_id idempotency suppresses duplicate events
// and duplicate pushes when a retry occurs after a partial network failure.
func (a *App) reportPutAudit(client *brokerClient, view pendingView, payload protocol.PutPayload, completion putCompletion) error {
	if completion.AuditReported {
		return nil
	}
	audit := protocol.VaultWriteAuditRequest{
		RequestID:           view.RequestID,
		// Item/field come from the bound completion record, never from a
		// re-decoded payload that might have been swapped under this request.
		Item:                completion.Item,
		Field:               completion.Field,
		Action:              protocol.VaultWriteActionAdded,
		VaultItemID:         completion.VaultItemID,
		VaultRev:            completion.VaultRev,
		RequesterDeviceID:   strings.TrimSpace(view.DeviceID),
		RequesterDeviceName: strings.TrimSpace(view.DeviceName),
		WrittenAt:           completion.WrittenAt,
	}
	if err := client.reportVaultWrite(audit); err != nil {
		log.Println("vault-write audit report failed")
		return fmt.Errorf("%w: audit report: %v", errPutTransientSend, err)
	}
	a.markPutAuditReported(view.RequestID)
	return nil
}

func deterministicPutRejection(err error) bool {
	return errors.Is(err, errPutInvalid) ||
		errors.Is(err, errPutConflictFail) ||
		errors.Is(err, vaultwrite.ErrInvalidInput) ||
		errors.Is(err, vaultwrite.ErrDuplicateName) ||
		errors.Is(err, vaultwrite.ErrItemNotFound)
}

func sendPutReceipt(client *brokerClient, view pendingView, out putExecution) error {
	pub, err := boxpayload.ParsePublic(view.SealPublicKey)
	if err != nil {
		return errPutInvalid
	}
	raw, err := protocol.EncodePutReceipt(protocol.PutReceipt{
		Item:     out.payload.Item,
		Field:    out.payload.Field,
		Action:   out.action,
		VaultRev: out.vaultRev,
	})
	if err != nil {
		return errPutInvalid
	}
	defer cli.ClearBytes(raw)
	envelope, err := boxpayload.Seal(pub, view.RequestID, raw)
	if err != nil {
		return err
	}
	if err := client.decidePutReceipt(view.RequestID, envelope); err != nil {
		if errors.Is(err, errPutReceiptRejected) {
			return err
		}
		return fmt.Errorf("%w: %v", errPutTransientSend, err)
	}
	return nil
}

// handlePutRequest applies the W1-simple rule chosen for this slice: brand-new
// items are written automatically by an unlocked approver, skip is acknowledged
// without a vault write, conflict=fail is rejected, and overwrite remains for
// phone biometric approval. Invalid sealed payloads are denied so requesters do
// not wait for expiry.
func (a *App) handlePutRequest(client *brokerClient, view pendingView) error {
	out, err := a.executePutRequest(client, view)
	if err != nil {
		if errors.Is(err, errPutNeedsPhone) || errors.Is(err, errVaultLocked) {
			return err
		}
		if deterministicPutRejection(err) {
			if decideErr := client.decide(view.RequestID, "deny", ""); decideErr != nil {
				return decideErr
			}
		}
		return err
	}
	if out.action == protocol.PutActionSkipped {
		if err := sendPutReceipt(client, view, out); err != nil {
			if errors.Is(err, errPutInvalid) || errors.Is(err, errPutReceiptRejected) {
				a.clearPutCompletion(view.RequestID)
			}
			return err
		}
		a.clearPutCompletion(view.RequestID)
		return nil
	}
	if out.action != protocol.PutActionAdded || out.vaultItemID == "" || out.vaultRev <= 0 {
		return errPutInvalid
	}
	if err := sendPutReceipt(client, view, out); err != nil {
		// Permanent receipt failures (bad seal key, broker 4xx) will never
		// succeed on retry; drop the completion instead of retrying every
		// poll until expiry. Journal pruning bounds any remaining records.
		if errors.Is(err, errPutInvalid) || errors.Is(err, errPutReceiptRejected) {
			a.clearPutCompletion(view.RequestID)
		}
		return err
	}
	a.clearPutCompletion(view.RequestID)
	return nil
}

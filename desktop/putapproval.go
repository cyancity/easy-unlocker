package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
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
	a.mu.Lock()
	if a.vault == nil {
		a.mu.Unlock()
		return putExecution{}, errVaultLocked
	}
	key := append([]byte(nil), a.vault.key...)
	vaultID := a.vault.plain.VaultID
	exists := putItemExists(a.vault.plain.Items, view.Item)
	a.mu.Unlock()
	defer cli.ClearBytes(key)

	completion, hasCompletion := a.putCompletionFor(view.RequestID)
	// Freshness is an acceptance-time anti-replay check. Once this device has
	// committed the write, its in-memory completion is the idempotency proof;
	// a long audit/receipt network outage must not turn that committed write into a denial.
	payload, err := openPutPayload(key, vaultID, view, !hasCompletion)
	if err != nil {
		return putExecution{}, err
	}
	out := putExecution{payload: payload}
	if hasCompletion {
		// A previous attempt committed the vault write but may have failed before
		// audit/receipt confirmation. Do not treat the now-existing item as a
		// conflict: reuse the exact committed metadata and finish the protocol.
		out.action = protocol.PutActionAdded
		out.vaultItemID = completion.VaultItemID
		out.vaultRev = completion.VaultRev
		if err := a.reportPutAudit(client, view, payload, completion); err != nil {
			return putExecution{}, err
		}
		return out, nil
	}
	if exists {
		switch payload.OnConflict {
		case protocol.PutConflictSkip:
			out.action = protocol.PutActionSkipped
			return out, nil
		case protocol.PutConflictOverwrite:
			return putExecution{}, errPutNeedsPhone
		default:
			return putExecution{}, errPutConflictFail
		}
	}

	var written vaultwrite.Item
	res, err := a.commitVaultEditResult(func(p *vaultPlaintext) error {
		var mutateErr error
		written, mutateErr = applyPutAddMutation(p, payload)
		return mutateErr
	})
	if err != nil {
		if errors.Is(err, errPutSkipped) {
			out.action = protocol.PutActionSkipped
			return out, nil
		}
		return putExecution{}, err
	}
	out.action = protocol.PutActionAdded
	out.vaultItemID = written.ID
	out.vaultRev = res.Rev
	completion = putCompletion{
		VaultItemID: written.ID,
		VaultRev:    res.Rev,
		WrittenAt:   time.Now().UTC().Format(time.RFC3339),
	}
	a.storePutCompletion(view.RequestID, completion)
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
		Item:                payload.Item,
		Field:               payload.Field,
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
			return err
		}
		a.clearPutCompletion(view.RequestID)
		return nil
	}
	if out.action != protocol.PutActionAdded || out.vaultItemID == "" || out.vaultRev <= 0 {
		return errPutInvalid
	}
	if err := sendPutReceipt(client, view, out); err != nil {
		return err
	}
	a.clearPutCompletion(view.RequestID)
	return nil
}

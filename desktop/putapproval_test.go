package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
)

func sealedPutView(t *testing.T, item, conflict, field, value string) (pendingView, boxpayload.KeyPair, protocol.PutPayload) {
	t.Helper()
	intake, err := vaultfile.DeriveIntakeKey(testVaultKey, "vault-test-1")
	if err != nil {
		t.Fatal(err)
	}
	defer intake.Clear()
	receiptKey, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	payload := protocol.PutPayload{
		Version: protocol.PutPayloadVersion, Kind: protocol.PutPayloadKind,
		Item: item, Aliases: []string{"agent-alias"}, Category: protocol.PutCategoryKey,
		Field: field, Value: value, CreatedAt: time.Now().Unix(),
		Filename: "google-services.json", ContentType: "application/json",
		OnConflict: conflict, Origin: "agent-put-test", SealPublicKey: receiptKey.PublicBase64(),
	}
	raw, err := protocol.EncodePutPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.ClearBytes(raw)
	requestKey := "0123456789abcdef0123456789abcdef"
	sealed, err := boxpayload.Seal(intake.Public, protocol.PutBinding(requestKey), raw)
	if err != nil {
		t.Fatal(err)
	}
	view := pendingView{
		RequestID: "req-put-test", Item: item, Mode: protocol.ModePut, Purpose: "agent test",
		TTL: 300, Delivery: protocol.DeliveryEphemeral, State: "waiting",
		SealPublicKey: receiptKey.PublicBase64(), PutPayload: sealed, RequestKey: requestKey,
		DeviceID: fbRequesterID, DeviceName: "builder-machine",
	}
	return view, receiptKey, payload
}

func preparePutApp(t *testing.T) (*fakeBroker, *App, *brokerClient) {
	t.Helper()
	isolateConfig(t)
	fb := newFakeBroker(t)
	fb.revMode = "json"
	blob := sealTestBlob(t, testVaultKey, testPlainJSON)
	fb.setVault(blob, "wrap-fixture")
	app := unlockedTestApp(t, fb.URL(), blob)
	app.cached.Rev = 1
	return fb, app, newBrokerClient(fb.URL(), fbApproverToken)
}

func openDecisionPutReceipt(t *testing.T, key boxpayload.KeyPair, requestID, envelope string) protocol.PutReceipt {
	t.Helper()
	raw, err := boxpayload.Open(key, requestID, envelope)
	if err != nil {
		t.Fatalf("open receipt: %v", err)
	}
	defer cli.ClearBytes(raw)
	receipt, err := protocol.DecodePutReceipt(raw)
	if err != nil {
		t.Fatalf("decode receipt: %v", err)
	}
	return receipt
}

func TestDesktopPutAutoAddsNewItemSealedReceiptAndAudit(t *testing.T) {
	fb, app, client := preparePutApp(t)
	const sentinel = "desktop-put-secret-sentinel"
	view, receiptKey, payload := sealedPutView(t, "agent-new-credential", protocol.PutConflictFail, protocol.FieldPassword, sentinel)
	defer receiptKey.Clear()

	if err := app.handlePutRequest(client, view); err != nil {
		t.Fatalf("handlePutRequest: %v", err)
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 || decisions[0].ID != view.RequestID {
		t.Fatalf("decision count/id mismatch")
	}
	if decisions[0].Body["decision"] != "approve" || decisions[0].Body["decision_kind"] != protocol.DecisionKindPutReceipt {
		t.Fatalf("put decision missing capability kind: %v", decisions[0].Body)
	}
	envelope, _ := decisions[0].Body["payload"].(string)
	if envelope == "" || strings.Contains(envelope, sentinel) {
		t.Fatal("receipt payload missing or contains plaintext")
	}
	receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
	if receipt.Action != protocol.PutActionAdded || receipt.Item != payload.Item || receipt.Field != protocol.FieldPassword || receipt.VaultRev == 0 {
		t.Fatalf("unexpected receipt metadata: %+v", receipt)
	}

	audits := fb.vaultAuditBodies()
	if len(audits) != 1 {
		t.Fatalf("vault-write audit count = %d, want 1", len(audits))
	}
	auditRaw, _ := json.Marshal(audits[0])
	if strings.Contains(string(auditRaw), sentinel) || strings.Contains(string(auditRaw), "google-services.json") {
		t.Fatal("audit must not contain secret value or filename")
	}
	if audits[0]["item"] != payload.Item || audits[0]["action"] != "added" || audits[0]["request_id"] != view.RequestID || audits[0]["vault_rev"] != float64(receipt.VaultRev) {
		t.Fatalf("unexpected audit metadata: %v", audits[0])
	}

	items := blobItems(t, fb.currentVault().Blob)
	var added map[string]any
	for _, item := range items {
		if item["name"] == payload.Item {
			added = item
		}
	}
	if added == nil {
		t.Fatal("uploaded vault does not contain the new item")
	}
	if added["secret"] != sentinel || added["category"] != payload.Category || added["filename"] != payload.Filename || added["content_type"] != payload.ContentType || added["origin"] != payload.Origin {
		t.Fatal("uploaded item field or metadata mismatch")
	}
	aliases, _ := added["aliases"].([]any)
	if len(aliases) != 1 || aliases[0] != "agent-alias" {
		t.Fatal("uploaded aliases mismatch")
	}
}

func TestDesktopPutSkipExistingSendsSkippedReceiptWithoutVaultWrite(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, _ := sealedPutView(t, "OPENAI_API_KEY", protocol.PutConflictSkip, protocol.FieldPassword, "replacement-must-not-write")
	defer receiptKey.Clear()

	if err := app.handlePutRequest(client, view); err != nil {
		t.Fatalf("handlePutRequest skip: %v", err)
	}
	if len(fb.putBodies()) != 0 || len(fb.vaultAuditBodies()) != 0 {
		t.Fatal("skip must not upload vault or report an addition audit")
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 || decisions[0].Body["decision_kind"] != protocol.DecisionKindPutReceipt {
		t.Fatalf("skip receipt decision missing: %v", decisions)
	}
	envelope, _ := decisions[0].Body["payload"].(string)
	receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
	if receipt.Action != protocol.PutActionSkipped || receipt.VaultRev != 0 {
		t.Fatalf("unexpected skip receipt: %+v", receipt)
	}
}

func TestDesktopPutFailConflictIsDeniedWithoutWrite(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, _ := sealedPutView(t, "OPENAI_API_KEY", protocol.PutConflictFail, protocol.FieldPassword, "replacement-must-not-write")
	defer receiptKey.Clear()

	err := app.handlePutRequest(client, view)
	if !errors.Is(err, errPutConflictFail) {
		t.Fatalf("handlePutRequest err = %v, want conflict", err)
	}
	if len(fb.putBodies()) != 0 || len(fb.vaultAuditBodies()) != 0 {
		t.Fatal("conflict=fail must not write or audit")
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 || decisions[0].Body["decision"] != "deny" {
		t.Fatalf("conflict should be denied exactly once: %v", decisions)
	}
	if _, hasKind := decisions[0].Body["decision_kind"]; hasKind {
		t.Fatal("deny must not carry put_receipt decision_kind")
	}
}

func TestDesktopPutOverwriteExistingWaitsForPhone(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, _ := sealedPutView(t, "OPENAI_API_KEY", protocol.PutConflictOverwrite, protocol.FieldPassword, "replacement-must-not-write")
	defer receiptKey.Clear()

	err := app.handlePutRequest(client, view)
	if !errors.Is(err, errPutNeedsPhone) {
		t.Fatalf("handlePutRequest err = %v, want phone-required", err)
	}
	if len(fb.putBodies()) != 0 || len(fb.decisionBodies()) != 0 || len(fb.vaultAuditBodies()) != 0 {
		t.Fatal("desktop must not overwrite, decide, or audit existing-item puts")
	}
}

func TestDesktopPutOverwriteOfMissingItemIsAnAutomaticAddition(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, _ := sealedPutView(t, "brand-new-overwrite-target", protocol.PutConflictOverwrite, protocol.FieldNote, "{\"json\":true}")
	defer receiptKey.Clear()

	if err := app.handlePutRequest(client, view); err != nil {
		t.Fatalf("handlePutRequest add through overwrite policy: %v", err)
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 {
		t.Fatalf("missing addition decision")
	}
	envelope, _ := decisions[0].Body["payload"].(string)
	receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
	if receipt.Action != protocol.PutActionAdded || receipt.Field != protocol.FieldNote {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
}

func TestDesktopPutRejectsStaleOrMismatchedPayload(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, payload := sealedPutView(t, "stale-item", protocol.PutConflictFail, protocol.FieldPassword, "stale-value")
	defer receiptKey.Clear()
	payload.CreatedAt = time.Now().Unix() - protocol.PutPayloadMaxClockSkewSeconds - 10
	raw, err := protocol.EncodePutPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	intake, err := vaultfile.DeriveIntakeKey(testVaultKey, "vault-test-1")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := boxpayload.Seal(intake.Public, protocol.PutBinding(view.RequestKey), raw)
	cli.ClearBytes(raw)
	intake.Clear()
	if err != nil {
		t.Fatal(err)
	}
	view.PutPayload = sealed

	if err := app.handlePutRequest(client, view); !errors.Is(err, errPutInvalid) {
		t.Fatalf("stale payload err = %v, want invalid", err)
	}
	if len(fb.putBodies()) != 0 || len(fb.decisionBodies()) != 1 || fb.decisionBodies()[0].Body["decision"] != "deny" {
		t.Fatal("stale payload must be denied once without a vault write")
	}
}

func TestDesktopPutRetriesAuditAndReceiptWithoutSecondWrite(t *testing.T) {
	t.Run("audit failure", func(t *testing.T) {
		fb, app, client := preparePutApp(t)
		fb.failAudits = 1
		view, receiptKey, _ := sealedPutView(t, "retry-audit-item", protocol.PutConflictFail, protocol.FieldPassword, "retry-secret")
		defer receiptKey.Clear()

		if err := app.handlePutRequest(client, view); !errors.Is(err, errPutTransientSend) {
			t.Fatalf("first attempt err=%v, want transient send", err)
		}
		if got := len(fb.putBodies()); got != 1 {
			t.Fatalf("vault writes after first attempt=%d, want 1", got)
		}
		if got := len(fb.vaultAuditBodies()); got != 0 {
			t.Fatalf("failed audit was recorded %d times", got)
		}
		if err := app.handlePutRequest(client, view); err != nil {
			t.Fatalf("retry after audit failure: %v", err)
		}
		if got := len(fb.putBodies()); got != 1 {
			t.Fatalf("retry wrote vault again, writes=%d", got)
		}
		if got := len(fb.vaultAuditBodies()); got != 1 {
			t.Fatalf("audit count after retry=%d, want 1", got)
		}
		decisions := fb.decisionBodies()
		if len(decisions) != 1 {
			t.Fatalf("decision count=%d, want 1", len(decisions))
		}
		envelope, _ := decisions[0].Body["payload"].(string)
		receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
		if receipt.Action != protocol.PutActionAdded || receipt.VaultRev != 2 {
			t.Fatalf("receipt after retry mismatch: %+v", receipt)
		}
	})

	t.Run("receipt decision failure", func(t *testing.T) {
		fb, app, client := preparePutApp(t)
		fb.failDecisions = 1
		view, receiptKey, _ := sealedPutView(t, "retry-decision-item", protocol.PutConflictFail, protocol.FieldPassword, "retry-secret")
		defer receiptKey.Clear()

		if err := app.handlePutRequest(client, view); !errors.Is(err, errPutTransientSend) {
			t.Fatalf("first attempt err=%v, want transient send", err)
		}
		if got := len(fb.vaultAuditBodies()); got != 1 {
			t.Fatalf("audit count after first attempt=%d, want 1", got)
		}
		if err := app.handlePutRequest(client, view); err != nil {
			t.Fatalf("retry after decision failure: %v", err)
		}
		if got := len(fb.putBodies()); got != 1 {
			t.Fatalf("retry wrote vault again, writes=%d", got)
		}
		if got := len(fb.vaultAuditBodies()); got != 1 {
			t.Fatalf("retry duplicated audit, count=%d", got)
		}
		decisions := fb.decisionBodies()
		if len(decisions) != 1 {
			t.Fatalf("successful decision count=%d, want 1", len(decisions))
		}
		envelope, _ := decisions[0].Body["payload"].(string)
		receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
		if receipt.Action != protocol.PutActionAdded || receipt.VaultRev != 2 {
			t.Fatalf("receipt after decision retry mismatch: %+v", receipt)
		}
	})
}

func TestDesktopPutCommittedCompletionSurvivesAuditReceiptRetryBeyondFreshnessWindow(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, payload := sealedPutView(t, "stale-committed-item", protocol.PutConflictFail, protocol.FieldPassword, "already-written")
	defer receiptKey.Clear()
	payload.CreatedAt = time.Now().Unix() - protocol.PutPayloadMaxClockSkewSeconds - 10
	raw, err := protocol.EncodePutPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	intake, err := vaultfile.DeriveIntakeKey(testVaultKey, "vault-test-1")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := boxpayload.Seal(intake.Public, protocol.PutBinding(view.RequestKey), raw)
	cli.ClearBytes(raw)
	intake.Clear()
	if err != nil {
		t.Fatal(err)
	}
	view.PutPayload = sealed
	app.storePutCompletion(view.RequestID, putCompletion{
		RequestKey:    view.RequestKey,
		PayloadSHA256: putPayloadDigest(view.PutPayload),
		VaultID:       "vault-test-1",
		Item:          payload.Item,
		Field:         payload.Field,
		VaultItemID:   "item-already-committed",
		VaultRev:      2,
		WrittenAt:     time.Now().UTC().Format(time.RFC3339),
		AuditReported: true,
	})

	if err := app.handlePutRequest(client, view); err != nil {
		t.Fatalf("committed retry must not become a stale denial: %v", err)
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 || decisions[0].Body["decision"] != "approve" {
		t.Fatalf("committed retry should finish approval receipt, decisions=%v", decisions)
	}
	envelope, _ := decisions[0].Body["payload"].(string)
	receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
	if receipt.Action != protocol.PutActionAdded || receipt.VaultRev != 2 {
		t.Fatalf("unexpected completion receipt: %+v", receipt)
	}
	if len(fb.putBodies()) != 0 || len(fb.vaultAuditBodies()) != 0 {
		t.Fatal("completion retry must not write vault or duplicate an already reported audit")
	}
}

func TestDesktopPutCorruptJournalFailsClosedToPhone(t *testing.T) {
	fb, app, client := preparePutApp(t)
	path, err := putJournalPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{half-written-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	view, receiptKey, _ := sealedPutView(t, "corrupt-journal-item", protocol.PutConflictFail, protocol.FieldPassword, "secret")
	defer receiptKey.Clear()

	if err := app.handlePutRequest(client, view); !errors.Is(err, errPutNeedsPhone) {
		t.Fatalf("corrupt journal err=%v, want needs-phone (no automatic decision)", err)
	}
	if len(fb.putBodies()) != 0 || len(fb.decisionBodies()) != 0 {
		t.Fatal("corrupt journal must not write the vault or decide the request")
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatalf("corrupt journal must be preserved aside for diagnosis: %v", err)
	}

	// The broken state must survive a restart: a fresh App over the same
	// config dir still refuses automatic processing while .corrupt remains.
	restarted := unlockedTestApp(t, fb.URL(), fb.currentVault().Blob)
	if err := restarted.handlePutRequest(client, view); !errors.Is(err, errPutNeedsPhone) {
		t.Fatalf("after restart err=%v, want needs-phone (broken journal must persist)", err)
	}
	if len(fb.putBodies()) != 0 {
		t.Fatal("restarted app must not write the vault with a broken journal")
	}
}

func TestDesktopCardShowsExecCommandAndThreatWarning(t *testing.T) {
	card := classifyPending(pendingView{
		RequestID: "req-exec-1", Item: "OPENAI_API_KEY", Mode: "write",
		Delivery: "ephemeral", State: "waiting",
		CommandDisplay: `"git" "push" "origin"`,
	})
	foundCmd, foundWarn := false, false
	for _, h := range card.Highlights {
		if strings.Contains(h, `"git" "push" "origin"`) {
			foundCmd = true
		}
		if strings.Contains(h, "无沙箱") {
			foundWarn = true
		}
	}
	if !foundCmd || !foundWarn {
		t.Fatalf("card highlights must show the exec command and threat warning: %v", card.Highlights)
	}
}

func TestDesktopPutConsumedRequestKeySurvivesRestart(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, _ := sealedPutView(t, "consumed-key-item", protocol.PutConflictFail, protocol.FieldPassword, "secret")
	defer receiptKey.Clear()
	if err := app.handlePutRequest(client, view); err != nil {
		t.Fatal(err)
	}
	restarted := unlockedTestApp(t, fb.URL(), fb.currentVault().Blob)
	if !restarted.putRequestKeyWasConsumed(view.RequestKey) {
		t.Fatal("consumed request_key must survive restart via the journal")
	}
}

func TestEnsureIntakeKeyRegistersAndRotatesDeterministicPublicKey(t *testing.T) {
	fb, app, _ := preparePutApp(t)
	if err := app.ensureIntakeKey(); err != nil {
		t.Fatalf("ensureIntakeKey register: %v", err)
	}
	expected, err := vaultfile.DeriveIntakeKey(testVaultKey, "vault-test-1")
	if err != nil {
		t.Fatal(err)
	}
	defer expected.Clear()
	fb.mu.Lock()
	if fb.intakePub != expected.PublicBase64() || len(fb.intakePuts) != 1 || fb.intakePuts[0]["replace"] == true {
		fb.mu.Unlock()
		t.Fatal("initial intake key registration mismatch")
	}
	fb.mu.Unlock()

	if err := app.ensureIntakeKey(); err != nil {
		t.Fatalf("ensureIntakeKey idempotent: %v", err)
	}
	if got := len(fb.intakePutBodies()); got != 1 {
		t.Fatalf("same key must not be re-put, puts=%d", got)
	}

	other, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Clear()
	fb.mu.Lock()
	fb.intakePub = other.PublicBase64()
	fb.mu.Unlock()
	if err := app.ensureIntakeKey(); err != nil {
		t.Fatalf("ensureIntakeKey rotate: %v", err)
	}
	puts := fb.intakePutBodies()
	if len(puts) != 2 || puts[1]["replace"] != true || puts[1]["intake_pub"] != expected.PublicBase64() {
		t.Fatalf("rotation must be explicit replace with derived key: %v", puts)
	}
}

// A completion only resumes for the identical bound request. Swapping the
// sealed payload under the same request_id must deny, never receipt "added"
// for an item that was not written.
func TestDesktopPutSwappedPayloadUnderCommittedRequestIsDenied(t *testing.T) {
	fb, app, client := preparePutApp(t)
	fb.failDecisions = 1
	view, receiptKey, _ := sealedPutView(t, "bound-item-a", protocol.PutConflictFail, protocol.FieldPassword, "secret-a")
	defer receiptKey.Clear()
	if err := app.handlePutRequest(client, view); !errors.Is(err, errPutTransientSend) {
		t.Fatalf("first attempt err=%v, want transient send", err)
	}
	if got := len(fb.putBodies()); got != 1 {
		t.Fatalf("vault writes after first attempt=%d, want 1", got)
	}

	swapped, swappedKey, _ := sealedPutView(t, "bound-item-b", protocol.PutConflictFail, protocol.FieldPassword, "secret-b")
	defer swappedKey.Clear()
	swapped.RequestID = view.RequestID
	if err := app.handlePutRequest(client, swapped); !errors.Is(err, errPutInvalid) {
		t.Fatalf("swapped payload err=%v, want invalid", err)
	}
	if got := len(fb.putBodies()); got != 1 {
		t.Fatalf("swapped payload caused another vault write, writes=%d", got)
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 || decisions[0].ID != view.RequestID || decisions[0].Body["decision"] != "deny" {
		t.Fatalf("swapped payload must be denied exactly once, decisions=%v", decisions)
	}
}

// The receipt public key bound inside the sealed payload must equal the outer
// request field; a broker-swapped outer key denies before any vault write.
func TestDesktopPutSwappedSealPublicKeyIsDeniedBeforeWrite(t *testing.T) {
	fb, app, client := preparePutApp(t)
	view, receiptKey, _ := sealedPutView(t, "seal-bind-item", protocol.PutConflictFail, protocol.FieldPassword, "secret")
	defer receiptKey.Clear()
	other, err := boxpayload.Generate()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Clear()
	view.SealPublicKey = other.PublicBase64()

	if err := app.handlePutRequest(client, view); !errors.Is(err, errPutInvalid) {
		t.Fatalf("swapped seal key err=%v, want invalid", err)
	}
	if len(fb.putBodies()) != 0 {
		t.Fatal("swapped seal key must be denied before any vault write")
	}
	if decisions := fb.decisionBodies(); len(decisions) != 1 || decisions[0].Body["decision"] != "deny" {
		t.Fatalf("swapped seal key must be denied, decisions=%v", decisions)
	}
}

// A completion journaled before a crash/restart resumes the receipt on the
// new App instead of re-deciding by conflict policy (which would deny/skip an
// item that was in fact written).
func TestDesktopPutCompletionSurvivesRestartViaJournal(t *testing.T) {
	fb, app, client := preparePutApp(t)
	fb.failDecisions = 1
	view, receiptKey, _ := sealedPutView(t, "restart-item", protocol.PutConflictFail, protocol.FieldPassword, "restart-secret")
	defer receiptKey.Clear()
	if err := app.handlePutRequest(client, view); !errors.Is(err, errPutTransientSend) {
		t.Fatalf("first attempt err=%v, want transient send", err)
	}
	if got := len(fb.putBodies()); got != 1 {
		t.Fatalf("vault writes after first attempt=%d, want 1", got)
	}

	restarted := unlockedTestApp(t, fb.URL(), fb.currentVault().Blob)
	restarted.cached.Rev = fb.currentVault().Rev
	if err := restarted.handlePutRequest(client, view); err != nil {
		t.Fatalf("restarted retry must resume completion: %v", err)
	}
	if got := len(fb.putBodies()); got != 1 {
		t.Fatalf("restart retry wrote vault again, writes=%d", got)
	}
	decisions := fb.decisionBodies()
	if len(decisions) != 1 || decisions[0].Body["decision"] != "approve" {
		t.Fatalf("restart retry must finish with the put receipt, decisions=%v", decisions)
	}
	envelope, _ := decisions[0].Body["payload"].(string)
	receipt := openDecisionPutReceipt(t, receiptKey, view.RequestID, envelope)
	if receipt.Action != protocol.PutActionAdded || receipt.Item != "restart-item" {
		t.Fatalf("unexpected receipt after restart: %+v", receipt)
	}
}

func TestDesktopPendingFiltersPutViews(t *testing.T) {
	fb, app, _ := preparePutApp(t)
	putView, receiptKey, _ := sealedPutView(t, "pending-put-item", protocol.PutConflictFail, protocol.FieldPassword, "secret")
	defer receiptKey.Clear()
	normal := pendingView{RequestID: "req-normal", Item: "some-item", Mode: "env", State: "waiting", Delivery: protocol.DeliveryEphemeral}
	fb.mu.Lock()
	fb.pendingList = []pendingView{putView, normal}
	fb.mu.Unlock()

	list, err := app.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].RequestID != "req-normal" {
		t.Fatalf("Pending must filter mode=put views, got %+v", list)
	}
}

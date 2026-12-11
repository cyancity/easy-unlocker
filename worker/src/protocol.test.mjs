import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  allowsDirectSigApproval,
  buildPendingView,
  MAX_BUNDLE_ITEMS,
  MAX_PUT_PAYLOAD_ENVELOPE_BYTES,
  RESERVED_BUNDLE_ITEM,
  pendingIdempotencyMatch,
  validateRequest,
} from "./protocol.ts";

const PARITY_FIXTURE_PATH = new URL("../../internal/protocol/testdata/request_parity.json", import.meta.url);

test("worker validateRequest matches Go protocol shared parity fixture", () => {
  const fixture = JSON.parse(readFileSync(PARITY_FIXTURE_PATH, "utf8"));
  assert.ok(Array.isArray(fixture.cases) && fixture.cases.length > 0);
  for (const tc of fixture.cases) {
    // Round-trip via JSON text to exercise the exact HTTP request parsing boundary.
    const parsed = JSON.parse(JSON.stringify(tc.body));
    const err = validateRequest(parsed, fixture.max_ttl);
    const gotOk = err === "";
    assert.equal(gotOk, tc.expect_ok, `parity case ${tc.name}: err=${err}`);
  }

  // 16 items allowed, 17 rejected
  const maxItems = {
    item: RESERVED_BUNDLE_ITEM,
    mode: "write",
    purpose: "deploy batch",
    ttl: 60,
    delivery: "ephemeral",
    seal_public_key: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
    lease_ttl: 7200,
    items: Array.from({ length: MAX_BUNDLE_ITEMS }, (_, i) => ({
      env: `VAR_${i}`,
      item: `item-${i}`,
    })),
  };
  assert.equal(validateRequest(maxItems, 3600), "");
  maxItems.items.push({ env: "VAR_16", item: "item-16" });
  assert.notEqual(validateRequest(maxItems, 3600), "");
});

test("worker PendingView exposes items and lease_ttl and disables direct sig approval for #bundle variants", () => {
  const view = buildPendingView({
    id: "req-1",
    item: RESERVED_BUNDLE_ITEM,
    mode: "write",
    purpose: "batch",
    ttl: 60,
    target: "",
    requester: "agent@example-host",
    delivery: "ephemeral",
    field: "",
    receivedAt: 1_700_000_000_000,
    expiresAt: 1_700_000_060_000,
    sealPublicKey: "PUBKEY",
    publicKey: "",
    sshUser: "",
    certTTL: 0,
    items: [{ env: "OPENAI_API_KEY", item: "openai", field: "password" }],
    leaseTTL: 7200,
    leaseMode: "revocable",
    deviceId: "dev1",
    deviceName: "workstation",
  });
  assert.deepEqual(view.items, [{ env: "OPENAI_API_KEY", item: "openai", field: "password" }]);
  assert.equal(view.lease_ttl, 7200);
  assert.equal(view.lease_mode, "revocable");
  assert.equal(allowsDirectSigApproval(RESERVED_BUNDLE_ITEM, "approve"), false);
  assert.equal(allowsDirectSigApproval(" #bundle ", "approve"), false);
  assert.equal(allowsDirectSigApproval("#BUNDLE", "approve"), false);
  assert.equal(allowsDirectSigApproval(RESERVED_BUNDLE_ITEM, "deny"), true);
  assert.equal(allowsDirectSigApproval("openai", "approve"), true);
});

const PUT_PARITY_FIXTURE_PATH = new URL("../../internal/protocol/testdata/put_parity.json", import.meta.url);

test("worker validateRequest matches Go put protocol shared parity fixture", () => {
  const fixture = JSON.parse(readFileSync(PUT_PARITY_FIXTURE_PATH, "utf8"));
  assert.ok(Array.isArray(fixture.cases) && fixture.cases.length > 0);
  for (const tc of fixture.cases) {
    const parsed = JSON.parse(JSON.stringify(tc.body));
    const err = validateRequest(parsed, fixture.max_ttl);
    assert.equal(err === "", tc.expect_ok, `put parity case ${tc.name}: err=${err}`);
  }

  const valid = JSON.parse(JSON.stringify(fixture.cases.find((tc) => tc.name === "valid_put").body));
  valid.put_payload = `v2.${"A".repeat(MAX_PUT_PAYLOAD_ENVELOPE_BYTES)}`;
  assert.notEqual(validateRequest(valid, fixture.max_ttl), "");
});

test("put pending view carries opaque payload and binding key, and direct sig is disabled", () => {
  const view = buildPendingView({
    id: "req-put",
    item: "android-google-services",
    mode: "put",
    purpose: "store credential",
    ttl: 60,
    target: "",
    requester: "agent@example-host",
    delivery: "ephemeral",
    field: "",
    receivedAt: 1_700_000_000_000,
    expiresAt: 1_700_000_060_000,
    sealPublicKey: "RECEIPT-PUB",
    publicKey: "",
    sshUser: "",
    certTTL: 0,
    putPayload: "v2.opaque-ciphertext",
    leaseTTL: 2592000,
    leaseMode: "revocable",
    deviceId: "dev1",
    deviceName: "workstation",
    requestKey: "0123456789abcdef",
  });
  assert.equal(view.put_payload, "v2.opaque-ciphertext");
  assert.equal(view.request_key, "0123456789abcdef");
  assert.equal(view.lease_ttl, 2592000);
  assert.equal(allowsDirectSigApproval("android-google-services", "approve", "put"), false);
  assert.equal(allowsDirectSigApproval("android-google-services", "deny", "put"), true);
});


test("request_key idempotency is scoped to tenant and device and rejects mixed reuse", () => {
  const record = {
    requestKey: "shared-key-0123456789",
    tenant: "tenant-a",
    deviceId: "device-a",
    mode: "put",
    item: "prod-token",
    state: "waiting",
    expiresAt: 2_000,
  };
  const input = { key: record.requestKey, tenant: "tenant-a", deviceId: "device-a", mode: "put", item: "prod-token" };
  assert.equal(pendingIdempotencyMatch(record, input, 1_000), "match");
  assert.equal(pendingIdempotencyMatch(record, { ...input, deviceId: "device-b" }, 1_000), "none");
  assert.equal(pendingIdempotencyMatch(record, { ...input, tenant: "tenant-b" }, 1_000), "none");
  assert.equal(pendingIdempotencyMatch(record, { ...input, item: "other-item" }, 1_000), "conflict");
  assert.equal(pendingIdempotencyMatch(record, { ...input, mode: "write" }, 1_000), "conflict");
  assert.equal(pendingIdempotencyMatch({ ...record, state: "approved" }, input, 1_000), "none");
  assert.equal(pendingIdempotencyMatch(record, input, 2_000), "none");
});

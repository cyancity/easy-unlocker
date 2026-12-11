import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  allowsDirectSigApproval,
  buildPendingView,
  MAX_BUNDLE_ITEMS,
  RESERVED_BUNDLE_ITEM,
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

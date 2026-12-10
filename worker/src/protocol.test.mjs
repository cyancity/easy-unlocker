import assert from "node:assert/strict";
import test from "node:test";
import {
  allowsDirectSigApproval,
  buildPendingView,
  MAX_BUNDLE_ITEMS,
  MAX_LEASE_TTL_SECONDS,
  RESERVED_BUNDLE_ITEM,
  validateRequest,
} from "./protocol.ts";

function baseBundle() {
  return {
    item: RESERVED_BUNDLE_ITEM,
    mode: "write",
    purpose: "deploy batch",
    ttl: 60,
    delivery: "ephemeral",
    seal_public_key: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
    lease_ttl: 7200,
    items: [
      { env: "OPENAI_API_KEY", item: "openai", field: "password" },
      { env: "CF_TOKEN", item: "cf-token", field: "note" },
    ],
  };
}

test("worker validateRequest matches Go protocol rules for #bundle and lease_ttl", () => {
  assert.equal(validateRequest(baseBundle(), 3600), "");

  // #bundle requires items
  const noItems = baseBundle();
  delete noItems.items;
  assert.notEqual(validateRequest(noItems, 3600), "");

  // non-#bundle forbids items
  assert.notEqual(
    validateRequest({
      item: "openai",
      mode: "write",
      purpose: "x",
      ttl: 10,
      items: [{ env: "A", item: "a" }],
    }, 3600),
    "",
  );

  // 16 items ok, 17 rejected
  const maxItems = baseBundle();
  maxItems.items = Array.from({ length: MAX_BUNDLE_ITEMS }, (_, i) => ({
    env: `VAR_${i}`,
    item: `item-${i}`,
  }));
  assert.equal(validateRequest(maxItems, 3600), "");
  maxItems.items.push({ env: "VAR_16", item: "item-16" });
  assert.notEqual(validateRequest(maxItems, 3600), "");

  // duplicate env rejected
  const dup = baseBundle();
  dup.items = [
    { env: "API_KEY", item: "a" },
    { env: "API_KEY", item: "b" },
  ];
  assert.notEqual(validateRequest(dup, 3600), "");

  // reserved item inside bundle rejected
  const res = baseBundle();
  res.items = [{ env: "API_KEY", item: "#items" }];
  assert.notEqual(validateRequest(res, 3600), "");

  // lease_ttl bounds & sign mode guard
  assert.equal(
    validateRequest({ item: "openai", mode: "write", purpose: "x", ttl: 10, lease_ttl: MAX_LEASE_TTL_SECONDS }, 3600),
    "",
  );
  assert.notEqual(
    validateRequest({ item: "openai", mode: "write", purpose: "x", ttl: 10, lease_ttl: MAX_LEASE_TTL_SECONDS + 1 }, 3600),
    "",
  );
  assert.notEqual(
    validateRequest({
      item: "ssh-ca",
      mode: "sign",
      purpose: "x",
      ttl: 10,
      public_key: "ssh-ed25519 AAAA test",
      seal_public_key: "AAAA",
      lease_ttl: 900,
    }, 3600),
    "",
  );
});

test("worker PendingView exposes items and lease_ttl and disables direct sig approval for #bundle", () => {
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
    deviceId: "dev1",
    deviceName: "workstation",
  });
  assert.deepEqual(view.items, [{ env: "OPENAI_API_KEY", item: "openai", field: "password" }]);
  assert.equal(view.lease_ttl, 7200);
  assert.equal(allowsDirectSigApproval(RESERVED_BUNDLE_ITEM, "approve"), false);
  assert.equal(allowsDirectSigApproval(RESERVED_BUNDLE_ITEM, "deny"), true);
  assert.equal(allowsDirectSigApproval("openai", "approve"), true);
});

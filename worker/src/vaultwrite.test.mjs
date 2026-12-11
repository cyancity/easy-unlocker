import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { buildFcmMessage } from "./fcm.ts";
import {
  LeaseCore,
  VAULT_WRITE_EVENT_RETENTION_MS,
  VAULT_WRITE_MAX_EVENTS_PER_TENANT,
  VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN,
  VAULT_WRITE_PUSH_MAX_PER_MIN,
} from "./leaseCore.ts";
import { routeLeaseRequest } from "./leaseHttp.ts";
import { validateVaultWriteAudit } from "./protocol.ts";

class MemStorage {
  map = new Map();
  txChain = Promise.resolve();
  rawOps() {
    return {
      get: async (k) => {
        const v = this.map.get(k);
        return v === undefined ? undefined : structuredClone(v);
      },
      put: async (k, v) => {
        this.map.set(k, structuredClone(v));
      },
      delete: async (k) => {
        const keys = Array.isArray(k) ? k : [k];
        for (const item of keys) this.map.delete(item);
        return true;
      },
      list: async (opts) => {
        const prefix = opts?.prefix ?? "";
        const out = new Map();
        for (const [k, v] of this.map.entries()) {
          if (k.startsWith(prefix)) out.set(k, structuredClone(v));
        }
        return out;
      },
    };
  }
  get(k) { return this.rawOps().get(k); }
  put(k, v) { return this.rawOps().put(k, v); }
  delete(k) { return this.rawOps().delete(k); }
  list(opts) { return this.rawOps().list(opts); }
  transaction(closure) {
    const run = this.txChain.then(() => closure(this.rawOps()));
    this.txChain = run.then(() => undefined, () => undefined);
    return run;
  }
}

function validCoreInput() {
  return {
    tenant: "t1",
    writerDeviceId: "writer-1",
    writerDeviceName: "desktop",
    requestId: "req-vw-1",
    item: "android-google-services",
    field: "note",
    action: "added",
    vaultItemId: "vault-item-1",
    vaultRev: 9,
    requesterDeviceId: "requester-1",
    requesterDeviceName: "build box",
    writtenAt: "2026-12-11T16:00:00Z",
    gateway: "https://broker.example.com",
  };
}


async function seedVaultWriteFacts(storage, tenant, rev, now = Date.now()) {
  await storage.put(`vault:${tenant}`, { blob: "encrypted", rev, updatedAt: now });
  await storage.put(`dev:token-${tenant}`, {
    id: "requester-1", name: "canonical build box", role: "requester", tenant,
    created: now, expiresAt: now + 30 * 24 * 60 * 60 * 1000,
  });
}


test("worker vault-write audit validation matches Go shared parity fixture", () => {
  const fixture = JSON.parse(readFileSync(new URL("../../internal/protocol/testdata/vault_write_audit_parity.json", import.meta.url), "utf8"));
  assert.ok(Array.isArray(fixture.cases) && fixture.cases.length > 0);
  for (const tc of fixture.cases) {
    const parsed = JSON.parse(JSON.stringify(tc.body));
    const err = validateVaultWriteAudit(parsed);
    assert.equal(err === "", tc.expect_ok, `parity case ${tc.name}: err=${err}`);
  }
});

test("validateVaultWriteAudit accepts metadata-only added writes and rejects value-shaped or invalid fields", () => {
  const valid = {
    request_id: "req-1",
    item: "android-google-services",
    field: "note",
    action: "added",
    vault_item_id: "item-1",
    vault_rev: 3,
    requester_device_id: "dev-1",
    requester_device_name: "forged display name",
    written_at: "2026-12-11T16:00:00Z",
  };
  assert.equal(validateVaultWriteAudit(valid), "");
  for (const mutate of [
    (x) => { delete x.request_id; },
    (x) => { x.item = "#bundle"; },
    (x) => { x.field = "secret"; },
    (x) => { x.action = "updated"; },
    (x) => { x.vault_rev = 0; },
    (x) => { x.vault_rev = 2 ** 53; },
    (x) => { x.item = "bad\nitem"; },
    (x) => { x.value = "plaintext"; },
  ]) {
    const bad = structuredClone(valid);
    mutate(bad);
    assert.notEqual(validateVaultWriteAudit(bad), "");
  }
});

test("LeaseCore vault-write audit is tenant scoped, idempotent, retained, rate limited, and push coalesced", async () => {
  let now = 1_800_000_000_000;
  const storage = new MemStorage();
  const core = new LeaseCore(storage, { now: () => now, approverPushTokens: async () => ["push-1"] });
  await seedVaultWriteFacts(storage, "t1", 9, now);
  await seedVaultWriteFacts(storage, "t-burst", 9, now);
  await storage.put("dev:legacy-approver-token", {
    id: "legacy-approver-1", name: "old approver", tenant: "t1",
    created: now, expiresAt: now + 30 * 24 * 60 * 60 * 1000,
  });

  const first = await core.recordVaultWriteAudit(validCoreInput());
  assert.equal(first.status, 200);
  assert.deepEqual(first.pushTokens, ["push-1"]);
  assert.equal(first.gateway, "https://broker.example.com");

  const retry = await core.recordVaultWriteAudit(validCoreInput());
  assert.equal(retry.status, 200);
  assert.equal(retry.eventId, first.eventId);
  assert.deepEqual(retry.pushTokens, []);

  const ev = await core.getVaultWriteEvent("t1", first.eventId);
  assert.equal(ev.item, "android-google-services");
  assert.equal(ev.writer_device_name, "desktop");
  assert.equal(ev.requester_device_name, "canonical build box");
  assert.equal(ev.action, "added");
  assert.equal(ev.vault_rev, 9);
  assert.equal(await core.getVaultWriteEvent("t2", first.eventId), null);
  assert.equal((await core.listVaultWriteEvents("t2")).events.length, 0);

  for (const mutate of [
    (x) => { x.action = "updated"; },
    (x) => { x.vaultRev = 0; },
    (x) => { x.vaultRev = 10; },
    (x) => { x.tenant = "t-no-vault"; },
    (x) => { x.item = "bad\u200bitem"; },
    (x) => { x.requesterDeviceId = "nonexistent-device"; },
    (x) => { x.requesterDeviceId = "legacy-approver-1"; },
    (x) => { x.requesterDeviceId = ""; x.requesterDeviceName = "unverifiable"; },
    (x) => { x.writtenAt = "not-a-time"; },
    (x) => { x.writtenAt = new Date(now + 10 * 60_000).toISOString(); },
  ]) {
    const bad = validCoreInput();
    bad.requestId = `bad-${Math.random()}`;
    mutate(bad);
    assert.equal((await core.recordVaultWriteAudit(bad)).status, 400);
  }

  // 元数据审计端点本身限流；直推每租户每分钟合并/封顶，事件仍完整落库供手机拉取。
  for (let i = 0; i < VAULT_WRITE_MAX_EVENTS_PER_TENANT + 5; i++) {
    if (i > 0 && i % VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN === 0) now += 61_000;
    const input = validCoreInput();
    input.tenant = "t-burst";
    input.requestId = `req-burst-${i}`;
    const res = await core.recordVaultWriteAudit(input);
    assert.equal(res.status, 200, `burst ${i}`);
    assert.deepEqual(res.pushTokens, i % VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN < VAULT_WRITE_PUSH_MAX_PER_MIN ? ["push-1"] : []);
  }
  assert.equal((await core.listVaultWriteEvents("t-burst")).events.length, VAULT_WRITE_MAX_EVENTS_PER_TENANT);

  await seedVaultWriteFacts(storage, "t-rate", 9, now);
  now += 61_000;
  for (let i = 0; i < VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN; i++) {
    const input = validCoreInput();
    input.tenant = "t-rate";
    input.requestId = `req-rate-${i}`;
    assert.equal((await core.recordVaultWriteAudit(input)).status, 200);
  }
  const overRate = validCoreInput();
  overRate.tenant = "t-rate";
  overRate.requestId = "req-rate-over";
  assert.equal((await core.recordVaultWriteAudit(overRate)).status, 429);

  const conflict = validCoreInput();
  conflict.item = "different-item";
  assert.equal((await core.recordVaultWriteAudit(conflict)).status, 409);

  now += VAULT_WRITE_EVENT_RETENTION_MS + 1000;
  await core.pruneExpired(now);
  assert.equal((await core.listVaultWriteEvents("t1")).events.length, 0);
});

test("LeaseCore vault-write request_id idempotency survives event-list eviction", async () => {
  let now = 1_800_000_000_000;
  const storage = new MemStorage();
  const core = new LeaseCore(storage, { now: () => now, approverPushTokens: async () => ["push-1"] });
  await seedVaultWriteFacts(storage, "t-evict", 9, now);
  const original = validCoreInput();
  original.tenant = "t-evict";
  original.requestId = "req-original";
  const first = await core.recordVaultWriteAudit(original);
  assert.equal(first.status, 200);

  now += 61_000;
  for (let i = 0; i < VAULT_WRITE_MAX_EVENTS_PER_TENANT; i++) {
    if (i > 0 && i % VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN === 0) now += 61_000;
    const fill = validCoreInput();
    fill.tenant = "t-evict";
    fill.requestId = `req-fill-${i}`;
    assert.equal((await core.recordVaultWriteAudit(fill)).status, 200, `fill ${i}`);
  }
  assert.equal(await core.getVaultWriteEvent("t-evict", first.eventId), null);
  const retry = await core.recordVaultWriteAudit(original);
  assert.equal(retry.status, 200);
  assert.equal(retry.eventId, first.eventId);
  assert.deepEqual(retry.pushTokens, []);
});

test("routeLeaseRequest vault-write endpoints enforce approver auth, strict JSON, detail pull, and data-only push hook", async () => {
  const storage = new MemStorage();
  const core = new LeaseCore(storage, { approverPushTokens: async () => ["push-1"] });
  await seedVaultWriteFacts(storage, "t1", 4);
  const diskPushes = [];
  const vaultPushes = [];
  const audits = [];
  const dispatch = async (req) => {
    const path = new URL(req.url).pathname;
    const resp = await routeLeaseRequest(req, path, {
      requireApproverTenant: async (r) => (r.headers.get("authorization") === "Bearer approver-tok" ? "t1" : null),
      requireApproverDevice: async (r) =>
        r.headers.get("authorization") === "Bearer approver-tok" ? { id: "writer-1", name: "desktop", tenant: "t1" } : null,
      requireRequesterDevice: async (r) =>
        r.headers.get("authorization") === "Bearer requester-tok" ? { id: "requester-1", name: "box", tenant: "t1" } : null,
      callDo: async (doPath, body) => await core.dispatchDo(doPath, body, "default"),
      sendDiskWritePush: async (tok, gw, eventId) => diskPushes.push({ tok, gw, eventId }),
      sendVaultWritePush: async (tok, gw, eventId) => vaultPushes.push({ tok, gw, eventId }),
      validateVaultWriteAudit,
      audit: (event, fields) => audits.push({ event, ...fields }),
    });
    assert.notEqual(resp, null);
    return resp;
  };
  const body = {
    request_id: "req-http-vw",
    item: "android-google-services",
    field: "note",
    action: "added",
    vault_item_id: "vault-item-1",
    vault_rev: 4,
    requester_device_id: "requester-1",
    requester_device_name: "build box",
    written_at: "2026-12-11T16:00:00Z",
  };

  assert.equal((await dispatch(new Request("https://gw/v1/audit/vault-write", {
    method: "POST", headers: { Authorization: "Bearer requester-tok" }, body: JSON.stringify(body),
  }))).status, 401);
  const badValue = { ...body, value: "must-not-be-accepted" };
  assert.equal((await dispatch(new Request("https://gw/v1/audit/vault-write", {
    method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: JSON.stringify(badValue),
  }))).status, 400);
  assert.equal((await dispatch(new Request("https://gw/v1/audit/vault-write", {
    method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: JSON.stringify({ ...body, action: "updated" }),
  }))).status, 400);

  const rawValid = JSON.stringify(body);
  for (const [name, raw] of [
    ["uppercase key", rawValid.replace('"request_id"', '"REQUEST_ID"')],
    ["decimal vault_rev", rawValid.replace('"vault_rev":4', '"vault_rev":4.0')],
    ["exponent vault_rev", rawValid.replace('"vault_rev":4', '"vault_rev":4e0')],
    ["oversized padded body", rawValid + " ".repeat(64 * 1024)],
    ["oversized multibyte body", `{"request_id":"${"雪".repeat(22000)}",` + rawValid.slice(1)],
  ]) {
    assert.equal((await dispatch(new Request("https://gw/v1/audit/vault-write", {
      method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: raw,
    }))).status, 400, name);
  }

  const ok = await dispatch(new Request("https://gw/v1/audit/vault-write", {
    method: "POST", headers: { Authorization: "Bearer approver-tok", "Content-Type": "application/json" }, body: JSON.stringify(body),
  }));
  assert.equal(ok.status, 200);
  const { event_id: eventId } = await ok.json();
  assert.equal(vaultPushes.length, 1);
  assert.deepEqual(vaultPushes[0], { tok: "push-1", gw: "https://gw", eventId });
  assert.equal(diskPushes.length, 0);
  assert.equal(audits.some((a) => a.event === "vault_write_recorded"), true);
  assert.equal(JSON.stringify(audits).includes("android-google-services"), false);

  const retry = await dispatch(new Request("https://gw/v1/audit/vault-write", {
    method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: JSON.stringify(body),
  }));
  assert.equal(retry.status, 200);
  assert.equal(vaultPushes.length, 1);
  assert.equal((await dispatch(new Request("https://gw/v1/audit/vault-write", {
    method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: JSON.stringify({ ...body, item: "different-item" }),
  }))).status, 409);

  const list = await dispatch(new Request("https://gw/v1/device/vault-write-events", { headers: { Authorization: "Bearer approver-tok" } }));
  assert.equal(list.status, 200);
  const listBody = await list.json();
  assert.equal(listBody.events.length, 1);
  assert.equal(listBody.events[0].id, eventId);
  assert.equal(listBody.events[0].writer_device_name, "desktop");
  assert.equal(listBody.events[0].requester_device_name, "canonical build box");
  assert.equal(JSON.stringify(listBody).includes("broker_share"), false);

  const detail = await dispatch(new Request(`https://gw/v1/device/vault-write-events/${eventId}`, { headers: { Authorization: "Bearer approver-tok" } }));
  assert.equal(detail.status, 200);
  assert.equal((await detail.json()).item, "android-google-services");
  assert.equal((await dispatch(new Request(`https://gw/v1/device/vault-write-events/${eventId}`, { headers: { Authorization: "Bearer requester-tok" } }))).status, 401);

  const fcm = buildFcmMessage("fcm-tok-1", { kind: "vault_write", eventId, gateway: "https://broker.example.com/" });
  assert.equal("notification" in fcm.message, false);
  assert.equal(fcm.message.android.priority, "HIGH");
  assert.equal("notification" in fcm.message.android, false);
  assert.deepEqual(fcm.message.data, { kind: "vault_write", event_id: eventId, gateway: "https://broker.example.com" });
});

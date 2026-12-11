import assert from "node:assert/strict";
import test from "node:test";
import { buildFcmMessage } from "./fcm.ts";
import {
  DISK_WRITE_EVENT_RETENTION_MS,
  DISK_WRITE_MAX_EVENTS_PER_TENANT,
  DISK_WRITE_PUSH_MAX_PER_MIN,
  DISK_WRITE_TICKET_TTL_MS,
  DISK_WRITE_UNCONFIRMED_MS,
  LEASE_RATE_WINDOW_MS,
  LEASE_UNLOCK_MAX_PER_MIN,
  LeaseCore,
  MAX_ACTIVE_LEASES_PER_DEVICE,
  MAX_ACTIVE_LEASES_PER_TENANT,
} from "./leaseCore.ts";
import { routeLeaseRequest } from "./leaseHttp.ts";
import { checkDecisionLeaseGrantsEligibility, shouldIssueDiskWriteTicket, validateLeaseGrants } from "./protocol.ts";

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

function hexId(n) {
  return n.toString(16).padStart(32, "0");
}

test("validateLeaseGrants enforces strict bounds, IDs, fields, and 30d TTL cap", () => {
  const ok = validateLeaseGrants([
    { id: hexId(1), item: "openai", vault_item: "OpenAI", vault_item_id: "v1", field: "password", requested_field: "", ttl: 2592000 },
  ]);
  assert.equal(ok.ok, true);
  assert.equal(validateLeaseGrants([]).ok, false);
  assert.equal(validateLeaseGrants(Array.from({ length: 17 }, (_, i) => ({ id: hexId(i + 1), item: `i${i}`, ttl: 60 }))).ok, false);
  assert.equal(validateLeaseGrants([{ id: hexId(1), item: "a", ttl: 60 }, { id: hexId(1), item: "b", ttl: 60 }]).ok, false);
  assert.equal(validateLeaseGrants([{ id: "BAD", item: "a", ttl: 60 }]).ok, false);
  assert.equal(validateLeaseGrants([{ id: hexId(1), item: "#bundle", ttl: 60 }]).ok, false);
  assert.equal(validateLeaseGrants([{ id: hexId(1), item: "a", ttl: 0 }]).ok, false);
  assert.equal(validateLeaseGrants([{ id: hexId(1), item: "a", ttl: 2592001 }]).ok, false);
  assert.equal(validateLeaseGrants([{ id: hexId(1), item: "a", ttl: 60, extra: 1 }]).ok, false);

  const base = { decision: "approve", deviceOK: true, mode: "write", delivery: "ephemeral", item: "openai", deviceId: "dev-1", sealPublicKey: "PUB", payload: "v2.box" };
  assert.equal(checkDecisionLeaseGrantsEligibility(base).ok, true);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, decision: "deny" }).status, 400);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, deviceOK: false }).status, 403);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, mode: "sign" }).status, 400);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, delivery: "file" }).status, 400);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, delivery: "" }).status, 400);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, item: "#items" }).status, 400);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, deviceId: "" }).status, 400);
  assert.equal(checkDecisionLeaseGrantsEligibility({ ...base, payload: "v1.box" }).status, 400);

  assert.equal(shouldIssueDiskWriteTicket("write", "file", "openai"), true);
  assert.equal(shouldIssueDiskWriteTicket("write", "", "openai"), true);
  assert.equal(shouldIssueDiskWriteTicket("write", "ephemeral", "openai"), false);
  assert.equal(shouldIssueDiskWriteTicket("write", "", "#items"), false);
  assert.equal(shouldIssueDiskWriteTicket("sign", "", "ssh-ca"), false);
});

test("LeaseCore atomic issue, same-key overwrite, unlock isolation, rate limit 429, revoke & device cascade", async () => {
  let now = 1_700_000_000_000;
  const storage = new MemStorage();
  const core = new LeaseCore(storage, {
    now: () => now,
    approverPushTokens: async () => ["push-a"],
  });

  // 1. Atomic creation of 2 leases (bundle).
  const id1 = hexId(101);
  const id2 = hexId(102);
  const issued = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, {
      tenant: "t1",
      deviceId: "dev-1",
      deviceName: "box-1",
      now,
      grants: [
        { id: id1, item: "openai", vault_item: "OpenAI", vault_item_id: "vid-1", field: "password", requested_field: "", ttl: 2592000 },
        { id: id2, item: "deploy", field: "note", requested_field: "note", ttl: 3600 },
      ],
    }),
  );
  assert.equal(issued.ok, true);
  assert.equal(issued.issued.length, 2);
  assert.equal(issued.issued[0].broker_share.length, 43);

  // 2. GET /v1/leases MUST NEVER leak broker_share.
  const listed = await core.listLeases("t1", "");
  assert.equal(listed.leases.length, 2);
  assert.equal(JSON.stringify(listed).includes("broker_share"), false);
  assert.equal(JSON.stringify(listed).includes("brokerShare"), false);
  assert.equal(JSON.stringify(listed).includes(issued.issued[0].broker_share), false);
  // Tenant isolation on listLeases.
  assert.equal((await core.listLeases("t2", "")).leases.length, 0);

  // 3. Same-key overwrite replaces old lease and invalidates old lease_id.
  const id1New = hexId(103);
  const overwritten = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, {
      tenant: "t1",
      deviceId: "dev-1",
      deviceName: "box-1",
      now,
      grants: [{ id: id1New, item: "openai", vault_item_id: "vid-1", field: "password", requested_field: "", ttl: 7200 }],
    }),
  );
  assert.equal(overwritten.ok, true);
  assert.equal((await core.listLeases("t1", "")).leases.length, 2);
  assert.equal((await core.unlockLease({ id: id1, tenant: "t1", deviceId: "dev-1", item: "openai", field: "", delivery: "ephemeral", purpose: "" })).status, 404);

  // 4. Cross-tenant / cross-device / wrong-item / wrong-field / non-ephemeral unlock checks.
  assert.equal((await core.unlockLease({ id: id1New, tenant: "t1", deviceId: "dev-1", item: "openai", field: "", delivery: "file", purpose: "" })).status, 400);
  assert.equal((await core.unlockLease({ id: id1New, tenant: "t2", deviceId: "dev-1", item: "openai", field: "", delivery: "ephemeral", purpose: "" })).status, 404);
  assert.equal((await core.unlockLease({ id: id1New, tenant: "t1", deviceId: "dev-2", item: "openai", field: "", delivery: "ephemeral", purpose: "" })).status, 404);
  assert.equal((await core.unlockLease({ id: id1New, tenant: "t1", deviceId: "dev-1", item: "other", field: "", delivery: "ephemeral", purpose: "" })).status, 404);
  assert.equal((await core.unlockLease({ id: id1New, tenant: "t1", deviceId: "dev-1", item: "openai", field: "note", delivery: "ephemeral", purpose: "" })).status, 404);
  assert.equal((await core.unlockLease({ id: id2, tenant: "t1", deviceId: "dev-1", item: "deploy", field: "password", delivery: "ephemeral", purpose: "" })).status, 404);
  assert.equal((await core.unlockLease({ id: id2, tenant: "t1", deviceId: "dev-1", item: "deploy", field: "", delivery: "ephemeral", purpose: "" })).status, 404);

  const okUnlock = await core.unlockLease({ id: id1New, tenant: "t1", deviceId: "dev-1", item: "openai", field: "password", delivery: "ephemeral", purpose: "run" });
  assert.equal(okUnlock.status, 200);
  assert.equal(okUnlock.body.broker_share, overwritten.issued[0].broker_share);
  assert.equal(okUnlock.body.mode, "no_disk");
  assert.equal(okUnlock.useCount, 1);

  // 5. Cross-tenant lease_id collision rejected atomically (409).
  const collide = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, {
      tenant: "t2",
      deviceId: "dev-x",
      deviceName: "x",
      now,
      grants: [{ id: id1New, item: "steal", ttl: 60 }],
    }),
  );
  assert.equal(collide.ok, false);
  assert.equal(collide.status, 409);

  // 6. Per-device 60/min unlock rate limit (60 total hits in window -> 61st returns 429).
  const idRate = hexId(104);
  await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, {
      tenant: "t1",
      deviceId: "dev-rate",
      deviceName: "r",
      now,
      grants: [{ id: idRate, item: "k", ttl: 3600 }],
    }),
  );
  for (let i = 0; i < LEASE_UNLOCK_MAX_PER_MIN; i++) {
    const r = await core.unlockLease({ id: idRate, tenant: "t1", deviceId: "dev-rate", item: "k", field: "", delivery: "ephemeral", purpose: "" });
    assert.equal(r.status, 200);
  }
  const limited = await core.unlockLease({ id: idRate, tenant: "t1", deviceId: "dev-rate", item: "k", field: "", delivery: "ephemeral", purpose: "" });
  assert.equal(limited.status, 429);
  now += LEASE_RATE_WINDOW_MS + 1000;
  const recovered = await core.unlockLease({ id: idRate, tenant: "t1", deviceId: "dev-rate", item: "k", field: "", delivery: "ephemeral", purpose: "" });
  assert.equal(recovered.status, 200);

  // 7. Immediate burn on revoke (cross-tenant revoke is a no-op; same-tenant revoke destroys share).
  assert.equal((await core.revokeLeases("t2", { id: id1New })).revoked, 0);
  assert.equal((await core.revokeLeases("t1", { id: id1New })).revoked, 1);
  assert.equal((await core.unlockLease({ id: id1New, tenant: "t1", deviceId: "dev-1", item: "openai", field: "", delivery: "ephemeral", purpose: "" })).status, 404);

  // 8. Device revocation cascades and deletes all leases for that device only.
  const removedCount = await storage.transaction((txn) => core.revokeDeviceLeasesInTxn(txn, "t1", "dev-1"));
  assert.equal(removedCount, 1); // id2
  assert.equal((await core.unlockLease({ id: id2, tenant: "t1", deviceId: "dev-1", item: "deploy", field: "note", delivery: "ephemeral", purpose: "" })).status, 404);
  // dev-rate lease untouched
  assert.equal((await core.listLeases("t1", "dev-rate")).leases.length, 1);
});

test("LeaseCore enforces 64/device and 256/tenant active lease quotas", async () => {
  const now = 1_700_000_000_000;
  const storage = new MemStorage();
  const core = new LeaseCore(storage, { now: () => now, approverPushTokens: async () => [] });

  let seq = 1000;
  for (let d = 0; d < 4; d++) {
    for (let batch = 0; batch < 4; batch++) {
      const grants = Array.from({ length: 16 }, (_, j) => ({
        id: hexId(++seq),
        item: `item-${batch}-${j}`,
        ttl: 3600,
      }));
      const r = await storage.transaction((txn) =>
        core.issueGrantsInTxn(txn, { tenant: "t1", deviceId: `dev-${d}`, deviceName: `d${d}`, grants, now }),
      );
      assert.equal(r.ok, true);
    }
  }
  assert.equal((await core.listLeases("t1", "dev-0")).leases.length, MAX_ACTIVE_LEASES_PER_DEVICE);
  assert.equal((await core.listLeases("t1", "")).leases.length, MAX_ACTIVE_LEASES_PER_TENANT);

  // 65th on dev-0 blocked (429), 257th on new dev-4 in same tenant blocked (429), while overwriting existing key on dev-0 succeeds.
  const devOver = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, { tenant: "t1", deviceId: "dev-0", deviceName: "d0", grants: [{ id: hexId(++seq), item: "extra", ttl: 60 }], now }),
  );
  assert.equal(devOver.ok, false);
  assert.equal(devOver.status, 429);

  const tenantOver = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, { tenant: "t1", deviceId: "dev-4", deviceName: "d4", grants: [{ id: hexId(++seq), item: "extra", ttl: 60 }], now }),
  );
  assert.equal(tenantOver.ok, false);
  assert.equal(tenantOver.status, 429);

  const overwriteAtCap = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, { tenant: "t1", deviceId: "dev-0", deviceName: "d0", grants: [{ id: hexId(++seq), item: "item-0-0", ttl: 60 }], now }),
  );
  assert.equal(overwriteAtCap.ok, true);
});

test("Disk-write one-time ticket, 30s unconfirmed fallback, push throttle 10/min, and data-only FCM", async () => {
  let now = 1_700_000_000_000;
  const storage = new MemStorage();
  const core = new LeaseCore(storage, { now: () => now, approverPushTokens: async () => ["fcm-tok-1"] });

  // 1. Ticket creation + cross-device / cross-tenant rejection without consuming ticket.
  await storage.transaction((txn) =>
    core.createDiskWriteTicketInTxn(txn, {
      requestId: "req-dw-1",
      tenant: "t1",
      deviceId: "dev-1",
      deviceName: "laptop",
      item: "openai",
      target: "/home/u/.env",
      gateway: "https://broker.example.com",
      now,
    }),
  );
  assert.equal(
    (await core.recordDiskWriteAudit({ tenant: "t1", deviceId: "dev-2", requestId: "req-dw-1", path: "/tmp/x", envKey: "", writtenAt: "", gateway: "" })).status,
    403,
  );
  assert.equal(
    (await core.recordDiskWriteAudit({ tenant: "t2", deviceId: "dev-1", requestId: "req-dw-1", path: "/tmp/x", envKey: "", writtenAt: "", gateway: "" })).status,
    403,
  );

  // 2. Valid one-time report succeeds, strips control chars, returns pushTokens; replay fails with 403.
  const ok = await core.recordDiskWriteAudit({
    tenant: "t1",
    deviceId: "dev-1",
    requestId: "req-dw-1",
    path: " /home/u/\x00app/.env\n ",
    envKey: "OPENAI_API_KEY",
    writtenAt: "2026-12-11T07:45:00Z",
    gateway: "https://broker.example.com",
  });
  assert.equal(ok.status, 200);
  assert.deepEqual(ok.pushTokens, ["fcm-tok-1"]);
  const replay = await core.recordDiskWriteAudit({
    tenant: "t1",
    deviceId: "dev-1",
    requestId: "req-dw-1",
    path: "/home/u/app/.env",
    envKey: "",
    writtenAt: "",
    gateway: "",
  });
  assert.equal(replay.status, 403);

  const ev = await core.getDiskWriteEvent("t1", ok.eventId);
  assert.equal(ev.path, "/home/u/app/.env");
  assert.equal(ev.env_key, "OPENAI_API_KEY");
  assert.equal(ev.device_name, "laptop");
  assert.equal(ev.item, "openai");
  assert.equal(ev.status, "confirmed");
  assert.equal(await core.getDiskWriteEvent("t2", ok.eventId), null);

  // 3. 30s unconfirmed fallback when CLI never reports back (fires once, not duplicated).
  await storage.transaction((txn) =>
    core.createDiskWriteTicketInTxn(txn, {
      requestId: "req-dw-unconfirmed",
      tenant: "t1",
      deviceId: "dev-1",
      deviceName: "laptop",
      item: "stripe",
      target: "/srv/prod/.env",
      gateway: "https://broker.example.com",
      now,
    }),
  );
  now += DISK_WRITE_UNCONFIRMED_MS;
  const p1 = await core.pruneExpired(now);
  assert.equal(p1.alerts.length, 1);
  assert.equal(p1.alerts[0].tenant, "t1");
  const unconfEv = await core.getDiskWriteEvent("t1", p1.alerts[0].eventId);
  assert.equal(unconfEv.status, "unconfirmed");
  assert.equal(unconfEv.path, "/srv/prod/.env");

  // Running prune again before 5m ticket expiry must NOT emit a duplicate unconfirmed alert.
  now += 15_000;
  const p2 = await core.pruneExpired(now);
  assert.equal(p2.alerts.length, 0);

  // Ticket expires at 5m.
  now += DISK_WRITE_TICKET_TTL_MS;
  await core.pruneExpired(now);
  assert.equal((await storage.list({ prefix: "dwticket:" })).size, 0);

  // 4. Per-tenant 10/min push throttle suppresses extra FCM while still persisting events (capped at 50).
  let pushed = 0;
  for (let i = 0; i < DISK_WRITE_MAX_EVENTS_PER_TENANT + 5; i++) {
    const reqId = `req-burst-${i}`;
    await storage.transaction((txn) =>
      core.createDiskWriteTicketInTxn(txn, {
        requestId: reqId, tenant: "t-burst", deviceId: "dev-b", deviceName: "b", item: "k", target: "/tmp/a", gateway: "https://b", now,
      }),
    );
    const res = await core.recordDiskWriteAudit({
      tenant: "t-burst", deviceId: "dev-b", requestId: reqId, path: `/tmp/f-${i}`, envKey: "", writtenAt: "", gateway: "https://b",
    });
    assert.equal(res.status, 200);
    if (res.pushTokens && res.pushTokens.length > 0) pushed++;
  }
  assert.equal(pushed, DISK_WRITE_PUSH_MAX_PER_MIN);
  assert.equal((await core.listDiskWriteEvents("t-burst")).events.length, DISK_WRITE_MAX_EVENTS_PER_TENANT);

  // 5. 7-day retention cleans up old events.
  now += DISK_WRITE_EVENT_RETENTION_MS + 1000;
  await core.pruneExpired(now);
  assert.equal((await core.listDiskWriteEvents("t-burst")).events.length, 0);

  // 6. D2 = N2 data-only high-priority FCM contains zero sensitive metadata.
  const fcm = buildFcmMessage("fcm-tok-1", { kind: "disk_write", eventId: "ev-123", gateway: "https://broker.example.com/" });
  assert.equal("notification" in fcm.message, false);
  assert.equal(fcm.message.android.priority, "HIGH");
  assert.equal("notification" in fcm.message.android, false);
  assert.deepEqual(fcm.message.data, { kind: "disk_write", event_id: "ev-123", gateway: "https://broker.example.com" });
});

test("routeLeaseRequest enforces approver vs requester auth, strict JSON, and redacted audit logs", async () => {
  const storage = new MemStorage();
  const core = new LeaseCore(storage, { approverPushTokens: async () => ["push-1"] });
  const pushes = [];
  const audits = [];
  const dispatch = async (req) => {
    const path = new URL(req.url).pathname;
    const resp = await routeLeaseRequest(req, path, {
      requireApproverTenant: async (r) => (r.headers.get("authorization") === "Bearer approver-tok" ? "t1" : null),
      requireRequesterDevice: async (r) =>
        r.headers.get("authorization") === "Bearer requester-tok" ? { id: "dev-1", name: "box", tenant: "t1" } : null,
      callDo: async (doPath, body) => await core.dispatchDo(doPath, body, "default"),
      sendDiskWritePush: async (tok, gw, eventId) => pushes.push({ tok, gw, eventId }),
      audit: (event, fields) => audits.push({ event, ...fields }),
    });
    assert.notEqual(resp, null);
    return resp;
  };

  // Seed one lease and one disk-write ticket.
  const lid = hexId(555);
  const issued = await storage.transaction((txn) =>
    core.issueGrantsInTxn(txn, { tenant: "t1", deviceId: "dev-1", deviceName: "box", grants: [{ id: lid, item: "openai", ttl: 3600 }], now: Date.now() }),
  );
  await storage.transaction((txn) =>
    core.createDiskWriteTicketInTxn(txn, {
      requestId: "req-http-dw", tenant: "t1", deviceId: "dev-1", deviceName: "box", item: "openai", target: "/tmp/.env", gateway: "https://gw", now: Date.now(),
    }),
  );

  // Auth separation: requester rejected on approver endpoints; approver rejected on requester endpoints.
  assert.equal((await dispatch(new Request("https://gw/v1/leases", { headers: { Authorization: "Bearer requester-tok" } }))).status, 401);
  assert.equal((await dispatch(new Request(`https://gw/v1/leases/${lid}/unlock`, { method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: JSON.stringify({ item: "openai", delivery: "ephemeral" }) }))).status, 401);
  assert.equal((await dispatch(new Request("https://gw/v1/audit/disk-write", { method: "POST", headers: { Authorization: "Bearer approver-tok" }, body: JSON.stringify({ request_id: "req-http-dw", path: "/tmp/.env" }) }))).status, 401);

  // Unlock works for requester and audit never leaks broker_share.
  const rUnlock = await dispatch(
    new Request(`https://gw/v1/leases/${lid}/unlock`, {
      method: "POST",
      headers: { Authorization: "Bearer requester-tok", "Content-Type": "application/json" },
      body: JSON.stringify({ item: "openai", delivery: "ephemeral" }),
    }),
  );
  assert.equal(rUnlock.status, 200);
  const unlockBody = await rUnlock.json();
  assert.equal(unlockBody.broker_share, issued.issued[0].broker_share);
  assert.equal(JSON.stringify(audits).includes(issued.issued[0].broker_share), false);

  // Approver lists leases without broker_share, then requester self-revokes.
  const rList = await dispatch(new Request("https://gw/v1/leases", { headers: { Authorization: "Bearer approver-tok" } }));
  assert.equal(rList.status, 200);
  const listText = await rList.text();
  assert.equal(listText.includes("broker_share"), false);
  assert.equal(listText.includes(issued.issued[0].broker_share), false);

  const rSelf = await dispatch(
    new Request(`https://gw/v1/leases/${lid}/self-revoke`, {
      method: "POST",
      headers: { Authorization: "Bearer requester-tok" },
    }),
  );
  assert.equal(rSelf.status, 200);
  assert.equal((await rSelf.json()).revoked, 1);

  // Disk-write audit triggers data-only push & approver can fetch event detail.
  const rDw = await dispatch(
    new Request("https://gw/v1/audit/disk-write", {
      method: "POST",
      headers: { Authorization: "Bearer requester-tok", "Content-Type": "application/json" },
      body: JSON.stringify({ request_id: "req-http-dw", path: "/home/u/.env", env_key: "OPENAI_API_KEY" }),
    }),
  );
  assert.equal(rDw.status, 200);
  const { event_id: eventId } = await rDw.json();
  assert.equal(pushes.length, 1);
  assert.equal(pushes[0].eventId, eventId);

  const rEv = await dispatch(new Request(`https://gw/v1/device/disk-write-events/${eventId}`, { headers: { Authorization: "Bearer approver-tok" } }));
  assert.equal(rEv.status, 200);
  assert.equal((await rEv.json()).path, "/home/u/.env");
});

import assert from "node:assert/strict";
import test from "node:test";
import { sealToPublic } from "./box.ts";
import { buildFcmMessage } from "./fcm.ts";
import { JOIN_MAX_PENDING_PER_LINK, JOIN_REQUEST_TTL_MS, JoinCore } from "./joinCore.ts";

class MemoryStorage {
  map = new Map();
  async get(key) {
    return this.map.get(key);
  }
  async put(key, value) {
    this.map.set(key, structuredClone(value));
  }
  async delete(key) {
    if (Array.isArray(key)) {
      for (const k of key) this.map.delete(k);
    } else {
      this.map.delete(key);
    }
  }
  async list(opts) {
    const out = new Map();
    const prefix = opts?.prefix ?? "";
    for (const [k, v] of this.map.entries()) {
      if (k.startsWith(prefix)) out.set(k, structuredClone(v));
    }
    return out;
  }
}

async function generateX25519B64Url() {
  const kp = await crypto.subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]);
  const raw = new Uint8Array(await crypto.subtle.exportKey("raw", kp.publicKey));
  let bin = "";
  for (const b of raw) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function makeCore(nowRef) {
  const storage = new MemoryStorage();
  const createdDevices = [];
  const core = new JoinCore(storage, {
    now: () => nowRef.now,
    seal: sealToPublic,
    createRequesterDevice: async (tenant, name) => {
      const token = `tok-${createdDevices.length + 1}`;
      createdDevices.push({ tenant, name, token });
      return { token, name };
    },
    approverPushTokens: async () => ["fcm-approver-1"],
  });
  return { core, storage, createdDevices };
}

test("worker JoinCore matches Go broker parity cases (approve, pub pin, burn, deny, expire, 429, rotate, fcm kind)", async () => {
  const clock = { now: 1_700_000_000_000 };
  const { core, createdDevices } = makeCore(clock);
  const pub = await generateX25519B64Url();

  // Create link (second call without rotate returns 409)
  const link1 = await core.createOrRotateLink("tenant-a", false);
  assert.equal(link1.status, 200);
  const joinId = link1.body.join_id;
  const dupLink = await core.createOrRotateLink("tenant-a", false);
  assert.equal(dupLink.status, 409);

  // Submit join
  const sub = await core.submitJoin({
    joinId,
    session: "worker-session-approve-001",
    pub,
    name: "vps-example",
    remoteIp: "203.0.113.10",
  });
  assert.equal(sub.status, 200);
  assert.deepEqual(sub.pushTokens, ["fcm-approver-1"]);

  // FCM join payload check
  const fcm = buildFcmMessage("fcm-approver-1", {
    kind: "join",
    joinRequestId: sub.joinRequestId,
    gateway: "https://broker.example.com/",
  });
  assert.equal(fcm.message.data.kind, "join");
  assert.equal(fcm.message.data.join_request_id, sub.joinRequestId);
  assert.equal(fcm.message.data.gateway, "https://broker.example.com");
  assert.equal(fcm.message.data.request_id, undefined);

  // List join requests
  const list = await core.listJoinRequests("tenant-a");
  assert.equal(list.length, 1);
  assert.equal(list[0].remote_ip, "203.0.113.10");

  // Wrong pub rejected
  const badApprove = await core.decideJoin("tenant-a", list[0].id, "approve", "wrong-pub");
  assert.equal(badApprove.status, 400);
  assert.equal(createdDevices.length, 0);

  // Matching pub approved -> read-once grant
  const okApprove = await core.decideJoin("tenant-a", list[0].id, "approve", pub);
  assert.equal(okApprove.status, 200);
  assert.equal(createdDevices.length, 1);

  const poll1 = await core.pollJoin("worker-session-approve-001");
  assert.equal(poll1.status, "approved");
  assert.ok(poll1.envelope && poll1.envelope.startsWith("v2."));

  const poll2 = await core.pollJoin("worker-session-approve-001");
  assert.equal(poll2.status, "expired");
  assert.equal(poll2.envelope, undefined);

  // Deny path
  const subDeny = await core.submitJoin({
    joinId,
    session: "worker-session-deny-000002",
    pub,
    name: "node-deny",
    remoteIp: "203.0.113.11",
  });
  assert.equal(subDeny.status, 200);
  const denyRes = await core.decideJoin("tenant-a", subDeny.joinRequestId, "deny", "");
  assert.equal(denyRes.status, 200);
  assert.equal((await core.pollJoin("worker-session-deny-000002")).status, "denied");

  // Expire path
  const subExp = await core.submitJoin({
    joinId,
    session: "worker-session-exp-0000003",
    pub,
    name: "node-exp",
    remoteIp: "203.0.113.12",
  });
  assert.equal(subExp.status, 200);
  clock.now += JOIN_REQUEST_TTL_MS + 1000;
  assert.equal((await core.pollJoin("worker-session-exp-0000003")).status, "expired");

  // Rate limit: 3 active pending ok, 4th returns 429 and pushTokens=[]
  for (let i = 0; i < JOIN_MAX_PENDING_PER_LINK; i++) {
    const r = await core.submitJoin({
      joinId,
      session: `worker-session-rl-000000${i}`,
      pub,
      name: "rl",
      remoteIp: `198.51.100.${i + 1}`,
    });
    assert.equal(r.status, 200);
  }
  const r4 = await core.submitJoin({
    joinId,
    session: "worker-session-rl-0000099",
    pub,
    name: "rl",
    remoteIp: "198.51.100.99",
  });
  assert.equal(r4.status, 429);
  assert.deepEqual(r4.pushTokens, []);

  // Rotate invalidates old link
  const rotated = await core.createOrRotateLink("tenant-a", true);
  assert.equal(rotated.status, 200);
  const oldAttempt = await core.submitJoin({
    joinId,
    session: "worker-session-old-link-01",
    pub,
    name: "old",
    remoteIp: "198.51.100.200",
  });
  assert.equal(oldAttempt.status, 403);
  const newAttempt = await core.submitJoin({
    joinId: rotated.body.join_id,
    session: "worker-session-new-link-01",
    pub,
    name: "new",
    remoteIp: "198.51.100.201",
  });
  assert.equal(newAttempt.status, 200);
});

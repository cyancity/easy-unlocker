import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { sealToPublic } from "./box.ts";

async function openSealed(privateKey, aad, wire) {
  assert.ok(wire.startsWith("v2."));
  const b64 = wire.slice(3);
  const pad = b64.length % 4 === 0 ? "" : "=".repeat(4 - (b64.length % 4));
  const bin = atob(b64.replace(/-/g, "+").replace(/_/g, "/") + pad);
  const raw = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) raw[i] = bin.charCodeAt(i);
  const ephPub = await crypto.subtle.importKey("raw", raw.subarray(0, 32), { name: "X25519" }, false, []);
  const shared = await crypto.subtle.deriveBits({ name: "X25519", public: ephPub }, privateKey, 256);
  const hkdf = await crypto.subtle.importKey("raw", shared, "HKDF", false, ["deriveBits"]);
  const enc = new TextEncoder();
  const keyBytes = await crypto.subtle.deriveBits(
    { name: "HKDF", hash: "SHA-256", salt: enc.encode("easy-unlocker/v2/box/"), info: enc.encode(aad) },
    hkdf,
    256,
  );
  const aesKey = await crypto.subtle.importKey("raw", keyBytes, "AES-GCM", false, ["decrypt"]);
  return new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv: raw.subarray(32, 44), additionalData: enc.encode(aad) }, aesKey, raw.subarray(44)));
}
import { buildFcmMessage } from "./fcm.ts";
import {
  JOIN_GRANT_TTL_MS,
  JOIN_MAX_PENDING_PER_LINK,
  JOIN_MAX_PER_IP_PER_HOUR,
  JOIN_MAX_PER_LINK_PER_HOUR,
  JOIN_RATE_WINDOW_MS,
  JOIN_REQUEST_TTL_MS,
  JOIN_TERMINAL_RETENTION_MS,
  JoinCore,
} from "./joinCore.ts";
import { routeJoinRequest } from "./joinHttp.ts";

class AsyncTransactionalStorage {
  map = new Map();
  txChain = Promise.resolve();

  delay() {
    return new Promise((r) => setTimeout(r, 2));
  }

  rawOps() {
    return {
      get: async (k) => {
        await this.delay();
        const v = this.map.get(k);
        return v === undefined ? undefined : structuredClone(v);
      },
      put: async (k, v) => {
        await this.delay();
        this.map.set(k, structuredClone(v));
      },
      delete: async (k) => {
        await this.delay();
        const keys = Array.isArray(k) ? k : [k];
        for (const item of keys) this.map.delete(item);
        return true;
      },
      list: async (opts) => {
        await this.delay();
        const prefix = opts?.prefix ?? "";
        const out = new Map();
        for (const [k, v] of this.map.entries()) {
          if (k.startsWith(prefix)) out.set(k, structuredClone(v));
        }
        return out;
      },
    };
  }

  get(k) {
    return this.rawOps().get(k);
  }
  put(k, v) {
    return this.rawOps().put(k, v);
  }
  delete(k) {
    return this.rawOps().delete(k);
  }
  list(opts) {
    return this.rawOps().list(opts);
  }

  transaction(closure) {
    const run = this.txChain.then(() => closure(this.rawOps()));
    this.txChain = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  }
}

async function generateX25519Pair() {
  const kp = await crypto.subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]);
  const rawPub = new Uint8Array(await crypto.subtle.exportKey("raw", kp.publicKey));
  const pubB64 = btoa(String.fromCharCode(...rawPub))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
  return { kp, pubB64 };
}

test("worker JoinCore concurrency & atomicity (B1 repro cases)", async () => {
  const storage = new AsyncTransactionalStorage();
  let deviceSeq = 0;
  const core = new JoinCore(storage, {
    seal: sealToPublic,
    prepareRequesterDevice: (tenant, name) => {
      const token = `dev-tok-${++deviceSeq}`;
      return { token, name, storageKey: `dev:${token}`, record: { tenant, name, role: "requester" } };
    },
    approverPushTokens: async () => ["push-1"],
  });

  const { kp, pubB64 } = await generateX25519Pair();
  const { body: { join_id: joinId } } = await core.createOrRotateLink("t1", false);

  // 1. Concurrent pollJoin on approved session: strictly 1 gets approved + envelope, rest expired.
  const sub1 = await core.submitJoin({
    joinId,
    session: "sess-race-poll-000001",
    pub: pubB64,
    name: "n1",
    remoteIp: "198.51.100.1",
  });
  assert.equal(sub1.status, 200);
  const dec1 = await core.decideJoin("t1", sub1.joinRequestId, "approve", pubB64, "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4");
  assert.equal(dec1.status, 200);
  const pollResults = await Promise.all(
    Array.from({ length: 10 }, () => core.pollJoin("sess-race-poll-000001")),
  );
  const approvedPolls = pollResults.filter((r) => r.status === "approved" && r.envelope);
  const expiredPolls = pollResults.filter((r) => r.status === "expired" && !r.envelope);
  assert.equal(approvedPolls.length, 1);
  assert.equal(expiredPolls.length, 9);
  const opened = JSON.parse(new TextDecoder().decode(await openSealed(kp.privateKey, "sess-race-poll-000001", approvedPolls[0].envelope)));
  assert.equal(opened.role, "requester");
  assert.equal(opened.intake_pub, "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4");

  // 2. Concurrent decideJoin on same request: strictly 1 returns 200, rest 409, strictly 1 device stored.
  const sub2 = await core.submitJoin({
    joinId,
    session: "sess-race-dec-000002",
    pub: pubB64,
    name: "n2",
    remoteIp: "198.51.100.2",
  });
  const devsBefore = (await storage.list({ prefix: "dev:" })).size;
  const decResults = await Promise.all(
    Array.from({ length: 8 }, () => core.decideJoin("t1", sub2.joinRequestId, "approve", pubB64)),
  );
  const devsAfter = (await storage.list({ prefix: "dev:" })).size;
  assert.equal(decResults.filter((r) => r.status === 200).length, 1);
  assert.equal(decResults.filter((r) => r.status === 409).length, 7);
  assert.equal(devsAfter - devsBefore, 1);

  // 3. Low-order all-zero X25519 pubkey rejected at submitJoin (400), AND sealing failure leaves 0 orphan devices.
  const zeroPub = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA";
  const subZero = await core.submitJoin({
    joinId,
    session: "sess-zero-pub-000003",
    pub: zeroPub,
    name: "n3",
    remoteIp: "198.51.100.3",
  });
  assert.equal(subZero.status, 400);

  const failingSealCore = new JoinCore(storage, {
    seal: async () => {
      throw new Error("simulated seal failure");
    },
    prepareRequesterDevice: (tenant, name) => {
      const token = `orphan-tok-${++deviceSeq}`;
      return { token, name, storageKey: `dev:${token}`, record: { tenant, name, role: "requester" } };
    },
    approverPushTokens: async () => ["push-1"],
  });
  const subSealFail = await failingSealCore.submitJoin({
    joinId,
    session: "sess-seal-fail-00004",
    pub: pubB64,
    name: "n4",
    remoteIp: "198.51.100.4",
  });
  assert.equal(subSealFail.status, 200);
  const devsBeforeFail = (await storage.list({ prefix: "dev:" })).size;
  const failDec = await failingSealCore.decideJoin("t1", subSealFail.joinRequestId, "approve", pubB64);
  assert.equal(failDec.status, 400);
  assert.equal((await storage.list({ prefix: "dev:" })).size, devsBeforeFail);

  // 4. Concurrent submitJoin: 8 parallel requests against max 3 pending per link -> strictly 3 pass, 5 get 429.
  const { body: { join_id: joinId2 } } = await core.createOrRotateLink("t2", false);
  const subRace = await Promise.all(
    Array.from({ length: 8 }, (_, i) =>
      core.submitJoin({
        joinId: joinId2,
        session: `sess-rl-concurrent-0${i}`,
        pub: pubB64,
        name: "n",
        remoteIp: `203.0.113.${i + 1}`,
      }),
    ),
  );
  assert.equal(subRace.filter((r) => r.status === 200).length, JOIN_MAX_PENDING_PER_LINK);
  assert.equal(subRace.filter((r) => r.status === 429).length, 5);
});

test("worker JoinCore security: I1 probing, I2 grant expiry, I3 rotate/delete, B2 no empty keys & prune, cross-tenant, FCM", async () => {
  let now = 1_700_000_000_000;
  const storage = new AsyncTransactionalStorage();
  let seq = 0;
  const core = new JoinCore(storage, {
    now: () => now,
    seal: sealToPublic,
    prepareRequesterDevice: (tenant, name) => {
      const token = `tok-${++seq}`;
      return { token, name, storageKey: `dev:${token}`, record: { tenant, name, role: "requester" } };
    },
    approverPushTokens: async () => ["push-a"],
  });
  const { pubB64 } = await generateX25519Pair();
  const { body: { join_id: joinIdA } } = await core.createOrRotateLink("tenant-a", false);

  // I1: invalid join_id probes consume per-IP 10/hr quota and hit 429 on 11th request.
  for (let i = 0; i < JOIN_MAX_PER_IP_PER_HOUR; i++) {
    const res = await core.submitJoin({
      joinId: "INVALIDJOIN000000000000000",
      session: `sess-probe-ip-${String(i).padStart(6, "0")}`,
      pub: pubB64,
      name: "probe",
      remoteIp: "198.51.100.99",
    });
    assert.equal(res.status, 403);
  }
  const blockedProbe = await core.submitJoin({
    joinId: joinIdA,
    session: "sess-probe-ip-blocked1",
    pub: pubB64,
    name: "probe",
    remoteIp: "198.51.100.99",
  });
  assert.equal(blockedProbe.status, 429);

  // Cross-tenant isolation + I2 approved grant expires after 5m.
  const subGrant = await core.submitJoin({
    joinId: joinIdA,
    session: "sess-grant-expire-001",
    pub: pubB64,
    name: "host-a",
    remoteIp: "198.51.100.1",
  });
  assert.equal(subGrant.status, 200);
  assert.equal((await core.listJoinRequests("tenant-b")).length, 0);
  assert.equal((await core.decideJoin("tenant-b", subGrant.joinRequestId, "approve", pubB64)).status, 404);
  assert.equal((await core.decideJoin("tenant-a", subGrant.joinRequestId, "approve", pubB64)).status, 200);
  now += JOIN_GRANT_TTL_MS + 1000;
  const expiredGrantPoll = await core.pollJoin("sess-grant-expire-001");
  assert.equal(expiredGrantPoll.status, "expired");
  assert.equal(expiredGrantPoll.envelope, undefined);

  // I3: rotate invalidates old pending requests.
  const subRot = await core.submitJoin({
    joinId: joinIdA,
    session: "sess-rotate-pend-0001",
    pub: pubB64,
    name: "host-r",
    remoteIp: "198.51.100.2",
  });
  assert.equal(subRot.status, 200);
  const rotated = await core.createOrRotateLink("tenant-a", true);
  assert.equal(rotated.status, 200);
  assert.equal((await core.listJoinRequests("tenant-a")).length, 0);
  assert.equal((await core.decideJoin("tenant-a", subRot.joinRequestId, "approve", pubB64)).status, 404);
  assert.equal((await core.pollJoin("sess-rotate-pend-0001")).status, "expired");

  // Per-link 10/hr limit + B2 no empty jrate_ip keys written on 429.
  const link2 = rotated.body.join_id;
  for (let i = 0; i < JOIN_MAX_PER_LINK_PER_HOUR; i++) {
    const s = await core.submitJoin({
      joinId: link2,
      session: `sess-link-hr-${String(i).padStart(7, "0")}`,
      pub: pubB64,
      name: "h",
      remoteIp: `203.0.113.${i + 1}`,
    });
    assert.equal(s.status, 200);
    await core.decideJoin("tenant-a", s.joinRequestId, "deny", "");
  }
  const ipKeysBefore429 = (await storage.list({ prefix: "jrate_ip:" })).size;
  for (let i = 0; i < 5; i++) {
    const r = await core.submitJoin({
      joinId: link2,
      session: `sess-link-429-${String(i).padStart(6, "0")}`,
      pub: pubB64,
      name: "h",
      remoteIp: `203.0.113.${i + 100}`,
    });
    assert.equal(r.status, 429);
  }
  assert.equal((await storage.list({ prefix: "jrate_ip:" })).size, ipKeysBefore429);

  // Delete link invalidates pending and pruneExpired removes stale keys.
  const { body: { join_id: link3 } } = await core.createOrRotateLink("tenant-c", false);
  const subDel = await core.submitJoin({
    joinId: link3,
    session: "sess-delete-link-0001",
    pub: pubB64,
    name: "del",
    remoteIp: "198.51.100.7",
  });
  assert.equal(subDel.status, 200);
  assert.equal((await core.deleteLink("tenant-c")).removed, 1);
  assert.equal((await core.listJoinRequests("tenant-c")).length, 0);

  now += JOIN_REQUEST_TTL_MS + JOIN_TERMINAL_RETENTION_MS + 60 * 60 * 1000;
  await core.pruneExpired(now);
  assert.equal((await storage.list({ prefix: "jreq:" })).size, 0);
  assert.equal((await storage.list({ prefix: "jses:" })).size, 0);
  assert.equal((await storage.list({ prefix: "jrate_ip:" })).size, 0);
  assert.equal((await storage.list({ prefix: "jrate_link:" })).size, 0);

  // FCM kind=join payload verification.
  const fcm = buildFcmMessage("fcm-tok", { kind: "join", joinRequestId: "join-req-99", gateway: "https://broker.example.com" });
  assert.equal(fcm.message.data.kind, "join");
  assert.equal(fcm.message.data.join_request_id, "join-req-99");
  assert.equal(fcm.message.data.gateway, "https://broker.example.com");
  assert.equal("approve_sig" in fcm.message.data, false);
});

test("worker HTTP routing enforces auth, CF-Connecting-IP only, empty poll 404, strict rotate type", async () => {
  const storage = new AsyncTransactionalStorage();
  let seq = 0;
  const core = new JoinCore(storage, {
    seal: sealToPublic,
    prepareRequesterDevice: (tenant, name) => {
      const token = `http-tok-${++seq}`;
      return { token, name, storageKey: `dev:${token}`, record: { tenant, name, role: "requester" } };
    },
    approverPushTokens: async () => [],
  });
  const audits = [];
  const dispatch = async (req) => {
    const path = new URL(req.url).pathname;
    const resp = await routeJoinRequest(req, path, {
      requireApproverTenant: async (r) => {
        const auth = r.headers.get("authorization") ?? "";
        return auth === "Bearer approver-tok" ? "t-http" : null;
      },
      callDo: async (doPath, body) => {
        if (doPath === "/join-link-create") return await core.createOrRotateLink(body.tenant, Boolean(body.rotate));
        if (doPath === "/join-link-delete") return await core.deleteLink(body.tenant);
        if (doPath === "/join-submit") return await core.submitJoin(body);
        if (doPath === "/join-poll") return await core.pollJoin(body.session);
        if (doPath === "/join-list") return await core.listJoinRequests(body.tenant);
        if (doPath === "/join-decide") return await core.decideJoin(body.tenant, body.id, body.decision, body.pub);
        throw new Error(`unexpected doPath ${doPath}`);
      },
      sendJoinPush: async () => {},
      audit: (event, fields) => audits.push({ event, ...fields }),
    });
    assert.notEqual(resp, null);
    return resp;
  };

  // Requester / unauthenticated cannot create join-link.
  const rUnauth = await dispatch(
    new Request("https://broker.example.com/v1/device/join-link", {
      method: "POST",
      headers: { Authorization: "Bearer requester-tok" },
    }),
  );
  assert.equal(rUnauth.status, 401);

  // Non-boolean rotate rejected with 400 (I5).
  const rBadRotate = await dispatch(
    new Request("https://broker.example.com/v1/device/join-link", {
      method: "POST",
      headers: { Authorization: "Bearer approver-tok", "Content-Type": "application/json" },
      body: JSON.stringify({ rotate: "true" }),
    }),
  );
  assert.equal(rBadRotate.status, 400);

  // Empty body succeeds.
  const rLink = await dispatch(
    new Request("https://broker.example.com/v1/device/join-link", {
      method: "POST",
      headers: { Authorization: "Bearer approver-tok" },
    }),
  );
  assert.equal(rLink.status, 200);
  const { join_id: joinId } = await rLink.json();

  // Empty poll path returns 404 (I5).
  const rEmptyPoll = await dispatch(new Request("https://broker.example.com/v1/pair/join/"));
  assert.equal(rEmptyPoll.status, 404);

  // Role injection returns 400; CF-Connecting-IP used while spoofed X-Forwarded-For ignored (B2).
  const { pubB64 } = await generateX25519Pair();
  const rRole = await dispatch(
    new Request("https://broker.example.com/v1/pair/join", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ join_id: joinId, session: "sess-http-role-000001", pub: pubB64, name: "x", role: "approver" }),
    }),
  );
  assert.equal(rRole.status, 400);

  const rSub = await dispatch(
    new Request("https://broker.example.com/v1/pair/join", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Forwarded-For": "10.9.9.9",
        "CF-Connecting-IP": "198.51.100.42",
      },
      body: JSON.stringify({ join_id: joinId, session: "sess-http-valid-00001", pub: pubB64, name: "vps" }),
    }),
  );
  assert.equal(rSub.status, 200);

  const rList = await dispatch(
    new Request("https://broker.example.com/v1/device/join-requests", {
      headers: { Authorization: "Bearer approver-tok" },
    }),
  );
  const list = await rList.json();
  assert.equal(list.length, 1);
  assert.equal(list[0].remote_ip, "198.51.100.42");

  // Without CF-Connecting-IP, X-Forwarded-For is NOT trusted (falls back to "unknown").
  const rNoCf = await dispatch(
    new Request("https://broker.example.com/v1/pair/join", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Forwarded-For": "10.8.8.8" },
      body: JSON.stringify({ join_id: joinId, session: "sess-http-nocf-000002", pub: pubB64, name: "vps2" }),
    }),
  );
  assert.equal(rNoCf.status, 200);
  const rList2 = await dispatch(
    new Request("https://broker.example.com/v1/device/join-requests", {
      headers: { Authorization: "Bearer approver-tok" },
    }),
  );
  const list2 = await rList2.json();
  assert.equal(list2.find((x) => x.session === "sess-http-nocf-000002").remote_ip, "unknown");

  // Audit events recorded without leaking secrets.
  const auditJson = JSON.stringify(audits);
  assert.ok(auditJson.includes("join_link_created"));
  assert.ok(auditJson.includes("join_request_created"));
  assert.equal(auditJson.includes(joinId), false);
  assert.equal(auditJson.includes(pubB64), false);
});

test("JoinCore N1/N3: full IP table fails closed without evicting blocked IPs, avoids O(N^2) txn.list, and schedules alarm on 403/409", async () => {
  const baseStorage = new AsyncTransactionalStorage();
  baseStorage.delay = () => Promise.resolve();
  let ipListCalls = 0;
  let ipListKeysRead = 0;
  const wrapOps = (ops) => ({
    get: (k) => ops.get(k),
    put: (k, v) => ops.put(k, v),
    delete: (k) => ops.delete(k),
    async list(options) {
      const m = await ops.list(options);
      if (options?.prefix === "jrate_ip:") {
        ipListCalls++;
        ipListKeysRead += m.size;
      }
      return m;
    },
  });
  const countedStorage = {
    ...wrapOps(baseStorage),
    transaction: (closure) => baseStorage.transaction((txn) => closure(wrapOps(txn))),
  };

  let now = 1_700_000_000_000;
  const alarms = [];
  const core = new JoinCore(countedStorage, {
    now: () => now,
    seal: async () => "v2.sealed",
    prepareRequesterDevice: (tenant, name) => ({ token: "tok", name, storageKey: "dev:tok", record: { tenant, name } }),
    approverPushTokens: async () => [],
    scheduleAlarm: async (deadline) => {
      alarms.push(deadline);
    },
  });

  const created = await core.createOrRotateLink("tenant-a", false);
  const joinId = created.body.join_id;
  const { pubB64 } = await generateX25519Pair();

  // 1) Block 203.0.113.1 via 10 invalid join_id probes (also verifies N3 alarm scheduled on 403).
  const blockedIp = "203.0.113.1";
  for (let i = 0; i < JOIN_MAX_PER_IP_PER_HOUR; i++) {
    const r = await core.submitJoin({
      joinId: "INVALIDJOINID0000000000000",
      session: `sess-block-w-${String(i).padStart(8, "0")}`,
      pub: pubB64,
      name: "probe",
      remoteIp: blockedIp,
    });
    assert.equal(r.status, 403);
  }
  assert.ok(alarms.length >= 1, "403 probe must schedule alarm for rate-limit cleanup");

  const beforeFlood = await core.submitJoin({
    joinId,
    session: "sess-blocked-before-0001",
    pub: pubB64,
    name: "probe",
    remoteIp: blockedIp,
  });
  assert.equal(beforeFlood.status, 429);

  // 2) Flood with 4096 distinct IPv6 addresses: fills remaining 4095 slots, then fails closed with 429.
  let flood403 = 0;
  let flood429 = 0;
  for (let i = 1; i <= 4100; i++) {
    const r = await core.submitJoin({
      joinId: "INVALIDJOINID0000000000000",
      session: `sess-flood-w-${String(i).padStart(8, "0")}`,
      pub: pubB64,
      name: "flood",
      remoteIp: `2001:db8::${i.toString(16)}`,
    });
    if (r.status === 403) flood403++;
    else if (r.status === 429) flood429++;
    else assert.fail(`unexpected status during flood: ${r.status}`);
  }
  assert.equal(flood403, 4095, "remaining 4095 slots filled");
  assert.equal(flood429, 5, "overflow IPs fail closed with 429");
  assert.ok(ipListCalls <= 2, `expected <= 2 jrate_ip list calls during 4100-IP flood, got ${ipListCalls}`);
  assert.ok(ipListKeysRead <= 4096, `expected <= 4096 jrate_ip keys scanned, got ${ipListKeysRead}`);

  // 3) Originally blocked IP MUST still be blocked (never evicted by flood).
  const afterFlood = await core.submitJoin({
    joinId,
    session: "sess-blocked-after-00001",
    pub: pubB64,
    name: "probe",
    remoteIp: blockedIp,
  });
  assert.equal(afterFlood.status, 429);

  // 4) After 1-hour rate window passes, expired keys are swept and new IP succeeds.
  now += JOIN_RATE_WINDOW_MS + 60_000;
  const recovered = await core.submitJoin({
    joinId,
    session: "sess-recovered-after-001",
    pub: pubB64,
    name: "ok",
    remoteIp: "2001:db8:abcd::1",
  });
  assert.equal(recovered.status, 200);
});

test("worker G2 & G6 shared HTTP join parity fixture matches Go Broker", async () => {
  const fixture = JSON.parse(
    readFileSync(new URL("../../internal/protocol/testdata/http_join_parity.json", import.meta.url), "utf8"),
  );
  const storage = new AsyncTransactionalStorage();
  storage.delay = () => Promise.resolve();
  let seq = 0;
  const core = new JoinCore(storage, {
    seal: sealToPublic,
    prepareRequesterDevice: (tenant, name) => {
      const token = `parity-tok-${++seq}`;
      return { token, name, storageKey: `dev:${token}`, record: { tenant, name, role: "requester" } };
    },
    approverPushTokens: async () => [],
  });
  const dispatch = async (req) => {
    const path = new URL(req.url).pathname;
    const resp = await routeJoinRequest(req, path, {
      requireApproverTenant: async (r) => (r.headers.get("authorization") === "Bearer approver-tok" ? "tenant-a" : null),
      callDo: async (doPath, body) => {
        if (doPath === "/join-link-create") return await core.createOrRotateLink(body.tenant, Boolean(body.rotate));
        if (doPath === "/join-link-delete") return await core.deleteLink(body.tenant);
        if (doPath === "/join-submit") return await core.submitJoin(body);
        if (doPath === "/join-poll") return await core.pollJoin(body.session);
        if (doPath === "/join-list") return await core.listJoinRequests(body.tenant);
        if (doPath === "/join-decide") return await core.decideJoin(body.tenant, body.id, body.decision, body.pub);
        throw new Error(`unexpected doPath ${doPath}`);
      },
      sendJoinPush: async () => {},
      audit: () => {},
    });
    assert.notEqual(resp, null);
    return resp;
  };

  const linkResp = await dispatch(
    new Request("https://broker.example.com/v1/device/join-link", {
      method: "POST",
      headers: { Authorization: "Bearer approver-tok" },
    }),
  );
  assert.equal(linkResp.status, 200);
  const { join_id: joinId } = await linkResp.json();
  const { pubB64: pub } = await generateX25519Pair();

  const seedResp = await dispatch(
    new Request("https://broker.example.com/v1/pair/join", {
      method: "POST",
      headers: { "Content-Type": "application/json", "CF-Connecting-IP": "203.0.113.50" },
      body: JSON.stringify({ join_id: joinId, session: "sess-parity-seed-000", pub, name: "seed-host" }),
    }),
  );
  assert.equal(seedResp.status, 200);
  const seedBody = await seedResp.json();
  assert.match(seedBody.broker_nonce, /^[0-9a-f]{32}$/);
  const listResp = await dispatch(
    new Request("https://broker.example.com/v1/device/join-requests", {
      headers: { Authorization: "Bearer approver-tok" },
    }),
  );
  const seededList = await listResp.json();
  assert.equal(seededList.length, 1);
  assert.equal(seededList[0].broker_nonce, seedBody.broker_nonce);
  const reqId = seededList[0].id;
  const seenNonces = new Set([seedBody.broker_nonce]);

  for (const tc of fixture.cases) {
    const path = tc.path.replaceAll("__REQ_ID__", reqId);
    const bodyStr = tc.body.replaceAll("__JOIN_ID__", joinId).replaceAll("__PUB__", pub);
    const headers = { "Content-Type": "application/json", "CF-Connecting-IP": "203.0.113.55" };
    if (tc.auth === "approver") headers.Authorization = "Bearer approver-tok";
    const resp = await dispatch(
      new Request(`https://broker.example.com${path}`, {
        method: tc.method,
        headers,
        body: bodyStr,
      }),
    );
    const respText = await resp.text();
    assert.equal(resp.status, tc.expect_status, `${tc.name}: got ${resp.status} (${respText}), want ${tc.expect_status}`);
    if (tc.expect_broker_nonce) {
      const parsed = JSON.parse(respText);
      assert.match(parsed.broker_nonce, /^[0-9a-f]{32}$/, `${tc.name}: expected 32-char hex broker_nonce`);
      assert.equal(seenNonces.has(parsed.broker_nonce), false, `${tc.name}: duplicate broker_nonce`);
      seenNonces.add(parsed.broker_nonce);
      const curList = await (
        await dispatch(
          new Request("https://broker.example.com/v1/device/join-requests", {
            headers: { Authorization: "Bearer approver-tok" },
          }),
        )
      ).json();
      const found = curList.find((x) => x.broker_nonce === parsed.broker_nonce);
      assert.ok(found, `${tc.name}: listed join requests missing broker_nonce`);
      if (tc.expect_listed_name) {
        assert.equal(found.name, tc.expect_listed_name, `${tc.name}: listed name mismatch`);
      }
    }
  }
});

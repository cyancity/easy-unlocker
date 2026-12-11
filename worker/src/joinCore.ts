export const JOIN_ID_LENGTH = 26;
export const JOIN_REQUEST_TTL_MS = 10 * 60 * 1000;
export const JOIN_GRANT_TTL_MS = 5 * 60 * 1000;
export const JOIN_TERMINAL_RETENTION_MS = 10 * 60 * 1000;
export const JOIN_MAX_PENDING_PER_LINK = 3;
export const JOIN_MAX_PER_LINK_PER_HOUR = 10;
export const JOIN_MAX_PER_IP_PER_HOUR = 10;
export const JOIN_RATE_WINDOW_MS = 60 * 60 * 1000;
export const MAX_TRACKED_JOIN_IPS = 4096;

const JOIN_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";
const JOIN_SESSION_RE = /^[A-Za-z0-9_-]{16,128}$/;
const SPACE_OR_FORMAT_RE = /[\s\p{Cf}\p{Cc}\u0085\uFEFF]/u;
const SPACE_OR_FORMAT_EDGE_RE = /^[\s\p{Cf}\p{Cc}\u0085\uFEFF]+|[\s\p{Cf}\p{Cc}\u0085\uFEFF]+$/gu;
const LINK_HASH_PREFIX = "jlink:";
const LINK_TENANT_PREFIX = "jtenant:";
const JOIN_REQ_PREFIX = "jreq:";
const JOIN_SES_PREFIX = "jses:";
const RATE_LINK_PREFIX = "jrate_link:";
const RATE_IP_PREFIX = "jrate_ip:";
const RATE_IP_COUNT_KEY = "jrate_ip_count";
const RATE_IP_SWEEP_AT_KEY = "jrate_ip_sweep_at";
const JOIN_IP_SWEEP_INTERVAL_MS = 30 * 1000;

// RFC 7748 Curve25519 low-order points (masked to 255 bits) that produce an all-zero shared secret.
const LOW_ORDER_HEX = [
  "0000000000000000000000000000000000000000000000000000000000000000",
  "0100000000000000000000000000000000000000000000000000000000000000",
  "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
  "5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
  "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
  "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
  "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
];

const CURVE25519_LOW_ORDER_POINTS: Uint8Array[] = LOW_ORDER_HEX.map((h) => {
  const out = new Uint8Array(32);
  for (let i = 0; i < 32; i++) out[i] = parseInt(h.slice(i * 2, i * 2 + 2), 16);
  return out;
});

export interface KVStoreOps {
  get<T = unknown>(key: string): Promise<T | undefined>;
  put<T = unknown>(key: string, value: T): Promise<void>;
  delete(key: string | string[]): Promise<unknown>;
  list<T = unknown>(options?: { prefix?: string }): Promise<Map<string, T>>;
}

export interface KVStorage extends KVStoreOps {
  transaction<T>(closure: (txn: KVStoreOps) => Promise<T>): Promise<T>;
}

export interface JoinLinkRecord {
  hash: string;
  tenant: string;
  createdAt: number;
}

export interface JoinRequestRecord {
  id: string;
  session: string;
  pub: string;
  brokerNonce: string;
  name: string;
  remoteIp: string;
  tenant: string;
  joinHash: string;
  receivedAt: number;
  expiresAt: number;
  grantExpiresAt?: number;
  terminalAt?: number;
  status: "pending" | "approved" | "denied" | "expired";
  envelope?: string;
}

export interface PreparedRequesterDevice {
  token: string;
  name: string;
  storageKey: string;
  record: unknown;
}

export interface JoinCoreHooks {
  now?: () => number;
  seal: (pub: string, aad: string, plaintext: Uint8Array) => Promise<string>;
  prepareRequesterDevice: (tenant: string, name: string) => PreparedRequesterDevice;
  approverPushTokens: (tenant: string) => Promise<string[]>;
  scheduleAlarm?: (deadline: number) => Promise<void>;
}

function hex(bytes: Uint8Array): string {
  return [...bytes].map((b) => b.toString(16).padStart(2, "0")).join("");
}

export async function hashJoinId(joinId: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(joinId.trim()));
  return hex(new Uint8Array(digest));
}

function randomJoinId(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(JOIN_ID_LENGTH));
  return [...bytes].map((b) => JOIN_ALPHABET[b % JOIN_ALPHABET.length]).join("");
}

function randomId(): string {
  return hex(crypto.getRandomValues(new Uint8Array(16)));
}

export function isValidJoinSession(session: string): boolean {
  return JOIN_SESSION_RE.test(session);
}

export function isValidX25519PublicKey(s: string): boolean {
  if (!/^[A-Za-z0-9_-]+$/.test(s)) return false;
  const pad = s.length % 4 === 0 ? "" : "=".repeat(4 - (s.length % 4));
  let bin: string;
  try {
    bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + pad);
  } catch {
    return false;
  }
  if (bin.length !== 32) return false;
  const raw = new Uint8Array(32);
  for (let i = 0; i < 32; i++) raw[i] = bin.charCodeAt(i);
  raw[31] &= 0x7f;
  for (const bad of CURVE25519_LOW_ORDER_POINTS) {
    let diff = 0;
    for (let i = 0; i < 32; i++) diff |= raw[i] ^ bad[i];
    if (diff === 0) return false;
  }
  return true;
}

async function saveRateHits(txn: KVStoreOps, key: string, hits: number[]): Promise<void> {
  if (hits.length === 0) {
    await txn.delete(key);
    return;
  }
  await txn.put(key, hits);
}

async function sweepExpiredIpHits(txn: KVStoreOps, now: number, cutoff: number): Promise<number> {
  const allIp = await txn.list<number[]>({ prefix: RATE_IP_PREFIX });
  const staleKeys: string[] = [];
  let liveCount = 0;
  for (const [k, arr] of allIp) {
    const filtered = arr.filter((t) => t > cutoff);
    if (filtered.length === 0) staleKeys.push(k);
    else liveCount++;
  }
  if (staleKeys.length > 0) await txn.delete(staleKeys);
  await txn.put(RATE_IP_COUNT_KEY, liveCount);
  await txn.put(RATE_IP_SWEEP_AT_KEY, now);
  return liveCount;
}

async function expirePendingForLink(txn: KVStoreOps, tenant: string, oldHash: string, now: number): Promise<void> {
  await txn.delete(RATE_LINK_PREFIX + oldHash);
  const allReqs = await txn.list<JoinRequestRecord>({ prefix: JOIN_REQ_PREFIX });
  for (const [key, rec] of allReqs) {
    if (rec.tenant === tenant && rec.joinHash === oldHash && rec.status === "pending") {
      rec.status = "expired";
      rec.terminalAt = now;
      await txn.put(key, rec);
    }
  }
}

export class JoinCore {
  private readonly storage: KVStorage;
  private readonly hooks: JoinCoreHooks;

  constructor(storage: KVStorage, hooks: JoinCoreHooks) {
    this.storage = storage;
    this.hooks = hooks;
  }

  private now(): number {
    return this.hooks.now ? this.hooks.now() : Date.now();
  }

  async pruneExpired(now = this.now()): Promise<number | null> {
    return await this.storage.transaction(async (txn) => {
      const cutoff = now - JOIN_RATE_WINDOW_MS;
      let nextDeadline: number | null = null;
      const track = (ts: number) => { if (nextDeadline === null || ts < nextDeadline) nextDeadline = ts; };
      const deleteKeys: string[] = [];
      for (const [key, rec] of await txn.list<JoinRequestRecord>({ prefix: JOIN_REQ_PREFIX })) {
        if (rec.status === "pending") {
          if (rec.expiresAt <= now) {
            rec.status = "expired";
            rec.terminalAt = rec.expiresAt;
            await txn.put(key, rec);
            track(rec.terminalAt + JOIN_TERMINAL_RETENTION_MS);
          } else track(rec.expiresAt);
          continue;
        }
        if (rec.status === "approved") {
          const grantExp = rec.grantExpiresAt ?? rec.expiresAt;
          if (grantExp <= now) deleteKeys.push(key, JOIN_SES_PREFIX + rec.session);
          else track(grantExp);
          continue;
        }
        const ref = rec.terminalAt ?? rec.expiresAt;
        if (now - ref >= JOIN_TERMINAL_RETENTION_MS) deleteKeys.push(key, JOIN_SES_PREFIX + rec.session);
        else track(ref + JOIN_TERMINAL_RETENTION_MS);
      }
      let liveIpCount = 0;
      for (const prefix of [RATE_LINK_PREFIX, RATE_IP_PREFIX]) {
        for (const [key, arr] of await txn.list<number[]>({ prefix })) {
          const filtered = arr.filter((t) => t > cutoff);
          if (filtered.length === 0) {
            deleteKeys.push(key);
          } else {
            if (prefix === RATE_IP_PREFIX) liveIpCount++;
            if (filtered.length !== arr.length) await txn.put(key, filtered);
            track(filtered[0] + JOIN_RATE_WINDOW_MS);
          }
        }
      }
      if (deleteKeys.length > 0) await txn.delete(deleteKeys);
      await txn.put(RATE_IP_COUNT_KEY, liveIpCount);
      await txn.put(RATE_IP_SWEEP_AT_KEY, now);
      return nextDeadline;
    });
  }

  async createOrRotateLink(tenant: string, rotate: boolean) {
    const joinId = randomJoinId();
    const hash = await hashJoinId(joinId);
    const createdAt = this.now();
    return await this.storage.transaction(async (txn) => {
      const existingHash = await txn.get<string>(LINK_TENANT_PREFIX + tenant);
      let rotated = false;
      if (existingHash) {
        if (!rotate) {
          const rec = await txn.get<JoinLinkRecord>(LINK_HASH_PREFIX + existingHash);
          return {
            status: 409 as const,
            rotated: false,
            body: {
              status: "exists",
              created_at: new Date(rec?.createdAt ?? createdAt).toISOString(),
              message: "join link already exists; set rotate=true to replace",
            },
          };
        }
        rotated = true;
        await txn.delete([LINK_HASH_PREFIX + existingHash, LINK_TENANT_PREFIX + tenant]);
        await expirePendingForLink(txn, tenant, existingHash, createdAt);
      }
      await txn.put(LINK_HASH_PREFIX + hash, { hash, tenant, createdAt } satisfies JoinLinkRecord);
      await txn.put(LINK_TENANT_PREFIX + tenant, hash);
      return { status: 200 as const, rotated, body: { join_id: joinId, created_at: new Date(createdAt).toISOString() } };
    });
  }

  async deleteLink(tenant: string) {
    const now = this.now();
    return await this.storage.transaction(async (txn) => {
      const existingHash = await txn.get<string>(LINK_TENANT_PREFIX + tenant);
      if (!existingHash) return { removed: 0 };
      await txn.delete([LINK_HASH_PREFIX + existingHash, LINK_TENANT_PREFIX + tenant]);
      await expirePendingForLink(txn, tenant, existingHash, now);
      return { removed: 1 };
    });
  }

  async submitJoin(input: { joinId: string; session: string; pub: string; name: string; remoteIp: string }) {
    const { joinId, session, pub } = input;
    if (joinId === "" || SPACE_OR_FORMAT_RE.test(joinId) || !isValidJoinSession(session) || pub === "" || SPACE_OR_FORMAT_RE.test(pub)) {
      return { status: 400 as const, body: { status: "invalid_request", message: "invalid join parameters" }, pushTokens: [] as string[] };
    }
    if (!isValidX25519PublicKey(pub)) {
      return { status: 400 as const, body: { status: "invalid_request", message: "invalid public key" }, pushTokens: [] as string[] };
    }
    const name = Array.from(input.name.replace(SPACE_OR_FORMAT_EDGE_RE, "") || "device").slice(0, 64).join("");
    const remoteIp = input.remoteIp.trim() || "unknown";
    const hash = await hashJoinId(joinId);
    const now = this.now();
    const cutoff = now - JOIN_RATE_WINDOW_MS;

    const txRes = await this.storage.transaction(async (txn) => {
      const ipKey = RATE_IP_PREFIX + remoteIp;
      const rawIpHits = await txn.get<number[]>(ipKey);
      const ipHits = (rawIpHits ?? []).filter((t) => t > cutoff);
      if (ipHits.length >= JOIN_MAX_PER_IP_PER_HOUR) {
        if (rawIpHits !== undefined && ipHits.length !== rawIpHits.length) await saveRateHits(txn, ipKey, ipHits);
        return { status: 429 as const, rateReason: "ip" as const, scheduleRateAlarm: false, body: { status: "rate_limited", message: "too many join requests" } };
      }
      const existed = rawIpHits !== undefined;
      let trackedCount: number | undefined;
      if (!existed) {
        trackedCount = await txn.get<number>(RATE_IP_COUNT_KEY);
        if (trackedCount === undefined) trackedCount = await sweepExpiredIpHits(txn, now, cutoff);
        if (trackedCount >= MAX_TRACKED_JOIN_IPS) {
          const lastSweep = (await txn.get<number>(RATE_IP_SWEEP_AT_KEY)) ?? 0;
          if (now - lastSweep >= JOIN_IP_SWEEP_INTERVAL_MS) trackedCount = await sweepExpiredIpHits(txn, now, cutoff);
          if (trackedCount >= MAX_TRACKED_JOIN_IPS) {
            return { status: 429 as const, rateReason: "ip_table_full" as const, scheduleRateAlarm: false, body: { status: "rate_limited", message: "too many join requests" } };
          }
        }
      }
      const recordHit = async () => {
        await txn.put(ipKey, [...ipHits, now]);
        if (!existed) await txn.put(RATE_IP_COUNT_KEY, (trackedCount ?? 0) + 1);
      };
      const link = await txn.get<JoinLinkRecord>(LINK_HASH_PREFIX + hash);
      if (!link) {
        await recordHit();
        return { status: 403 as const, scheduleRateAlarm: true, body: { status: "invalid_join", message: "invalid join link" } };
      }
      if (await txn.get<string>(JOIN_SES_PREFIX + session)) {
        await recordHit();
        return { status: 409 as const, scheduleRateAlarm: true, body: { status: "invalid_request", message: "duplicate session" } };
      }
      const linkHits = ((await txn.get<number[]>(RATE_LINK_PREFIX + hash)) ?? []).filter((t) => t > cutoff);
      let activePending = 0;
      for (const [k, rec] of await txn.list<JoinRequestRecord>({ prefix: JOIN_REQ_PREFIX })) {
        if (rec.status === "pending" && rec.expiresAt <= now) {
          rec.status = "expired";
          rec.terminalAt = rec.expiresAt;
          await txn.put(k, rec);
          continue;
        }
        if (rec.status === "pending" && rec.expiresAt > now && rec.joinHash === hash) activePending++;
      }
      if (activePending >= JOIN_MAX_PENDING_PER_LINK || linkHits.length >= JOIN_MAX_PER_LINK_PER_HOUR) {
        await saveRateHits(txn, RATE_LINK_PREFIX + hash, linkHits);
        if (existed) {
          await saveRateHits(txn, ipKey, ipHits);
          if (ipHits.length === 0) {
            const cur = await txn.get<number>(RATE_IP_COUNT_KEY);
            if (cur !== undefined && cur > 0) await txn.put(RATE_IP_COUNT_KEY, cur - 1);
          }
        }
        return { status: 429 as const, tenant: link.tenant, rateReason: "link" as const, scheduleRateAlarm: false, body: { status: "rate_limited", message: "too many join requests" } };
      }
      const id = randomId();
      const brokerNonce = randomId();
      const expiresAt = now + JOIN_REQUEST_TTL_MS;
      const rec: JoinRequestRecord = { id, session, pub, brokerNonce, name, remoteIp, tenant: link.tenant, joinHash: hash, receivedAt: now, expiresAt, status: "pending" };
      await txn.put(JOIN_REQ_PREFIX + id, rec);
      await txn.put(JOIN_SES_PREFIX + session, id);
      await txn.put(RATE_LINK_PREFIX + hash, [...linkHits, now]);
      await recordHit();
      return { status: 200 as const, tenant: link.tenant, joinRequestId: id, expiresAt, scheduleRateAlarm: false, body: { status: "pending", expires_at: new Date(expiresAt).toISOString(), broker_nonce: brokerNonce } };
    });

    if (txRes.status !== 200) {
      if (txRes.scheduleRateAlarm && this.hooks.scheduleAlarm) {
        await this.hooks.scheduleAlarm(now + JOIN_RATE_WINDOW_MS);
      }
      return { ...txRes, pushTokens: [] as string[] };
    }
    if (this.hooks.scheduleAlarm) await this.hooks.scheduleAlarm(txRes.expiresAt);
    const pushTokens = await this.hooks.approverPushTokens(txRes.tenant);
    return { status: 200 as const, tenant: txRes.tenant, joinRequestId: txRes.joinRequestId, pushTokens, body: txRes.body };
  }

  async pollJoin(session: string) {
    const clean = session.trim();
    if (!isValidJoinSession(clean)) return { status: "expired" as const };
    const now = this.now();
    return await this.storage.transaction(async (txn) => {
      const id = await txn.get<string>(JOIN_SES_PREFIX + clean);
      if (!id) return { status: "expired" as const };
      const rec = await txn.get<JoinRequestRecord>(JOIN_REQ_PREFIX + id);
      if (!rec) return { status: "expired" as const };
      if (rec.status === "pending" && rec.expiresAt <= now) {
        rec.status = "expired";
        rec.terminalAt = rec.expiresAt;
        await txn.put(JOIN_REQ_PREFIX + id, rec);
        return { status: "expired" as const };
      }
      if (rec.status === "approved") {
        const grantExp = rec.grantExpiresAt ?? rec.expiresAt;
        await txn.delete([JOIN_REQ_PREFIX + id, JOIN_SES_PREFIX + clean]);
        if (grantExp <= now) return { status: "expired" as const };
        return { status: "approved" as const, envelope: rec.envelope ?? "" };
      }
      return { status: rec.status };
    });
  }

  async listJoinRequests(tenant: string) {
    const now = this.now();
    return await this.storage.transaction(async (txn) => {
      const activeHash = await txn.get<string>(LINK_TENANT_PREFIX + tenant);
      const pending: JoinRequestRecord[] = [];
      for (const [key, rec] of await txn.list<JoinRequestRecord>({ prefix: JOIN_REQ_PREFIX })) {
        if (rec.tenant !== tenant || rec.status !== "pending") continue;
        if (rec.expiresAt <= now || rec.joinHash !== activeHash) {
          rec.status = "expired";
          rec.terminalAt = now;
          await txn.put(key, rec);
          continue;
        }
        pending.push(rec);
      }
      pending.sort((a, b) => a.receivedAt - b.receivedAt || a.id.localeCompare(b.id));
      return pending.map((r) => ({ id: r.id, session: r.session, pub: r.pub, broker_nonce: r.brokerNonce, name: r.name, remote_ip: r.remoteIp, received_at: new Date(r.receivedAt).toISOString(), expires_at: new Date(r.expiresAt).toISOString() }));
    });
  }

  async decideJoin(tenant: string, id: string, decision: string, pub: string, intakePub = "") {
    if (decision !== "approve" && decision !== "deny") {
      return { status: 400 as const, body: { status: "invalid_request", message: "invalid join decision" } };
    }
    const now = this.now();
    if (decision === "deny") {
      return await this.storage.transaction(async (txn) => {
        const rec = await txn.get<JoinRequestRecord>(JOIN_REQ_PREFIX + id);
        if (!rec || rec.tenant !== tenant || rec.status !== "pending") {
          return { status: 404 as const, body: { status: "failed", message: "join request not found" } };
        }
        const activeHash = await txn.get<string>(LINK_TENANT_PREFIX + tenant);
        if (rec.expiresAt <= now || rec.joinHash !== activeHash) {
          rec.status = "expired";
          rec.terminalAt = now;
          await txn.put(JOIN_REQ_PREFIX + id, rec);
          return { status: 410 as const, body: { status: "expired", message: "join request expired" } };
        }
        rec.status = "denied";
        rec.terminalAt = now;
        await txn.put(JOIN_REQ_PREFIX + id, rec);
        return { status: 200 as const, body: { status: "ok" } };
      });
    }

    const pre = await this.storage.transaction(async (txn) => {
      const rec = await txn.get<JoinRequestRecord>(JOIN_REQ_PREFIX + id);
      if (!rec || rec.tenant !== tenant || rec.status !== "pending") {
        return { ok: false as const, status: 404 as const, body: { status: "failed", message: "join request not found" } };
      }
      const activeHash = await txn.get<string>(LINK_TENANT_PREFIX + tenant);
      if (rec.expiresAt <= now || rec.joinHash !== activeHash) {
        rec.status = "expired";
        rec.terminalAt = now;
        await txn.put(JOIN_REQ_PREFIX + id, rec);
        return { ok: false as const, status: 410 as const, body: { status: "expired", message: "join request expired" } };
      }
      if (pub !== rec.pub) {
        return { ok: false as const, status: 400 as const, body: { status: "pub_mismatch", message: "public key mismatch" } };
      }
      if (!isValidX25519PublicKey(rec.pub)) {
        return { ok: false as const, status: 400 as const, body: { status: "invalid_request", message: "invalid public key" } };
      }
      return { ok: true as const, rec };
    });
    if (!pre.ok) return { status: pre.status, body: pre.body };

    const prepared = this.hooks.prepareRequesterDevice(tenant, pre.rec.name);
    const grantFields: Record<string, string> = { device_token: prepared.token, role: "requester", name: prepared.name };
    if (intakePub !== "") grantFields.intake_pub = intakePub;
    const grant = new TextEncoder().encode(JSON.stringify(grantFields));
    let envelope: string;
    try {
      envelope = await this.hooks.seal(pre.rec.pub, pre.rec.session, grant);
    } catch {
      return { status: 400 as const, body: { status: "invalid_request", message: "cannot seal grant" } };
    }

    const commitNow = this.now();
    const grantExpiresAt = commitNow + JOIN_GRANT_TTL_MS;
    const committed = await this.storage.transaction(async (txn) => {
      const rec = await txn.get<JoinRequestRecord>(JOIN_REQ_PREFIX + id);
      if (!rec || rec.tenant !== tenant || rec.status !== "pending") {
        return { status: 409 as const, body: { status: "conflict", message: "join request already decided" } };
      }
      const activeHash = await txn.get<string>(LINK_TENANT_PREFIX + tenant);
      if (rec.expiresAt <= commitNow || rec.joinHash !== activeHash) {
        rec.status = "expired";
        rec.terminalAt = commitNow;
        await txn.put(JOIN_REQ_PREFIX + id, rec);
        return { status: 410 as const, body: { status: "expired", message: "join request expired" } };
      }
      if (pub !== rec.pub) {
        return { status: 400 as const, body: { status: "pub_mismatch", message: "public key mismatch" } };
      }
      await txn.put(prepared.storageKey, prepared.record);
      rec.status = "approved";
      rec.envelope = envelope;
      rec.grantExpiresAt = grantExpiresAt;
      await txn.put(JOIN_REQ_PREFIX + id, rec);
      return { status: 200 as const, body: { status: "ok" } };
    });
    if (committed.status === 200 && this.hooks.scheduleAlarm) await this.hooks.scheduleAlarm(grantExpiresAt);
    return committed;
  }
}

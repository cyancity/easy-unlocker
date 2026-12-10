export const JOIN_ID_LENGTH = 26;
export const JOIN_REQUEST_TTL_MS = 10 * 60 * 1000;
export const JOIN_MAX_PENDING_PER_LINK = 3;
export const JOIN_MAX_PER_LINK_PER_HOUR = 10;
export const JOIN_MAX_PER_IP_PER_HOUR = 10;
export const JOIN_RATE_WINDOW_MS = 60 * 60 * 1000;

const JOIN_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";

const LINK_HASH_PREFIX = "jlink:";
const LINK_TENANT_PREFIX = "jtenant:";
const JOIN_REQ_PREFIX = "jreq:";
const JOIN_SES_PREFIX = "jses:";
const RATE_LINK_PREFIX = "jrate_link:";
const RATE_IP_PREFIX = "jrate_ip:";

export interface KVStorage {
  get<T = unknown>(key: string): Promise<T | undefined>;
  put<T = unknown>(key: string, value: T): Promise<void>;
  delete(key: string | string[]): Promise<unknown>;
  list<T = unknown>(options?: { prefix?: string }): Promise<Map<string, T>>;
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
  name: string;
  remoteIp: string;
  tenant: string;
  joinHash: string;
  receivedAt: number;
  expiresAt: number;
  status: "pending" | "approved" | "denied" | "expired";
  envelope?: string;
}

export interface JoinCoreHooks {
  now?: () => number;
  seal: (pub: string, aad: string, plaintext: Uint8Array) => Promise<string>;
  createRequesterDevice: (tenant: string, name: string) => Promise<{ token: string; name: string }>;
  approverPushTokens: (tenant: string) => Promise<string[]>;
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

function decodeBase64UrlLen(s: string): number {
  if (!/^[A-Za-z0-9_-]+$/.test(s)) return -1;
  const pad = s.length % 4 === 0 ? "" : "=".repeat(4 - (s.length % 4));
  try {
    return atob(s.replace(/-/g, "+").replace(/_/g, "/") + pad).length;
  } catch {
    return -1;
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

  async createOrRotateLink(tenant: string, rotate: boolean) {
    const existingHash = await this.storage.get<string>(LINK_TENANT_PREFIX + tenant);
    if (existingHash) {
      if (!rotate) {
        const rec = await this.storage.get<JoinLinkRecord>(LINK_HASH_PREFIX + existingHash);
        return {
          status: 409 as const,
          body: {
            status: "exists",
            created_at: new Date(rec?.createdAt ?? this.now()).toISOString(),
            message: "join link already exists; set rotate=true to replace",
          },
        };
      }
      await this.storage.delete([LINK_HASH_PREFIX + existingHash, LINK_TENANT_PREFIX + tenant]);
    }
    const joinId = randomJoinId();
    const hash = await hashJoinId(joinId);
    const createdAt = this.now();
    await this.storage.put(LINK_HASH_PREFIX + hash, { hash, tenant, createdAt } satisfies JoinLinkRecord);
    await this.storage.put(LINK_TENANT_PREFIX + tenant, hash);
    return {
      status: 200 as const,
      body: { join_id: joinId, created_at: new Date(createdAt).toISOString() },
    };
  }

  async deleteLink(tenant: string) {
    const existingHash = await this.storage.get<string>(LINK_TENANT_PREFIX + tenant);
    if (!existingHash) return { removed: 0 };
    await this.storage.delete([LINK_HASH_PREFIX + existingHash, LINK_TENANT_PREFIX + tenant]);
    return { removed: 1 };
  }

  async submitJoin(input: { joinId: string; session: string; pub: string; name: string; remoteIp: string }) {
    const joinId = input.joinId.trim();
    const session = input.session.trim();
    const pub = input.pub.trim();
    if (joinId === "" || session.length < 16 || session.length > 128 || pub === "") {
      return { status: 400 as const, body: { status: "invalid_request", message: "invalid join parameters" }, pushTokens: [] as string[] };
    }
    if (decodeBase64UrlLen(pub) !== 32) {
      return { status: 400 as const, body: { status: "invalid_request", message: "invalid public key" }, pushTokens: [] as string[] };
    }
    const name = (input.name.trim() || "device").slice(0, 64);
    const remoteIp = input.remoteIp.trim() || "unknown";
    const hash = await hashJoinId(joinId);
    const link = await this.storage.get<JoinLinkRecord>(LINK_HASH_PREFIX + hash);
    if (!link) {
      return { status: 403 as const, body: { status: "invalid_join", message: "invalid join link" }, pushTokens: [] as string[] };
    }

    const now = this.now();
    const cutoff = now - JOIN_RATE_WINDOW_MS;
    const linkHits = ((await this.storage.get<number[]>(RATE_LINK_PREFIX + hash)) ?? []).filter((t) => t > cutoff);
    const ipHits = ((await this.storage.get<number[]>(RATE_IP_PREFIX + remoteIp)) ?? []).filter((t) => t > cutoff);

    const allReqs = await this.storage.list<JoinRequestRecord>({ prefix: JOIN_REQ_PREFIX });
    let activePending = 0;
    for (const rec of allReqs.values()) {
      if (rec.status === "pending" && rec.expiresAt > now && rec.joinHash === hash) activePending++;
    }
    if (
      activePending >= JOIN_MAX_PENDING_PER_LINK ||
      linkHits.length >= JOIN_MAX_PER_LINK_PER_HOUR ||
      ipHits.length >= JOIN_MAX_PER_IP_PER_HOUR
    ) {
      await this.storage.put(RATE_LINK_PREFIX + hash, linkHits);
      await this.storage.put(RATE_IP_PREFIX + remoteIp, ipHits);
      return { status: 429 as const, body: { status: "rate_limited", message: "too many join requests" }, pushTokens: [] as string[] };
    }

    if (await this.storage.get<string>(JOIN_SES_PREFIX + session)) {
      return { status: 409 as const, body: { status: "invalid_request", message: "duplicate session" }, pushTokens: [] as string[] };
    }

    const id = randomId();
    const expiresAt = now + JOIN_REQUEST_TTL_MS;
    const rec: JoinRequestRecord = {
      id,
      session,
      pub,
      name,
      remoteIp,
      tenant: link.tenant,
      joinHash: hash,
      receivedAt: now,
      expiresAt,
      status: "pending",
    };
    await this.storage.put(JOIN_REQ_PREFIX + id, rec);
    await this.storage.put(JOIN_SES_PREFIX + session, id);
    await this.storage.put(RATE_LINK_PREFIX + hash, [...linkHits, now]);
    await this.storage.put(RATE_IP_PREFIX + remoteIp, [...ipHits, now]);
    const pushTokens = await this.hooks.approverPushTokens(link.tenant);
    return {
      status: 200 as const,
      joinRequestId: id,
      pushTokens,
      body: { status: "pending", expires_at: new Date(expiresAt).toISOString() },
    };
  }

  async pollJoin(session: string) {
    const clean = session.trim();
    if (clean === "") return { status: "expired" as const };
    const id = await this.storage.get<string>(JOIN_SES_PREFIX + clean);
    if (!id) return { status: "expired" as const };
    const rec = await this.storage.get<JoinRequestRecord>(JOIN_REQ_PREFIX + id);
    if (!rec) return { status: "expired" as const };
    const now = this.now();
    if (rec.status === "pending" && rec.expiresAt <= now) {
      rec.status = "expired";
      await this.storage.put(JOIN_REQ_PREFIX + id, rec);
    }
    if (rec.status === "approved") {
      const envelope = rec.envelope ?? "";
      await this.storage.delete([JOIN_REQ_PREFIX + id, JOIN_SES_PREFIX + clean]);
      return { status: "approved" as const, envelope };
    }
    return { status: rec.status };
  }

  async listJoinRequests(tenant: string) {
    const now = this.now();
    const all = await this.storage.list<JoinRequestRecord>({ prefix: JOIN_REQ_PREFIX });
    const pending: JoinRequestRecord[] = [];
    for (const [key, rec] of all) {
      if (rec.tenant !== tenant || rec.status !== "pending") continue;
      if (rec.expiresAt <= now) {
        rec.status = "expired";
        await this.storage.put(key, rec);
        continue;
      }
      pending.push(rec);
    }
    pending.sort((a, b) => a.receivedAt - b.receivedAt);
    return pending.map((r) => ({
      id: r.id,
      session: r.session,
      pub: r.pub,
      name: r.name,
      remote_ip: r.remoteIp,
      received_at: new Date(r.receivedAt).toISOString(),
      expires_at: new Date(r.expiresAt).toISOString(),
    }));
  }

  async decideJoin(tenant: string, id: string, decision: string, pub: string) {
    const rec = await this.storage.get<JoinRequestRecord>(JOIN_REQ_PREFIX + id);
    if (!rec || rec.tenant !== tenant || rec.status !== "pending") {
      return { status: 404 as const, body: { status: "failed", message: "join request not found" } };
    }
    if (rec.expiresAt <= this.now()) {
      rec.status = "expired";
      await this.storage.put(JOIN_REQ_PREFIX + id, rec);
      return { status: 410 as const, body: { status: "expired", message: "join request expired" } };
    }
    if (decision === "deny") {
      rec.status = "denied";
      await this.storage.put(JOIN_REQ_PREFIX + id, rec);
      return { status: 200 as const, body: { status: "ok" } };
    }
    if (decision !== "approve") {
      return { status: 400 as const, body: { status: "invalid_request", message: "invalid join decision" } };
    }
    if (pub.trim() !== rec.pub) {
      return { status: 400 as const, body: { status: "pub_mismatch", message: "public key mismatch" } };
    }
    const created = await this.hooks.createRequesterDevice(tenant, rec.name);
    const grant = new TextEncoder().encode(
      JSON.stringify({ device_token: created.token, role: "requester", name: created.name }),
    );
    let envelope: string;
    try {
      envelope = await this.hooks.seal(rec.pub, rec.session, grant);
    } catch {
      return { status: 400 as const, body: { status: "invalid_request", message: "cannot seal grant" } };
    }
    rec.status = "approved";
    rec.envelope = envelope;
    await this.storage.put(JOIN_REQ_PREFIX + id, rec);
    return { status: 200 as const, body: { status: "ok" } };
  }
}

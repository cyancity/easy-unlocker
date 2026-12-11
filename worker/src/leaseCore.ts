import type { KVStorage, KVStoreOps } from "./joinCore";
import type { DiskWriteEventView, LeaseGrantInput, LeaseIssued, LeaseView, VaultWriteEventView } from "./protocol";

export type { DiskWriteEventView, LeaseGrantInput, LeaseIssued, LeaseView, VaultWriteEventView };

export const MAX_LEASE_GRANTS = 16;
export const MAX_DISK_WRITE_PATH_BYTES = 4096;
export const MAX_ACTIVE_LEASES_PER_TENANT = 256;
export const MAX_ACTIVE_LEASES_PER_DEVICE = 64;
export const LEASE_UNLOCK_MAX_PER_MIN = 60;
export const LEASE_RATE_WINDOW_MS = 60_000;
export const DISK_WRITE_TICKET_TTL_MS = 5 * 60_000;
export const DISK_WRITE_UNCONFIRMED_MS = 30_000;
export const DISK_WRITE_EVENT_RETENTION_MS = 7 * 24 * 60 * 60_000;
export const DISK_WRITE_MAX_EVENTS_PER_TENANT = 50;
export const DISK_WRITE_PUSH_MAX_PER_MIN = 10;
export const VAULT_WRITE_EVENT_RETENTION_MS = DISK_WRITE_EVENT_RETENTION_MS;
export const VAULT_WRITE_MAX_EVENTS_PER_TENANT = 200;
export const VAULT_WRITE_REQUEST_ID_RETENTION_MS = DISK_WRITE_EVENT_RETENTION_MS;
export const VAULT_WRITE_MAX_REQUEST_IDS_PER_TENANT = 1000;
export const VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN = 30;
export const VAULT_WRITE_PUSH_MAX_PER_MIN = 10;
export const VAULT_WRITE_MAX_FUTURE_SKEW_MS = 5 * 60_000;

const LEASE_MODE_NO_DISK = "no_disk" as const;
const LEASE_ID_RE = /^[0-9a-f]{32}$/;
const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
const RFC3339_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(?:Z|([+-])(\d{2}):(\d{2}))$/;
const CTRL_RE = /\p{Cc}+/gu;
const EDGE_RE = /^[\s\p{Cf}\p{Cc}\u0085\uFEFF]+|[\s\p{Cf}\p{Cc}\u0085\uFEFF]+$/gu;
const CONTROL_OR_FORMAT_RE = /[\p{Cc}\p{Cf}]/u;
const REQ_PREFIX = "req:";
const LEASE_PREFIX = "lease:";
const LRATE_PREFIX = "lrate:";
const DWT_PREFIX = "dwticket:";
const DWE_PREFIX = "dwe:";
const VWE_PREFIX = "vwe:";
const VWR_PREFIX = "vwreq:";
const DWPUSH_PREFIX = "dwpush:";
const VWRATE_PREFIX = "vwrate:";
const VWPUSH_PREFIX = "vwpush:";
const DEV_PREFIX = "dev:";
const VAULT_PREFIX = "vault:";
const utf8Encoder = new TextEncoder();

const utf8Bytes = (s: string) => utf8Encoder.encode(s).length;
const trimSpaceOrFormat = (s: string) => s.replace(EDGE_RE, "");
const isValidLeaseId = (id: string) => LEASE_ID_RE.test(id);
const isValidField = (s: string) => s === "" || s === "password" || s === "note";
const isReservedItemName = (n: string) => { const l = trimSpaceOrFormat(n).toLowerCase(); return l === "#items" || l === "#bundle"; };
const isValidEnvName = (n: string) => n !== "" && utf8Bytes(n) <= 128 && ENV_NAME_RE.test(n);

export function sanitizeDiskWritePath(raw: string): string {
  const cleaned = raw.replace(CTRL_RE, "").trim();
  return cleaned === "" || utf8Bytes(cleaned) > MAX_DISK_WRITE_PATH_BYTES ? "" : cleaned;
}

/** 严格校验 RFC3339 / RFC3339Nano（与 Go ParseStrictRFC3339 对齐，拒绝非标日期、溢出日历日与非法 UTC offset）。 */
export function parseStrictRFC3339(s: string): number | null {
  const m = RFC3339_RE.exec(s);
  if (!m) return null;
  const [year, month, day, hour, min, sec] = m.slice(1, 7).map(Number);
  if (month < 1 || month > 12 || hour > 23 || min > 59 || sec > 59) return null;
  const leap = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
  const daysInMonth = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1];
  if (day < 1 || day > daysInMonth) return null;
  if (m[7] && (Number(m[8]) > 23 || Number(m[9]) > 59)) return null;
  const ms = Date.parse(s);
  return Number.isFinite(ms) ? ms : null;
}

export interface LeaseRecord {
  id: string; tenant: string; deviceId: string; deviceName: string; item: string;
  vaultItem: string; vaultItemId: string; field: string; requestedField: string;
  mode: "no_disk"; brokerShare: string; createdAt: number; expiresAt: number; lastUsedAt?: number; useCount: number;
}
export interface DiskWriteTicketRecord {
  requestId: string; tenant: string; deviceId: string; deviceName: string; item: string;
  target: string; gateway: string; approvedAt: number; unconfirmedAt: number; expiresAt: number; unconfirmedSent?: boolean;
}
export interface DiskWriteEventRecord {
  id: string; tenant: string; requestId: string; deviceId: string; deviceName: string; item: string;
  path: string; envKey: string; status: "confirmed" | "unconfirmed"; approvedAt: number;
  writtenAt?: number; createdAt: number; expiresAt: number;
}
export interface VaultWriteEventRecord {
  id: string; tenant: string; requestId: string;
  writerDeviceId: string; writerDeviceName: string;
  requesterDeviceId: string; requesterDeviceName: string;
  item: string; field: string; action: "added"; vaultItemId: string; vaultRev: number;
  writtenAt: number; createdAt: number; expiresAt: number;
}
export interface VaultWriteRequestRecord {
  tenant: string; requestId: string; eventId: string;
  item: string; field: string; vaultItemId?: string; vaultRev: number;
  createdAt: number; expiresAt: number;
}
interface VaultBlobMeta { rev?: number }
interface DeviceMeta { id: string; tenant?: string; role?: string; name: string; expiresAt: number }
export interface LeaseCoreHooks {
  now?: () => number;
  approverPushTokens: (tenant: string) => Promise<string[]>;
  scheduleAlarm?: (deadline: number) => Promise<void>;
}

function randomHexId(): string {
  return [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, "0")).join("");
}

function randomShare(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

/** 构造给批准端看的租约视图：显式白名单，绝不包含 brokerShare。 */
function toLeaseView(r: LeaseRecord): LeaseView {
  return {
    id: r.id, device_id: r.deviceId, device_name: r.deviceName || undefined, item: r.item,
    vault_item: r.vaultItem || undefined, vault_item_id: r.vaultItemId || undefined,
    field: r.field || undefined, requested_field: r.requestedField || undefined, mode: r.mode,
    created_at: new Date(r.createdAt).toISOString(), expires_at: new Date(r.expiresAt).toISOString(),
    last_used_at: r.lastUsedAt ? new Date(r.lastUsedAt).toISOString() : undefined, use_count: r.useCount,
  };
}

function toDiskWriteEventView(r: DiskWriteEventRecord): DiskWriteEventView {
  return {
    id: r.id, request_id: r.requestId, device_id: r.deviceId || undefined, device_name: r.deviceName || undefined,
    item: r.item, path: r.path, env_key: r.envKey || undefined, status: r.status,
    approved_at: new Date(r.approvedAt).toISOString(),
    written_at: r.writtenAt ? new Date(r.writtenAt).toISOString() : undefined,
    created_at: new Date(r.createdAt).toISOString(),
  };
}

function toVaultWriteEventView(r: VaultWriteEventRecord): VaultWriteEventView {
  return {
    id: r.id, request_id: r.requestId,
    writer_device_id: r.writerDeviceId || undefined, writer_device_name: r.writerDeviceName || undefined,
    requester_device_id: r.requesterDeviceId || undefined, requester_device_name: r.requesterDeviceName || undefined,
    item: r.item, field: r.field || undefined, action: r.action, vault_item_id: r.vaultItemId || undefined,
    vault_rev: r.vaultRev,
    written_at: new Date(r.writtenAt).toISOString(), created_at: new Date(r.createdAt).toISOString(),
  };
}

/** 吊销/覆写即焚：同步扫除所有 req:* 中已吊销 lease_id 的 broker_share 副本，杜绝延迟残留。 */
async function scrubPendingLeasesInTxn(txn: KVStoreOps, revokedIds: Set<string>, clearAll = false): Promise<void> {
  if (!clearAll && revokedIds.size === 0) return;
  for (const [key, rec] of await txn.list<{ leases?: LeaseIssued[] }>({ prefix: REQ_PREFIX })) {
    if (!rec.leases || rec.leases.length === 0) continue;
    const kept = clearAll ? [] : rec.leases.filter((l) => !revokedIds.has(l.id));
    if (kept.length !== rec.leases.length) {
      rec.leases = kept.length > 0 ? kept : undefined;
      await txn.put(key, rec);
    }
  }
}

async function consumeDiskWritePushQuota(txn: KVStoreOps, tenant: string, now: number): Promise<boolean> {
  const key = DWPUSH_PREFIX + tenant;
  const hits = ((await txn.get<number[]>(key)) ?? []).filter((t) => t > now - LEASE_RATE_WINDOW_MS);
  if (hits.length >= DISK_WRITE_PUSH_MAX_PER_MIN) { await txn.put(key, hits); return false; }
  await txn.put(key, [...hits, now]);
  return true;
}


async function consumeVaultWritePushQuota(txn: KVStoreOps, tenant: string, now: number): Promise<boolean> {
  const key = VWPUSH_PREFIX + tenant;
  const hits = ((await txn.get<number[]>(key)) ?? []).filter((t) => t > now - LEASE_RATE_WINDOW_MS);
  if (hits.length >= VAULT_WRITE_PUSH_MAX_PER_MIN) { await txn.put(key, hits); return false; }
  await txn.put(key, [...hits, now]);
  return true;
}

function vaultWriteRequestKey(tenant: string, requestId: string): string {
  return VWR_PREFIX + JSON.stringify([tenant, requestId]);
}

async function capTenantDiskWriteEvents(txn: KVStoreOps, tenant: string, now: number): Promise<void> {
  const live: DiskWriteEventRecord[] = [];
  const stale: string[] = [];
  for (const [key, ev] of await txn.list<DiskWriteEventRecord>({ prefix: DWE_PREFIX })) {
    if (ev.expiresAt <= now) stale.push(key);
    else if (ev.tenant === tenant) live.push(ev);
  }
  if (live.length > DISK_WRITE_MAX_EVENTS_PER_TENANT) {
    live.sort((a, b) => b.createdAt - a.createdAt || a.id.localeCompare(b.id));
    for (const drop of live.slice(DISK_WRITE_MAX_EVENTS_PER_TENANT)) stale.push(DWE_PREFIX + drop.id);
  }
  if (stale.length > 0) await txn.delete(stale);
}

async function capTenantVaultWriteEvents(txn: KVStoreOps, tenant: string, now: number): Promise<void> {
  const live: VaultWriteEventRecord[] = [];
  const stale: string[] = [];
  for (const [key, ev] of await txn.list<VaultWriteEventRecord>({ prefix: VWE_PREFIX })) {
    if (ev.expiresAt <= now) stale.push(key);
    else if (ev.tenant === tenant) live.push(ev);
  }
  if (live.length > VAULT_WRITE_MAX_EVENTS_PER_TENANT) {
    live.sort((a, b) => b.createdAt - a.createdAt || a.id.localeCompare(b.id));
    for (const drop of live.slice(VAULT_WRITE_MAX_EVENTS_PER_TENANT)) stale.push(VWE_PREFIX + drop.id);
  }
  if (stale.length > 0) await txn.delete(stale);
}


async function capTenantVaultWriteRequests(txn: KVStoreOps, tenant: string, now: number): Promise<void> {
  const live: Array<{ key: string; rec: VaultWriteRequestRecord }> = [];
  const stale: string[] = [];
  for (const [key, rec] of await txn.list<VaultWriteRequestRecord>({ prefix: VWR_PREFIX })) {
    if (rec.expiresAt <= now) stale.push(key);
    else if (rec.tenant === tenant) live.push({ key, rec });
  }
  if (stale.length > 0) await txn.delete(stale);
  if (live.length <= VAULT_WRITE_MAX_REQUEST_IDS_PER_TENANT) return;
  live.sort((a, b) => b.rec.createdAt - a.rec.createdAt || a.rec.eventId.localeCompare(b.rec.eventId));
  await txn.delete(live.slice(VAULT_WRITE_MAX_REQUEST_IDS_PER_TENANT).map((entry) => entry.key));
}

export class LeaseCore {
  private readonly storage: KVStorage;
  private readonly hooks: LeaseCoreHooks;

  constructor(storage: KVStorage, hooks: LeaseCoreHooks) {
    this.storage = storage;
    this.hooks = hooks;
  }

  private now(): number {
    return this.hooks.now ? this.hooks.now() : Date.now();
  }

  async dispatchDo(path: string, body: Record<string, unknown>, defaultTenant = "default"): Promise<unknown> {
    const tenant = String(body.tenant ?? defaultTenant);
    switch (path) {
      case "/leases-list":
        return await this.listLeases(tenant, String(body.deviceId ?? ""));
      case "/leases-revoke":
        return await this.revokeLeases(tenant, {
          id: String(body.id ?? ""), deviceId: String(body.deviceId ?? ""),
          vaultItemId: String(body.vaultItemId ?? ""), all: body.all === true,
        });
      case "/lease-unlock":
        return await this.unlockLease({
          id: String(body.id ?? ""), tenant, deviceId: String(body.deviceId ?? ""),
          item: String(body.item ?? ""), field: String(body.field ?? ""),
          delivery: String(body.delivery ?? ""), purpose: String(body.purpose ?? ""),
        });
      case "/lease-self-revoke":
        return await this.selfRevokeLease(tenant, String(body.deviceId ?? ""), String(body.id ?? ""));
      case "/disk-write-audit":
        return await this.recordDiskWriteAudit({
          tenant, deviceId: String(body.deviceId ?? ""), requestId: String(body.requestId ?? ""),
          path: String(body.path ?? ""), envKey: String(body.envKey ?? ""),
          writtenAt: String(body.writtenAt ?? ""), gateway: String(body.gateway ?? ""),
        });
      case "/disk-write-events-list":
        return await this.listDiskWriteEvents(tenant);
      case "/disk-write-event-get": {
        const event = await this.getDiskWriteEvent(tenant, String(body.id ?? ""));
        return event ? { found: true, event } : { found: false };
      }
      case "/vault-write-audit":
        return await this.recordVaultWriteAudit({
          tenant,
          writerDeviceId: String(body.writerDeviceId ?? ""), writerDeviceName: String(body.writerDeviceName ?? ""),
          requestId: String(body.requestId ?? ""), item: String(body.item ?? ""), field: String(body.field ?? ""),
          action: String(body.action ?? ""), vaultItemId: String(body.vaultItemId ?? ""),
          vaultRev: typeof body.vaultRev === "number" ? body.vaultRev : 0,
          requesterDeviceId: String(body.requesterDeviceId ?? ""), requesterDeviceName: String(body.requesterDeviceName ?? ""),
          writtenAt: String(body.writtenAt ?? ""), gateway: String(body.gateway ?? ""),
        });
      case "/vault-write-events-list":
        return await this.listVaultWriteEvents(tenant);
      case "/vault-write-event-get": {
        const event = await this.getVaultWriteEvent(tenant, String(body.id ?? ""));
        return event ? { found: true, event } : { found: false };
      }
      default:
        return { ok: false, reason: "unknown lease route" };
    }
  }

  /** 交付即焚：离线重连的 /wait 取出 req:<id> 中暂存的 leases 后立即从 DO 存储抹除。 */
  async consumePendingLeases(reqKeyOrId: string): Promise<LeaseIssued[]> {
    const key = reqKeyOrId.startsWith(REQ_PREFIX) ? reqKeyOrId : REQ_PREFIX + reqKeyOrId;
    return await this.storage.transaction(async (txn) => {
      const rec = await txn.get<{ leases?: LeaseIssued[] }>(key);
      if (!rec?.leases || rec.leases.length === 0) return [];
      const out = rec.leases;
      rec.leases = undefined;
      await txn.put(key, rec);
      return out;
    });
  }

  /** 在 BrokerState.decide 事务内原子签发租约，覆盖同键旧租约并强制配额（租户 256 / 设备 64）。 */
  async issueGrantsInTxn(
    txn: KVStoreOps,
    p: { tenant: string; deviceId: string; deviceName: string; grants: LeaseGrantInput[]; now: number },
  ): Promise<{ ok: true; issued: LeaseIssued[]; earliestExpiry: number } | { ok: false; status: number; reason: string }> {
    const grantIds = new Set(p.grants.map((g) => g.id));
    const grantTuples = new Set(p.grants.map((g) => `${g.item}\0${g.requested_field ?? ""}`));
    const del: string[] = [];
    const scrubbedIds = new Set<string>();
    let tenantActive = 0;
    let deviceActive = 0;
    for (const [key, rec] of await txn.list<LeaseRecord>({ prefix: LEASE_PREFIX })) {
      if (rec.expiresAt <= p.now) { del.push(key); scrubbedIds.add(rec.id); continue; }
      const sameOwner = rec.tenant === p.tenant && rec.deviceId === p.deviceId;
      if (grantIds.has(rec.id) && !sameOwner) return { ok: false, status: 409, reason: "lease_id collision" };
      if (sameOwner && (grantIds.has(rec.id) || grantTuples.has(`${rec.item}\0${rec.requestedField}`))) {
        del.push(key);
        scrubbedIds.add(rec.id);
        continue;
      }
      if (rec.tenant === p.tenant) {
        tenantActive++;
        if (rec.deviceId === p.deviceId) deviceActive++;
      }
    }
    if (tenantActive + p.grants.length > MAX_ACTIVE_LEASES_PER_TENANT || deviceActive + p.grants.length > MAX_ACTIVE_LEASES_PER_DEVICE) {
      return { ok: false, status: 429, reason: "lease quota exceeded" };
    }
    if (del.length > 0) await txn.delete(del);
    await scrubPendingLeasesInTxn(txn, scrubbedIds);

    const issued: LeaseIssued[] = [];
    let earliestExpiry = Number.POSITIVE_INFINITY;
    for (const g of p.grants) {
      const expiresAt = p.now + g.ttl * 1000;
      if (expiresAt < earliestExpiry) earliestExpiry = expiresAt;
      const brokerShare = randomShare();
      const rec: LeaseRecord = {
        id: g.id, tenant: p.tenant, deviceId: p.deviceId, deviceName: p.deviceName, item: g.item,
        vaultItem: g.vault_item ?? "", vaultItemId: g.vault_item_id ?? "",
        field: g.field ?? "", requestedField: g.requested_field ?? "",
        mode: LEASE_MODE_NO_DISK, brokerShare, createdAt: p.now, expiresAt, useCount: 0,
      };
      await txn.put(LEASE_PREFIX + rec.id, rec);
      issued.push({ id: rec.id, item: rec.item, field: rec.field || undefined, broker_share: brokerShare, expires_at: new Date(expiresAt).toISOString() });
    }
    return { ok: true, issued, earliestExpiry };
  }

  /** 在 BrokerState.decide 事务内签发一次性落盘审计票据（5m 有效，30s 未回报兜底告警）。 */
  async createDiskWriteTicketInTxn(
    txn: KVStoreOps,
    p: { requestId: string; tenant: string; deviceId: string; deviceName: string; item: string; target: string; gateway: string; now: number },
  ): Promise<{ unconfirmedAt: number }> {
    const unconfirmedAt = p.now + DISK_WRITE_UNCONFIRMED_MS;
    await txn.put(DWT_PREFIX + p.requestId, {
      ...p, approvedAt: p.now, unconfirmedAt, expiresAt: p.now + DISK_WRITE_TICKET_TTL_MS,
    } satisfies DiskWriteTicketRecord);
    return { unconfirmedAt };
  }

  async unlockLease(input: {
    id: string; tenant: string; deviceId: string; item: string; field: string; delivery: string; purpose: string;
  }): Promise<{ status: number; body: unknown; useCount?: number }> {
    if (input.delivery !== "ephemeral") return { status: 400, body: { status: "invalid_request", message: "delivery must be ephemeral" } };
    if (trimSpaceOrFormat(input.item) === "" || utf8Bytes(input.item) > 256 || isReservedItemName(input.item) || !isValidField(input.field) || utf8Bytes(input.purpose) > 4096) {
      return { status: 400, body: { status: "invalid_request", message: "invalid unlock body" } };
    }
    const now = this.now();
    const invalid = { status: 404, body: { status: "lease_invalid", message: "lease invalid" }, scheduleRate: true };
    const res = await this.storage.transaction(async (txn) => {
      const rateKey = LRATE_PREFIX + input.deviceId;
      const hits = ((await txn.get<number[]>(rateKey)) ?? []).filter((t) => t > now - LEASE_RATE_WINDOW_MS);
      if (hits.length >= LEASE_UNLOCK_MAX_PER_MIN) {
        await txn.put(rateKey, hits);
        return { status: 429, body: { status: "rate_limited", message: "too many lease unlock requests" }, scheduleRate: false };
      }
      await txn.put(rateKey, [...hits, now]);
      if (!isValidLeaseId(input.id)) return invalid;
      const key = LEASE_PREFIX + input.id;
      const rec = await txn.get<LeaseRecord>(key);
      if (!rec) return invalid;
      if (rec.expiresAt <= now) { await txn.delete(key); return invalid; }
      const fieldOk = rec.requestedField !== "" ? input.field === rec.requestedField : input.field === "" || (rec.field !== "" && input.field === rec.field);
      if (rec.tenant !== input.tenant || rec.deviceId !== input.deviceId || rec.mode !== LEASE_MODE_NO_DISK || rec.item !== input.item || !fieldOk) {
        return invalid;
      }
      rec.useCount += 1;
      rec.lastUsedAt = now;
      await txn.put(key, rec);
      return {
        status: 200, useCount: rec.useCount, scheduleRate: true,
        body: { lease_id: rec.id, broker_share: rec.brokerShare, expires_at: new Date(rec.expiresAt).toISOString(), mode: rec.mode },
      };
    });
    if (res.scheduleRate && this.hooks.scheduleAlarm) await this.hooks.scheduleAlarm(now + LEASE_RATE_WINDOW_MS);
    return { status: res.status, body: res.body, useCount: "useCount" in res ? res.useCount : undefined };
  }

  async selfRevokeLease(tenant: string, deviceId: string, id: string): Promise<{ status: "ok"; revoked: 0 | 1 }> {
    if (!isValidLeaseId(id)) return { status: "ok", revoked: 0 };
    return await this.storage.transaction(async (txn) => {
      const rec = await txn.get<LeaseRecord>(LEASE_PREFIX + id);
      if (!rec || rec.tenant !== tenant || rec.deviceId !== deviceId) return { status: "ok" as const, revoked: 0 as const };
      await txn.delete(LEASE_PREFIX + id);
      await scrubPendingLeasesInTxn(txn, new Set([id]));
      return { status: "ok" as const, revoked: 1 as const };
    });
  }

  async listLeases(tenant: string, deviceIdFilter: string): Promise<{ leases: LeaseView[] }> {
    const now = this.now();
    return await this.storage.transaction(async (txn) => {
      const stale: string[] = [];
      const live: LeaseRecord[] = [];
      for (const [key, rec] of await txn.list<LeaseRecord>({ prefix: LEASE_PREFIX })) {
        if (rec.expiresAt <= now) stale.push(key);
        else if (rec.tenant === tenant && (deviceIdFilter === "" || rec.deviceId === deviceIdFilter)) live.push(rec);
      }
      if (stale.length > 0) await txn.delete(stale);
      live.sort((a, b) => b.createdAt - a.createdAt || a.id.localeCompare(b.id));
      return { leases: live.map(toLeaseView) };
    });
  }

  async revokeLeases(
    tenant: string,
    filter: { id?: string; deviceId?: string; vaultItemId?: string; all?: boolean },
  ): Promise<{ status: "ok"; revoked: number }> {
    const id = (filter.id ?? "").trim();
    const deviceId = (filter.deviceId ?? "").trim();
    const vaultItemId = (filter.vaultItemId ?? "").trim();
    const all = filter.all === true;
    // 纵深 fail-closed 防御：all=false 且全部选择器为空时严禁回退匹配全租户。
    if (!all && !id && !deviceId && !vaultItemId) {
      throw new Error("revokeLeases requires at least one selector or all=true");
    }
    return await this.storage.transaction(async (txn) => {
      const keys: string[] = [];
      const revokedIds = new Set<string>();
      if (!all && id !== "" && deviceId === "" && vaultItemId === "") {
        const rec = await txn.get<LeaseRecord>(LEASE_PREFIX + id);
        if (rec && rec.tenant === tenant) { keys.push(LEASE_PREFIX + id); revokedIds.add(rec.id); }
      } else {
        for (const [key, rec] of await txn.list<LeaseRecord>({ prefix: LEASE_PREFIX })) {
          if (rec.tenant !== tenant) continue;
          if (all || ((id === "" || rec.id === id) && (deviceId === "" || rec.deviceId === deviceId) && (vaultItemId === "" || rec.vaultItemId === vaultItemId))) {
            keys.push(key);
            revokedIds.add(rec.id);
          }
        }
      }
      if (keys.length > 0) await txn.delete(keys);
      await scrubPendingLeasesInTxn(txn, revokedIds);
      return { status: "ok" as const, revoked: keys.length };
    });
  }

  async revokeDeviceLeasesInTxn(txn: KVStoreOps, tenant: string, deviceId: string): Promise<number> {
    const keys: string[] = [];
    const revokedIds = new Set<string>();
    for (const [key, rec] of await txn.list<LeaseRecord>({ prefix: LEASE_PREFIX })) {
      if (rec.tenant === tenant && rec.deviceId === deviceId) { keys.push(key); revokedIds.add(rec.id); }
    }
    if (keys.length > 0) await txn.delete(keys);
    await txn.delete(LRATE_PREFIX + deviceId);
    await scrubPendingLeasesInTxn(txn, revokedIds);
    return keys.length;
  }

  async clearAllLeasesInTxn(txn: KVStoreOps): Promise<void> {
    const keys = [...(await txn.list({ prefix: LEASE_PREFIX })).keys(), ...(await txn.list({ prefix: LRATE_PREFIX })).keys()];
    if (keys.length > 0) await txn.delete(keys);
    await scrubPendingLeasesInTxn(txn, new Set(), true);
  }

  async recordDiskWriteAudit(input: {
    tenant: string; deviceId: string; requestId: string; path: string; envKey: string; writtenAt: string; gateway: string;
  }): Promise<{ status: number; body: unknown; eventId?: string; pushTokens?: string[]; gateway?: string }> {
    const requestId = trimSpaceOrFormat(input.requestId);
    const cleanedPath = sanitizeDiskWritePath(input.path);
    if (requestId === "" || utf8Bytes(requestId) > 128 || cleanedPath === "") {
      return { status: 400, body: { status: "invalid_request", message: "invalid disk-write audit body" } };
    }
    if (input.envKey !== "" && !isValidEnvName(input.envKey)) {
      return { status: 400, body: { status: "invalid_request", message: "invalid env_key" } };
    }
    const now = this.now();
    let writtenAtMs = now;
    if (input.writtenAt !== "") {
      const parsed = parseStrictRFC3339(input.writtenAt);
      if (parsed === null) return { status: 400, body: { status: "invalid_request", message: "invalid written_at" } };
      writtenAtMs = parsed;
    }
    const txRes = await this.storage.transaction(async (txn) => {
      const key = DWT_PREFIX + requestId;
      const ticket = await txn.get<DiskWriteTicketRecord>(key);
      if (!ticket || ticket.expiresAt <= now) {
        if (ticket) await txn.delete(key);
        return { status: 403 as const, body: { status: "invalid_ticket", message: "invalid or expired disk-write ticket" } };
      }
      if (ticket.tenant !== input.tenant || ticket.deviceId === "" || ticket.deviceId !== input.deviceId) {
        return { status: 403 as const, body: { status: "invalid_ticket", message: "invalid or expired disk-write ticket" } };
      }
      await txn.delete(key);
      const eventId = randomHexId();
      await txn.put(DWE_PREFIX + eventId, {
        id: eventId, tenant: ticket.tenant, requestId: ticket.requestId, deviceId: ticket.deviceId,
        deviceName: ticket.deviceName, item: ticket.item, path: cleanedPath, envKey: input.envKey,
        status: "confirmed", approvedAt: ticket.approvedAt, writtenAt: writtenAtMs, createdAt: now,
        expiresAt: now + DISK_WRITE_EVENT_RETENTION_MS,
      } satisfies DiskWriteEventRecord);
      await capTenantDiskWriteEvents(txn, ticket.tenant, now);
      const shouldPush = await consumeDiskWritePushQuota(txn, ticket.tenant, now);
      return { status: 200 as const, eventId, shouldPush, gateway: input.gateway || ticket.gateway, body: { status: "ok", event_id: eventId } };
    });
    if (txRes.status !== 200) return txRes;
    if (this.hooks.scheduleAlarm) await this.hooks.scheduleAlarm(now + LEASE_RATE_WINDOW_MS);
    const pushTokens = txRes.shouldPush ? await this.hooks.approverPushTokens(input.tenant) : [];
    return { status: 200, body: txRes.body, eventId: txRes.eventId, pushTokens, gateway: txRes.gateway };
  }

  async listDiskWriteEvents(tenant: string): Promise<{ events: DiskWriteEventView[] }> {
    const now = this.now();
    const live = [...(await this.storage.list<DiskWriteEventRecord>({ prefix: DWE_PREFIX })).values()]
      .filter((ev) => ev.tenant === tenant && ev.expiresAt > now)
      .sort((a, b) => b.createdAt - a.createdAt || a.id.localeCompare(b.id));
    return { events: live.slice(0, DISK_WRITE_MAX_EVENTS_PER_TENANT).map(toDiskWriteEventView) };
  }

  async getDiskWriteEvent(tenant: string, id: string): Promise<DiskWriteEventView | null> {
    if (id === "" || id.includes("/")) return null;
    const ev = await this.storage.get<DiskWriteEventRecord>(DWE_PREFIX + id);
    return !ev || ev.tenant !== tenant || ev.expiresAt <= this.now() ? null : toDiskWriteEventView(ev);
  }

  /** 记录批准端「新增条目已入库」的元数据审计。request_id 幂等索引独立于事件列表容量，冲突复用 fail-closed。 */
  async recordVaultWriteAudit(input: {
    tenant: string; writerDeviceId: string; writerDeviceName: string;
    requestId: string; item: string; field: string; action: string; vaultItemId: string; vaultRev: number;
    requesterDeviceId: string; requesterDeviceName: string; writtenAt: string; gateway: string;
  }): Promise<{ status: number; body: unknown; eventId?: string; pushTokens?: string[]; gateway?: string }> {
    const textOK = (value: string, maxBytes: number, required: boolean) => {
      if (value === "") return !required;
      return utf8Bytes(value) <= maxBytes && !CONTROL_OR_FORMAT_RE.test(value) && trimSpaceOrFormat(value) !== "";
    };
    const invalid = { status: 400 as const, body: { status: "invalid_request", message: "invalid vault-write audit body" } };
    const tenant = input.tenant || "default";
    if (
      !textOK(input.requestId, 128, true) || trimSpaceOrFormat(input.requestId) !== input.requestId ||
      !textOK(input.item, 200, true) || trimSpaceOrFormat(input.item) !== input.item ||
      input.item.startsWith("#") || isReservedItemName(input.item) ||
      !textOK(input.vaultItemId, 128, false) || !textOK(input.requesterDeviceId, 128, false) ||
      !textOK(input.requesterDeviceName, 128, false) ||
      (input.field !== "password" && input.field !== "note") || input.action !== "added" ||
      !Number.isSafeInteger(input.vaultRev) || input.vaultRev < 1 || input.vaultRev > 2 ** 53 - 1
    ) return invalid;
    const now = this.now();
    let writtenAtMs = now;
    if (input.writtenAt !== "") {
      const parsed = parseStrictRFC3339(input.writtenAt);
      if (parsed === null) return invalid;
      if (parsed > now + VAULT_WRITE_MAX_FUTURE_SKEW_MS) return invalid;
      writtenAtMs = parsed;
    }
    const txRes: { status: number; body: unknown; eventId?: string; isNew?: boolean; shouldPush?: boolean } = await this.storage.transaction(async (txn) => {
      const rateKey = VWRATE_PREFIX + JSON.stringify([tenant, input.writerDeviceId]);
      const hits = ((await txn.get<number[]>(rateKey)) ?? []).filter((t) => t > now - LEASE_RATE_WINDOW_MS);
      if (hits.length >= VAULT_WRITE_AUDIT_MAX_PER_DEVICE_PER_MIN) {
        await txn.put(rateKey, hits);
        return { status: 429 as const, body: { status: "rate_limited", message: "too many vault-write audit reports" } };
      }
      await txn.put(rateKey, [...hits, now]);

      const vault = await txn.get<VaultBlobMeta>(VAULT_PREFIX + tenant);
      const currentRev = vault ? (typeof vault.rev === "number" && vault.rev > 0 ? vault.rev : 1) : 0;
      if (!vault || input.vaultRev > currentRev) return invalid;

      let requesterDeviceName = "";
      if (input.requesterDeviceId !== "") {
        let known = false;
        for (const [, device] of await txn.list<DeviceMeta>({ prefix: DEV_PREFIX })) {
          if (
            device.id === input.requesterDeviceId && (device.tenant || "default") === tenant &&
            (device.role ?? "approver") === "requester" && device.expiresAt > now
          ) {
            known = true;
            requesterDeviceName = device.name;
            break;
          }
        }
        if (!known) return invalid;
      } else if (input.requesterDeviceName !== "") {
        return invalid;
      }

      const requestKey = vaultWriteRequestKey(tenant, input.requestId);
      const previous = await txn.get<VaultWriteRequestRecord>(requestKey);
      if (previous && previous.expiresAt > now) {
        if (previous.item !== input.item || previous.field !== input.field || (previous.vaultItemId ?? "") !== input.vaultItemId || previous.vaultRev !== input.vaultRev) {
          return { status: 409 as const, body: { status: "conflict", message: "request_id already used for different vault-write metadata" } };
        }
        return { status: 200 as const, eventId: previous.eventId, isNew: false, shouldPush: false, body: { status: "ok", event_id: previous.eventId } };
      }
      if (previous) await txn.delete(requestKey);

      const eventId = randomHexId();
      await txn.put(VWE_PREFIX + eventId, {
        id: eventId, tenant, requestId: input.requestId,
        writerDeviceId: input.writerDeviceId, writerDeviceName: input.writerDeviceName,
        requesterDeviceId: input.requesterDeviceId, requesterDeviceName,
        item: input.item, field: input.field, action: "added", vaultItemId: input.vaultItemId, vaultRev: input.vaultRev,
        writtenAt: writtenAtMs, createdAt: now, expiresAt: now + VAULT_WRITE_EVENT_RETENTION_MS,
      } satisfies VaultWriteEventRecord);
      await txn.put(requestKey, {
        tenant, requestId: input.requestId, eventId,
        item: input.item, field: input.field, vaultItemId: input.vaultItemId, vaultRev: input.vaultRev,
        createdAt: now, expiresAt: now + VAULT_WRITE_REQUEST_ID_RETENTION_MS,
      } satisfies VaultWriteRequestRecord);
      await capTenantVaultWriteEvents(txn, tenant, now);
      await capTenantVaultWriteRequests(txn, tenant, now);
      const shouldPush = await consumeVaultWritePushQuota(txn, tenant, now);
      return { status: 200 as const, eventId, isNew: true, shouldPush, body: { status: "ok", event_id: eventId } };
    });
    if (txRes.status !== 200) return txRes;
    if (txRes.isNew && this.hooks.scheduleAlarm) await this.hooks.scheduleAlarm(now + VAULT_WRITE_EVENT_RETENTION_MS);
    const pushTokens = txRes.isNew && txRes.shouldPush ? await this.hooks.approverPushTokens(tenant) : [];
    return { status: 200, body: txRes.body, eventId: txRes.eventId, pushTokens, gateway: input.gateway };
  }

  async listVaultWriteEvents(tenant: string): Promise<{ events: VaultWriteEventView[] }> {
    const now = this.now();
    const live = [...(await this.storage.list<VaultWriteEventRecord>({ prefix: VWE_PREFIX })).values()]
      .filter((ev) => ev.tenant === tenant && ev.expiresAt > now)
      .sort((a, b) => b.createdAt - a.createdAt || a.id.localeCompare(b.id));
    return { events: live.slice(0, VAULT_WRITE_MAX_EVENTS_PER_TENANT).map(toVaultWriteEventView) };
  }

  async getVaultWriteEvent(tenant: string, id: string): Promise<VaultWriteEventView | null> {
    if (id === "" || id.includes("/")) return null;
    const ev = await this.storage.get<VaultWriteEventRecord>(VWE_PREFIX + id);
    return !ev || ev.tenant !== tenant || ev.expiresAt <= this.now() ? null : toVaultWriteEventView(ev);
  }

  async pruneExpired(now = this.now()): Promise<{
    nextDeadline: number | null;
    alerts: Array<{ tenant: string; eventId: string; gateway: string; pushTokens: string[] }>;
  }> {
    const cutoff = now - LEASE_RATE_WINDOW_MS;
    const pendingAlerts: Array<{ tenant: string; eventId: string; gateway: string }> = [];
    const nextDeadline = await this.storage.transaction(async (txn) => {
      let next: number | null = null;
      const track = (ts: number) => { if (next === null || ts < next) next = ts; };
      const del: string[] = [];
      for (const [key, rec] of await txn.list<LeaseRecord>({ prefix: LEASE_PREFIX })) {
        if (rec.expiresAt <= now) del.push(key); else track(rec.expiresAt);
      }
      for (const prefix of [LRATE_PREFIX, DWPUSH_PREFIX, VWRATE_PREFIX, VWPUSH_PREFIX]) {
        for (const [key, arr] of await txn.list<number[]>({ prefix })) {
          const filtered = arr.filter((t) => t > cutoff);
          if (filtered.length === 0) del.push(key);
          else { if (filtered.length !== arr.length) await txn.put(key, filtered); track(filtered[0] + LEASE_RATE_WINDOW_MS); }
        }
      }
      for (const [key, ev] of await txn.list<DiskWriteEventRecord>({ prefix: DWE_PREFIX })) {
        if (ev.expiresAt <= now) del.push(key); else track(ev.expiresAt);
      }
      for (const [key, ev] of await txn.list<VaultWriteEventRecord>({ prefix: VWE_PREFIX })) {
        if (ev.expiresAt <= now) del.push(key); else track(ev.expiresAt);
      }
      for (const [key, rec] of await txn.list<VaultWriteRequestRecord>({ prefix: VWR_PREFIX })) {
        if (rec.expiresAt <= now) del.push(key); else track(rec.expiresAt);
      }
      const touchedTenants = new Set<string>();
      for (const [key, ticket] of await txn.list<DiskWriteTicketRecord>({ prefix: DWT_PREFIX })) {
        if (!ticket.unconfirmedSent && ticket.unconfirmedAt <= now) {
          const eventId = randomHexId();
          await txn.put(DWE_PREFIX + eventId, {
            id: eventId, tenant: ticket.tenant, requestId: ticket.requestId, deviceId: ticket.deviceId,
            deviceName: ticket.deviceName, item: ticket.item, path: sanitizeDiskWritePath(ticket.target) || "(unknown)",
            envKey: "", status: "unconfirmed", approvedAt: ticket.approvedAt, createdAt: now,
            expiresAt: now + DISK_WRITE_EVENT_RETENTION_MS,
          } satisfies DiskWriteEventRecord);
          touchedTenants.add(ticket.tenant);
          track(now + DISK_WRITE_EVENT_RETENTION_MS);
          if (await consumeDiskWritePushQuota(txn, ticket.tenant, now)) {
            pendingAlerts.push({ tenant: ticket.tenant, eventId, gateway: ticket.gateway });
            track(now + LEASE_RATE_WINDOW_MS);
          }
          if (ticket.expiresAt <= now) del.push(key);
          else { ticket.unconfirmedSent = true; await txn.put(key, ticket); track(ticket.expiresAt); }
        } else if (ticket.expiresAt <= now) del.push(key);
        else track(ticket.unconfirmedSent ? ticket.expiresAt : ticket.unconfirmedAt);
      }
      if (del.length > 0) await txn.delete(del);
      for (const t of touchedTenants) await capTenantDiskWriteEvents(txn, t, now);
      return next;
    });
    const alerts: Array<{ tenant: string; eventId: string; gateway: string; pushTokens: string[] }> = [];
    for (const a of pendingAlerts) {
      const pushTokens = await this.hooks.approverPushTokens(a.tenant);
      if (pushTokens.length > 0) alerts.push({ ...a, pushTokens });
    }
    return { nextDeadline, alerts };
  }
}

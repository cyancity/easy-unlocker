import type { KVStorage } from "./joinCore";

// 对齐 Go broker/vault.go：/v1/vault 的 rev 乐观锁与 since_rev 增量检查。

/** vault 同步体比请求体大得多：整库密文 + wrap，上限 2MB（对齐 Go maxVaultBody）。 */
const MAX_VAULT_BODY = 2 * 1024 * 1024;
const MAX_INTAKE_KEY_BODY = 4 * 1024;
const VAULT_PREFIX = "vault:";
const INTAKE_PREFIX = "intake-key:";

/** 租户级 vault 同步载体：blob 是 vault.eu1 密文原文，wrap 是可选的密码包裹。
 * broker 只保管不解读。rev 每次写入加一；老记录没有 rev，按 1 算。 */
interface VaultBlob {
  blob: string;
  wrap?: string;
  rev?: number;
  updatedAt: number;
}

/** 租户级写入口公钥：只是公钥，不是秘密；写入权限仍限 approver。 */
interface IntakeKeyRecord {
  intakePub: string;
  updatedAt: number;
}

export type IntakeKeyResult = { found: false } | { found: true; intakePub: string; updatedAt: number };
export type IntakeKeyPutResult =
  | { outcome: "invalid" }
  | { outcome: "conflict" }
  | { outcome: "ok"; intakePub: string; updatedAt: number; action: "registered" | "replaced" | "unchanged" };

// RFC 7748 low-order points。joinCore.ts 也有一份；测试直接用 node 跑 TS，跨文件
// extensionless runtime import 解析不了，所以这里保持小型纯函数副本并靠 parity 测试对齐。
const INTAKE_LOW_ORDER_HEX = [
  "0000000000000000000000000000000000000000000000000000000000000000",
  "0100000000000000000000000000000000000000000000000000000000000000",
  "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
  "5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
  "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
  "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
  "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
];

function isLowOrderIntakeKey(raw: Uint8Array): boolean {
  const masked = new Uint8Array(raw);
  masked[31] &= 0x7f;
  for (const hex of INTAKE_LOW_ORDER_HEX) {
    let diff = 0;
    for (let i = 0; i < 32; i++) diff |= masked[i] ^ parseInt(hex.slice(i * 2, i * 2 + 2), 16);
    if (diff === 0) return true;
  }
  return false;
}

export function validateIntakePublicKey(value: unknown): value is string {
  if (typeof value !== "string" || !/^[A-Za-z0-9_-]{43}$/.test(value)) return false;
  const bin = atob(value.replace(/-/g, "+").replace(/_/g, "/") + "=");
  if (bin.length !== 32) return false;
  const raw = new Uint8Array(32);
  for (let i = 0; i < 32; i++) raw[i] = bin.charCodeAt(i);
  let binary = "";
  for (const b of raw) binary += String.fromCharCode(b);
  const canonical = btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  return canonical === value && !isLowOrderIntakeKey(raw);
}

export type VaultGetResult =
  | { found: false }
  | { found: true; blob: string; wrap: string; rev: number; updatedAt: number };

export type VaultPutResult =
  | { outcome: "ok"; rev: number; updatedAt: number }
  | { outcome: "conflict"; rev: number }
  | { outcome: "invalid" };

function revOf(record: VaultBlob | undefined): number {
  if (!record) return 0;
  return typeof record.rev === "number" && record.rev > 0 ? record.rev : 1;
}

function tenantKey(tenant: unknown): string {
  return VAULT_PREFIX + (String(tenant ?? "") || "default");
}

function intakeTenantKey(tenant: unknown): string {
  return INTAKE_PREFIX + (String(tenant ?? "") || "default");
}

export async function intakeKeyGet(storage: KVStorage, tenant: unknown): Promise<IntakeKeyResult> {
  const record = await storage.get<IntakeKeyRecord>(intakeTenantKey(tenant));
  if (!record || !validateIntakePublicKey(record.intakePub)) return { found: false };
  return { found: true, intakePub: record.intakePub, updatedAt: record.updatedAt };
}

export async function intakeKeyPut(storage: KVStorage, tenant: unknown, intakePub: unknown, replace: unknown): Promise<IntakeKeyPutResult> {
  if (!validateIntakePublicKey(intakePub) || (replace !== undefined && replace !== null && typeof replace !== "boolean")) {
    return { outcome: "invalid" };
  }
  const key = intakeTenantKey(tenant);
  return await storage.transaction(async (txn) => {
    const previous = await txn.get<IntakeKeyRecord>(key);
    if (previous && previous.intakePub !== intakePub && replace !== true) return { outcome: "conflict" as const };
    const action = !previous ? "registered" : previous.intakePub === intakePub ? "unchanged" : "replaced";
    const record = { intakePub, updatedAt: Date.now() } satisfies IntakeKeyRecord;
    await txn.put(key, record);
    return { outcome: "ok" as const, intakePub, updatedAt: record.updatedAt, action };
  });
}

export async function vaultGet(storage: KVStorage, tenant: unknown): Promise<VaultGetResult> {
  const record = await storage.get<VaultBlob>(tenantKey(tenant));
  if (!record) return { found: false };
  return { found: true, blob: record.blob, wrap: record.wrap ?? "", rev: revOf(record), updatedAt: record.updatedAt };
}

/** Durable Object 侧写入：expectedRev 为 null 是老客户端，照旧覆盖；否则必须等于当前 rev。 */
export async function vaultPut(
  storage: KVStorage,
  tenant: unknown,
  blob: unknown,
  wrap: unknown,
  expectedRev: unknown,
): Promise<VaultPutResult> {
  if (typeof blob !== "string" || blob === "") return { outcome: "invalid" };
  const expected = expectedRev === null || expectedRev === undefined ? null : expectedRev;
  if (expected !== null && !isRev(expected)) return { outcome: "invalid" };
  const key = tenantKey(tenant);
  return await storage.transaction(async (txn) => {
    const current = revOf(await txn.get<VaultBlob>(key));
    if (expected !== null && expected !== current) return { outcome: "conflict", rev: current };
    const next = current + 1;
    const updatedAt = Date.now();
    await txn.put(key, {
      blob,
      wrap: typeof wrap === "string" ? wrap : "",
      rev: next,
      updatedAt,
    } satisfies VaultBlob);
    return { outcome: "ok", rev: next, updatedAt };
  });
}

function isRev(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function jsonResp(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json; charset=utf-8" },
  });
}

/** 解析可选的 since_rev：null 表示没带，undefined 表示格式不对。 */
function parseSinceRev(raw: string | null): number | null | undefined {
  if (raw === null || raw === "") return null;
  if (!/^[0-9]{1,15}$/.test(raw)) return undefined;
  return Number(raw);
}

export interface VaultHttpDeps {
  requireApproverTenant: (request: Request) => Promise<string | null>;
  callDo: <T>(path: string, body: unknown) => Promise<T>;
  readJsonLimit: (request: Request, allowed: string[], maxBytes: number) => Promise<Record<string, unknown> | null>;
}

/** 租户级 vault 同步：approver 存取整库密文（+可选密码包裹），broker 只保管不解读。 */
export async function handleVault(request: Request, deps: VaultHttpDeps): Promise<Response> {
  const tenant = await deps.requireApproverTenant(request);
  if (tenant === null) {
    return jsonResp(401, { status: "unauthorized", message: "approver device required" });
  }
  if (request.method === "GET") {
    const sinceRev = parseSinceRev(new URL(request.url).searchParams.get("since_rev"));
    if (sinceRev === undefined) {
      return jsonResp(400, { status: "invalid_request", message: "since_rev must be a non-negative integer" });
    }
    const result = await deps.callDo<VaultGetResult>("/vault-get", { tenant });
    if (!result.found) {
      return jsonResp(404, { status: "failed", message: "no vault synced" });
    }
    if (sinceRev !== null && sinceRev === result.rev) {
      return new Response(null, { status: 304 });
    }
    return jsonResp(200, {
      blob: result.blob,
      wrap: result.wrap,
      rev: result.rev,
      updated_at: new Date(result.updatedAt).toISOString(),
    });
  }
  if (request.method === "POST") {
    const body = await deps.readJsonLimit(request, ["blob", "wrap", "expected_rev"], MAX_VAULT_BODY);
    if (body === null || typeof body.blob !== "string" || body.blob.trim() === "") {
      return jsonResp(400, { status: "invalid_request", message: "blob required" });
    }
    if (body.wrap !== undefined && typeof body.wrap !== "string") {
      return jsonResp(400, { status: "invalid_request", message: "wrap must be a string" });
    }
    const expectedRev = body.expected_rev ?? null;
    if (expectedRev !== null && !isRev(expectedRev)) {
      return jsonResp(400, { status: "invalid_request", message: "expected_rev must be a non-negative integer" });
    }
    const put = await deps.callDo<VaultPutResult>("/vault-put", {
      tenant,
      blob: body.blob,
      wrap: typeof body.wrap === "string" ? body.wrap : "",
      expectedRev,
    });
    if (put.outcome === "conflict") {
      return jsonResp(409, { status: "conflict", message: "vault changed since expected_rev", rev: put.rev });
    }
    if (put.outcome === "invalid") {
      return jsonResp(400, { status: "invalid_request", message: "blob required" });
    }
    return jsonResp(200, { status: "ok", rev: put.rev, updated_at: new Date(put.updatedAt).toISOString() });
  }
  return jsonResp(405, { status: "failed", message: "method not allowed" });
}

export interface VaultIntakeKeyHttpDeps {
  /** 任意同租户已配对设备（approver/requester）；GET 用。 */
  requireDevice: (request: Request) => Promise<{ tenant: string; role: string } | null>;
  callDo: <T>(path: string, body: unknown) => Promise<T>;
  readJsonLimit: (request: Request, allowed: string[], maxBytes: number) => Promise<Record<string, unknown> | null>;
}

/** 租户级写入口公钥：同租户 requester 可 GET 用于密封 put；只有 approver 可 PUT/POST 替换。 */
export async function handleVaultIntakeKey(request: Request, deps: VaultIntakeKeyHttpDeps): Promise<Response> {
  const device = await deps.requireDevice(request);
  if (device === null) {
    return jsonResp(401, { status: "unauthorized", message: "paired device required" });
  }
  if (request.method === "GET") {
    const result = await deps.callDo<IntakeKeyResult>("/intake-key-get", { tenant: device.tenant });
    if (!result.found) {
      return jsonResp(404, { status: "failed", message: "no intake key registered" });
    }
    return jsonResp(200, { intake_pub: result.intakePub, updated_at: new Date(result.updatedAt).toISOString() });
  }
  if (request.method !== "PUT" && request.method !== "POST") {
    return jsonResp(405, { status: "failed", message: "method not allowed" });
  }
  if (device.role !== "approver") {
    return jsonResp(401, { status: "unauthorized", message: "approver device required" });
  }
  const body = await deps.readJsonLimit(request, ["intake_pub", "replace"], MAX_INTAKE_KEY_BODY);
  if (body === null || !validateIntakePublicKey(body.intake_pub)) {
    return jsonResp(400, { status: "invalid_request", message: "invalid intake_pub" });
  }
  if (body.replace !== undefined && typeof body.replace !== "boolean") {
    return jsonResp(400, { status: "invalid_request", message: "replace must be a boolean" });
  }
  const put = await deps.callDo<IntakeKeyPutResult>("/intake-key-put", {
    tenant: device.tenant,
    intakePub: body.intake_pub,
    replace: body.replace === true,
  });
  if (put.outcome === "conflict") {
    return jsonResp(409, { status: "conflict", message: "intake key replacement requires replace=true" });
  }
  if (put.outcome !== "ok") {
    return jsonResp(400, { status: "invalid_request", message: "invalid intake_pub" });
  }
  if (put.action !== "unchanged") {
    console.log(JSON.stringify({ event: put.action === "replaced" ? "vault_intake_key_replaced" : "vault_intake_key_registered", tenant: device.tenant, result: "ok" }));
  }
  return jsonResp(200, { intake_pub: put.intakePub, updated_at: new Date(put.updatedAt).toISOString() });
}

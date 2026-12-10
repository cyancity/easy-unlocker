import type { KVStorage } from "./joinCore";

// 对齐 Go broker/vault.go：/v1/vault 的 rev 乐观锁与 since_rev 增量检查。

/** vault 同步体比请求体大得多：整库密文 + wrap，上限 2MB（对齐 Go maxVaultBody）。 */
const MAX_VAULT_BODY = 2 * 1024 * 1024;
const VAULT_PREFIX = "vault:";

/** 租户级 vault 同步载体：blob 是 vault.eu1 密文原文，wrap 是可选的密码包裹。
 * broker 只保管不解读。rev 每次写入加一；老记录没有 rev，按 1 算。 */
interface VaultBlob {
  blob: string;
  wrap?: string;
  rev?: number;
  updatedAt: number;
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

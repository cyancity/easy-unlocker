const MAX_BODY = 64 * 1024;
const utf8Encoder = new TextEncoder();

export interface DeviceAuth {
  id: string;
  name: string;
  tenant: string;
}

export type RequesterAuth = DeviceAuth;

export interface LeaseHttpDeps {
  requireApproverTenant: (request: Request) => Promise<string | null>;
  requireApproverDevice: (request: Request) => Promise<DeviceAuth | null>;
  requireRequesterDevice: (request: Request) => Promise<RequesterAuth | null>;
  callDo: <T>(path: string, body: unknown) => Promise<T>;
  sendDiskWritePush: (pushToken: string, gateway: string, eventId: string) => Promise<void>;
  sendVaultWritePush: (pushToken: string, gateway: string, eventId: string) => Promise<void>;
  validateVaultWriteAudit: (body: unknown) => string;
  audit?: (event: string, fields: Record<string, unknown>) => void;
}

function jsonResp(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json; charset=utf-8" },
  });
}

function methodNotAllowed(): Response {
  return jsonResp(405, { status: "failed", message: "method not allowed" });
}

function optStr(v: unknown): { ok: boolean; value: string } {
  if (v === undefined || v === null) return { ok: true, value: "" };
  return typeof v === "string" ? { ok: true, value: v } : { ok: false, value: "" };
}

function skipJsonWhitespace(text: string, i: number): number {
  while (i < text.length && /\s/.test(text[i])) i++;
  return i;
}

function scanJsonStringEnd(text: string, start: number): number {
  for (let i = start + 1; i < text.length; i++) {
    if (text[i] === "\\") i++;
    else if (text[i] === '"') return i + 1;
  }
  return -1;
}

function scanJsonValueEnd(text: string, start: number): number {
  if (text[start] === '"') return scanJsonStringEnd(text, start);
  if (text[start] === "{" || text[start] === "[") {
    let depth = 0;
    for (let i = start; i < text.length; i++) {
      if (text[i] === '"') {
        i = scanJsonStringEnd(text, i) - 1;
        continue;
      }
      if (text[i] === "{" || text[i] === "[") depth++;
      if (text[i] === "}" || text[i] === "]") {
        depth--;
        if (depth === 0) return i + 1;
      }
    }
    return -1;
  }
  let end = start;
  while (end < text.length && text[end] !== "," && text[end] !== "}") end++;
  return end;
}

/** 返回顶层某个数字键的所有原始 JSON 词素；用于区分 1、1.0 与 1e2（JSON.parse 会抹掉这个差异）。 */
function topLevelNumberLexemes(text: string, wantedKey: string): string[] {
  const out: string[] = [];
  let i = skipJsonWhitespace(text, 0);
  if (text[i] !== "{") return out;
  i++;
  while (i < text.length) {
    i = skipJsonWhitespace(text, i);
    if (text[i] === "}") return out;
    if (text[i] !== '"') return [];
    const keyEnd = scanJsonStringEnd(text, i);
    if (keyEnd < 0) return [];
    let key = "";
    try { key = JSON.parse(text.slice(i, keyEnd)); } catch { return []; }
    i = skipJsonWhitespace(text, keyEnd);
    if (text[i] !== ":") return [];
    i = skipJsonWhitespace(text, i + 1);
    const valueEnd = scanJsonValueEnd(text, i);
    if (valueEnd < 0) return [];
    if (key === wantedKey) out.push(text.slice(i, valueEnd).trim());
    i = skipJsonWhitespace(text, valueEnd);
    if (text[i] === ",") { i++; continue; }
    if (text[i] === "}") return out;
    return [];
  }
  return [];
}

async function readStrictJson(request: Request, allowed: string[], allowEmpty = false, strictIntegerKeys: string[] = []): Promise<Record<string, unknown> | null> {
  const text = await request.text();
  if (utf8Encoder.encode(text).length > MAX_BODY) return null;
  if (allowEmpty && text.trim() === "") return {};
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return null;
  }
  if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) return null;
  const allow = new Set(allowed);
  for (const key of Object.keys(parsed as Record<string, unknown>)) {
    if (!allow.has(key)) return null;
  }
  for (const key of strictIntegerKeys) {
    const lexemes = topLevelNumberLexemes(text, key);
    // JSON.parse/encoding/json 都以后出现的重复键为准；这里同样检查最后一个词素，避免单键策略分叉。
    if (lexemes.length === 0 || !/^-?(?:0|[1-9]\d*)$/.test(lexemes[lexemes.length - 1])) return null;
  }
  return parsed as Record<string, unknown>;
}

/** 处理 /v1/leases*、/v1/audit/disk-write 与 /v1/device/disk-write-events* 路由；不匹配返回 null。 */
export async function routeLeaseRequest(request: Request, path: string, deps: LeaseHttpDeps): Promise<Response | null> {
  const emitAudit = (event: string, fields: Record<string, unknown>) => {
    if (deps.audit) deps.audit(event, fields);
    else console.log(JSON.stringify({ event, ...fields }));
  };

  if (path === "/v1/leases") {
    if (request.method !== "GET") return methodNotAllowed();
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    const deviceId = new URL(request.url).searchParams.get("device_id")?.trim() ?? "";
    return jsonResp(200, await deps.callDo("/leases-list", { tenant, deviceId }));
  }

  if (path === "/v1/leases/revoke") {
    if (request.method !== "POST") return methodNotAllowed();
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    const body = await readStrictJson(request, ["id", "device_id", "vault_item_id", "all"]);
    if (body === null) return jsonResp(400, { status: "invalid_request", message: "invalid revoke body" });
    const id = optStr(body.id);
    const deviceId = optStr(body.device_id);
    const vaultItemId = optStr(body.vault_item_id);
    const idVal = id.value.trim();
    const deviceVal = deviceId.value.trim();
    const vaultItemVal = vaultItemId.value.trim();
    const allOk = body.all === undefined || body.all === null || typeof body.all === "boolean";
    const all = body.all === true;
    if (!id.ok || !deviceId.ok || !vaultItemId.ok || !allOk || (!all && !idVal && !deviceVal && !vaultItemVal)) {
      return jsonResp(400, { status: "invalid_request", message: "invalid revoke selector" });
    }
    const res = await deps.callDo<{ status: string; revoked: number }>("/leases-revoke", {
      tenant,
      id: idVal,
      deviceId: deviceVal,
      vaultItemId: vaultItemVal,
      all,
    });
    emitAudit("leases_revoked", { tenant, revoked: res.revoked, all });
    return jsonResp(200, res);
  }

  if (path.startsWith("/v1/leases/")) {
    const rest = path.slice("/v1/leases/".length);
    const parts = rest.split("/");
    if (parts.length === 2 && (parts[1] === "unlock" || parts[1] === "self-revoke")) {
      if (request.method !== "POST") return methodNotAllowed();
      const requester = await deps.requireRequesterDevice(request);
      if (requester === null) return jsonResp(401, { status: "unauthorized", message: "requester device required" });
      const id = parts[0];
      if (parts[1] === "self-revoke") {
        const body = await readStrictJson(request, [], true);
        if (body === null) return jsonResp(400, { status: "invalid_request", message: "invalid body" });
        const res = await deps.callDo<{ status: string; revoked: number }>("/lease-self-revoke", {
          tenant: requester.tenant,
          deviceId: requester.id,
          id,
        });
        emitAudit("lease_self_revoked", { tenant: requester.tenant, device_id: requester.id, lease_id: id, revoked: res.revoked });
        return jsonResp(200, res);
      }
      const body = await readStrictJson(request, ["item", "field", "delivery", "purpose"]);
      if (body === null) return jsonResp(400, { status: "invalid_request", message: "invalid unlock body" });
      const item = optStr(body.item);
      const field = optStr(body.field);
      const delivery = optStr(body.delivery);
      const purpose = optStr(body.purpose);
      if (!item.ok || !field.ok || !delivery.ok || !purpose.ok) {
        return jsonResp(400, { status: "invalid_request", message: "invalid unlock body" });
      }
      const res = await deps.callDo<{ status: number; body: unknown; useCount?: number }>("/lease-unlock", {
        id,
        tenant: requester.tenant,
        deviceId: requester.id,
        item: item.value,
        field: field.value,
        delivery: delivery.value,
        purpose: purpose.value,
      });
      if (res.status === 200) {
        emitAudit("lease_unlocked", { tenant: requester.tenant, device_id: requester.id, lease_id: id, use_count: res.useCount ?? 0 });
      }
      return jsonResp(res.status, res.body);
    }
    return jsonResp(404, { status: "failed", message: "not found" });
  }

  if (path === "/v1/audit/disk-write") {
    if (request.method !== "POST") return methodNotAllowed();
    const requester = await deps.requireRequesterDevice(request);
    if (requester === null) return jsonResp(401, { status: "unauthorized", message: "requester device required" });
    const body = await readStrictJson(request, ["request_id", "path", "env_key", "written_at"]);
    if (body === null) return jsonResp(400, { status: "invalid_request", message: "invalid disk-write audit body" });
    const requestId = optStr(body.request_id);
    const targetPath = optStr(body.path);
    const envKey = optStr(body.env_key);
    const writtenAt = optStr(body.written_at);
    if (!requestId.ok || !targetPath.ok || !envKey.ok || !writtenAt.ok) {
      return jsonResp(400, { status: "invalid_request", message: "invalid disk-write audit body" });
    }
    const gateway = new URL(request.url).origin;
    const res = await deps.callDo<{ status: number; body: unknown; eventId?: string; pushTokens?: string[]; gateway?: string }>(
      "/disk-write-audit",
      {
        tenant: requester.tenant,
        deviceId: requester.id,
        requestId: requestId.value,
        path: targetPath.value,
        envKey: envKey.value,
        writtenAt: writtenAt.value,
        gateway,
      },
    );
    if (res.status === 200 && res.eventId) {
      emitAudit("disk_write_recorded", { tenant: requester.tenant, device_id: requester.id, event_id: res.eventId });
      for (const pushToken of res.pushTokens ?? []) {
        await deps.sendDiskWritePush(pushToken, res.gateway || gateway, res.eventId).catch(() => {});
      }
    }
    return jsonResp(res.status, res.body);
  }

  if (path === "/v1/audit/vault-write") {
    if (request.method !== "POST") return methodNotAllowed();
    const writer = await deps.requireApproverDevice(request);
    if (writer === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    const body = await readStrictJson(request, [
      "request_id", "item", "field", "action", "vault_item_id", "vault_rev",
      "requester_device_id", "requester_device_name", "written_at",
    ], false, ["vault_rev"]);
    if (body === null) return jsonResp(400, { status: "invalid_request", message: "invalid vault-write audit body" });
    if (deps.validateVaultWriteAudit(body) !== "") {
      return jsonResp(400, { status: "invalid_request", message: "invalid vault-write audit body" });
    }
    const gateway = new URL(request.url).origin;
    const res = await deps.callDo<{ status: number; body: unknown; eventId?: string; pushTokens?: string[]; gateway?: string }>(
      "/vault-write-audit",
      {
        tenant: writer.tenant,
        writerDeviceId: writer.id,
        writerDeviceName: writer.name,
        requestId: String(body.request_id ?? ""),
        item: String(body.item ?? ""),
        field: String(body.field ?? ""),
        action: String(body.action ?? ""),
        vaultItemId: String(body.vault_item_id ?? ""),
        vaultRev: body.vault_rev,
        requesterDeviceId: String(body.requester_device_id ?? ""),
        requesterDeviceName: String(body.requester_device_name ?? ""),
        writtenAt: String(body.written_at ?? ""),
        gateway,
      },
    );
    if (res.status === 200 && res.eventId) {
      emitAudit("vault_write_recorded", { tenant: writer.tenant, device_id: writer.id, event_id: res.eventId });
      for (const pushToken of res.pushTokens ?? []) {
        await deps.sendVaultWritePush(pushToken, res.gateway || gateway, res.eventId).catch(() => {});
      }
    }
    return jsonResp(res.status, res.body);
  }

  if (path === "/v1/device/vault-write-events") {
    if (request.method !== "GET") return methodNotAllowed();
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    return jsonResp(200, await deps.callDo("/vault-write-events-list", { tenant }));
  }

  if (path.startsWith("/v1/device/vault-write-events/")) {
    if (request.method !== "GET") return methodNotAllowed();
    const id = path.slice("/v1/device/vault-write-events/".length);
    if (id === "" || id.includes("/")) return jsonResp(404, { status: "failed", message: "vault-write event not found" });
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    const res = await deps.callDo<{ found: boolean; event?: unknown }>("/vault-write-event-get", { tenant, id });
    if (!res.found) return jsonResp(404, { status: "failed", message: "vault-write event not found" });
    return jsonResp(200, res.event);
  }

  if (path === "/v1/device/disk-write-events") {
    if (request.method !== "GET") return methodNotAllowed();
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    return jsonResp(200, await deps.callDo("/disk-write-events-list", { tenant }));
  }

  if (path.startsWith("/v1/device/disk-write-events/")) {
    if (request.method !== "GET") return methodNotAllowed();
    const id = path.slice("/v1/device/disk-write-events/".length);
    if (id === "" || id.includes("/")) return jsonResp(404, { status: "failed", message: "disk-write event not found" });
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    const res = await deps.callDo<{ found: boolean; event?: unknown }>("/disk-write-event-get", { tenant, id });
    if (!res.found) return jsonResp(404, { status: "failed", message: "disk-write event not found" });
    return jsonResp(200, res.event);
  }

  return null;
}

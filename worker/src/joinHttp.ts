const MAX_BODY = 64 * 1024;
const JOIN_SESSION_RE = /^[A-Za-z0-9_-]{16,128}$/;

export interface JoinHttpDeps {
  requireApproverTenant: (request: Request) => Promise<string | null>;
  callDo: <T>(path: string, body: unknown) => Promise<T>;
  sendJoinPush: (pushToken: string, gateway: string, joinRequestId: string) => Promise<void>;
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

function optStrictStr(value: unknown): { ok: boolean; value: string } {
  if (value === undefined || value === null) return { ok: true, value: "" };
  if (typeof value === "string") return { ok: true, value };
  return { ok: false, value: "" };
}

async function readStrictJson(request: Request, allowed: string[]): Promise<Record<string, unknown> | null> {
  const text = await request.text();
  if (text.length > MAX_BODY) return null;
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
  return parsed as Record<string, unknown>;
}

/** Handles all /v1/device/join-* and /v1/pair/join* HTTP routes; returns null if path does not match. */
export async function routeJoinRequest(request: Request, path: string, deps: JoinHttpDeps): Promise<Response | null> {
  const emitAudit = (event: string, fields: Record<string, unknown>) => {
    if (deps.audit) deps.audit(event, fields);
    else console.log(JSON.stringify({ event, ...fields }));
  };

  if (path === "/v1/device/join-link") {
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) {
      return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    }
    if (request.method === "POST") {
      const text = await request.text();
      let rotate = false;
      if (text.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "") !== "") {
        if (text.length > MAX_BODY) return jsonResp(400, { status: "invalid_request", message: "invalid body" });
        let parsed: unknown;
        try {
          parsed = JSON.parse(text);
        } catch {
          return jsonResp(400, { status: "invalid_request", message: "invalid body" });
        }
        if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
          return jsonResp(400, { status: "invalid_request", message: "invalid body" });
        }
        const obj = parsed as Record<string, unknown>;
        for (const k of Object.keys(obj)) {
          if (k !== "rotate") return jsonResp(400, { status: "invalid_request", message: "invalid body" });
        }
        if (obj.rotate !== undefined && obj.rotate !== null) {
          if (typeof obj.rotate !== "boolean") {
            return jsonResp(400, { status: "invalid_request", message: "rotate must be boolean" });
          }
          rotate = obj.rotate;
        }
      }
      const res = await deps.callDo<{ status: number; rotated?: boolean; body: unknown }>("/join-link-create", {
        tenant,
        rotate,
      });
      if (res.status === 200) {
        emitAudit(res.rotated ? "join_link_rotated" : "join_link_created", { tenant });
      }
      return jsonResp(res.status, res.body);
    }
    if (request.method === "DELETE") {
      const res = await deps.callDo<{ removed: number }>("/join-link-delete", { tenant });
      if (res.removed > 0) emitAudit("join_link_deleted", { tenant });
      return jsonResp(200, { status: "ok", removed: res.removed });
    }
    return methodNotAllowed();
  }

  if (path === "/v1/pair/join") {
    if (request.method !== "POST") return methodNotAllowed();
    const body = await readStrictJson(request, ["join_id", "session", "pub", "name"]);
    if (body === null) {
      return jsonResp(400, { status: "invalid_request", message: "invalid join body" });
    }
    const joinIdF = optStrictStr(body.join_id);
    const sessionF = optStrictStr(body.session);
    const pubF = optStrictStr(body.pub);
    const nameF = optStrictStr(body.name);
    if (!joinIdF.ok || !sessionF.ok || !pubF.ok || !nameF.ok) {
      return jsonResp(400, { status: "invalid_request", message: "invalid join body" });
    }
    // Trust only Cloudflare's CF-Connecting-IP; never fall back to attacker-controlled X-Forwarded-For.
    const remoteIp = request.headers.get("cf-connecting-ip")?.trim() || "unknown";
    const res = await deps.callDo<{
      status: number;
      body: unknown;
      tenant?: string;
      rateReason?: string;
      joinRequestId?: string;
      pushTokens?: string[];
    }>("/join-submit", {
      joinId: joinIdF.value,
      session: sessionF.value,
      pub: pubF.value,
      name: nameF.value,
      remoteIp,
    });
    if (res.status === 429) {
      emitAudit("join_rate_limited", { tenant: res.tenant ?? "", reason: `${res.rateReason ?? "ip"}:${remoteIp}` });
    }
    if (res.status === 200 && res.joinRequestId) {
      emitAudit("join_request_created", {
        request_id: res.joinRequestId,
        tenant: res.tenant ?? "",
        remote_ip: remoteIp,
      });
      if (Array.isArray(res.pushTokens)) {
        const gateway = new URL(request.url).origin;
        for (const pushToken of res.pushTokens) {
          await deps.sendJoinPush(pushToken, gateway, res.joinRequestId).catch(() => {});
        }
      }
    }
    return jsonResp(res.status, res.body);
  }

  if (path.startsWith("/v1/pair/join/")) {
    if (request.method !== "GET") return methodNotAllowed();
    const session = path.slice("/v1/pair/join/".length);
    if (!JOIN_SESSION_RE.test(session)) {
      return jsonResp(404, { status: "expired" });
    }
    const res = await deps.callDo<{ status: string; envelope?: string }>("/join-poll", { session });
    return jsonResp(200, res);
  }

  if (path === "/v1/device/join-requests") {
    if (request.method !== "GET") return methodNotAllowed();
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) {
      return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    }
    return jsonResp(200, await deps.callDo("/join-list", { tenant }));
  }

  if (path.startsWith("/v1/device/join-requests/")) {
    if (request.method !== "POST") return methodNotAllowed();
    const id = path.slice("/v1/device/join-requests/".length);
    if (id === "" || id.includes("/")) {
      return jsonResp(404, { status: "failed", message: "join request not found" });
    }
    const tenant = await deps.requireApproverTenant(request);
    if (tenant === null) {
      return jsonResp(401, { status: "unauthorized", message: "approver device required" });
    }
    const body = await readStrictJson(request, ["decision", "pub"]);
    const pubF = body ? optStrictStr(body.pub) : { ok: false, value: "" };
    if (body === null || !pubF.ok || (body.decision !== "approve" && body.decision !== "deny")) {
      return jsonResp(400, { status: "invalid_request", message: "invalid join decision" });
    }
    const res = await deps.callDo<{ status: number; body: unknown }>("/join-decide", {
      tenant,
      id,
      decision: body.decision,
      pub: pubF.value,
    });
    if (res.status === 200) {
      emitAudit(body.decision === "approve" ? "join_request_approved" : "join_request_denied", {
        request_id: id,
        tenant,
        decision: body.decision,
      });
    }
    return jsonResp(res.status, res.body);
  }

  return null;
}

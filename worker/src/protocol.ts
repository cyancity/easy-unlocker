export interface BundleItem {
  env: string;
  item: string;
  field?: string;
}

export const RESERVED_LIST_ITEM = "#items";
export const RESERVED_BUNDLE_ITEM = "#bundle";
export const MAX_BUNDLE_ITEMS = 16;
export const MAX_LEASE_TTL_SECONDS = 28800;
export const MAX_ENV_NAME_LEN = 128;

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
const SPACE_OR_FORMAT_EDGE_RE = /^[\s\p{Cf}\p{Cc}\u0085\uFEFF]+|[\s\p{Cf}\p{Cc}\u0085\uFEFF]+$/gu;
const ALLOWED_REQUEST_KEY_SET = new Set([
  "item",
  "mode",
  "purpose",
  "ttl",
  "target",
  "requester",
  "delivery",
  "field",
  "public_key",
  "ssh_user",
  "cert_ttl",
  "seal_public_key",
  "request_key",
  "items",
  "lease_ttl",
]);
const utf8Encoder = new TextEncoder();

function utf8Bytes(s: string): number {
  return utf8Encoder.encode(s).length;
}

export function trimSpaceOrFormat(s: string): string {
  return s.replace(SPACE_OR_FORMAT_EDGE_RE, "");
}

export function isReservedItemName(name: string): boolean {
  const lower = trimSpaceOrFormat(name).toLowerCase();
  return lower === RESERVED_LIST_ITEM || lower === RESERVED_BUNDLE_ITEM;
}

export function isBundleItemName(name: string): boolean {
  return trimSpaceOrFormat(name).toLowerCase() === RESERVED_BUNDLE_ITEM;
}

export function validateEnvName(name: string): string {
  if (name === "" || utf8Bytes(name) > MAX_ENV_NAME_LEN || !ENV_NAME_RE.test(name)) {
    return "invalid env name";
  }
  return "";
}

function optStr(value: unknown): { ok: boolean; value: string } {
  if (value === undefined || value === null) return { ok: true, value: "" };
  if (typeof value === "string") return { ok: true, value };
  return { ok: false, value: "" };
}

function optInt(value: unknown): { ok: boolean; value: number } {
  if (value === undefined || value === null) return { ok: true, value: 0 };
  if (typeof value === "number" && Number.isInteger(value)) return { ok: true, value };
  return { ok: false, value: 0 };
}

/** 对齐 Go internal/protocol/protocol.go + bundle.go + strict_json.go 的 Request 解码与校验 */
export function validateRequest(body: unknown, maxTTL: number): string {
  if (body === null || typeof body !== "object" || Array.isArray(body)) {
    return "request body must be an object";
  }
  const obj = body as Record<string, unknown>;
  for (const key of Object.keys(obj)) {
    if (!ALLOWED_REQUEST_KEY_SET.has(key)) return "unknown request field";
  }
  const itemF = optStr(obj.item);
  if (!itemF.ok) return "item must be a string";
  const rawItem = itemF.value;
  if (trimSpaceOrFormat(rawItem) === "") return "item is required";
  if (utf8Bytes(rawItem) > 256) return "item is too long";
  if (isReservedItemName(rawItem) && rawItem !== RESERVED_LIST_ITEM && rawItem !== RESERVED_BUNDLE_ITEM) {
    return "reserved item name must match exact canonical form";
  }

  const modeF = optStr(obj.mode);
  if (!modeF.ok || (modeF.value !== "sign" && modeF.value !== "write")) return "mode is invalid";

  const purposeF = optStr(obj.purpose);
  if (!purposeF.ok) return "purpose must be a string";
  if (trimSpaceOrFormat(purposeF.value) === "") return "purpose is required";
  if (utf8Bytes(purposeF.value) > 4096) return "purpose is too long";

  if (typeof obj.ttl !== "number" || !Number.isInteger(obj.ttl) || obj.ttl < 1) {
    return "ttl must be positive";
  }
  if (maxTTL > 0 && obj.ttl > maxTTL) return "ttl is too large";

  const targetF = optStr(obj.target);
  if (!targetF.ok || utf8Bytes(targetF.value) > 4096) return "target is invalid";

  const deliveryF = optStr(obj.delivery);
  if (!deliveryF.ok) return "delivery must be a string";
  if (deliveryF.value !== "" && deliveryF.value !== "file" && deliveryF.value !== "ephemeral") {
    return "delivery is invalid";
  }

  const fieldF = optStr(obj.field);
  if (!fieldF.ok) return "field must be a string";
  if (fieldF.value !== "" && fieldF.value !== "password" && fieldF.value !== "note") {
    return "field is invalid";
  }

  const requesterF = optStr(obj.requester);
  if (!requesterF.ok || utf8Bytes(requesterF.value) > 512) return "requester is invalid";

  const pubKeyF = optStr(obj.public_key);
  if (!pubKeyF.ok || utf8Bytes(pubKeyF.value) > 8192) return "public_key is invalid";

  const sshUserF = optStr(obj.ssh_user);
  if (!sshUserF.ok || utf8Bytes(sshUserF.value) > 256) return "ssh_user is invalid";

  const sealPubF = optStr(obj.seal_public_key);
  if (!sealPubF.ok || utf8Bytes(sealPubF.value) > 128) return "seal_public_key is invalid";

  const reqKeyF = optStr(obj.request_key);
  if (!reqKeyF.ok || utf8Bytes(reqKeyF.value) > 128) return "request_key is invalid";

  const certTtlF = optInt(obj.cert_ttl);
  if (!certTtlF.ok || certTtlF.value < 0 || certTtlF.value > 86400) {
    return "cert_ttl is invalid";
  }

  const leaseTtlF = optInt(obj.lease_ttl);
  if (!leaseTtlF.ok || leaseTtlF.value < 0 || leaseTtlF.value > MAX_LEASE_TTL_SECONDS) {
    return "lease_ttl is invalid";
  }
  if (modeF.value === "sign" && leaseTtlF.value > 0) {
    return "lease_ttl is not allowed for sign mode";
  }

  const isBundle = rawItem === RESERVED_BUNDLE_ITEM;
  if (obj.items !== undefined && obj.items !== null && !Array.isArray(obj.items)) {
    return "items must be an array";
  }
  const items = Array.isArray(obj.items) ? obj.items : [];
  const hasItems = items.length > 0;
  if (isBundle && !hasItems) return "items is required when item is #bundle";
  if (!isBundle && hasItems) return "items is only allowed when item is #bundle";

  if (isBundle) {
    if (modeF.value !== "write") return "#bundle requires mode=write";
    if (sealPubF.value.trim() === "") return "seal_public_key is required for #bundle";
    if (deliveryF.value !== "ephemeral") return "delivery must be ephemeral for #bundle";
    if (items.length > MAX_BUNDLE_ITEMS) return "items exceeds limit";
    const seen = new Set<string>();
    for (const raw of items) {
      if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return "invalid bundle item";
      const child = raw as Record<string, unknown>;
      for (const k of Object.keys(child)) {
        if (k !== "env" && k !== "item" && k !== "field") return "unknown bundle item field";
      }
      const envF = optStr(child.env);
      if (!envF.ok || validateEnvName(envF.value) !== "") return "invalid bundle env";
      if (seen.has(envF.value)) return "duplicate bundle env";
      seen.add(envF.value);
      const childItemF = optStr(child.item);
      if (
        !childItemF.ok ||
        trimSpaceOrFormat(childItemF.value) === "" ||
        utf8Bytes(childItemF.value) > 256 ||
        isReservedItemName(childItemF.value)
      ) {
        return "invalid bundle item name";
      }
      const childFieldF = optStr(child.field);
      if (!childFieldF.ok || (childFieldF.value !== "" && childFieldF.value !== "password" && childFieldF.value !== "note")) {
        return "invalid bundle item field";
      }
    }
  }

  if (modeF.value === "sign") {
    if (pubKeyF.value.trim() === "") return "public_key is required for sign";
    if (sealPubF.value.trim() === "") return "seal_public_key is required for sign";
  }
  return "";
}

export function normalizeBundleItems(raw: unknown): BundleItem[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  return raw.map((entry) => {
    const obj = entry as Record<string, unknown>;
    const item: BundleItem = {
      env: typeof obj.env === "string" ? obj.env : "",
      item: typeof obj.item === "string" ? obj.item : "",
    };
    const field = typeof obj.field === "string" ? obj.field : "";
    if (field !== "") item.field = field;
    return item;
  });
}

/** 批量请求禁用通知栏直达批准（必须打开 App 看清单后生物识别）。 */
export function allowsDirectSigApproval(item: string, decision: string): boolean {
  if (decision === "approve" && isBundleItemName(item)) return false;
  return true;
}

export interface PendingViewInput {
  id: string;
  item: string;
  mode: string;
  purpose: string;
  ttl: number;
  target: string;
  requester: string;
  delivery: string;
  field: string;
  receivedAt: number;
  expiresAt: number;
  sealPublicKey: string;
  publicKey: string;
  sshUser: string;
  certTTL: number;
  items?: BundleItem[];
  leaseTTL?: number;
  deviceId: string;
  deviceName: string;
}

export function buildPendingView(record: PendingViewInput) {
  return {
    request_id: record.id,
    item: record.item,
    mode: record.mode,
    purpose: record.purpose,
    ttl: record.ttl,
    target: record.target || undefined,
    requester: record.requester || undefined,
    delivery: record.delivery || undefined,
    field: record.field || undefined,
    received_at: new Date(record.receivedAt).toISOString(),
    expires_at: new Date(record.expiresAt).toISOString(),
    state: "waiting",
    seal_public_key: record.sealPublicKey || undefined,
    public_key: record.publicKey || undefined,
    ssh_user: record.sshUser || undefined,
    cert_ttl: record.certTTL || undefined,
    items: record.items && record.items.length > 0 ? record.items : undefined,
    lease_ttl: record.leaseTTL || undefined,
    device_id: record.deviceId || undefined,
    device_name: record.deviceName || undefined,
  };
}

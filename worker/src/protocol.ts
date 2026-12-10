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

export function isReservedItemName(name: string): boolean {
  const trimmed = name.trim();
  return trimmed === RESERVED_LIST_ITEM || trimmed === RESERVED_BUNDLE_ITEM;
}

export function validateEnvName(name: string): string {
  if (name === "" || name.length > MAX_ENV_NAME_LEN || !ENV_NAME_RE.test(name)) {
    return "invalid env name";
  }
  return "";
}

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** 对齐 Go internal/protocol/protocol.go + bundle.go 的 Request.Validate */
export function validateRequest(body: Record<string, unknown>, maxTTL: number): string {
  const item = str(body.item).trim();
  if (item === "") return "item is required";
  if (item.length > 256) return "item is too long";
  if (body.mode !== "sign" && body.mode !== "write") return "mode is invalid";
  if (str(body.purpose).trim() === "") return "purpose is required";
  if (str(body.purpose).length > 4096) return "purpose is too long";
  if (typeof body.ttl !== "number" || !Number.isInteger(body.ttl) || body.ttl < 1) {
    return "ttl must be positive";
  }
  if (maxTTL > 0 && body.ttl > maxTTL) return "ttl is too large";
  if (str(body.target).length > 4096) return "target is too long";
  if (str(body.delivery) !== "" && str(body.delivery) !== "file" && str(body.delivery) !== "ephemeral") {
    return "delivery is invalid";
  }
  if (str(body.field) !== "" && str(body.field) !== "password" && str(body.field) !== "note") {
    return "field is invalid";
  }
  if (str(body.requester).length > 512) return "requester is too long";
  if (str(body.public_key).length > 8192) return "public_key is too long";
  if (str(body.ssh_user).length > 256) return "ssh_user is too long";
  if (str(body.seal_public_key).length > 128) return "seal_public_key is too long";
  if (str(body.request_key).length > 128) return "request_key is too long";
  if (
    body.cert_ttl !== undefined &&
    (typeof body.cert_ttl !== "number" || !Number.isInteger(body.cert_ttl) || body.cert_ttl < 0 || body.cert_ttl > 86400)
  ) {
    return "cert_ttl is invalid";
  }
  if (
    body.lease_ttl !== undefined &&
    (typeof body.lease_ttl !== "number" ||
      !Number.isInteger(body.lease_ttl) ||
      body.lease_ttl < 0 ||
      body.lease_ttl > MAX_LEASE_TTL_SECONDS)
  ) {
    return "lease_ttl is invalid";
  }
  const leaseTTL = typeof body.lease_ttl === "number" ? body.lease_ttl : 0;
  if (body.mode === "sign" && leaseTTL > 0) {
    return "lease_ttl is not allowed for sign mode";
  }

  const isBundle = item === RESERVED_BUNDLE_ITEM;
  if (body.items !== undefined && !Array.isArray(body.items)) {
    return "items must be an array";
  }
  const items = Array.isArray(body.items) ? body.items : [];
  const hasItems = items.length > 0;
  if (isBundle && !hasItems) return "items is required when item is #bundle";
  if (!isBundle && hasItems) return "items is only allowed when item is #bundle";

  if (isBundle) {
    if (body.mode !== "write") return "#bundle requires mode=write";
    if (str(body.seal_public_key).trim() === "") return "seal_public_key is required for #bundle";
    if (str(body.delivery) !== "ephemeral") return "delivery must be ephemeral for #bundle";
    if (items.length > MAX_BUNDLE_ITEMS) return "items exceeds limit";
    const seen = new Set<string>();
    for (const raw of items) {
      if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return "invalid bundle item";
      const obj = raw as Record<string, unknown>;
      for (const k of Object.keys(obj)) {
        if (k !== "env" && k !== "item" && k !== "field") return "unknown bundle item field";
      }
      const env = str(obj.env);
      if (validateEnvName(env) !== "") return "invalid bundle env";
      if (seen.has(env)) return "duplicate bundle env";
      seen.add(env);
      const itemName = str(obj.item);
      if (itemName.trim() === "" || itemName.length > 256 || isReservedItemName(itemName)) {
        return "invalid bundle item name";
      }
      const field = str(obj.field);
      if (field !== "" && field !== "password" && field !== "note") {
        return "invalid bundle item field";
      }
    }
  }

  if (body.mode === "sign") {
    if (str(body.public_key).trim() === "") return "public_key is required for sign";
    if (str(body.seal_public_key).trim() === "") return "seal_public_key is required for sign";
  }
  return "";
}

export function normalizeBundleItems(raw: unknown): BundleItem[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  return raw.map((entry) => {
    const obj = entry as Record<string, unknown>;
    const item: BundleItem = { env: str(obj.env), item: str(obj.item) };
    const field = str(obj.field);
    if (field !== "") item.field = field;
    return item;
  });
}

/** 批量请求禁用通知栏直达批准（必须打开 App 看清单后生物识别）。 */
export function allowsDirectSigApproval(item: string, decision: string): boolean {
  if (decision === "approve" && item === RESERVED_BUNDLE_ITEM) return false;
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

export interface BundleItem {
  env: string;
  item: string;
  field?: string;
}

export const RESERVED_LIST_ITEM = "#items";
export const RESERVED_BUNDLE_ITEM = "#bundle";
export const MAX_BUNDLE_ITEMS = 16;
export const MAX_LEASE_TTL_SECONDS = 28800;
export const MAX_REVOCABLE_LEASE_TTL_SECONDS = 2592000;
export const LEASE_MODE_REVOCABLE = "revocable";
export const LEASE_MODE_NO_DISK = "no_disk";
export const MAX_LEASE_GRANTS = MAX_BUNDLE_ITEMS;
export const MAX_DISK_WRITE_PATH_BYTES = 4096;
export const MAX_ENV_NAME_LEN = 128;
export const MAX_PUT_PLAINTEXT_BYTES = 128 * 1024;
export const MAX_PUT_PAYLOAD_ENVELOPE_BYTES = 192 * 1024;
export const MAX_PUT_REQUEST_BODY_BYTES = 256 * 1024;
export const MAX_PUT_ALIASES = 8;
export const PUT_PAYLOAD_VERSION = 1;
export const PUT_PAYLOAD_KIND = "put";
export const DECISION_KIND_PUT_RECEIPT = "put_receipt";

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
const LEASE_ID_RE = /^[0-9a-f]{32}$/;
const CTRL_RE = /\p{Cc}+/gu;
const ALLOWED_GRANT_KEYS = new Set(["id", "item", "vault_item", "vault_item_id", "field", "requested_field", "ttl"]);
const SPACE_OR_FORMAT_EDGE_RE = /^[\s\p{Cf}\p{Cc}\u0085\uFEFF]+|[\s\p{Cf}\p{Cc}\u0085\uFEFF]+$/gu;
export const ALLOWED_REQUEST_KEYS = [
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
  "put_payload",
  "lease_ttl",
  "lease_mode",
  "command_display",
];
const ALLOWED_REQUEST_KEY_SET = new Set(ALLOWED_REQUEST_KEYS);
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

export function isValidLeaseId(id: string): boolean {
  return LEASE_ID_RE.test(id);
}

export function validateEnvName(name: string): string {
  if (name === "" || utf8Bytes(name) > MAX_ENV_NAME_LEN || !ENV_NAME_RE.test(name)) {
    return "invalid env name";
  }
  return "";
}


function hasControlOrFormat(value: string): boolean {
  return /[\p{Cc}\p{Cf}]/u.test(value);
}

/** 对齐 Go validatePutName：写入条目名走 vaultwrite 的 200 字节/字符边界。 */
function validatePutName(name: string, what: string): string {
  if (trimSpaceOrFormat(name) !== name || name.trim() !== name) {
    return `${what} must not have leading or trailing whitespace`;
  }
  if (trimSpaceOrFormat(name) === "") return `${what} is required`;
  if (utf8Bytes(name) > 200) return `${what} is too long`;
  if (name.startsWith("#") || isReservedItemName(name)) return `${what} cannot be a reserved name`;
  if (hasControlOrFormat(name)) return `${what} contains control or format characters`;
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
  if (!modeF.ok || (modeF.value !== "sign" && modeF.value !== "write" && modeF.value !== "put")) return "mode is invalid";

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

  const putPayloadF = optStr(obj.put_payload);
  if (!putPayloadF.ok) return "put_payload must be a string";

  const certTtlF = optInt(obj.cert_ttl);
  if (!certTtlF.ok || certTtlF.value < 0 || certTtlF.value > 86400) {
    return "cert_ttl is invalid";
  }

  const commandDisplayF = optStr(obj.command_display);
  if (!commandDisplayF.ok || utf8Bytes(commandDisplayF.value) > 4096 || /[\u0000-\u001f\u007f]/.test(commandDisplayF.value)) return "command_display is invalid";

  const leaseModeF = optStr(obj.lease_mode);
  if (!leaseModeF.ok || (leaseModeF.value !== "" && leaseModeF.value !== LEASE_MODE_REVOCABLE)) {
    return "lease_mode is invalid";
  }

  const maxLeaseTtl =
    leaseModeF.value === LEASE_MODE_REVOCABLE ? MAX_REVOCABLE_LEASE_TTL_SECONDS : MAX_LEASE_TTL_SECONDS;
  const leaseTtlF = optInt(obj.lease_ttl);
  if (!leaseTtlF.ok || leaseTtlF.value < 0 || leaseTtlF.value > maxLeaseTtl) {
    return "lease_ttl is invalid";
  }
  if (modeF.value === "sign" && (leaseTtlF.value > 0 || leaseModeF.value !== "")) {
    return "lease is not allowed for sign mode";
  }
  if (rawItem === RESERVED_LIST_ITEM && (leaseTtlF.value > 0 || leaseModeF.value !== "")) {
    return "lease is not allowed for #items";
  }
  if (deliveryF.value !== "ephemeral" && (leaseTtlF.value > 0 || leaseModeF.value !== "")) {
    return "lease is only allowed for ephemeral delivery";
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

  if (modeF.value !== "put" && putPayloadF.value !== "") return "put_payload is only allowed for put mode";
  if (modeF.value === "put") {
    const putNameErr = validatePutName(rawItem, "item");
    if (putNameErr !== "") return putNameErr;
    if (
      utf8Bytes(reqKeyF.value) < 16 ||
      trimSpaceOrFormat(reqKeyF.value) !== reqKeyF.value ||
      hasControlOrFormat(reqKeyF.value)
    ) {
      return "put mode requires a random request_key of at least 16 bytes";
    }
    if (putPayloadF.value.trim() === "") return "put_payload is required for put mode";
    if (utf8Bytes(putPayloadF.value) > MAX_PUT_PAYLOAD_ENVELOPE_BYTES) return "put_payload is too long";
    if (!putPayloadF.value.startsWith("v2.")) return "put_payload must be a v2 boxpayload";
    if (deliveryF.value !== "ephemeral") return "delivery must be ephemeral for put mode";
    if (sealPubF.value.trim() === "") return "seal_public_key is required for put receipts";
    if (targetF.value !== "" || pubKeyF.value !== "" || sshUserF.value !== "" || certTtlF.value !== 0 || fieldF.value !== "") {
      return "put mode does not allow target, field, sign fields or cert_ttl";
    }
    if (leaseTtlF.value !== 0 || leaseModeF.value !== "") {
      return "put mode does not allow leases";
    }
  }

  if (modeF.value === "sign") {
    if (pubKeyF.value.trim() === "") return "public_key is required for sign";
    if (sealPubF.value.trim() === "") return "seal_public_key is required for sign";
  }
  return "";
}


export interface PendingIdempotencyIdentity {
  requestKey?: string;
  tenant?: string;
  deviceId?: string;
  mode: string;
  item: string;
  state: string;
  expiresAt: number;
}

/** 对齐 Go pendingResultKey 语义：request_key 只在同租户、同发起设备内幂等；
 * 同设备同 key 但 mode/item 不同是冲突，跨设备同 key 必须完全无关。 */
export function pendingIdempotencyMatch(
  record: PendingIdempotencyIdentity,
  input: { key: string; tenant: string; deviceId: string; mode: string; item: string },
  now: number,
): "match" | "conflict" | "none" {
  if (
    record.requestKey !== input.key ||
    (record.tenant || "default") !== input.tenant ||
    (record.deviceId || "") !== input.deviceId ||
    record.state !== "waiting" ||
    record.expiresAt <= now
  ) {
    return "none";
  }
  return record.mode === input.mode && record.item === input.item ? "match" : "conflict";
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

/** 批量请求禁用通知栏直达批准；put 因 Broker 看不见新增/覆盖也必须进 App 生物识别。 */
export function allowsDirectSigApproval(item: string, decision: string, mode = ""): boolean {
  if (decision !== "approve") return true;
  return !isBundleItemName(item) && mode !== "put";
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
  putPayload?: string;
  leaseTTL?: number;
  leaseMode?: string;
  commandDisplay?: string;
  deviceId: string;
  deviceName: string;
  requestKey?: string;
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
    put_payload: record.putPayload || undefined,
    lease_ttl: record.leaseTTL || undefined,
    lease_mode: record.leaseMode || undefined,
    command_display: record.commandDisplay || undefined,
    device_id: record.deviceId || undefined,
    device_name: record.deviceName || undefined,
    request_key: record.mode === "put" ? record.requestKey || undefined : undefined,
  };
}

export interface LeaseGrantInput {
  id: string;
  item: string;
  vault_item?: string;
  vault_item_id?: string;
  field?: string;
  requested_field?: string;
  ttl: number;
}

export interface LeaseIssued {
  id: string;
  item: string;
  field?: string;
  broker_share: string;
  expires_at: string;
}

export interface LeaseView {
  id: string;
  device_id: string;
  device_name?: string;
  item: string;
  vault_item?: string;
  vault_item_id?: string;
  field?: string;
  requested_field?: string;
  mode: "no_disk";
  created_at: string;
  expires_at: string;
  last_used_at?: string;
  use_count: number;
}

export interface DiskWriteEventView {
  id: string;
  request_id: string;
  device_id?: string;
  device_name?: string;
  item: string;
  path: string;
  env_key?: string;
  status: "confirmed" | "unconfirmed";
  approved_at: string;
  written_at?: string;
  created_at: string;
}

export function sanitizeDiskWritePath(raw: string): string {
  const cleaned = raw.replace(CTRL_RE, "").trim();
  return cleaned === "" || utf8Bytes(cleaned) > MAX_DISK_WRITE_PATH_BYTES ? "" : cleaned;
}

/** decision_kind 是 capability 证明：缺省表示老读取批准，显式 null/空串/非字符串都不能按缺省放行。 */
export function validateDecisionKind(value: unknown): string {
  if (value === undefined) return "";
  if (typeof value !== "string" || value === "" || value !== DECISION_KIND_PUT_RECEIPT) return "invalid decision_kind";
  return "";
}

export function validateLeaseGrants(raw: unknown): { ok: true; grants: LeaseGrantInput[] } | { ok: false; error: string } {
  if (!Array.isArray(raw) || raw.length < 1 || raw.length > MAX_LEASE_GRANTS) {
    return { ok: false, error: "lease_grants must have 1..16 entries" };
  }
  const seen = new Set<string>();
  const grants: LeaseGrantInput[] = [];
  for (const elem of raw) {
    if (elem === null || typeof elem !== "object" || Array.isArray(elem)) return { ok: false, error: "invalid lease grant" };
    const obj = elem as Record<string, unknown>;
    for (const k of Object.keys(obj)) if (!ALLOWED_GRANT_KEYS.has(k)) return { ok: false, error: "unknown lease grant field" };
    const [id, item, vaultItem, vaultItemId, field, reqField] = [
      optStr(obj.id), optStr(obj.item), optStr(obj.vault_item), optStr(obj.vault_item_id), optStr(obj.field), optStr(obj.requested_field),
    ];
    if (!id.ok || !isValidLeaseId(id.value) || seen.has(id.value)) return { ok: false, error: "invalid lease id" };
    seen.add(id.value);
    if (!item.ok || trimSpaceOrFormat(item.value) === "" || utf8Bytes(item.value) > 256 || isReservedItemName(item.value)) {
      return { ok: false, error: "invalid lease item" };
    }
    if (!vaultItem.ok || utf8Bytes(vaultItem.value) > 256 || !vaultItemId.ok || utf8Bytes(vaultItemId.value) > 128) {
      return { ok: false, error: "invalid vault metadata" };
    }
    const isField = (s: string) => s === "" || s === "password" || s === "note";
    if (!field.ok || !isField(field.value) || !reqField.ok || !isField(reqField.value)) {
      return { ok: false, error: "invalid lease field" };
    }
    if (typeof obj.ttl !== "number" || !Number.isInteger(obj.ttl) || obj.ttl < 1 || obj.ttl > MAX_REVOCABLE_LEASE_TTL_SECONDS) {
      return { ok: false, error: "invalid lease ttl" };
    }
    grants.push({
      id: id.value,
      item: item.value,
      vault_item: vaultItem.value || undefined,
      vault_item_id: vaultItemId.value || undefined,
      field: field.value || undefined,
      requested_field: reqField.value || undefined,
      ttl: obj.ttl,
    });
  }
  return { ok: true, grants };
}

export function checkDecisionLeaseGrantsEligibility(p: {
  decision: string;
  deviceOK: boolean;
  mode: string;
  delivery: string;
  item: string;
  deviceId: string;
  sealPublicKey: string;
  payload: string;
}): { ok: true } | { ok: false; status: number; reason: string } {
  if (p.decision !== "approve") return { ok: false, status: 400, reason: "lease_grants only allowed on approve" };
  if (!p.deviceOK) return { ok: false, status: 403, reason: "approver device token required for lease_grants" };
  if (p.mode !== "write" || p.delivery !== "ephemeral" || p.item === RESERVED_LIST_ITEM || p.deviceId === "") {
    return { ok: false, status: 400, reason: "request not eligible for lease_grants" };
  }
  if (p.sealPublicKey === "" || !p.payload.startsWith("v2.")) {
    return { ok: false, status: 400, reason: "sealed v2 payload required for lease_grants" };
  }
  return { ok: true };
}

/** 仅对真正的持久落盘写入（write + 非 ephemeral + 非 #items 列表握手）签发落盘审计票据。 */
export function shouldIssueDiskWriteTicket(mode: string, delivery: string, item: string): boolean {
  return mode === "write" && delivery !== "ephemeral" && item !== RESERVED_LIST_ITEM;
}

export const VAULT_WRITE_ACTION_ADDED = "added";
export const MAX_VAULT_WRITE_AUDIT_REV = 2 ** 53 - 1;

export interface VaultWriteEventView {
  id: string;
  request_id: string;
  writer_device_id?: string;
  writer_device_name?: string;
  requester_device_id?: string;
  requester_device_name?: string;
  item: string;
  field?: string;
  action: string;
  vault_item_id?: string;
  vault_rev: number;
  written_at: string;
  created_at: string;
}

const CONTROL_OR_FORMAT_RE = /[\p{Cc}\p{Cf}]/u;
const RFC3339_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(?:Z|([+-])(\d{2}):(\d{2}))$/;
const ALLOWED_VAULT_WRITE_AUDIT_KEYS = new Set([
  "request_id",
  "item",
  "field",
  "action",
  "vault_item_id",
  "vault_rev",
  "requester_device_id",
  "requester_device_name",
  "written_at",
]);

function auditTextError(name: string, value: string, maxBytes: number, required: boolean): string {
  if (value === "") return required ? `${name} is required` : "";
  if (utf8Bytes(value) > maxBytes) return `${name} is too long`;
  if (CONTROL_OR_FORMAT_RE.test(value)) return `${name} contains control or format characters`;
  if (trimSpaceOrFormat(value) === "") return `${name} must not be whitespace-only`;
  return "";
}

function isStrictRFC3339(s: string): boolean {
  const m = RFC3339_RE.exec(s);
  if (!m) return false;
  const [year, month, day, hour, min, sec] = m.slice(1, 7).map(Number);
  if (month < 1 || month > 12 || hour > 23 || min > 59 || sec > 59) return false;
  const leap = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
  const daysInMonth = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1];
  if (day < 1 || day > daysInMonth) return false;
  if (m[7] && (Number(m[8]) > 23 || Number(m[9]) > 59)) return false;
  return Number.isFinite(Date.parse(s));
}

/** 对齐 Go VaultWriteAuditRequest.Validate：只接受 added 的元数据审计；审计字段不是数据传输通道。 */
export function validateVaultWriteAudit(body: unknown): string {
  if (body === null || typeof body !== "object" || Array.isArray(body)) return "audit body must be an object";
  const obj = body as Record<string, unknown>;
  for (const key of Object.keys(obj)) if (!ALLOWED_VAULT_WRITE_AUDIT_KEYS.has(key)) return "unknown audit field";
  const requestId = optStr(obj.request_id);
  if (!requestId.ok) return "request_id must be a string";
  const requestIdErr = auditTextError("request_id", requestId.value, 128, true);
  if (requestIdErr !== "") return requestIdErr;
  if (trimSpaceOrFormat(requestId.value) !== requestId.value) return "request_id must not have leading or trailing whitespace";
  const item = optStr(obj.item);
  if (!item.ok) return "item must be a string";
  const itemErr = auditTextError("item", item.value, 200, true);
  if (itemErr !== "") return itemErr;
  if (trimSpaceOrFormat(item.value) !== item.value) return "item must not have leading or trailing whitespace";
  if (item.value.startsWith("#") || isReservedItemName(item.value)) return "item cannot be a reserved name";
  const field = optStr(obj.field);
  if (!field.ok || (field.value !== "password" && field.value !== "note")) return "field must be password or note";
  const action = optStr(obj.action);
  if (!action.ok || action.value !== VAULT_WRITE_ACTION_ADDED) return "action must be added";
  const vaultItemId = optStr(obj.vault_item_id);
  if (!vaultItemId.ok) return "vault_item_id must be a string";
  const vaultItemIdErr = auditTextError("vault_item_id", vaultItemId.value, 128, false);
  if (vaultItemIdErr !== "") return vaultItemIdErr;
  if (typeof obj.vault_rev !== "number" || !Number.isSafeInteger(obj.vault_rev) || obj.vault_rev < 1 || obj.vault_rev > MAX_VAULT_WRITE_AUDIT_REV) {
    return "vault_rev is invalid";
  }
  const requesterId = optStr(obj.requester_device_id);
  if (!requesterId.ok) return "requester_device_id must be a string";
  const requesterIdErr = auditTextError("requester_device_id", requesterId.value, 128, false);
  if (requesterIdErr !== "") return requesterIdErr;
  const requesterName = optStr(obj.requester_device_name);
  if (!requesterName.ok) return "requester_device_name must be a string";
  const requesterNameErr = auditTextError("requester_device_name", requesterName.value, 128, false);
  if (requesterNameErr !== "") return requesterNameErr;
  if (requesterName.value !== "" && requesterId.value === "") return "requester_device_name requires requester_device_id";
  const writtenAt = optStr(obj.written_at);
  if (!writtenAt.ok) return "written_at must be a string";
  if (writtenAt.value !== "" && !isStrictRFC3339(writtenAt.value)) return "written_at must be RFC3339";
  return "";
}

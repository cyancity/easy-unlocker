"use strict";

// bridge.js：Wails 后端绑定的兼容适配层。
// 已有方法（Items、CopyItem、Unlock 等）直接调用；等后端 2A/2B 合并的新方法按名字探测，
// 探测不到就隐藏对应入口或退回已有能力，不影响配对、解锁、批准。方法契约见 ../BRIDGE.md。

const CAPS = {
  itemDetail: "ItemDetail",
  reveal: "RevealItem",
  clearClipboard: "ClearClipboard",
  setPurpose: "SetItemPurpose",
  addItem: "AddItem",
  importPending: "ImportEnvPendingCount",
  importLocations: "ImportEnvLocations",
  importPickFolder: "ImportEnvPickFolder",
  importScan: "ImportEnvScan",
  importMore: "ImportEnvMore",
  importCancel: "ImportEnvCancel",
  importPayload: "ImportEnvPayload",
  importCommit: "ImportEnvCommit",
  restoreSources: "RestoreSources",
  restoreApply: "RestoreFrom",
  restorePickFile: "RestorePickFile",
  bioAvailable: "BiometricAvailable",
  bioEnable: "EnableBiometricUnlock",
  approveLease: "ApproveWithLease",
  leases: "Leases",
  revokeLease: "RevokeLease",
  revokeDeviceLeases: "RevokeDeviceLeases",
  diskWrites: "DiskWriteEvents",
};

const has = (cap) => !!(A && typeof A[CAPS[cap]] === "function");
const capCall = (cap, ...args) => (has(cap)
  ? A[CAPS[cap]](...args)
  : Promise.reject(new Error("这个版本的桌面端还不支持")));

const CLIP_CLEAR_MS = 30000;
let clipTimer = null;

const str = (v) => (v == null ? "" : String(v));
const arr = (v) => (Array.isArray(v) ? v : []);
const num = (v) => (Number.isFinite(+v) && v !== "" && v != null ? +v : null);

// 后端条目元数据 → 前端统一形状。只有名字和形状，没有值。
function normItem(raw) {
  const r = raw || {};
  const key = str(r.name);
  const usages = arr(r.usages).map((u) => ({
    project: str(u.project), path: str(u.path), line: num(u.line), machine: str(u.machine),
  })).filter((u) => u.project || u.path);
  return {
    key,
    name: str(r.title) || key,
    aliases: arr(r.aliases).map(str).filter(Boolean),
    hasValue: !!r.has_value,
    hasNote: !!r.has_note,
    cat: CAT_KEYS.includes(r.category) ? r.category : classifyName(key, r.aliases),
    vendor: str(r.vendor),
    varName: str(r.var_name),
    tail: str(r.tail).slice(-4),
    purpose: str(r.purpose),
    purposeShort: str(r.purpose_short),
    purposeSource: str(r.purpose_source),
    usages,
    lastUsedAt: str(r.last_used_at),
    lastUsedNote: str(r.last_used_note),
    expiresAt: str(r.expires_at),
    scope: str(r.scope),
    site: str(r.site),
    username: str(r.username),
    host: str(r.host),
    port: str(r.port),
    database: str(r.database),
    fingerprint: str(r.fingerprint),
    keyType: str(r.key_type),
    keyPath: str(r.key_path),
    recoveryTotal: num(r.recovery_total),
    recoveryUsed: num(r.recovery_used),
  };
}

// 可吊销租约（GET /v1/leases，从不含 broker_share）→ 前端形状。全是展示用字符串，渲染时只走 textContent。
function normLease(raw) {
  const r = raw || {};
  return {
    id: str(r.id),
    deviceId: str(r.device_id),
    deviceName: str(r.device_name),
    item: str(r.item),
    vaultItem: str(r.vault_item),
    field: str(r.field),
    createdAt: str(r.created_at),
    expiresAt: str(r.expires_at),
    lastUsedAt: str(r.last_used_at),
    useCount: num(r.use_count) || 0,
  };
}

// 落盘审计事件（GET /v1/device/disk-write-events）。status 只认 confirmed / unconfirmed。
function normDiskWrite(raw) {
  const r = raw || {};
  return {
    id: str(r.id),
    deviceName: str(r.device_name),
    item: str(r.item),
    path: str(r.path),
    envKey: str(r.env_key),
    unconfirmed: r.status === "unconfirmed",
    at: str(r.written_at) || str(r.created_at) || str(r.approved_at),
  };
}

function expiryInfo(iso) {
  if (!iso) return null;
  const days = Math.ceil((new Date(iso).getTime() - Date.now()) / 86400e3);
  if (!Number.isFinite(days)) return null;
  if (days < 0) return { text: `${fmtNum(-days)} 天前已过期`, warn: true };
  if (days <= 30) return { text: `${fmtNum(days)} 天后过期`, warn: true };
  return { text: `${fmtWhen(iso)}到期`, warn: false };
}

async function clipWrite(text) {
  if (window.runtime && typeof window.runtime.ClipboardSetText === "function") return window.runtime.ClipboardSetText(text);
  if (navigator.clipboard) return navigator.clipboard.writeText(text);
  throw new Error("剪贴板不可用");
}

// 清空剪贴板：后端有专门方法时交给后端（可先比对再清），否则直接写空。
function clearClipNow() {
  const p = has("clearClipboard") ? capCall("clearClipboard").catch(() => clipWrite("")) : clipWrite("");
  return Promise.resolve(p).catch(() => {});
}

function scheduleClipClear() {
  clearTimeout(clipTimer);
  clipTimer = setTimeout(() => { clipTimer = null; clearClipNow(); }, CLIP_CLEAR_MS);
}

// 锁库、解除配对前调用：还有没到点的清空任务就马上清。
function flushClipClear() {
  if (!clipTimer) return Promise.resolve();
  clearTimeout(clipTimer);
  clipTimer = null;
  return clearClipNow();
}

const B = {
  has,
  async items() { return arr(await A.Items()).map(normItem); },
  async detail(key) {
    if (!has("itemDetail")) return null;
    return normItem(await capCall("itemDetail", key));
  },
  async copySecret(key, field) {
    await call("CopyItem", key, field);
    scheduleClipClear();
  },
  copyPlain: clipWrite,
  scheduleClipClear,
  flushClipClear,
  reveal: (key, field) => capCall("reveal", key, field),
  setPurpose: (key, text) => capCall("setPurpose", key, text),
  // 添加面板 → AddItem(input)，input 形状见 BRIDGE.md「手动添加/编辑凭据」；返回的元数据不含明文。
  async addItem(p) {
    const fields = { secret: p.secret };
    if (p.username) fields.username = p.username;
    if (p.site) fields.site = p.site;
    const input = { name: p.name, category: p.category, fields };
    if (p.purpose) input.purpose = p.purpose;
    return normItem(await capCall("addItem", input));
  },
  async importPendingCount() {
    if (!has("importPending")) return 0;
    return num(await capCall("importPending").catch(() => 0)) || 0;
  },
  importLocations: () => capCall("importLocations"),
  importPickFolder: () => capCall("importPickFolder"),
  importScan: (paths, skipFiles) => capCall("importScan", paths, skipFiles || []),
  importMore: (group, offset, limit) => capCall("importMore", group, offset || 0, limit || 200),
  importCancel: () => (has("importCancel") ? capCall("importCancel") : Promise.resolve()),
  importPayload: () => capCall("importPayload"),
  importCommit: (decisions) => capCall("importCommit", decisions),
  restoreSources: () => capCall("restoreSources"),
  restoreApply: (id) => capCall("restoreApply", id),
  restorePickFile: () => capCall("restorePickFile"),
  async bioAvailable() { return has("bioEnable") && (!has("bioAvailable") || !!(await capCall("bioAvailable").catch(() => false))); },
  bioEnable: () => capCall("bioEnable"),
  approveWithLease: (rid, item, field, ttl) => capCall("approveLease", rid, item, field, ttl),
  async leases() { return arr(await capCall("leases")).map(normLease).filter((l) => l.id); },
  revokeLease: (id) => capCall("revokeLease", id),
  revokeDeviceLeases: (deviceId) => capCall("revokeDeviceLeases", deviceId),
  async diskWrites() { return arr(await capCall("diskWrites")).map(normDiskWrite); },
  on(name, fn) {
    if (window.runtime && typeof window.runtime.EventsOn === "function") return window.runtime.EventsOn(name, fn);
    return () => {};
  },
};

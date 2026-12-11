"use strict";

// app.js：全局状态、路由与门禁、解锁页、取凭据页、设备页、同步与启动。
const state = { status: null, items: [], itemsLoaded: false, itemsError: false, pending: [], importPending: 0 };
let page = "";
let brokerOnline = true;
let reqTtl = 900;

// ---------- 路由与门禁 ----------

function goto(p) {
  if (page === "restore" && p !== "restore") stopQr();
  if (p !== "library") { lib.flash = ""; if (lib.adding) dropAdd(); }
  page = p;
  document.body.classList.toggle("bare", p === "restore" || p === "lock");
  document.body.style.overflow = "";
  document.querySelectorAll(".page").forEach((el) => el.classList.toggle("active", el.id === "page-" + p));
  if (p === "library") renderLibrary();
  else if (p === "import") enterImport();
  else if (p === "restore") renderRestore();
  else if (p === "approve") renderPending();
  else if (p === "devices") refreshDevices();
  else if (p === "request") refreshItemHints();
  renderNav();
}

// approver 配对后库未解锁：整个应用只剩解锁页。
function gated() {
  const s = state.status;
  return !!(s && s.paired && s.role === "approver" && s.vault_state !== "unlocked");
}

function showLock() {
  goto("lock");
  const s = state.status;
  $("lock-sub").textContent = s && s.vault_state === "none"
    ? "本机还没有库。先从服务器同步一次，再用手机上设的密码解锁。"
    : "解锁一次，直到锁屏、重启或手动锁上。";
  setLockMsg("");
  setTimeout(() => $("lock-input").focus(), 60);
  if (s && s.paired) A.SyncVault().then(refreshStatus).catch(() => {});
}

function showSetup() {
  restoreReset();
  goto("restore");
}

// ---------- 状态与数据 ----------

const ROLE_NAMES = { approver: "批准端", requester: "取凭据端" };

async function refreshStatus() {
  state.status = await A.Status();
  renderSideFoot();
  return state.status;
}

async function loadItems() {
  if (state.status?.vault_state !== "unlocked") {
    state.items = []; state.itemsLoaded = true; state.itemsError = false;
    return state.items;
  }
  try {
    state.items = await B.items();
    state.itemsError = false;
  } catch (e) {
    state.items = [];
    state.itemsError = true;
  }
  state.itemsLoaded = true;
  if (page === "library") renderLibPanes();
  else renderNav();
  return state.items;
}

async function doSync() {
  try {
    const got = await call("SyncVault");
    brokerOnline = true;
    toast(got ? "已从服务器同步" : "服务器上还没有库");
    await refreshStatus();
    if (gated()) { showLock(); return; }
    await loadItems();
    if (page === "library") renderLibrary();
  } catch (e) { /* call() 已提示 */ }
}

// 锁库时先把明文和条目从界面拿掉，没到点的剪贴板也马上清。
function wipeVaultUi() {
  releaseHolds();
  lib.detail = null; lib.sel = ""; lib.editNote = false; lib.fresh = null;
  ["lib-detail", "lib-list", "device-list"].forEach((id) => { const el = $(id); if (el) el.innerHTML = ""; });
  wipeLeasePanels();
  dropAdd(); lib.added.clear();
  return B.flushClipClear();
}

async function doLock() {
  await wipeVaultUi();
  try {
    await call("Lock");
    toast("库已锁上");
    state.items = []; state.itemsLoaded = false;
    await refreshStatus();
    showLock();
  } catch (e) { if (page === "library") renderLibrary(); }
}

// ---------- 解锁 ----------

// 本地密文可能落后于手机（改了密码或条目），解不开时拉一次再试。
async function unlockWithRetry(v) {
  try { return await A.Unlock(v); }
  catch (e1) {
    try { if (await A.SyncVault()) return await A.Unlock(v); } catch (e2) { /* 用第一次的错误 */ }
    throw e1;
  }
}

function setLockMsg(text) {
  const el = $("lock-msg");
  el.hidden = !text;
  el.querySelector("span").textContent = text;
  $("lock-pw").classList.toggle("err", !!text);
}

async function doUnlock() {
  const input = $("lock-input");
  if (!input.value) { setLockMsg("输入解锁密码或恢复码"); input.focus(); return; }
  setLockMsg("");
  $("lock-unlock-btn").disabled = true;
  try {
    const n = await unlockWithRetry(input.value);
    input.value = "";
    toast(`解锁成功，${fmtNum(n)} 条`);
    await refreshStatus();
    state.itemsLoaded = false;
    goto("approve");
    loadItems();
    refreshPending();
  } catch (e) {
    setLockMsg(errText(e));
    input.focus();
  } finally {
    $("lock-unlock-btn").disabled = false;
  }
}

function bindLock() {
  $("lock-form").onsubmit = (e) => { e.preventDefault(); doUnlock(); };
  $("lock-sync-btn").onclick = doSync;
  $("lock-eye").onclick = () => {
    const input = $("lock-input");
    const show = input.type === "password";
    input.type = show ? "text" : "password";
    $("lock-eye").setAttribute("aria-label", show ? "隐藏密码" : "显示密码");
    $("lock-eye").innerHTML = ic(show ? "eyeoff" : "eye");
    input.focus();
  };
}

// ---------- 取凭据 ----------

async function refreshItemHints() {
  const dl = $("req-item-list");
  if (state.status?.vault_state === "unlocked") {
    const items = state.itemsLoaded ? state.items : await loadItems();
    dl.innerHTML = items.map((i) => `<option value="${esc(i.key)}">`).join("");
  } else {
    dl.innerHTML = `<option value="#items">`;
  }
}

function bindRequest() {
  const seg = $("req-ttl-seg");
  seg.querySelectorAll("button").forEach((b) => {
    b.onclick = () => {
      seg.querySelectorAll("button").forEach((x) => x.setAttribute("aria-checked", String(x === b)));
      moveLens(seg, b, "x");
      const custom = b.dataset.ttl === "custom";
      $("req-ttl-custom").hidden = !custom;
      if (custom) $("req-ttl").focus();
      else reqTtl = +b.dataset.ttl;
    };
  });
  $("req-form").onsubmit = async (e) => {
    e.preventDefault();
    const item = $("req-item").value.trim();
    if (!item) { toast("填条目名", true); return; }
    const custom = seg.querySelector('[aria-checked="true"]').dataset.ttl === "custom";
    const ttl = custom ? (+$("req-ttl").value || 300) : reqTtl;
    $("req-btn").disabled = true;
    $("req-msg").textContent = "等待批准，可在手机或其他设备上批";
    try {
      const msg = await call("RequestValue", item, $("req-purpose").value.trim(), ttl);
      B.scheduleClipClear();
      toast(`${msg || "已复制到剪贴板"}，30 秒后清空剪贴板`);
      $("req-purpose").value = "";
    } catch (e2) { /* call() 已提示 */ }
    $("req-msg").textContent = "批准后明文进剪贴板，30 秒后自动清空，不在本机留文件。";
    $("req-btn").disabled = false;
  };
}

// ---------- 设备 ----------

async function refreshDevices() {
  const s = await refreshStatus();
  $("self-name").textContent = s.device_name || "本机";
  let devices = [];
  try { devices = await call("Devices"); } catch (e) { return; }
  if (gated()) return;
  const isApprover = s.role === "approver";
  $("device-list").innerHTML = devices.map((d) => `<div class="dev-row"><span class="cat-tile" aria-hidden="true">${ic(d.role === "approver" ? "phone" : "laptop")}</span>
    <div class="grow"><div class="t1">${esc(d.name)}${d.current ? "（本机）" : ""}</div><div class="t2">${esc(ROLE_NAMES[d.role] || d.role || "未知角色")}，${esc(relTime(d.last_used_at))}</div></div>
    ${isApprover && !d.current ? `<button type="button" class="iconbtn" data-rename="${esc(d.id)}" data-name="${esc(d.name)}" aria-label="重命名 ${esc(d.name)}" title="重命名">${ic("pencil")}</button>` : ""}
    ${!d.current ? `<button type="button" class="iconbtn danger" data-revoke="${esc(d.id)}" data-name="${esc(d.name)}" aria-label="撤销 ${esc(d.name)}" title="撤销">${ic("x")}</button>` : ""}</div>`).join("");
  refreshLeasePanels();
}

function bindDevices() {
  $("device-list").addEventListener("click", async (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    if (b.dataset.revoke) {
      if (!await dialog({ title: "撤销设备", body: `撤销后 <b>${esc(b.dataset.name)}</b> 立即失能，名下的免认证租约一并作废，需要重新配对。`, confirmText: "撤销", danger: true })) return;
      try { await call("RevokeDevice", b.dataset.revoke); toast("已撤销"); refreshDevices(); } catch (err) { /* call() 已提示 */ }
    } else if (b.dataset.rename) {
      const name = await dialogPrompt({ title: "重命名设备", label: "设备名称", value: b.dataset.name });
      if (!name) return;
      try { await call("RenameDevice", b.dataset.rename, name); toast("已改名"); refreshDevices(); } catch (err) { /* call() 已提示 */ }
    }
  });
  $("unpair-btn").onclick = async () => {
    if (!await dialog({ title: "解除本机配对", body: "本机令牌作废、本地库缓存清空，等于退出登录。", confirmText: "解除配对", danger: true })) return;
    try { await B.flushClipClear(); await call("Unpair"); location.reload(); } catch (e) { /* call() 已提示 */ }
  };
}

// ---------- 轮询、事件与启动 ----------

let pollTick = 0;
setInterval(() => {
  if (!state.status?.paired) return;
  pollTick++;
  if (page !== "approve" && pollTick % 3 !== 0) return;
  refreshPending();
}, 3000);

function bindRuntimeEvents() {
  B.on("vault:locked", () => {
    wipeVaultUi();
    toast("屏幕已锁定，库已重新上锁");
    state.items = []; state.itemsLoaded = false;
    refreshStatus().then(() => { if (gated()) showLock(); });
  });
  B.on("pending:new", () => {
    if (!state.status?.paired || gated()) return;
    if (page !== "approve") goto("approve");
    refreshPending();
  });
  B.on("vault:changed", () => { loadItems(); });
}

let resizeTimer = null;
window.addEventListener("resize", () => {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => { if (page === "library") renderLibrary(); else renderNav(); }, 120);
});

async function boot() {
  initChrome();
  bindNav(); bindLibrary(); bindImport(); bindRestore(); bindLayer(); bindLock(); bindRequest(); bindDevices(); bindRuntimeEvents();
  if (!A) { showSetup(); return; }
  try {
    const s = await refreshStatus();
    if (!s.paired) {
      showSetup();
    } else if (gated()) {
      showLock();
    } else {
      goto("approve");
      await refreshPending();
      loadItems();
      A.SyncVault().catch(() => {});
    }
    B.importPendingCount().then((n) => { state.importPending = n; renderNav(); });
    if (A.ConsumeStartupNotice) {
      const notice = await A.ConsumeStartupNotice().catch(() => "");
      if (notice) await dialog({ title: "安全升级提示", body: esc(notice), confirmText: "知道了", hideCancel: true });
    }
  } catch (e) {
    showSetup();
  }
}
boot();

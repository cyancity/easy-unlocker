"use strict";

// nav.js：玻璃侧栏（6 类分两组 + 滑动胶囊）、侧栏底部状态、窄窗口底部标签栏。

function navItem(key, icon, label, right, current, cls) {
  return `<button type="button" class="nav-item${cls ? " " + cls : ""}" data-nav="${key}" title="${esc(label)}"${current ? ' aria-current="page"' : ""}>${icon}<span class="grow">${label}</span>${right || ""}</button>`;
}

function libReady() {
  return state.status?.vault_state === "unlocked" && state.itemsLoaded && !state.itemsError;
}

// 侧栏：待批准、凭据库（6 类是它的子项，前 2 类和后 4 类之间空一格加细线）、设备；
// 取一条凭据和换机恢复放底部。分组不写标题，组的意思靠间隔表达。
function renderNav() {
  const nav = $("nav");
  if (!nav) return;
  const ready = libReady();
  const byCat = countByCat(state.items);
  const pend = state.pending.length;
  const inLib = page === "library";
  const libAll = inLib && lib.cat === "all";
  const count = (n) => (ready ? `<span class="count">${fmtNum(n)}</span>` : "");
  let h = "";
  h += navItem("approve", ic("inbox"), "待批准", pend ? `<span class="badge">${fmtNum(pend)}</span>` : "", page === "approve");
  h += navItem("library", ic("vault"), "凭据库", count(state.items.length), libAll, inLib && !libAll ? "parent-on" : "");
  h += `<div class="nav-subs" role="group" aria-label="凭据分类">`;
  GROUPS.forEach((g, gi) => {
    if (gi) h += `<div class="nav-split" aria-hidden="true"></div>`;
    catsIn(g.g).forEach((c) => {
      h += navItem("cat:" + c.k, navDot(c.k), c.name, count(byCat[c.k]), inLib && lib.cat === c.k, "sub");
    });
  });
  h += `</div>`;
  h += navItem("devices", ic("devices"), "设备", "", page === "devices");
  h += `<div class="nav-tail">`;
  h += navItem("request", ic("key"), "取一条凭据", "", page === "request");
  h += navItem("restore", ic("refresh"), "换机恢复", "", page === "restore");
  h += `</div>`;
  const lens = nav.querySelector(":scope > .lens");
  nav.innerHTML = h;
  if (lens) nav.prepend(lens);
  moveLens(nav, nav.querySelector('[aria-current="page"]'), "y");
  renderSideFoot();
  renderTabbar();
}

function renderSideFoot() {
  const s = state.status;
  const el = $("side-foot");
  if (!el) return;
  if (!s || !s.paired) {
    el.innerHTML = `<span class="st-ico off">${ic("phone")}</span><span class="grow">还没连上手机</span>`;
    return;
  }
  const label = brokerOnline ? "已连上网关" : "网关连不上";
  const title = `${s.device_name || "本机"}，${s.version || "dev"}`;
  const canLock = s.role === "approver" && s.vault_state === "unlocked";
  el.innerHTML = `<span class="st-ico ${brokerOnline ? "on" : "off"}">${ic("phone")}</span>
    <span class="grow" title="${esc(title)}">${label}</span>
    <button type="button" class="icon-btn" data-act="sync" aria-label="从服务器同步" title="从服务器同步">${ic("refresh")}</button>
    ${canLock ? `<button type="button" class="icon-btn" data-act="lock" aria-label="锁上凭据库" title="锁上凭据库">${ic("lock")}</button>` : ""}`;
}

function renderTabbar() {
  const bar = $("tabbar");
  if (!bar) return;
  const pend = state.pending.length;
  const tabs = [["approve", "inbox", "待批准", pend], ["library", "vault", "凭据库", 0], ["import", "scan", "导入", 0], ["devices", "devices", "设备", 0]];
  const lens = bar.querySelector(":scope > .lens");
  bar.innerHTML = tabs.map(([k, icon, label, n]) => `<button type="button" class="tab" role="tab" data-nav="${k}" aria-selected="${page === k}">${ic(icon)}<span>${label}</span>${n ? `<span class="badge tb">${fmtNum(n)}</span>` : ""}</button>`).join("");
  if (lens) bar.prepend(lens);
  if (isNarrow()) moveLens(bar, bar.querySelector('[aria-selected="true"]'), "x");
}

function navTo(key) {
  if (!state.status || !state.status.paired) { goto("restore"); return; }
  if (key === "restore") { goto("restore"); return; }
  if (gated()) { toast("库已锁上，先解锁", true); showLock(); return; }
  if (key.startsWith("cat:")) { libSetCat(key.slice(4)); goto("library"); return; }
  if (key === "library") libSetCat("all");
  goto(key);
}

function bindNav() {
  const onClick = (e) => {
    const b = e.target.closest("[data-nav]");
    if (b) { navTo(b.dataset.nav); return; }
    const a = e.target.closest("[data-act]");
    if (!a) return;
    if (a.dataset.act === "sync") doSync();
    if (a.dataset.act === "lock") doLock();
  };
  $("sidebar").addEventListener("click", onClick);
  $("tabbar").addEventListener("click", onClick);
}

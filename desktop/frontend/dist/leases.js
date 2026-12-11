"use strict";

// leases.js：设备页的「已授权租约」与「近期落盘记录」。
// 设备名、条目名、落盘路径都来自网关，一律用 textContent 和 DOM API 渲染，不拼 HTML。

const LEASE_FIELDS = { password: "密码", note: "备注" };
let leaseSeq = 0;

function node(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text != null) n.textContent = String(text);
  return n;
}

function iconNode(name) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", "ic");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(ns, "use");
  use.setAttribute("href", "#i-" + name);
  svg.appendChild(use);
  return svg;
}

function leaseLeft(iso) {
  const ms = new Date(iso).getTime() - Date.now();
  if (!Number.isFinite(ms)) return { text: "到期时间未知", warn: true };
  if (ms <= 0) return { text: "已到期", warn: true };
  if (ms >= 86400e3) return { text: `剩 ${Math.floor(ms / 86400e3)} 天`, warn: false };
  return { text: `剩 ${Math.max(1, Math.ceil(ms / 3600e3))} 小时`, warn: true };
}

function leaseNote(list, text) {
  list.replaceChildren(node("p", "lease-note", text));
}

// 吊销一条或一台设备的全部租约。确认框正文走 esc()，按钮回调闭包持有编号，不进 DOM 属性。
async function revokeLeases({ title, who, what, run }) {
  const ok = await dialog({
    title,
    body: `吊销后 <b>${esc(who)}</b> ${esc(what)}，下次取值要重新批准。网关上的密钥片立即销毁，无法恢复。`,
    confirmText: "吊销",
    danger: true,
  });
  if (!ok) return;
  try {
    const n = Number(await run()) || 0;
    toast(n > 0 ? `已吊销 ${fmtNum(n)} 条租约` : "租约已不在（可能已过期或被吊销）");
    refreshLeasePanels();
  } catch (e) {
    // 失败时保留现有列表和按钮，直接再点一次就能重试。
    toast(errText(e), true);
  }
}

function leaseRow(l, deviceLabel) {
  const name = l.vaultItem || l.item;
  const row = node("li", "lease-row");
  const main = node("div", "grow");
  const t1 = node("div", "t1");
  t1.appendChild(node("span", "mono", name));
  if (l.vaultItem && l.item && l.item !== l.vaultItem) t1.appendChild(node("span", "lease-alias", `请求名 ${l.item}`));
  const used = l.useCount > 0 ? `已免认证取用 ${fmtNum(l.useCount)} 次` : "还没免认证取用过";
  const last = l.lastUsedAt ? `，最近 ${relTime(l.lastUsedAt)}` : "";
  main.append(t1, node("div", "t2", `${LEASE_FIELDS[l.field] || "默认栏"}，${used}${last}`));
  const left = leaseLeft(l.expiresAt);
  const chip = node("span", "chip " + (left.warn ? "warn-chip" : "accent"), left.text);
  const btn = node("button", "iconbtn danger");
  btn.type = "button";
  btn.title = "吊销";
  btn.setAttribute("aria-label", `吊销 ${name}`);
  btn.appendChild(iconNode("x"));
  btn.addEventListener("click", () => revokeLeases({
    title: "吊销这条租约",
    who: deviceLabel,
    what: `对「${name}」的免认证取值立即失效`,
    run: () => B.revokeLease(l.id),
  }));
  row.append(main, chip, btn);
  return row;
}

function renderLeases(list, leases) {
  if (!leases.length) { leaseNote(list, "现在没有已授权的租约。批准不落盘请求时选了免认证时长，才会出现在这里。"); return; }
  const groups = new Map();
  for (const l of leases) {
    const key = l.deviceId || "(unknown)";
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(l);
  }
  const frag = document.createDocumentFragment();
  for (const [deviceId, rows] of groups) {
    const label = rows[0].deviceName || (deviceId === "(unknown)" ? "未知设备" : deviceId);
    rows.sort((a, b) => String(a.expiresAt).localeCompare(String(b.expiresAt)));
    const group = node("div", "lease-group");
    const head = node("div", "lease-head");
    const tile = node("span", "cat-tile");
    tile.setAttribute("aria-hidden", "true");
    tile.appendChild(iconNode("laptop"));
    const meta = node("div", "grow");
    meta.append(node("div", "t1", label), node("div", "t2", `${fmtNum(rows.length)} 条租约，仅不落盘取值生效`));
    head.append(tile, meta);
    if (deviceId !== "(unknown)") {
      const all = node("button", "btn btn-ghost quiet danger lease-revoke-all", "整机吊销");
      all.type = "button";
      all.setAttribute("aria-label", `吊销 ${label} 的全部租约`);
      all.addEventListener("click", () => revokeLeases({
        title: "吊销这台设备的全部租约",
        who: label,
        what: `名下 ${fmtNum(rows.length)} 条免认证租约全部失效（设备本身不撤销）`,
        run: () => B.revokeDeviceLeases(deviceId),
      }));
      head.appendChild(all);
    }
    const ul = node("ul", "lease-rows");
    rows.forEach((l) => ul.appendChild(leaseRow(l, label)));
    group.append(head, ul);
    frag.appendChild(group);
  }
  list.replaceChildren(frag);
}

function diskWriteRow(ev) {
  const row = node("li", "dw-row");
  const main = node("div", "grow");
  const t1 = node("div", "t1");
  t1.append(node("span", "", ev.deviceName || "未知设备"), node("span", "dw-sep", "写入"), node("span", "mono", ev.item || "?"));
  if (ev.envKey) t1.appendChild(node("span", "mono muted", `[${ev.envKey}]`));
  main.append(t1, node("div", "dw-path mono", ev.path || "未回报路径"));
  const side = node("div", "dw-side");
  side.appendChild(node("span", "dw-when", ev.at ? relTime(ev.at) : ""));
  if (ev.unconfirmed) side.appendChild(node("span", "chip warn-chip", "未回报，按申请路径记录"));
  row.append(main, side);
  return row;
}

function renderDiskWrites(list, events) {
  if (!events.length) { leaseNote(list, "最近 7 天没有凭据被写入磁盘。"); return; }
  const ul = node("ul", "dw-rows");
  events.forEach((ev) => ul.appendChild(diskWriteRow(ev)));
  list.replaceChildren(ul);
}

// 锁库时调用：作废在途请求，藏起两块并清空里面的设备名、条目名和落盘路径。
function wipeLeasePanels() {
  leaseSeq++;
  ["lease-sec", "dw-sec"].forEach((id) => { const el = $(id); if (el) el.hidden = true; });
  ["lease-list", "dw-list"].forEach((id) => { const el = $(id); if (el) el.replaceChildren(); });
}

// 设备页打开、吊销或撤销设备后调用。只有已解锁的批准端能看；旧网关或旧后端就藏起两块。
async function refreshLeasePanels() {
  const allowed = state.status?.role === "approver" && !gated();
  if (!allowed) { wipeLeasePanels(); return; }
  const leaseSec = $("lease-sec");
  const dwSec = $("dw-sec");
  leaseSec.hidden = !B.has("leases");
  dwSec.hidden = !B.has("diskWrites");
  const seq = ++leaseSeq;
  const load = async (sec, list, fetch, render) => {
    if (sec.hidden) return;
    let rows = null;
    let err = null;
    try { rows = await fetch(); } catch (e) { err = e; }
    // 锁库或有更新的刷新时，迟到的结果一律丢掉，不回写页面。
    if (seq !== leaseSeq || gated()) return;
    if (err) leaseNote(list, errText(err));
    else render(list, rows);
  };
  await Promise.all([
    load(leaseSec, $("lease-list"), () => B.leases(), renderLeases),
    load(dwSec, $("dw-list"), () => B.diskWrites(), renderDiskWrites),
  ]);
}

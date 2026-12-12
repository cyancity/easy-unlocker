"use strict";

// approve.js：待批准页渲染。卡片、倒计时、智能默认（有密码放密码，纯备注放备注）。

// ---------- 待批准 ----------

let lastPendingKey = "";

const MAX_REVOCABLE_LEASE = 2592000;

function fmtLeaseTtl(sec) {
  if (!sec || sec <= 0) return "";
  if (sec >= 86400 && sec % 86400 === 0) return `${sec / 86400} 天`;
  if (sec % 3600 === 0) return `${sec / 3600} 小时`;
  if (sec % 60 === 0) return `${sec / 60} 分钟`;
  return `${sec} 秒`;
}

// 后端给的租约档位只取整数秒且不超过请求方上限；文字在前端按秒数重算，不用服务端字符串。
function leaseOptionsOf(c, max) {
  const seen = new Set();
  return (Array.isArray(c.lease_options) ? c.lease_options : [])
    .map((o) => Number(o && o.ttl))
    .filter((t) => Number.isInteger(t) && t >= 0 && t <= max && t <= MAX_REVOCABLE_LEASE && !seen.has(t) && seen.add(t))
    .sort((a, b) => a - b)
    .map((t) => ({ ttl: t, label: t === 0 ? "仅这次" : fmtLeaseTtl(t) }));
}

function normalizeCard(r) {
  if (r.card && typeof r.card === "object" && r.card.kind) {
    const c = r.card;
    const bundleItems = Array.isArray(c.bundle_items) && c.bundle_items.length
      ? c.bundle_items
      : (Array.isArray(r.items) ? r.items : []);
    const leaseTtl = c.lease_ttl > 0 ? +c.lease_ttl : 0;
    const deliveryKind = String(c.delivery_kind || "");
    // 落盘请求永远不给租约选择，哪怕后端卡片带了档位。
    const revocable = !!c.revocable && !!c.approvable && deliveryKind === "memory" && String(c.kind) === "single";
    return {
      kind: String(c.kind),
      title: String(c.title || r.item || ""),
      deliveryKind,
      target: String(c.target != null ? c.target : (r.target || "")),
      leaseTtl,
      revocable,
      leaseOptions: revocable ? leaseOptionsOf(c, leaseTtl) : [],
      items: bundleItems,
      approvable: !!c.approvable,
      blockReason: String(c.block_reason || ""),
      requiresFreshPassword: !!c.requires_fresh_password,
    };
  }
  const mode = (r.mode || "").trim().toLowerCase();
  const rawItem = String(r.item || "");
  const trimmedItem = rawItem.trim();
  const isSign = mode === "sign" || !!(r.public_key && r.public_key.trim());
  const isUnknownMode = !isSign && mode !== "" && mode !== "write";
  const isBundle = !isSign && !isUnknownMode && trimmedItem.toLowerCase() === "#bundle";
  const isItems = !isSign && !isUnknownMode && rawItem === "#items";
  const isMalformed = !isSign && !isUnknownMode && !isBundle && !isItems && trimmedItem.startsWith("#");
  const kind = isSign ? "sign"
    : isUnknownMode ? "unknown_mode"
    : isBundle ? "bundle"
    : isItems ? "item_list"
    : isMalformed ? "malformed"
    : "single";
  const isEphemeral = (r.delivery || "").trim().toLowerCase() === "ephemeral";
  const deliveryKind = (kind === "sign" || kind === "unknown_mode") ? "" : (isEphemeral ? "memory" : "disk");
  const leaseTtl = deliveryKind === "memory" && r.lease_ttl > 0 ? +r.lease_ttl : 0;
  const title = kind === "bundle" ? "批量请求（#bundle）" : kind === "item_list" ? "条目清单" : trimmedItem;
  const reasons = {
    unknown_mode: "桌面端不支持该请求模式，请在手机上批准",
    malformed: "保留条目名格式不规范，已拒绝批准",
  };
  let blockReason = reasons[kind] || "";
  if (!blockReason && kind === "bundle" && deliveryKind === "disk") {
    blockReason = "包含落盘标记的批量请求不允许批准";
  }
  const requiresFreshPassword = kind === "sign"
    || (kind === "single" && deliveryKind === "disk")
    || ((kind === "bundle" || kind === "single") && deliveryKind === "memory" && leaseTtl > 0);
  return {
    kind,
    title,
    deliveryKind,
    target: String(r.target || "").trim(),
    leaseTtl,
    revocable: false,
    leaseOptions: [],
    items: Array.isArray(r.items) ? r.items : [],
    approvable: !blockReason,
    blockReason,
    requiresFreshPassword: !blockReason && requiresFreshPassword,
  };
}

function pendingCard(r, freshIds) {
  const ttl = r.ttl > 0 ? r.ttl : 300;
  const card = normalizeCard(r);
  const isSignReq = card.kind === "sign";
  const isUnsupportedMode = card.kind === "unknown_mode";
  const isItemsReq = card.kind === "item_list";
  const isBundleReq = card.kind === "bundle";
  const isMalformedReq = card.kind === "malformed";
  const isEphemeral = card.deliveryKind === "memory";
  const isFileDelivery = !isSignReq && !isUnsupportedMode && !isItemsReq && !isBundleReq && !isMalformedReq && card.deliveryKind === "disk";
  const leaseLabel = isEphemeral ? fmtLeaseTtl(card.leaseTtl) : "";
  const leasePick = card.revocable && card.leaseOptions.length > 1 && B.has("approveLease");
  const items = card.items;
  const leaseDefault = leasePick ? card.leaseTtl : 0;
  const showPw = card.requiresFreshPassword || leaseDefault > 0;
  const pwInput = (showPw || leasePick)
    ? `<input type="password" class="input approve-password" placeholder="输入库密码确认" aria-label="输入解锁密码确认" autocomplete="current-password"${showPw ? "" : " hidden"}>`
    : "";

  const metaParts = [
    `<div><dt>来源</dt><dd class="mono">${esc(r.requester || "?")}</dd></div>`,
    `<div><dt>用途</dt><dd>${esc(r.purpose || "未说明")}</dd></div>`,
  ];
  if (isSignReq) {
    if (r.ssh_user) metaParts.push(`<div><dt>SSH 账号</dt><dd class="mono">${esc(r.ssh_user)}</dd></div>`);
    if (r.cert_ttl > 0) metaParts.push(`<div><dt>证书有效期</dt><dd>${esc(fmtLeaseTtl(r.cert_ttl))}</dd></div>`);
  } else if (!isItemsReq && !isUnsupportedMode && !isMalformedReq) {
    if (isFileDelivery) {
      metaParts.push(`<div><dt>交付方式</dt><dd class="danger-text">落盘写入（会留在本机磁盘）</dd></div>`);
    } else if (isEphemeral) {
      metaParts.push(`<div><dt>交付方式</dt><dd class="ok">不落盘（仅交给子进程）</dd></div>`);
    } else {
      metaParts.push(`<div><dt>交付方式</dt><dd class="danger-text">非临时交付</dd></div>`);
    }
    if (card.target) {
      metaParts.push(`<div><dt>目标路径</dt><dd class="mono">${esc(card.target)}</dd></div>`);
    } else if (isFileDelivery) {
      metaParts.push(`<div><dt>目标路径</dt><dd class="warn">未指定路径（落盘）</dd></div>`);
    }
    if (leaseLabel) {
      metaParts.push(`<div><dt>免批租约</dt><dd>${esc(card.revocable ? `请求最长 ${leaseLabel}，可吊销` : leaseLabel)}</dd></div>`);
    }
  }
  const meta = metaParts.join("\n    ");

  const chipList = [];
  if (isSignReq) chipList.push(`<span class="chip warn-chip">SSH 签名</span>`);
  if (isUnsupportedMode) chipList.push(`<span class="chip warn-chip">未知模式</span>`);
  if (isMalformedReq) chipList.push(`<span class="chip danger-chip">保留名异常</span>`);
  if (isFileDelivery) chipList.push(`<span class="chip danger-chip">落盘写入</span>`);
  // 「不落盘」已经写在交付方式一栏，不再重复挂小标。
  if (leaseLabel) chipList.push(`<span class="chip warn-chip">${card.revocable ? "可吊销租约" : "租约"} ${esc(leaseLabel)}</span>`);
  if (items.length > 0) chipList.push(`<span class="chip accent">${items.length} 条变量</span>`);
  const chips = chipList.join(" ");

  const itemsBlock = items.length > 0
    ? `<div class="req-items"><div class="req-items-title">请求条目</div><ul>${
        items.map((it) => {
          const fieldSuffix = it.field ? ` <span class="muted">(${esc(it.field)})</span>` : "";
          return `<li class="mono">${esc(it.env || "?")} = ${esc(it.item || "?")}${fieldSuffix}</li>`;
        }).join("")
      }</ul></div>`
    : "";

  const leaseBlock = leasePick
    ? `<div class="req-lease">
         <span class="req-lease-l">免认证时长</span>
         <div class="seg plain lease-seg" role="radiogroup" aria-label="免认证时长">${
           card.leaseOptions.map((o) => {
             const on = o.ttl === card.leaseTtl;
             return `<button type="button" role="radio" class="lease-opt${on ? " active" : ""}" aria-checked="${on}" data-lease="${o.ttl}">${esc(o.label)}</button>`;
           }).join("")
         }</div>
         <span class="req-lease-hint">仅不写磁盘生效，随时可在「设备」页吊销</span>
       </div>`
    : "";

  const body = !card.approvable
    ? `<div class="req-actions">
         <span class="small ${isFileDelivery || isMalformedReq ? "danger-text" : "muted"}">${esc(card.blockReason || "请在手机上批准")}</span>
         <button type="button" class="btn quiet danger deny-btn">拒绝</button>
       </div>`
    : isItemsReq
    ? `<div class="req-actions">
         <span class="small muted">请求条目清单，只有名称不含值</span>
         <button type="button" class="btn primary approve-btn">${ic("check")}批准并放出</button>
         <button type="button" class="btn quiet danger deny-btn">拒绝</button>
       </div>`
    : isSignReq
    ? `<div class="req-actions">
         <button type="button" class="btn primary approve-btn">${ic("check")}签发证书</button>
         <button type="button" class="btn quiet danger deny-btn">拒绝</button>
         <button type="button" class="linkbtn alt-toggle">换一条当 CA</button>
         ${pwInput}
       </div>
       <div class="req-alt" hidden>
         <select class="approve-item" aria-label="选哪条当 CA"></select>
       </div>`
    : isBundleReq
    ? `<div class="req-actions">
         <button type="button" class="btn primary approve-btn">${ic("check")}批准并放出</button>
         <button type="button" class="btn quiet danger deny-btn">拒绝</button>
         ${pwInput}
       </div>`
    : `<div class="req-actions">
         <button type="button" class="btn primary approve-btn">${ic("check")}批准并放出</button>
         <button type="button" class="btn quiet danger deny-btn">拒绝</button>
         <button type="button" class="linkbtn alt-toggle">换一条条目</button>
         ${pwInput}
       </div>
       <div class="req-alt" hidden>
         <select class="approve-item" aria-label="选哪条条目"></select>
         <div class="seg plain" role="group" aria-label="放出哪栏">
           <button type="button" class="seg-btn active" data-field="secret">密码</button>
           <button type="button" class="seg-btn" data-field="note">备注</button>
         </div>
       </div>`;
  const cardClasses = [
    "req-card",
    freshIds.includes(r.request_id) ? "fresh" : "",
    isFileDelivery ? "file-delivery" : "",
  ].filter(Boolean).join(" ");
  return `<article class="${cardClasses}" data-rid="${esc(r.request_id)}" data-exp="${esc(r.expires_at)}" data-ttl="${ttl}" data-fresh="${card.requiresFreshPassword ? "1" : "0"}" data-lease="${card.leaseTtl || 0}">
    <div class="req-top">
      <span class="req-item">${esc(card.title)}</span>
      <span class="req-ttl">${ic("clock")}<span data-countdown></span></span>
    </div>
    <dl class="req-meta">${meta}</dl>
    ${chips ? `<div class="req-chips">${chips}</div>` : ""}
    ${itemsBlock}
    ${leaseBlock}
    <div class="req-bar"><i></i></div>
    ${body}
  </article>`;
}

function bindCard(card, list) {
  const rid = card.dataset.rid;
  const r = list.find((x) => x.request_id === rid);
  const alt = card.querySelector(".req-alt");
  card.querySelector(".alt-toggle")?.addEventListener("click", () => {
    alt.hidden = !alt.hidden;
    if (!alt.hidden) { syncAltField(card); card.querySelector(".approve-item").focus(); }
  });
  alt?.querySelectorAll(".seg-btn").forEach((b) => {
    b.onclick = () => {
      alt.querySelectorAll(".seg-btn").forEach((x) => x.classList.remove("active"));
      b.classList.add("active");
    };
  });
  const leaseSeg = card.querySelector(".lease-seg");
  leaseSeg?.querySelectorAll(".lease-opt").forEach((b) => {
    b.onclick = () => {
      leaseSeg.querySelectorAll(".lease-opt").forEach((x) => {
        x.classList.toggle("active", x === b);
        x.setAttribute("aria-checked", String(x === b));
      });
      const pw = card.querySelector(".approve-password");
      if (pw) pw.hidden = !(card.dataset.fresh === "1" || Number(b.dataset.lease) > 0);
    };
  });
  card.querySelector(".approve-btn")?.addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    const item = alt && !alt.hidden ? alt.querySelector(".approve-item").value : "";
    const field = alt && !alt.hidden ? alt.querySelector(".seg-btn.active").dataset.field : (card.dataset.fieldDefault || "secret");
    const lease = leaseSeg ? Number(leaseSeg.querySelector('[aria-checked="true"]')?.dataset.lease || 0) : null;
    const pwInput = card.querySelector(".approve-password");
    const needsPw = !!pwInput && !pwInput.hidden;
    const password = pwInput ? pwInput.value : "";
    if (pwInput) pwInput.value = "";
    btn.disabled = true;
    try {
      if (needsPw) {
        const confirmedLease = lease !== null ? lease : (r.card?.kind === "bundle" || r.item === "#bundle" ? Number(card.dataset.lease || 0) : -1);
        await call("ApproveConfirmed", rid, item, field, confirmedLease, password);
      }
      else if (lease === null) await call("Approve", rid, item, field);
      else await call("ApproveWithLease", rid, item, field, lease);
      toast(lease > 0 ? `已放行 ${item || r.item}，${fmtLeaseTtl(lease)}内免认证` : `已放行 ${item || r.item}`);
      card.remove();
      refreshPending();
    } catch (e2) { btn.disabled = false; }
  });
  card.querySelector(".deny-btn")?.addEventListener("click", async (e) => {
    e.currentTarget.disabled = true;
    try { await call("Deny", rid); toast("已拒绝"); card.remove(); refreshPending(); }
    catch (e2) { e.currentTarget.disabled = false; }
  });
}

// 与 Android VaultField.defaultFor 同义：有密码放密码，没密码有备注放备注——
// 纯备注条目默认就放备注，批准端不用每次手切。
// 请求方指定了栏（CLI 的 --field）就以它为准：值存在备注里的条目，
// 不必每次都让用户手切。前端用 "secret"/"note"，协议用 "password"/"note"。
function fieldDefaultFor(name, requested) {
  if (requested === "note" || requested === "password") {
    return requested === "note" ? "note" : "secret";
  }
  const m = state.itemMetas?.get(name);
  if (m && !m.hasValue && m.hasNote) return "note";
  return "secret";
}

function syncAltField(card) {
  const alt = card.querySelector(".req-alt");
  if (!alt) return;
  const def = fieldDefaultFor(card.querySelector(".approve-item").value, card.dataset.fieldRequested);
  alt.querySelectorAll(".seg-btn").forEach((b) => b.classList.toggle("active", b.dataset.field === def));
}

async function fillItemSelects(wrap, list) {
  let metas = [];
  if (state.status?.vault_state === "unlocked") {
    metas = state.itemsLoaded ? state.items : await loadItems();
  }
  state.itemMetas = new Map(metas.map((m) => [m.key, m]));
  wrap.querySelectorAll(".req-card").forEach((card) => {
    const sel = card.querySelector(".approve-item");
    if (!sel) return;
    const request = list.find((r) => r.request_id === card.dataset.rid);
    const want = request?.item;
    sel.innerHTML = [want, ...metas.map((m) => m.key).filter((n) => n !== want)].map((n) => `<option>${esc(n)}</option>`).join("");
    card.dataset.fieldRequested = request?.field || "";
    card.dataset.fieldDefault = fieldDefaultFor(want, card.dataset.fieldRequested);
    sel.addEventListener("change", () => syncAltField(card));
  });
}

// 渲染差量：列表有焦点（正在选条目/按按钮）时跳过重绘，避免把交互打断。
async function renderPending(freshIds = []) {
  if (!state.status?.paired) return;
  const list = state.pending;
  const wrap = $("pending-list");
  const key = list.map((r) => [
    r.request_id, r.item, r.mode, r.delivery, r.target, r.lease_ttl, (r.items || []).length,
    r.card?.kind || "", r.card?.delivery_kind || "", r.card?.approvable ? "1" : "0", r.card?.block_reason || "", r.card?.lease_ttl || 0,
    r.lease_mode || "", r.card?.revocable ? "1" : "0", (r.card?.lease_options || []).length, r.card?.requires_fresh_password ? "1" : "0",
  ].join(":")).join("|");
  if (!list.length) {
    wrap.innerHTML = `<div class="empty inline"><div><div class="ico">${ic("shield")}</div><h2>现在没有等待批准的请求</h2>
      <p>窗口留在托盘；新请求到达时自动弹出并提醒。</p></div></div>`;
    lastPendingKey = key;
    return;
  }
  const active = document.activeElement;
  const interacting = !!(active && wrap.contains(active) && !active.classList.contains("req-card"));
  if (key !== lastPendingKey && !interacting) {
    wrap.innerHTML = list.map((r) => pendingCard(r, freshIds)).join("");
    wrap.querySelectorAll(".req-card").forEach((c) => bindCard(c, list));
    const leadCard = markLeadApprove(wrap);
    await fillItemSelects(wrap, list);
    tickCountdowns();
    // 焦点落在最先到期的那张主卡片本身而非批准按钮：窗口自动弹出时误按 Enter 不至于直接放密码，
    // 且卡片高亮边框跟着主操作按钮走，不会固定留在第一张卡上。
    const fresh = (leadCard && leadCard.classList.contains("fresh") ? leadCard : null) || wrap.querySelector(".req-card.fresh");
    if (fresh && freshIds.length) { fresh.setAttribute("tabindex", "-1"); fresh.focus(); }
    lastPendingKey = key;
  }
  tickCountdowns();
}

// 每屏一个主操作：最先到期的那张用实心主按钮，其余用浅底次按钮。
function markLeadApprove(wrap) {
  const btns = [...wrap.querySelectorAll(".req-card .approve-btn")];
  const at = (b) => { const t = new Date(b.closest(".req-card").dataset.exp).getTime(); return Number.isFinite(t) ? t : Infinity; };
  const lead = btns.reduce((a, b) => (!a || at(b) < at(a) ? b : a), null);
  const leadCard = lead ? lead.closest(".req-card") : null;
  btns.forEach((b) => { b.classList.toggle("primary", b === lead); b.classList.toggle("btn-soft", b !== lead); });
  wrap.querySelectorAll(".req-card").forEach((c) => c.classList.toggle("lead", c === leadCard));
  return leadCard;
}

// 1 秒滴答：只更新倒计时文字和进度条，不动 DOM 结构。
function tickCountdowns() {
  const now = Date.now();
  document.querySelectorAll(".req-card").forEach((card) => {
    const left = Math.round((new Date(card.dataset.exp).getTime() - now) / 1000);
    const total = +card.dataset.ttl || 300;
    const label = card.querySelector("[data-countdown]");
    const bar = card.querySelector(".req-bar");
    const fill = bar?.querySelector("i");
    if (!Number.isFinite(left)) {
      if (label) label.textContent = "--:--";
      return;
    }
    if (label) label.textContent = fmtTtl(left);
    if (fill) fill.style.width = `${Math.max(0, Math.min(100, (left / total) * 100))}%`;
    const urgent = left <= 60;
    bar?.classList.toggle("urgent", urgent);
    card.querySelector(".req-ttl")?.classList.toggle("urgent", urgent);
  });
}
setInterval(tickCountdowns, 1000);

async function refreshPending() {
  if (!state.status?.paired) return;
  let list = [];
  const wasOnline = brokerOnline;
  try { list = await A.Pending(); brokerOnline = true; }
  catch (e) {
    brokerOnline = false;
    if (wasOnline) { renderNav(); if (page === "library") renderLibPanes(); }
    return;
  }
  const prev = new Set(state.pending.map((r) => r.request_id));
  const freshIds = list.filter((r) => !prev.has(r.request_id)).map((r) => r.request_id);
  const changed = list.length !== state.pending.length || freshIds.length > 0 || !wasOnline;
  state.pending = list;
  if (changed) {
    renderNav();
    if (page === "library") renderLibPanes();
  }
  if (page === "approve") renderPending(freshIds);
}


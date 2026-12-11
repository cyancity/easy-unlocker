"use strict";

// detail.js：凭据详情。按类别换字段模板；值默认打码，按住才向后端要一次，松开即从界面清掉。

const MASK = "••••••••";

function copyMainBtn(label, field) {
  return `<button type="button" class="btn btn-sm btn-soft" data-copy-secret="${field}" aria-label="复制${label}" title="复制${label}"><span class="swap"><span class="s1">${ic("copy")}<span>复制${label}</span></span><span class="s2" aria-hidden="true">${ic("check")}<span>已复制</span></span></span></button>`;
}

function copyPlainBtn(label, text) {
  return `<button type="button" class="icon-btn" data-copy-plain="${esc(text)}" aria-label="复制${label}" title="复制${label}">${ic("copy")}</button>`;
}

function secretRow(it, label, field, opts) {
  const o = opts || {};
  const mask = o.mask || (MASK + (it.tail ? " " + it.tail : ""));
  let acts = "";
  if (!o.noReveal && B.has("reveal")) acts += holdBtn(field, label);
  acts += copyMainBtn(label, field);
  return `<div class="f-row key-row"><span class="f-label">${label}</span><span class="val"><span class="secret${o.plain ? " plain" : ""}"><span class="mask">${esc(mask)}</span><span class="real"></span></span>${o.note ? `<span class="hint-line">${o.note}</span>` : ""}</span><span class="f-acts">${acts}</span></div>`;
}

function textRow(label, value, mono, copy) {
  if (!value) return "";
  return `<div class="f-row"><span class="f-label">${label}</span><span class="val one${mono ? " mono" : ""}" title="${esc(value)}">${esc(value)}</span><span class="f-acts">${copy ? copyPlainBtn(label, value) : ""}</span></div>`;
}

function noteRow(it) {
  if (!it.hasNote) return "";
  const reveal = B.has("reveal") ? holdBtn("note", "备注") : "";
  return `<div class="f-row"><span class="f-label">备注</span><span class="val"><span class="secret plain"><span class="mask">已存一段备注</span><span class="real"></span></span></span><span class="f-acts">${reveal}<button type="button" class="icon-btn" data-copy-secret="note" aria-label="复制备注" title="复制备注">${ic("copy")}</button></span></div>`;
}

const holdBtn = (field, label) => `<button type="button" class="btn btn-sm btn-ghost hold" data-hold="${field}" aria-label="按住显示${label}" title="按住显示${label}">${ic("eye")}<span>按住显示</span></button>`;

function recoverySummary(it) {
  const used = it.recoveryUsed || 0;
  return `${fmtNum(it.recoveryTotal)} 个${used ? `，用掉 ${fmtNum(used)} 个` : ""}`;
}

function recoveryRow(it) {
  const can = B.has("reveal");
  return `<div class="f-row codes-row"><span class="f-label">恢复码</span><span class="val"><span class="secret plain codes"><span class="mask">${esc(recoverySummary(it))}</span><span class="real"></span></span>${can ? "" : '<span class="hint-line">恢复码在手机上看</span>'}</span><span class="f-acts">${can ? holdBtn("recovery", "恢复码") : ""}</span></div>`;
}

function revealText(field, v) {
  if (field !== "recovery") return String(v ?? "");
  const list = Array.isArray(v) ? v : String(v ?? "").split("\n");
  return list.map((c) => (c && typeof c === "object" ? `${str(c.code)}${c.used ? "（已用）" : ""}` : String(c ?? "").trim())).filter(Boolean).join("\n");
}

function fieldsHtml(it) {
  const c = catOf(it.cat);
  let h = "";
  if (it.hasValue) {
    if (it.cat === "key") h += secretRow(it, c.secret, "secret", { noReveal: true, plain: true, mask: "私钥不在屏幕上显示", note: "复制后 30 秒自动清空剪贴板" });
    else h += secretRow(it, c.secret, "secret", it.cat === "totp" ? { mask: "••• •••" } : null);
  } else if (it.hasNote) {
    h += secretRow(it, "备注", "note", { plain: true, mask: "已存一段备注" });
  }
  if (it.hasValue) h += noteRow(it);
  if (it.cat === "login") h += textRow("用户名", it.username, false, true) + textRow("网站", it.site);
  if (it.cat === "totp") h += textRow("对应账号", [it.username, it.site].filter(Boolean).join("，")) + (it.recoveryTotal ? recoveryRow(it) : "");
  if (it.cat === "api" || it.cat === "token") h += textRow("变量名", it.varName, true, true);
  if (it.cat === "token") {
    h += textRow("能做什么", it.scope);
    const exp = expiryInfo(it.expiresAt);
    if (exp) h += `<div class="f-row"><span class="f-label">有效期</span><span class="val">${exp.warn ? `<span class="chip warn">${ic("alert")}${esc(exp.text)}</span>` : esc(exp.text)}</span><span class="f-acts"></span></div>`;
  }
  if (it.cat === "db") h += textRow("主机", it.host, true, true) + textRow("端口", it.port, true) + textRow("用户名", it.username, true, true) + textRow("库名", it.database, true) + textRow("变量名", it.varName, true, true);
  if (it.cat === "key") h += textRow("公钥指纹", it.fingerprint, true, true) + textRow("类型", it.keyType) + textRow("文件位置", it.keyPath, true);
  h += textRow("别名", it.aliases.join("、"), true);
  return h ? `<div class="fields">${h}</div>` : "";
}

function purposeHtml(it) {
  const note = it.purpose;
  let h = `<div class="section"><h3>用途</h3>`;
  if (lib.editNote) {
    return h + `<div class="note-box note-edit"><label class="sr" for="note-ta">用途</label><textarea id="note-ta">${esc(note)}</textarea><div class="note-foot"><span class="grow"></span><button type="button" class="btn btn-sm btn-ghost" data-act="note-cancel">取消</button><button type="button" class="btn btn-sm btn-ghost" data-act="note-save">${ic("check")}保存用途</button></div></div></div>`;
  }
  const src = !note ? "" : it.purposeSource === "user" ? `<span class="chip">${ic("pencil")}你改过</span>`
    : it.purposeSource === "auto" ? `<span class="chip">${ic("code")}自动写的</span><span>依据是代码里的用法</span>` : "";
  const edit = B.has("setPurpose") ? `<button type="button" class="btn btn-sm btn-text" data-act="note-edit">${ic("pencil")}${note ? "改用途" : "写用途"}</button>` : "";
  h += `<div class="note-box"><p class="note-text${note ? "" : " muted"}">${note ? esc(note) : "代码里没找到它的用法，还没写用途。"}</p>`;
  if (src || edit) h += `<div class="note-foot">${src}<span class="grow"></span>${edit}</div>`;
  return h + "</div></div>";
}

function usageHtml(it) {
  if (!it.usages.length) return "";
  // 每条两行：项目名加机器小标；下面是「文件:行号」，等宽灰字，太长从中间省略
  return `<div class="section"><h3>谁在用它</h3><div class="fields">${it.usages.map((u) => {
    const path = u.path + (u.line ? `:${u.line}` : "");
    return `<div class="usage"><div class="u1"><span class="proj" title="${esc(u.project)}">${esc(u.project)}</span>${u.machine ? `<span class="chip" title="${esc(u.machine)}">${esc(u.machine)}</span>` : ""}</div><span class="usage-path" title="${esc(path)}">${splitPath(path)}</span></div>`;
  }).join("")}</div></div>`;
}

function howHtml(it) {
  let h = `<div class="section"><h3>怎么取用</h3><div class="fields">`;
  if (it.cat === "api" || it.cat === "token" || it.cat === "db") {
    const cmd = `easyGet env ${it.key} --exec '<你的命令>'`;
    h += `<div class="how">${ic("terminal")}<div class="grow"><div>脚本这样取，每次都要你批准：</div><div class="mono-block"><code>${esc(cmd)}</code>${copyPlainBtn("取用命令", cmd)}</div></div></div>`;
  } else {
    h += `<div class="how">${ic("copy")}<div>复制后 30 秒自动清空剪贴板。</div></div>`;
  }
  const last = it.lastUsedNote || (it.lastUsedAt ? `${relTime(it.lastUsedAt)}取用过` : "还没被取用过");
  return h + `<div class="how">${ic("clock")}<div>最近：${esc(last)}</div></div></div></div>`;
}

function detailHtml(it) {
  const c = catOf(it.cat);
  let h = `<div class="m-back glass"><button type="button" class="btn btn-text" data-act="mclose">${ic("left")}返回</button></div>`;
  h += `<div class="d-head">${monoTile(it, true)}<div class="grow"><h2 class="selectable">${esc(it.name)}</h2><div class="meta">${catDot(it.cat)}<span>${c.name}${it.vendor ? "，" + esc(it.vendor) : ""}</span></div></div></div>`;
  const pend = pendingFor(it.key);
  if (pend.length) {
    const who = pend[0].requester ? `${esc(pend[0].requester)} 正在等这条` : "有请求正在等这条";
    h += `<div class="notice warn d-notice">${ic("clock")}<div class="grow">${who}${pend[0].purpose ? "：" + esc(pend[0].purpose) : "。"}</div><button type="button" class="btn btn-sm btn-ghost" data-act="goapprove">去批准</button></div>`;
  }
  h += `<div class="section">${fieldsHtml(it)}</div>`;
  return h + purposeHtml(it) + usageHtml(it) + howHtml(it);
}

function flashDone(btn) {
  btn.classList.add("done");
  if (btn.classList.contains("icon-btn")) {
    const prev = btn.innerHTML;
    btn.innerHTML = ic("check");
    setTimeout(() => { btn.classList.remove("done"); btn.innerHTML = prev; }, 1600);
    return;
  }
  setTimeout(() => btn.classList.remove("done"), 1600);
}

async function detailClick(t) {
  const d = t.dataset;
  const it = currentItem();
  if (!it) return;
  if (d.copySecret) {
    if (t.classList.contains("done")) return;
    try {
      await B.copySecret(it.key, d.copySecret);
      flashDone(t);
      announce("已复制，30 秒后清空剪贴板");
      toast("已复制，30 秒后清空剪贴板");
    } catch (e) { /* call() 已提示 */ }
    return;
  }
  if (d.copyPlain !== undefined) {
    try { await B.copyPlain(d.copyPlain); flashDone(t); announce("已复制"); } catch (e) { toast(errText(e), true); }
    return;
  }
  if (d.act === "note-edit") {
    lib.editNote = true;
    renderLibDetail();
    const ta = $("note-ta");
    if (ta) { ta.focus(); ta.setSelectionRange(ta.value.length, ta.value.length); }
  } else if (d.act === "note-cancel") {
    lib.editNote = false;
    renderLibDetail();
  } else if (d.act === "note-save") {
    const v = $("note-ta").value.trim();
    t.disabled = true;
    try {
      await B.setPurpose(it.key, v);
      const base = state.items.find((x) => x.key === it.key);
      [base, lib.detail].forEach((o) => { if (o && o.key === it.key) { o.purpose = v; o.purposeSource = v ? "user" : ""; } });
      lib.editNote = false;
      toast("用途已保存");
      renderLibDetail();
    } catch (e) { t.disabled = false; toast(errText(e), true); }
  }
}

// 按住显示：按下时向后端要一次值放进界面，松开立刻藏起并清掉文字。
let holdSeq = 0;
async function holdOn(btn) {
  const row = btn.closest(".f-row");
  const it = currentItem();
  if (!row || !it || btn.classList.contains("holding")) return;
  const seq = ++holdSeq;
  btn.classList.add("holding");
  btn.querySelector("span").textContent = "松开就藏起来";
  try {
    const v = await B.reveal(it.key, btn.dataset.hold);
    if (seq !== holdSeq || !btn.classList.contains("holding")) return;
    const real = row.querySelector(".real"), text = revealText(btn.dataset.hold, v);
    if (btn.dataset.hold === "recovery") real.replaceChildren(...text.split("\n").map((t) => Object.assign(document.createElement("span"), { textContent: t })));
    else real.textContent = text;
    row.classList.add("revealed");
  } catch (e) {
    holdOff(btn);
    toast(errText(e), true);
  }
}

function holdOff(btn) {
  const row = btn.closest(".f-row");
  holdSeq++;
  btn.classList.remove("holding");
  const label = btn.querySelector("span");
  if (label) label.textContent = "按住显示";
  if (!row) return;
  row.classList.remove("revealed");
  const real = row.querySelector(".real");
  if (real) real.textContent = "";
}

function releaseHolds() {
  holdSeq++;
  document.querySelectorAll(".hold.holding").forEach(holdOff);
  document.querySelectorAll(".f-row.revealed").forEach((row) => {
    row.classList.remove("revealed");
    const real = row.querySelector(".real");
    if (real) real.textContent = "";
  });
}

function bindHold(root) {
  root.addEventListener("pointerdown", (e) => {
    const h = e.target.closest("[data-hold]");
    if (!h) return;
    e.preventDefault();
    if (h.setPointerCapture) h.setPointerCapture(e.pointerId);
    holdOn(h);
  });
  ["pointerup", "pointercancel", "visibilitychange"].forEach((n) => document.addEventListener(n, releaseHolds));
  window.addEventListener("blur", releaseHolds);
  root.addEventListener("focusout", (e) => {
    const h = e.target.closest && e.target.closest("[data-hold]");
    if (h && h.classList.contains("holding")) holdOff(h);
  });
  root.addEventListener("keydown", (e) => {
    const h = e.target.closest && e.target.closest("[data-hold]");
    if (h && (e.key === " " || e.key === "Enter")) { e.preventDefault(); if (!e.repeat) holdOn(h); }
  });
  root.addEventListener("keyup", (e) => { if (e.key === " " || e.key === "Enter") releaseHolds(); });
}

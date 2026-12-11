"use strict";

// 启动期错误可视化：boot 之前没有任何 UI 可依赖，直接铺横幅（发布版也保留，错误必可见）。
function bootBanner(text, bottom) {
  const el = document.createElement("pre");
  el.style.cssText = `position:fixed;inset:auto 0 ${bottom}px 0;z-index:999;margin:0;padding:10px 14px;background:var(--boot-err);color:var(--on-accent);font:14px/1.5 var(--mono);white-space:pre-wrap`;
  el.textContent = text;
  document.body.appendChild(el);
}
window.addEventListener("error", (e) => {
  bootBanner("JS error: " + (e.message || "?") + " @ " + (e.filename || "") + ":" + (e.lineno || 0), 0);
});
window.addEventListener("unhandledrejection", (e) => {
  bootBanner("unhandled rejection: " + String((e.reason && e.reason.message) || e.reason), 44);
});

// ui.js：与业务无关的界面原语。Wails 绑定、$、esc、图标、提示条、对话框、选中胶囊、格式化。

const A = window.go && window.go.main && window.go.main.App;

const $ = (id) => document.getElementById(id);
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) =>
  ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
// 品牌标：28px 显示的扁平版应用图标，按屏幕倍率取 1x/2x/3x。
const BRAND_MARK = `<img class="brand-mark" src="brand-28.png" srcset="brand-28.png 1x, brand-56.png 2x, brand-84.png 3x" width="28" height="28" alt="">`;
const ic = (name, cls) => `<svg class="ic${cls ? " " + cls : ""}" aria-hidden="true"><use href="#i-${name}"/></svg>`;
const fmtNum = (n) => Number(n || 0).toLocaleString("en-US");
const mq = (q) => !!(window.matchMedia && window.matchMedia(q).matches);
const reduceMotion = () => mq("(prefers-reduced-motion: reduce)");
const isNarrow = () => mq("(max-width: 760px)");

function announce(text) {
  const live = $("live");
  if (!live) return;
  live.textContent = "";
  setTimeout(() => { live.textContent = text; }, 30);
}

// ---------- 提示条 / 对话框 ----------

function toast(msg, isErr) {
  const root = $("toast-root");
  const t = document.createElement("div");
  t.className = "toast glass thick float" + (isErr ? " err" : "");
  t.setAttribute("role", isErr ? "alert" : "status");
  t.innerHTML = ic(isErr ? "alert-circle" : "check") + `<span>${esc(msg)}</span>`;
  root.appendChild(t);
  while (root.children.length > 3) root.firstChild.remove();
  setTimeout(() => { t.classList.add("leaving"); setTimeout(() => t.remove(), 220); }, 3200);
}

function errText(e) {
  return String((e && e.message) || e || "调用失败").replace(/^Error:\s*/, "");
}

function call(fn, ...args) {
  if (!A || typeof A[fn] !== "function") {
    const msg = "桌面端还没准备好，稍后再试";
    toast(msg, true);
    return Promise.reject(new Error(msg));
  }
  return A[fn](...args).catch((e) => {
    const msg = errText(e);
    toast(msg, true);
    throw new Error(msg);
  });
}

function mountDialog(title, inner) {
  const root = $("dialog-root");
  root.innerHTML = `<div class="dialog-mask"><div class="dialog glass thick float" role="dialog" aria-modal="true" aria-label="${esc(title)}">
    <h2>${esc(title)}</h2>${inner}</div></div>`;
  return root;
}

// 确认对话框：resolve(true) 表示确认。Esc 或点遮罩等于取消。
function dialog({ title, body, confirmText, danger, hideCancel }) {
  return new Promise((resolve) => {
    const root = mountDialog(title, `<div class="body">${body}</div>
      <div class="actions">
        ${hideCancel ? "" : '<button type="button" class="btn btn-ghost" data-act="cancel">取消</button>'}
        <button type="button" class="btn ${danger ? "btn-danger" : "btn-primary"}" data-act="ok">${esc(confirmText || "好")}</button>
      </div>`);
    const done = (v) => { root.innerHTML = ""; document.removeEventListener("keydown", onKey); resolve(v); };
    const onKey = (e) => { if (e.key === "Escape") done(false); if (e.key === "Enter") done(true); };
    document.addEventListener("keydown", onKey);
    root.querySelector('[data-act="cancel"]')?.addEventListener("click", () => done(false));
    root.querySelector('[data-act="ok"]').onclick = () => done(true);
    root.querySelector(".dialog-mask").onclick = (e) => { if (e.target === e.currentTarget) done(false); };
    root.querySelector('[data-act="ok"]').focus();
  });
}

// 单行输入对话框：resolve(输入值) 或 resolve(null) 表示取消。
function dialogPrompt({ title, label, value }) {
  return new Promise((resolve) => {
    const root = mountDialog(title, `<form><label class="field-l" for="dlg-input">${esc(label)}</label>
        <input type="text" id="dlg-input" class="input" value="${esc(value || "")}" /></form>
      <div class="actions">
        <button type="button" class="btn btn-ghost" data-act="cancel">取消</button>
        <button type="button" class="btn btn-primary" data-act="ok">保存</button>
      </div>`);
    const input = root.querySelector("#dlg-input");
    input.focus(); input.select();
    const done = (v) => { root.innerHTML = ""; document.removeEventListener("keydown", onKey); resolve(v); };
    const onKey = (e) => { if (e.key === "Escape") done(null); };
    document.addEventListener("keydown", onKey);
    root.querySelector("form").onsubmit = (e) => { e.preventDefault(); done(input.value.trim()); };
    root.querySelector('[data-act="cancel"]').onclick = () => done(null);
    root.querySelector('[data-act="ok"]').onclick = () => done(input.value.trim());
  });
}

// ---------- 液态玻璃选中胶囊：滑动并沿方向拉伸 1.06 再收回 ----------

const lensMemo = {};
function moveLens(container, target, axis) {
  if (!container) return;
  let lens = container.querySelector(":scope > .lens");
  if (!target) { if (lens) lens.style.opacity = "0"; return; }
  const key = container.id || "";
  if (!lens) {
    lens = document.createElement("span");
    lens.className = "lens";
    lens.setAttribute("aria-hidden", "true");
    container.prepend(lens);
    if (key && lensMemo[key]) lens.dataset.pos = lensMemo[key];
  }
  lens.style.opacity = "1";
  lens.style.width = target.offsetWidth + "px";
  lens.style.height = target.offsetHeight + "px";
  const to = `translate(${target.offsetLeft}px,${target.offsetTop}px)`;
  const from = lens.dataset.pos;
  lens.style.transform = to;
  if (from && from !== to && !reduceMotion() && lens.animate) {
    const f = from.match(/-?[\d.]+/g), t = to.match(/-?[\d.]+/g);
    const mid = `translate(${(+f[0] + +t[0]) / 2}px,${(+f[1] + +t[1]) / 2}px) ${axis === "x" ? "scaleX(1.06)" : "scaleY(1.06)"}`;
    lens.animate([{ transform: from }, { transform: mid, offset: 0.5 }, { transform: to }],
      { duration: 250, easing: "cubic-bezier(0.22, 1, 0.36, 1)" });
  }
  lens.dataset.pos = to;
  if (key) lensMemo[key] = to;
}

// ---------- 格式化 ----------

function fmtTtl(sec) {
  sec = Math.max(0, sec);
  const m = Math.floor(sec / 60), s = sec % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

function relTime(iso) {
  if (!iso) return "还没用过";
  const ms = Date.now() - new Date(iso).getTime();
  if (!Number.isFinite(ms)) return "还没用过";
  if (ms < 60e3) return "刚刚";
  if (ms < 3600e3) return `${Math.floor(ms / 60e3)} 分钟前`;
  if (ms < 86400e3) return `${Math.floor(ms / 3600e3)} 小时前`;
  return fmtWhen(iso);
}

// 今天 14:02 / 12 月 8 日 / 2025 年 3 月 1 日
function fmtWhen(iso) {
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return "";
  const now = new Date();
  const hm = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  if (d.toDateString() === now.toDateString()) return `今天 ${hm}`;
  if (d.getFullYear() === now.getFullYear()) return `${d.getMonth() + 1} 月 ${d.getDate()} 日`;
  return `${d.getFullYear()} 年 ${d.getMonth() + 1} 月 ${d.getDate()} 日`;
}

// 按字形取首字（emoji、组合字不拆半）。
function firstGlyph(s) {
  const t = String(s || "").trim();
  if (!t) return "?";
  if (window.Intl && Intl.Segmenter) {
    const it = new Intl.Segmenter("zh", { granularity: "grapheme" }).segment(t)[Symbol.iterator]().next();
    if (!it.done) return it.value.segment.toUpperCase();
  }
  return Array.from(t)[0].toUpperCase();
}

// 路径中间截断：目录部分可省略，文件名和行号永远完整。
function splitPath(p) {
  const s = String(p || "");
  let i = s.lastIndexOf("/");
  if (i < 0) i = s.lastIndexOf("\\");
  if (i < 0) return `<span class="ut">${esc(s)}</span>`;
  return `<span class="uh">${esc(s.slice(0, i + 1))}</span><span class="ut">${esc(s.slice(i + 1))}</span>`;
}

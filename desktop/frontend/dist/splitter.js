"use strict";

// splitter.js：凭据库列表和详情之间的分割线。拖动、左右键调列表宽度，双击回默认宽度。
// 只往本机存一个数字（列表宽度，像素）；上下限来自 tokens.css 的 --list-min / --detail-min，
// CSS 里的 clamp 也按同一对令牌兜底，所以缩窗时详情栏不会被挤出横向滚动。

const LW_KEY = "eu.listWidth";
const LW_STEP = 16;
const LW_STEP_BIG = 64;

function lwSaved() {
  try {
    const n = Math.round(Number(localStorage.getItem(LW_KEY)));
    return n > 0 ? n : 0;
  } catch { return 0; }
}

function lwSave(n) {
  try {
    if (n) localStorage.setItem(LW_KEY, String(Math.round(n)));
    else localStorage.removeItem(LW_KEY);
  } catch { /* 存不了就只在本次生效 */ }
}

function lwPx(name) {
  return parseFloat(getComputedStyle(document.documentElement).getPropertyValue(name)) || 0;
}

// 当前窗口下列表能取的范围：最小 --list-min，最大 --list-max，且让详情栏至少留 --detail-min。
function lwBounds() {
  const box = document.querySelector("#page-library > .content");
  const total = box ? box.clientWidth : 0;
  const min = lwPx("--list-min");
  return { min, max: Math.max(min, Math.min(lwPx("--list-max"), total - lwPx("--detail-min"))) };
}

function lwClamp(n, b) { return Math.min(b.max, Math.max(b.min, Math.round(n))); }

function lwApply(n) {
  const root = $("page-library");
  if (!root) return;
  if (n) root.style.setProperty("--list-user", `${n}px`);
  else root.style.removeProperty("--list-user");
  lwSync();
}

// 分割线的 aria 数值跟着实际宽度走（CSS clamp 之后的宽度）。
function lwSync() {
  const sep = document.querySelector(".lib-split");
  const list = $("lib-list");
  if (!sep || !list) return;
  const b = lwBounds();
  sep.setAttribute("aria-valuemin", String(Math.round(b.min)));
  sep.setAttribute("aria-valuemax", String(Math.round(b.max)));
  sep.setAttribute("aria-valuenow", String(Math.round(list.getBoundingClientRect().width)));
}

function lwSet(n) {
  const v = lwClamp(n, lwBounds());
  lwSave(v);
  lwApply(v);
}

function lwReset() {
  lwSave(0);
  lwApply(0);
}

function splitterHtml() {
  return `<div class="lib-split" role="separator" aria-orientation="vertical" aria-controls="lib-list" aria-label="列表宽度，左右键调整，双击恢复默认" tabindex="0"></div>`;
}

function bindSplitter(root) {
  lwApply(lwSaved());
  root.addEventListener("pointerdown", (e) => {
    const sep = e.target.closest(".lib-split");
    if (!sep || e.button !== 0) return;
    e.preventDefault();
    sep.focus();
    const startX = e.clientX;
    const startW = $("lib-list").getBoundingClientRect().width;
    const b = lwBounds();
    let w = startW;
    sep.setPointerCapture(e.pointerId);
    document.body.classList.add("col-resizing");
    const move = (ev) => { w = lwClamp(startW + ev.clientX - startX, b); lwApply(w); };
    const up = () => {
      sep.removeEventListener("pointermove", move);
      sep.removeEventListener("pointerup", up);
      sep.removeEventListener("pointercancel", up);
      document.body.classList.remove("col-resizing");
      if (Math.round(w) !== Math.round(startW)) lwSave(w);
    };
    sep.addEventListener("pointermove", move);
    sep.addEventListener("pointerup", up);
    sep.addEventListener("pointercancel", up);
  });
  root.addEventListener("dblclick", (e) => { if (e.target.closest(".lib-split")) lwReset(); });
  root.addEventListener("keydown", (e) => {
    if (!e.target.closest(".lib-split")) return;
    const cur = $("lib-list").getBoundingClientRect().width;
    const step = e.shiftKey ? LW_STEP_BIG : LW_STEP;
    const b = lwBounds();
    const to = { ArrowLeft: cur - step, ArrowRight: cur + step, Home: b.min, End: b.max }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    lwSet(to);
  });
}

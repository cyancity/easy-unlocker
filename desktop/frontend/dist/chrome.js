"use strict";

// chrome.js：Windows 上的自绘标题栏。窗口无边框（main.go 的 Frameless），标题栏和内容融成一层：
// 拖动走 Wails 的 --wails-draggable（系统移动循环，保留拖到屏幕边贴靠和 Win+方向键），
// 双击空白处最大化或还原；关闭按钮只把窗口收进托盘，和系统关闭按钮的行为一致。
// 其他平台保留系统标题栏，这条不显示。

const RT = () => window.runtime || {};
let lastDown = { t: 0, x: 0, y: 0 };

function isDragTarget(el) {
  return !!el && getComputedStyle(el).getPropertyValue("--wails-draggable").trim() === "drag";
}

async function syncMaxIcon() {
  const rt = RT();
  if (typeof rt.WindowIsMaximised !== "function") return;
  const max = !!(await Promise.resolve(rt.WindowIsMaximised()).catch(() => false));
  const b = document.querySelector('.cap[data-win="max"]');
  if (!b) return;
  b.setAttribute("aria-label", max ? "还原" : "最大化");
  b.title = max ? "还原" : "最大化";
  b.querySelector("use").setAttribute("href", max ? "#cap-restore" : "#cap-max");
  document.documentElement.classList.toggle("win-max", max);
}

function winAction(kind) {
  const rt = RT();
  if (kind === "min" && rt.WindowMinimise) rt.WindowMinimise();
  else if (kind === "max" && rt.WindowToggleMaximise) { rt.WindowToggleMaximise(); setTimeout(syncMaxIcon, 120); }
  else if (kind === "close") {
    if (A && typeof A.CloseWindow === "function") A.CloseWindow();
    else if (rt.WindowHide) rt.WindowHide();
  }
}

function enableCustomChrome() {
  document.documentElement.classList.add("chrome-custom");
  $("titlebar").hidden = false;
  $("titlebar").addEventListener("click", (e) => {
    const b = e.target.closest("[data-win]");
    if (b) winAction(b.dataset.win);
  });
  // Wails 在第一次按下就进系统移动循环，第二次按下拿不到 dblclick，这里自己认双击。
  // 捕获阶段先于 Wails 的监听，认出双击就拦下，不再开始拖动。
  window.addEventListener("mousedown", (e) => {
    if (e.button !== 0 || !isDragTarget(e.target)) return;
    const now = Date.now();
    const near = Math.abs(e.clientX - lastDown.x) < 6 && Math.abs(e.clientY - lastDown.y) < 6;
    if (now - lastDown.t < 450 && near) {
      lastDown.t = 0;
      e.preventDefault();
      e.stopImmediatePropagation();
      winAction("max");
      return;
    }
    lastDown = { t: now, x: e.clientX, y: e.clientY };
  }, true);
  window.addEventListener("resize", () => { clearTimeout(enableCustomChrome.t); enableCustomChrome.t = setTimeout(syncMaxIcon, 80); });
  syncMaxIcon();
}

async function initChrome() {
  const rt = RT();
  if (typeof rt.Environment !== "function") return;
  try {
    const env = await rt.Environment();
    if (env && env.platform === "windows") enableCustomChrome();
  } catch (e) { /* 拿不到平台就用系统标题栏 */ }
}

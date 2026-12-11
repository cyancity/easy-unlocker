// Playwright 公共工具：起浏览器、注入模拟后端、打开 dist/index.html、收集报错、量溢出和字号。
import { chromium } from "playwright";
import { fileURLToPath, pathToFileURL } from "node:url";
import path from "node:path";

const here = path.dirname(fileURLToPath(import.meta.url));
export const DIST = path.resolve(here, "../dist");
export const MOCK = path.resolve(here, "mock-bridge.js");
export const INDEX_URL = pathToFileURL(path.join(DIST, "index.html")).href;

export async function launch() {
  return chromium.launch({ args: ["--disable-gpu", "--font-render-hinting=none"] });
}

// 打开一页：mock = { fixture, caps, ... }；返回 { page, errors }。
export async function openApp(browser, { width = 1280, height = 800, theme = "light", mock = {}, reducedMotion = "reduce" } = {}) {
  const context = await browser.newContext({ viewport: { width, height }, colorScheme: theme, reducedMotion, deviceScaleFactor: 1, locale: "zh-CN" });
  const page = await context.newPage();
  const errors = [];
  page.on("console", (m) => { if (m.type() === "error") errors.push("console.error: " + m.text()); });
  page.on("pageerror", (e) => errors.push("pageerror: " + e.message));
  await page.addInitScript((cfg) => { window.__EU_MOCK = cfg; }, Object.assign({ speed: 0.2 }, mock));
  await page.addInitScript({ path: MOCK });
  await page.goto(INDEX_URL);
  await page.waitForFunction(() => document.querySelector(".page.active"));
  return { page, context, errors };
}

export async function nav(page, key) {
  await page.evaluate((k) => navTo(k), key);
  await page.waitForTimeout(80);
}

// 水平溢出：文档、当前页和所有滚动容器都不能比视口宽。
export async function overflowReport(page) {
  return page.evaluate(() => {
    const out = [];
    const de = document.documentElement;
    if (de.scrollWidth > de.clientWidth + 1) out.push(`document ${de.scrollWidth}>${de.clientWidth}`);
    document.querySelectorAll(".page.active, .page.active .pane, .page.active .wiz-body, .page.active .ledger-body, .page.active .onb, .sidebar .nav").forEach((el) => {
      if (el.scrollWidth > el.clientWidth + 1) out.push(`${el.className || el.id} ${el.scrollWidth}>${el.clientWidth}`);
    });
    return out;
  });
}

// 可见文字的最小字号。唯一例外：凭据库列表的列表头、分组头 13px，行里的备注小标题和分类信息 12px。
export async function minFontReport(page) {
  return page.evaluate(() => {
    const bad = [];
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    let n;
    while ((n = walker.nextNode())) {
      if (!n.textContent.trim()) continue;
      const el = n.parentElement;
      if (!el || el.closest("svg, script, style, .sr")) continue;
      const r = el.getBoundingClientRect();
      if (!r.width || !r.height) continue;
      const fs = parseFloat(getComputedStyle(el).fontSize);
      const meta = (fs === 13 && el.closest(".list-head .t, .group-head")) || (fs === 12 && el.closest("#page-library .row .t2, #page-library .row .t3"));
      if (fs < 14 && !meta) bad.push(`${fs}px「${n.textContent.trim().slice(0, 16)}」`);
    }
    return bad;
  });
}

// 外部前端硬规：可点控件 pointer（禁用 not-allowed），外壳不可选，正文可选。
export async function g5Report(page) {
  return page.evaluate(() => {
    const bad = [];
    document.querySelectorAll("button, [role=tab], [role=radio], [data-sel], label[for], input[type=checkbox]").forEach((el) => {
      const r = el.getBoundingClientRect();
      if (!r.width || !r.height) return;
      const cur = getComputedStyle(el).cursor;
      const want = el.disabled ? "not-allowed" : "pointer";
      if (cur !== want) bad.push(`${el.tagName}.${el.className} cursor=${cur}`);
    });
    const us = getComputedStyle(document.body).userSelect;
    if (us !== "none") bad.push("body user-select=" + us);
    document.querySelectorAll(".val, .usage-path, .mono-block code, .payload, .note-text").forEach((el) => {
      const v = getComputedStyle(el).userSelect;
      if (v !== "text" && v !== "auto") bad.push(`${el.className} user-select=${v}`);
    });
    return bad;
  });
}

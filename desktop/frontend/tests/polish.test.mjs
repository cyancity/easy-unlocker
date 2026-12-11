// 2026-12-11 打磨回归：自绘标题栏、默认窗口和最小窗口不横向滚动、侧栏分类是凭据库子项、添加面板、导入账本收进抽屉。
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { launch, openApp, nav } from "./lib.mjs";

let browser;
before(async () => { browser = await launch(); });
after(async () => { await browser?.close(); });

// 当前页里所有能横向滚的容器（不只是登记过的几个）。
const hScroll = (page) => page.evaluate(() => [...document.querySelectorAll(".page.active, .page.active *")]
  .filter((el) => /auto|scroll/.test(getComputedStyle(el).overflowX) && el.scrollWidth > el.clientWidth + 1)
  .map((el) => `${el.id || el.className} ${el.scrollWidth}>${el.clientWidth}`));

test("Windows 上显示自绘标题栏：最小化、最大化、关闭收进托盘，双击拖动区切换最大化", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1280, height: 820 });
  await page.waitForSelector("#titlebar:not([hidden])");
  assert.ok(await page.evaluate(() => document.documentElement.classList.contains("chrome-custom")));
  await page.click('.cap[data-win="min"]');
  await page.click('.cap[data-win="max"]');
  await page.waitForFunction(() => document.querySelector('.cap[data-win="max"]').getAttribute("aria-label") === "还原");
  await page.click('.cap[data-win="close"]');
  const drag = await page.locator(".tb-drag").boundingBox();
  await page.mouse.click(drag.x + 40, drag.y + 10);
  await page.mouse.click(drag.x + 40, drag.y + 10);
  const log = await page.evaluate(() => window.__mockLog.filter((x) => x[0] === "win").map((x) => x[1]));
  assert.deepEqual(log, ["min", "toggle-max", "close", "toggle-max"]);
  assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector(".tb-drag")).getPropertyValue("--wails-draggable").trim()), "drag");
  assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector(".cap")).getPropertyValue("--wails-draggable").trim()), "no-drag");
  assert.deepEqual(errors, []);
  await context.close();
});

test("其他平台用系统标题栏，不画自绘标题栏", async () => {
  const { page, context } = await openApp(browser, { mock: { platform: "darwin" } });
  await page.waitForTimeout(150);
  assert.ok(await page.locator("#titlebar").isHidden());
  assert.ok(await page.locator(".sidebar .brand").isVisible());
  await context.close();
});

for (const [w, h] of [[960, 640], [1104, 720], [1280, 820], [1440, 900]]) {
  test(`凭据库 ${w}x${h}：每一类的详情都不横向滚动，工具条左区和列表栏同宽，侧栏名字不截断`, async () => {
    for (const fixture of ["default", "worst"]) {
      const { page, errors, context } = await openApp(browser, { width: w, height: h, mock: { fixture } });
      await nav(page, "library");
      const keys = await page.evaluate(() => {
        const seen = new Set();
        return state.items.filter((it) => !seen.has(it.cat) && seen.add(it.cat)).map((it) => it.key);
      });
      for (const key of keys) {
        await page.click(`[data-sel="${key}"]`);
        await page.waitForTimeout(60);
        assert.deepEqual(await hScroll(page), [], `${fixture} ${key} 在 ${w} 宽横向滚动`);
      }
      const [left, list] = await page.evaluate(() => [".lt-left", "#lib-list"].map((s) => Math.round(document.querySelector(s).getBoundingClientRect().width)));
      assert.ok(Math.abs(left - list) <= 1, `搜索区 ${left} 和列表栏 ${list} 不一样宽`);
      if (w >= 1024) assert.deepEqual(await page.evaluate(() => [...document.querySelectorAll(".nav-item .grow")].filter((g) => g.scrollWidth > g.clientWidth).map((g) => g.textContent)), [], "侧栏有名字被截断");
      assert.deepEqual(errors, []);
      await context.close();
    }
  });
}

test("侧栏：6 类是凭据库的子项，不写分组标题；选了分类时凭据库保持弱选中，列表头写分组说明", async () => {
  const { page, context } = await openApp(browser, {});
  await nav(page, "library");
  const side = await page.locator("#sidebar").innerText();
  assert.doesNotMatch(side, /你自己登录用|给程序和脚本用|其他/);
  assert.equal(await page.locator('.nav-subs .nav-item.sub').count(), 6);
  await page.click('.nav-item[data-nav="cat:api"]');
  assert.match(await page.locator('.nav-item[data-nav="library"]').getAttribute("class"), /parent-on/);
  assert.equal(await page.locator('.nav-item[data-nav="cat:api"]').getAttribute("aria-current"), "page");
  assert.match(await page.locator(".list-head").innerText(), /API 密钥 6 条 · 给程序和脚本用/);
  await context.close();
});

test("添加面板：在详情栏原位打开，保存后新行挂刚加，值不留在界面上；重名就地报错", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "library");
  await page.click('.lib-top [data-act="add"]');
  await page.waitForSelector("#lib-detail .add-panel");
  await page.selectOption("#add-cat", "api");
  await page.fill("#add-name", "OPENAI_API_KEY");
  await page.fill("#add-secret", "demo-typed-value");
  await page.click("#add-save");
  assert.match(await page.locator("#add-err").innerText(), /已经有「OPENAI_API_KEY」/);
  await page.fill("#add-name", "NEW_DEMO_KEY");
  await page.fill("#add-purpose", "演示用");
  await page.click("#add-save");
  await page.waitForSelector('[data-sel="NEW_DEMO_KEY"] .chip.ok');
  assert.match(await page.locator('[data-sel="NEW_DEMO_KEY"]').innerText(), /刚加/);
  assert.equal(await page.locator(".add-panel").count(), 0);
  assert.ok(!(await page.evaluate(() => document.body.innerHTML.includes("demo-typed-value"))), "保存后值还留在页面上");
  const add = await page.evaluate(() => window.__mockLog.filter((x) => x[0] === "add-item").pop());
  assert.deepEqual(add, ["add-item", "NEW_DEMO_KEY", "api"]);
  await page.click('.lib-top [data-act="add"]');
  await page.fill("#add-secret", "demo-typed-value");
  await page.evaluate(() => doLock());
  await page.waitForSelector("#page-lock.active");
  assert.ok(!(await page.evaluate(() => document.body.innerHTML.includes("demo-typed-value"))), "锁库后值还留在页面上");
  assert.deepEqual(errors, []);
  await context.close();
});

test("智能导入：单栏向导，账本默认收起成一行，点开是抽屉；步骤条在默认窗口不折行", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1104, height: 720 });
  await nav(page, "import");
  await page.waitForSelector("[data-act=scan]");
  assert.equal(await page.locator("#page-import .ledger").count(), 0);
  const steps = await page.locator(".steps").boundingBox();
  assert.ok(steps.height <= 32, `步骤条高 ${steps.height}，折行了`);
  await page.click("[data-act=ledger]");
  await page.waitForSelector(".ledger-sheet");
  assert.match(await page.locator(".ledger-sheet").innerText(), /原 \.env 文件只读，不改不删/);
  await page.keyboard.press("Escape");
  await page.click("[data-act=scan]");
  await page.waitForSelector("#imp-seg");
  const wraps = await page.evaluate(() => [...document.querySelectorAll(".q-row .seg button")].filter((b) => b.scrollHeight > b.clientHeight + 1 || b.getBoundingClientRect().height > 40).length);
  assert.equal(wraps, 0, "分段按钮折行了");
  assert.deepEqual(await hScroll(page), []);
  assert.deepEqual(errors, []);
  await context.close();
});

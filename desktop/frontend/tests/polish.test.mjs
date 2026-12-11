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
  // 隐藏的读屏播报区贴在窗口底边外，经典滚动条下不能因此冒出整页滚动条。
  assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).overflowY), "hidden");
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

test("打包字体含英文、数字、空格和标点，没装 Noto 的电脑上不会退回系统字体", async () => {
  const { page, context } = await openApp(browser, {});
  const ok = await page.evaluate(async () => {
    await document.fonts.load('400 14px "EU Sans SC"', "Aa09 ,.:;!?()-_/@#%&*+=<>[]{}'\"~`|$^");
    const f = [...document.fonts].find((x) => x.family.replace(/"/g, "") === "EU Sans SC");
    return f && f.status === "loaded";
  });
  assert.ok(ok, "EU Sans SC 没加载");
  // 用打包字体和一个必然缺字的回退字体各量一遍 ASCII 宽度：字体里没有 ASCII 时两者相同。
  const [a, b] = await page.evaluate(() => {
    const c = document.createElement("canvas").getContext("2d");
    const s = "The quick brown fox 0123456789 ,.;:!?()";
    c.font = '400 20px "EU Sans SC", monospace'; const w1 = c.measureText(s).width;
    c.font = "400 20px monospace"; const w2 = c.measureText(s).width;
    return [w1, w2];
  });
  assert.notEqual(Math.round(a), Math.round(b), "ASCII 字符没有走打包字体");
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

test("设计师复核：列表行 56、列表头 500、滚动条不超过 6px、抽屉不盖住窗口按钮、页面没有 1px 溢出、待批准字段行 44", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1104, height: 720 });
  await nav(page, "library");
  const m = await page.evaluate(() => {
    const list = document.querySelector("#lib-list");
    const de = document.documentElement;
    return {
      row: Math.round(document.querySelector("#lib-list .row:not(:has(.t3))").getBoundingClientRect().height), // 带备注的行多一行，见 listresize
      head: getComputedStyle(document.querySelector(".list-head .t")).fontWeight,
      gutter: list.offsetWidth - list.clientWidth - 1, // 减去左边 1px 分隔线
      root: de.scrollHeight - de.clientHeight,
    };
  });
  assert.equal(m.row, 56, "列表行高");
  assert.equal(m.head, "500", "列表头字重");
  assert.ok(m.gutter <= 6, `滚动条占 ${m.gutter}px`);
  assert.equal(m.root, 0, "页面比窗口高");
  await nav(page, "import");
  await page.click("[data-act=ledger]");
  await page.waitForSelector(".scrim.open");
  const hit = await page.evaluate(() => {
    const r = document.querySelector('.cap[data-win="close"]').getBoundingClientRect();
    return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)?.closest(".cap")?.dataset.win || "";
  });
  assert.equal(hit, "close", "抽屉打开时点不到关闭键");
  await page.keyboard.press("Escape");
  await nav(page, "approve");
  await page.waitForSelector(".req-meta dt");
  const rows = await page.evaluate(() => [...document.querySelectorAll(".req-meta dt")].map((e) => Math.round(e.getBoundingClientRect().height)));
  assert.ok(rows.length && rows.every((h) => h >= 44), `待批准字段行高 ${rows}`);
  assert.deepEqual(errors, []);
  await context.close();
});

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
  // 保存后选中新条目、详情是它、弹成功提示（R2-1：之前代次判断误把自己的结果当过期丢掉）。
  await page.waitForFunction(() => lib.sel === "NEW_DEMO_KEY");
  await page.waitForFunction(() => /NEW_DEMO_KEY/.test(document.querySelector("#lib-detail h2")?.textContent || ""));
  await page.waitForFunction(() => [...document.querySelectorAll("#toast-root .toast")].some((t) => /已添加/.test(t.textContent)));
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

// 后端照常收下 AddItem，但结果扣住，直到测试调 window.__releaseAdd()（模拟慢同步）；记下调用次数。
const holdAdd = (page) => page.evaluate(() => {
  const app = window.go.main.App;
  const orig = app.AddItem.bind(app);
  window.__addCalls = 0;
  app.AddItem = (...a) => { window.__addCalls++; const p = orig(...a); return new Promise((res, rej) => { window.__releaseAdd = () => p.then(res, rej); }); };
});

test("添加面板：保存在途时改窗口大小或改类型，不能再提交第二次（F1）", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1280, height: 820 });
  await nav(page, "library");
  await holdAdd(page);
  await page.click('.lib-top [data-act="add"]');
  await page.selectOption("#add-cat", "api");
  await page.fill("#add-name", "RACE_ONE");
  await page.fill("#add-secret", "demo-typed-value");
  await page.click("#add-save");
  await page.setViewportSize({ width: 1200, height: 800 });
  await page.waitForTimeout(200);
  assert.ok(await page.locator("#add-save").isDisabled(), "改窗口大小后保存按钮又能点了");
  assert.ok(await page.locator("#add-cat").isDisabled(), "保存在途时还能改类型");
  await page.locator("#add-save").click({ force: true });
  await page.evaluate(() => document.getElementById("add-form").requestSubmit());
  assert.equal(await page.evaluate(() => window.__addCalls), 1);
  await page.evaluate(() => window.__releaseAdd());
  await page.waitForSelector('[data-sel="RACE_ONE"] .chip.ok');
  assert.equal(await page.evaluate(() => window.__addCalls), 1);
  assert.deepEqual(errors, []);
  await context.close();
});

test("添加面板：保存在途时锁库，迟到的结果不回写凭据库、不弹成功提示（F2）", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "library");
  await holdAdd(page);
  await page.click('.lib-top [data-act="add"]');
  await page.selectOption("#add-cat", "api");
  await page.fill("#add-name", "RACE_LOCK");
  await page.fill("#add-secret", "demo-typed-value");
  await page.click("#add-save");
  await page.evaluate(() => doLock());
  await page.waitForSelector("#page-lock.active");
  await page.evaluate(() => window.__releaseAdd());
  await page.waitForTimeout(300);
  const st = await page.evaluate(() => ({
    page: document.querySelector(".page.active").id,
    added: [...lib.added], sel: lib.sel,
    toasts: [...document.querySelectorAll("#toast-root .toast")].map((t) => t.textContent).filter((t) => /已添加/.test(t)),
  }));
  assert.deepEqual(st, { page: "page-lock", added: [], sel: "", toasts: [] });
  assert.deepEqual(errors, []);
  await context.close();
});

test("添加面板：切到别的页面（含新审批自动跳转）就关掉，输入的值不留在隐藏的 DOM 里（F3）", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "library");
  await page.click('.lib-top [data-act="add"]');
  await page.fill("#add-secret", "demo-typed-value");
  await page.evaluate(() => goto("approve"));
  const st = await page.evaluate(() => ({
    adding: lib.adding, panel: !!document.querySelector(".add-panel"),
    leaked: [...document.querySelectorAll("input, textarea")].some((el) => el.value === "demo-typed-value"),
  }));
  assert.deepEqual(st, { adding: null, panel: false, leaked: false });
  await nav(page, "library");
  assert.equal(await page.locator('.lib-top [data-act="add"]').getAttribute("aria-pressed"), "false");
  assert.deepEqual(errors, []);
  await context.close();
});

test("添加面板：点列表行关面板时，「添加」按钮不再是按下态（F4）", async () => {
  const { page, context } = await openApp(browser, {});
  await nav(page, "library");
  await page.click('.lib-top [data-act="add"]');
  assert.equal(await page.locator('.lib-top [data-act="add"]').getAttribute("aria-pressed"), "true");
  await page.click("#lib-list .row");
  assert.equal(await page.locator('.lib-top [data-act="add"]').getAttribute("aria-pressed"), "false");
  await context.close();
});

test("添加面板：空库手动添加第一条后，切回列表态，出现搜索框并选中它（R2-1）", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { fixture: "empty" } });
  await nav(page, "library");
  await page.click('#lib-list [data-act="add"]');
  await page.selectOption("#add-cat", "api");
  await page.fill("#add-name", "FIRST_KEY");
  await page.fill("#add-secret", "demo-typed-value");
  await page.click("#add-save");
  await page.waitForSelector("#lib-q", { timeout: 3000 });
  await page.waitForFunction(() => lib.sel === "FIRST_KEY");
  assert.ok(!(await page.evaluate(() => document.body.innerHTML.includes("demo-typed-value"))));
  assert.deepEqual(errors, []);
  await context.close();
});

// 安全回归：DOM 注入、剪贴板定时清空、按住显示的收尾、锁库清理、扫描竞态、原型属性键名。
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { launch, openApp, nav, MOCK, INDEX_URL } from "./lib.mjs";

let browser;
before(async () => { browser = await launch(); });
after(async () => { await browser?.close(); });

async function openClock(mock = {}) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  await context.clock.install();
  const page = await context.newPage();
  await page.addInitScript((cfg) => { window.__EU_MOCK = cfg; }, Object.assign({ speed: 0.2 }, mock));
  await page.addInitScript({ path: MOCK });
  await page.goto(INDEX_URL);
  await page.clock.runFor(500);
  return { page, context };
}

const clearCount = (page) => page.evaluate(() => window.__mockLog.filter((x) => x[0] === "clipboard-clear").length);

async function fakeScan(page, review) {
  await nav(page, "import");
  await page.waitForSelector("[data-act=scan]");
  await page.evaluate((r) => { window.go.main.App.ImportEnvScan = async () => r; }, review);
  await page.click("[data-act=scan]");
  await page.waitForSelector("#imp-seg");
}

const injected = (page, scope) => page.evaluate((sel) => {
  const els = [...document.querySelectorAll(`${sel} *`)];
  return {
    imgs: document.querySelectorAll(`${sel} img`).length,
    attrs: els.flatMap((el) => [...el.attributes].filter((a) => /^on/i.test(a.name) || a.name === "data-x").map((a) => a.name)),
    pwn: window.__pwn ?? null,
  };
}, scope);

test("分类白名单：恶意 options 和分类名不注入任何节点或属性", async () => {
  const { page, context } = await openApp(browser, {});
  const evil = 'api" onmouseover="window.__pwn=1" data-x="';
  await fakeScan(page, {
    stats: { vars: 3 },
    unsure: [
      { var: "EVIL1", where: "w", guess: "g", guess_cat: "", options: [evil, '<img src=x onerror="window.__pwn=2">', "token", "none"] },
      { var: "EVIL2", where: "w", guess: "g", guess_cat: "", options: [evil] },
    ],
    sorted: [{ cat: 'api"><img src=x onerror="window.__pwn=3"><b data-x="', count: 1, rows: [{ var: "R1", purpose: "p" }] }],
    config: { count: 0, rows: [] },
  });
  let r = await injected(page, "#page-import");
  assert.deepEqual(r, { imgs: 0, attrs: [], pwn: null });
  const tos = await page.locator("#page-import [data-to]").evaluateAll((bs) => bs.map((b) => b.dataset.to));
  assert.deepEqual(tos, ["token", "none", "api", "token", "none"]);
  await page.locator("[data-decide=EVIL1]").first().hover();
  await page.click('[data-imptab="sorted"]');
  r = await injected(page, "#page-import");
  assert.deepEqual(r, { imgs: 0, attrs: [], pwn: null });
  const html = await page.evaluate(() => {
    const evilCat = 'x"><img src=x onerror="window.__pwn=4">';
    const d = document.createElement("div");
    d.innerHTML = catTile(evilCat) + catDot(evilCat) + navDot(evilCat) + monoTile({ name: "n", cat: evilCat });
    return { imgs: d.querySelectorAll("img").length, classes: [...d.children].map((c) => c.className) };
  });
  assert.equal(html.imgs, 0);
  html.classes.forEach((c) => assert.match(c, /^[\w -]+$/));
  await context.close();
});

test("取一条凭据：批准后写进剪贴板，30 秒后清空", async () => {
  const { page, context } = await openClock();
  await page.evaluate(() => navTo("request"));
  await page.fill("#req-item", "OPENAI_API_KEY");
  await page.click("#req-btn");
  await page.clock.runFor(200);
  assert.match(await page.locator("#toast-root").innerText(), /30 秒后清空剪贴板/);
  assert.equal(await clearCount(page), 0);
  await page.clock.runFor(30000);
  assert.equal(await clearCount(page), 1, "30 秒后没清剪贴板");
  await context.close();
});

async function holdBySpace(page) {
  const hold = page.locator("[data-hold=secret]").first();
  await hold.waitFor();
  await hold.focus();
  await page.keyboard.down(" ");
  await page.waitForSelector(".f-row.key-row.revealed");
}
const leftovers = (page) => page.evaluate(() => ({
  revealed: document.querySelectorAll(".revealed, .hold.holding").length,
  plain: document.body.innerHTML.includes("demo-not-a-real-key"),
}));

test("按住显示：空格按住后 Tab 走开、焦点外松键、切到后台都会藏起", async () => {
  const { page, context } = await openApp(browser, {});
  await nav(page, "library");

  await holdBySpace(page);
  await page.keyboard.press("Tab");
  await page.keyboard.up(" ");
  assert.deepEqual(await leftovers(page), { revealed: 0, plain: false }, "Tab 走开后明文还在");

  await holdBySpace(page);
  await page.evaluate(() => document.querySelector("#lib-q").dispatchEvent(new KeyboardEvent("keyup", { key: " ", bubbles: true })));
  assert.deepEqual(await leftovers(page), { revealed: 0, plain: false }, "焦点外松开空格后明文还在");
  await page.keyboard.up(" ");

  await holdBySpace(page);
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  assert.deepEqual(await leftovers(page), { revealed: 0, plain: false }, "切到后台后明文还在");
  await page.keyboard.up(" ");
  await context.close();
});

for (const how of ["doLock", "vault:locked"]) {
  test(`锁库（${how}）：立刻藏起明文、清掉详情和列表、马上清剪贴板`, async () => {
    const { page, context } = await openClock();
    await page.evaluate(() => navTo("library"));
    await page.clock.runFor(500);
    await page.click("[data-copy-secret=secret]");
    await page.clock.runFor(100);
    assert.equal(await clearCount(page), 0);
    const hold = page.locator("[data-hold=secret]").first();
    await hold.focus();
    await page.keyboard.down(" ");
    await page.clock.runFor(100);
    assert.equal((await leftovers(page)).plain, true);
    if (how === "doLock") await page.evaluate(() => doLock());
    else await page.evaluate(async () => { await window.go.main.App.Lock(); window.__mockEmit("vault:locked"); });
    await page.clock.runFor(100);
    assert.deepEqual(await leftovers(page), { revealed: 0, plain: false });
    const st = await page.evaluate(() => ({ detail: lib.detail, sel: lib.sel, d: $("lib-detail")?.innerHTML ?? "", l: $("lib-list")?.innerHTML ?? "" }));
    assert.deepEqual(st, { detail: null, sel: "", d: "", l: "" });
    assert.equal(await clearCount(page), 1, "锁库时没立刻清剪贴板");
    await page.clock.runFor(31000);
    assert.equal(await clearCount(page), 1, "锁库后定时器还在");
    await page.keyboard.up(" ");
    await context.close();
  });
}

test("解除配对：刷新页面前先清掉待清空的剪贴板", async () => {
  const { page, context } = await openApp(browser, {});
  const rec = [];
  await page.exposeFunction("__rec", (x) => { rec.push(x); });
  await nav(page, "library");
  await page.evaluate(() => {
    const A = window.go.main.App;
    A.ClearClipboard = () => { window.__rec("clear"); return Promise.resolve(); };
    const unpair = A.Unpair;
    A.Unpair = () => { window.__rec("unpair"); return unpair(); };
  });
  await page.click("[data-copy-secret=secret]");
  await nav(page, "devices");
  await page.click("#unpair-btn");
  const loaded = page.waitForEvent("load");
  await page.click('#dialog-root [data-act="ok"]');
  await loaded;
  assert.ok(rec.includes("clear"), `刷新前没清剪贴板：${JSON.stringify(rec)}`);
  assert.ok(rec.includes("unpair"));
  await context.close();
});

test("扫描竞态：停止后重扫，旧扫描迟到的结果或报错都被忽略", async () => {
  const { page, context } = await openApp(browser, {});
  await nav(page, "import");
  await page.waitForSelector("[data-act=scan]");
  await page.evaluate(() => {
    window.__scans = [];
    window.go.main.App.ImportEnvScan = () => new Promise((res, rej) => window.__scans.push({ res, rej }));
  });
  const review = (v) => ({ stats: { vars: 1 }, unsure: [{ var: v, where: "w", guess: "g", guess_cat: "api", options: ["api", "none"] }], sorted: [], config: { count: 0, rows: [] } });
  const rescan = async () => {
    await page.click("[data-act=cancelscan]");
    await page.click("[data-act=scan]");
    await page.waitForSelector("[data-act=cancelscan]");
  };
  await page.click("[data-act=scan]");
  await page.waitForSelector("[data-act=cancelscan]");
  await rescan();
  await page.evaluate((r) => window.__scans[0].res(r), review("OLD_SCAN"));
  await page.waitForTimeout(150);
  assert.equal(await page.locator("#imp-seg").count(), 0, "旧扫描结果把页面带到了核对步");
  assert.doesNotMatch(await page.locator("#page-import").innerText(), /OLD_SCAN/);

  await rescan();
  await page.evaluate(() => window.__scans[1].rej(new Error("旧扫描的迟到报错")));
  await page.waitForTimeout(150);
  assert.equal(await page.locator("[data-act=cancelscan]").count(), 1, "旧扫描报错把页面退回了第 1 步");
  assert.doesNotMatch(await page.locator("#toast-root").innerText(), /旧扫描的迟到报错/);

  await page.evaluate((r) => window.__scans[2].res(r), review("NEW_SCAN"));
  await page.waitForSelector("#imp-seg");
  assert.match(await page.locator("#page-import").innerText(), /NEW_SCAN/);
  await context.close();
});

test("核对字典：变量名叫 toString、constructor、__proto__ 时不误判", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await fakeScan(page, {
    stats: { vars: 5 },
    unsure: [
      { var: "toString", where: "w", guess: "像是令牌", guess_cat: "token", options: ["token", "api", "none"] },
      { var: "constructor", where: "w", guess: "猜不出来", guess_cat: "", options: ["api", "token", "none"] },
      { var: "__proto__", where: "w", guess: "像是密钥", guess_cat: "api", options: ["api", "none"] },
    ],
    sorted: [{ cat: "api", count: 1, rows: [{ var: "valueOf", purpose: "p", evidence: "e" }] }],
    config: { count: 1, rows: [{ var: "hasOwnProperty", why: "w" }] },
  });
  const body = page.locator("#page-import");
  assert.match(await body.locator("h2").innerText(), /有 3 条拿不准/);
  assert.doesNotMatch(await body.innerText(), /你选了/);
  assert.equal(await page.locator("#imp-n").innerText(), "3");
  await page.click('[data-imptab="sorted"]');
  assert.equal(await page.locator('[data-ev="valueOf"]').getAttribute("aria-expanded"), "false");
  await page.click('[data-imptab="config"]');
  assert.equal(await page.locator('[data-take="hasOwnProperty"]').getAttribute("aria-pressed"), "false");
  await page.evaluate(() => {
    window.go.main.App.ImportEnvCommit = async (d) => { window.__decisions = JSON.stringify(d); return { stored: 3, added: 3 }; };
  });
  await page.click("[data-act=store]");
  await page.waitForSelector(".done-mark");
  const got = Object.entries(JSON.parse(await page.evaluate(() => window.__decisions))).sort();
  assert.deepEqual(got, [["__proto__", "api"], ["constructor", "none"], ["toString", "token"]]);
  assert.deepEqual(errors, []);
  await context.close();
});

// 渲染自检：用模拟后端在无头 Chromium 里把三页走一遍，查报错、溢出、字号、硬规和关键交互。
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { launch, openApp, nav, overflowReport, minFontReport, g5Report } from "./lib.mjs";
import { fileURLToPath } from "node:url";

let browser;
before(async () => { browser = await launch(); });
after(async () => { await browser?.close(); });

const VIEWS = [
  { width: 1280, height: 800, theme: "light" },
  { width: 1440, height: 900, theme: "dark" },
  { width: 390, height: 844, theme: "light" },
];

async function healthy(page, errors, label) {
  assert.deepEqual(errors, [], `${label} 有报错`);
  assert.deepEqual(await overflowReport(page), [], `${label} 水平溢出`);
  assert.deepEqual(await minFontReport(page), [], `${label} 有小于 14px 的字`);
  assert.deepEqual(await g5Report(page), [], `${label} 违反可点或可选规则`);
}

for (const v of VIEWS) {
  test(`三页在 ${v.width}x${v.height} ${v.theme} 下干净`, async () => {
    const { page, errors, context } = await openApp(browser, v);
    for (const p of ["library", "import", "restore"]) {
      await nav(page, p);
      await page.waitForTimeout(250);
      await healthy(page, errors, `${p} ${v.width}`);
    }
    await nav(page, "import");
    await page.waitForSelector("[data-act=scan]");
    await page.click("[data-act=scan]");
    await page.waitForSelector("#imp-seg");
    await healthy(page, errors, `核对 ${v.width}`);
    await context.close();
  });
}

test("凭据库按真实数据显示条数，待批准为 0 时不挂徽标", async () => {
  let { page, context } = await openApp(browser, {});
  await nav(page, "library");
  await page.waitForSelector(".row");
  assert.equal(await page.locator('.nav-item[data-nav="approve"] .badge').innerText(), "1");
  assert.match(await page.locator("#page-library .toolbar .sub").innerText(), /共 23 条，1 条在等你批准/);
  assert.equal(await page.locator('.nav-item[data-nav="cat:api"] .count').innerText(), "6");
  await context.close();

  ({ page, context } = await openApp(browser, { mock: { fixture: "empty" } }));
  await nav(page, "library");
  await page.waitForSelector("#page-library .empty h2");
  assert.equal(await page.locator('.nav-item[data-nav="approve"] .badge').count(), 0);
  assert.equal(await page.locator('.nav-item[data-nav="import"] .badge').count(), 0);
  assert.match(await page.locator("#page-library .empty h2").innerText(), /库里还没有凭据/);
  await context.close();

  ({ page, context } = await openApp(browser, { mock: { fixture: "huge" } }));
  await nav(page, "library");
  await page.waitForSelector(".row");
  assert.match(await page.locator("#page-library .toolbar .sub").innerText(), /共 1,284 条/);
  await context.close();
});

test("复制密钥原地变「已复制」宽度不变，30 秒后清空剪贴板", async () => {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  await context.clock.install();
  const page = await context.newPage();
  await page.addInitScript(() => { window.__EU_MOCK = { speed: 0.2 }; });
  await page.addInitScript({ path: fileURLToPath(new URL("./mock-bridge.js", import.meta.url)) });
  await page.goto(new URL("../dist/index.html", import.meta.url).href);
  await page.clock.runFor(500);
  await page.evaluate(() => navTo("library"));
  await page.clock.runFor(500);
  const btn = page.locator("[data-copy-secret=secret]").first();
  const hold = page.locator("[data-hold=secret]").first();
  const w0 = (await btn.boundingBox()).width;
  const h0 = (await hold.boundingBox()).x;
  await btn.click();
  await page.clock.runFor(100);
  assert.match(await btn.getAttribute("class"), /\bdone\b/);
  assert.equal((await btn.boundingBox()).width, w0);
  assert.equal((await hold.boundingBox()).x, h0);
  assert.match(await page.locator("#toast-root").innerText(), /30 秒后清空剪贴板/);
  let log = await page.evaluate(() => window.__mockLog);
  assert.deepEqual(log.find((x) => x[0] === "copy"), ["copy", "OPENAI_API_KEY", "secret"]);
  assert.ok(!log.some((x) => x[0] === "clipboard-clear"));
  await page.clock.runFor(30000);
  log = await page.evaluate(() => window.__mockLog);
  assert.ok(log.some((x) => x[0] === "clipboard-clear"), "30 秒后没清剪贴板");
  await context.close();
});

test("按住显示：按下才拿值，松开立刻从界面清掉", async () => {
  const { page, context } = await openApp(browser, {});
  await nav(page, "library");
  const hold = page.locator("[data-hold=secret]").first();
  await hold.waitFor();
  const row = page.locator(".f-row.key-row").first();
  assert.equal(await row.locator(".real").innerText(), "");
  await hold.hover();
  await page.mouse.down();
  await page.waitForFunction(() => document.querySelector(".f-row.key-row.revealed"));
  assert.match(await row.locator(".real").textContent(), /demo-not-a-real-key/);
  await page.mouse.up();
  await page.waitForTimeout(50);
  assert.equal(await row.locator(".real").textContent(), "");
  assert.doesNotMatch(await row.getAttribute("class"), /revealed/);
  await context.close();
});

test("导入向导走通，账本写明原 .env 不改，原文抽屉只显示打码内容", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "import");
  await page.waitForSelector("[data-act=scan]");
  await page.click("[data-act=ledger]");
  await page.waitForSelector(".ledger-sheet");
  assert.match(await page.locator(".ledger-sheet").innerText(), /原 \.env 文件只读，不改不删/);
  await page.keyboard.press("Escape");
  await page.click("[data-act=scan]");
  await page.waitForSelector("#imp-seg");
  const n0 = await page.locator("#imp-n").innerText();
  await page.click('[data-decide="TOKEN"][data-to="none"]');
  assert.equal(+(await page.locator("#imp-n").innerText()), +n0 - 1);
  await page.click("[data-act=ledger]");
  await page.click("[data-act=payload]");
  await page.waitForSelector(".payload .m");
  assert.match(await page.locator(".payload .m").innerText(), /已打码/);
  await page.keyboard.press("Escape");
  await page.click("[data-act=store]");
  await page.waitForSelector(".done-mark");
  const body = await page.locator("#page-import").innerText();
  assert.match(body, /\.env 文件原样没动，里面的明文还在/);
  assert.doesNotMatch(body, /清空 ?\.env|删除 ?\.env/);
  assert.equal(await page.locator("#page-import button", { hasText: /清空|删除/ }).count(), 0);
  await page.click("[data-act=tolib]");
  await page.waitForSelector("#page-library .notice.ok");
  assert.deepEqual(errors, []);
  await context.close();
});

test("换机恢复：未配对从扫码走到完成", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { fixture: "unpaired" } });
  await page.waitForSelector("#page-restore.active [data-act=r-next]");
  assert.ok(await page.evaluate(() => document.body.classList.contains("bare")));
  await page.click("[data-act=r-next]");
  await page.fill("#pair-broker", "https://broker.example.com");
  await page.click("[data-act=r-qr]");
  await page.waitForSelector(".qr img");
  await page.waitForSelector("[data-act=r-apply]", { timeout: 8000 });
  assert.equal(await page.locator('[data-rpick][aria-checked="true"] .chip.ok').innerText(), "最新");
  await page.click("[data-act=r-apply]");
  await page.fill("#r-pw", "wrong");
  await page.click("[data-act=r-unlock]");
  await page.waitForSelector("#r-pw-err");
  await page.fill("#r-pw", "demo-pass");
  await page.click("[data-act=r-unlock]");
  await page.waitForSelector("[data-act=r-bio]");
  await page.click("[data-act=r-bio]");
  await page.waitForSelector(".done-mark");
  assert.match(await page.locator("#page-restore h2").innerText(), /23 条凭据已恢复/);
  await page.click("[data-act=r-done]");
  await page.waitForSelector("#page-library.active .row");
  assert.deepEqual(errors, []);
  await context.close();
});

test("后端还没合并新方法时优雅降级，已有功能照常", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { caps: "legacy" } });
  await nav(page, "library");
  await page.waitForSelector(".row");
  assert.equal(await page.locator("[data-hold]").count(), 0);
  assert.equal(await page.locator('[data-act="note-edit"]').count(), 0);
  assert.equal(await page.locator("[data-copy-secret=secret]").count(), 1);
  assert.equal(await page.locator('.nav-item[data-nav="cat:api"] .count').innerText(), "6");
  await nav(page, "import");
  assert.match(await page.locator("#page-import .empty h2").innerText(), /这个版本还不能智能导入/);
  await nav(page, "restore");
  await page.click("[data-act=r-next]");
  await page.waitForSelector("[data-act=r-apply]");
  assert.match(await page.locator("[data-rpick]").innerText(), /同步网关上的密文副本/);
  await nav(page, "approve");
  await page.waitForSelector(".req-card");
  assert.deepEqual(errors, []);
  await context.close();
});

test("锁着时只有解锁页，解锁后回到应用", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { fixture: "locked" } });
  await page.waitForSelector("#page-lock.active");
  await page.fill("#lock-input", "wrong");
  await page.click("#lock-unlock-btn");
  await page.waitForSelector("#lock-msg:not([hidden])");
  await page.fill("#lock-input", "demo-pass");
  await page.click("#lock-unlock-btn");
  await page.waitForSelector("#page-approve.active");
  assert.deepEqual(errors, []);
  await context.close();
});

test("选中胶囊：正常时滑动拉伸，减少动效时直接到位", async () => {
  for (const [motion, want] of [["no-preference", true], ["reduce", false]]) {
    const { page, context } = await openApp(browser, { reducedMotion: motion });
    await nav(page, "library");
    await page.click('.nav-item[data-nav="cat:db"]');
    const anims = await page.evaluate(() => document.querySelector("#nav > .lens").getAnimations().length);
    assert.equal(anims > 0, want, `reducedMotion=${motion}`);
    await context.close();
  }
});

for (const v of VIEWS) {
  test(`设备页的已授权租约和落盘记录在 ${v.width}x${v.height} ${v.theme} 下干净`, async () => {
    const { page, errors, context } = await openApp(browser, v);
    await nav(page, "devices");
    await page.waitForSelector(".lease-group");
    await page.waitForSelector(".dw-row");
    await healthy(page, errors, `设备 ${v.width}`);
    await context.close();
  });
}

test("已授权租约按设备分组、写剩余时间，单条和整机都能一键吊销", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "devices");
  await page.waitForSelector(".lease-group");
  const groups = await page.locator(".lease-group .lease-head .t1").allInnerTexts();
  assert.deepEqual(groups, ["小号机", "构建服务器"]);
  const first = await page.locator(".lease-group").first().innerText();
  assert.match(first, /2 条租约/);
  assert.match(first, /剩 29 天/);
  assert.match(first, /剩 5 小时/, "不足一天按小时写");
  assert.match(first, /请求名 hf/);
  assert.match(first, /已免认证取用 14 次/);
  assert.match(await page.locator(".lease-group").nth(1).innerText(), /备注，还没免认证取用过/);
  const dw = await page.locator("#dw-list").innerText();
  assert.match(dw, /构建服务器/);
  assert.match(dw, /\/srv\/sellerpen\/\.env/);
  assert.match(dw, /\[DATABASE_URL\]/);
  assert.match(dw, /未回报，按申请路径记录/);

  await page.click('.lease-row button[aria-label="吊销 OPENAI_API_KEY"]');
  await page.click('#dialog-root [data-act="ok"]');
  await page.waitForFunction(() => document.querySelectorAll(".lease-row").length === 2);
  await page.click('.lease-revoke-all[aria-label="吊销 构建服务器 的全部租约"]');
  assert.match(await page.locator("#dialog-root").innerText(), /设备本身不撤销/);
  await page.click('#dialog-root [data-act="ok"]');
  await page.waitForFunction(() => document.querySelectorAll(".lease-group").length === 1);
  const log = await page.evaluate(() => window.__mockLog.filter((x) => String(x[0]).startsWith("revoke")));
  assert.deepEqual(log, [["revoke-lease", "a1".padEnd(32, "0")], ["revoke-device-leases", "d4"]]);
  assert.deepEqual(errors, []);
  await context.close();
});

test("没有租约接口的旧后端：设备页不显示租约和落盘两块，设备列表照常", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { caps: "legacy" } });
  await nav(page, "devices");
  await page.waitForSelector(".dev-row");
  assert.equal(await page.locator("#lease-sec").isHidden(), true);
  assert.equal(await page.locator("#dw-sec").isHidden(), true);
  assert.deepEqual(errors, []);
  await context.close();
});

test("待批准：可吊销请求给四档免认证时长，默认请求方要的上限，选哪档就按哪档批；落盘请求没有租约选择", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await page.evaluate(async () => {
    const exp = new Date(Date.now() + 180e3).toISOString();
    const opts = [0, 7200, 28800, 2592000].map((ttl) => ({ ttl, label: "x" }));
    const pend = [
      {
        request_id: "lease-30d", item: "OPENAI_API_KEY", mode: "write", delivery: "ephemeral", ttl: 300, expires_at: exp, requester: "cli", lease_ttl: 2592000, lease_mode: "revocable",
        card: { kind: "single", title: "OPENAI_API_KEY", delivery_kind: "memory", lease_ttl: 2592000, approvable: true, revocable: true, lease_options: opts, highlights: [] },
      },
      {
        request_id: "disk-1", item: "DATABASE_URL", mode: "write", delivery: "file", target: "/srv/.env", ttl: 300, expires_at: exp, requester: "cli",
        card: { kind: "single", title: "DATABASE_URL", delivery_kind: "disk", target: "/srv/.env", approvable: true, revocable: true, requires_fresh_password: true, lease_options: opts, highlights: [] },
      },
    ];
    window.go.main.App.Pending = async () => pend.slice();
    window.go.main.App.ApproveWithLease = async (rid, item, field, ttl) => { window.__mockLog.push(["approve-lease", rid, ttl]); pend.splice(0, 1); };
    window.go.main.App.ApproveConfirmed = async (rid, item, field, ttl, pw) => { window.__mockLog.push(["approve-confirmed", rid, ttl, pw]); pend.splice(0, 1); };
    await refreshPending();
  });
  await page.waitForFunction(() => document.querySelectorAll(".req-card").length === 2);
  const card = page.locator('.req-card[data-rid="lease-30d"]');
  assert.deepEqual(await card.locator(".lease-opt").allInnerTexts(), ["仅这次", "2 小时", "8 小时", "30 天"]);
  assert.equal(await card.locator('.lease-opt[aria-checked="true"]').innerText(), "30 天");
  assert.match(await card.innerText(), /仅不写磁盘生效，随时可在「设备」页吊销/);
  assert.equal(await page.locator('.req-card[data-rid="disk-1"] .lease-opt').count(), 0, "落盘请求不许出现租约选择");
  assert.equal(await page.locator('.req-card[data-rid="disk-1"] .approve-btn').count(), 1, "落盘请求在桌面端可以批准");
  assert.equal(await page.locator('.req-card[data-rid="disk-1"] .approve-password').count(), 1, "落盘请求批准前要重新输入库密码");
  await card.locator('.lease-opt[data-lease="7200"]').click();
  assert.equal(await card.locator('.lease-opt[aria-checked="true"]').count(), 1);
  assert.equal(await card.locator(".approve-password").isVisible(), true, "选了租约时长要先输库密码确认");
  await card.locator(".approve-password").fill("test-password");
  await card.locator(".approve-btn").click();
  await page.waitForFunction(() => window.__mockLog.some((x) => x[0] === "approve-confirmed"));
  const log = await page.evaluate(() => window.__mockLog.filter((x) => x[0] === "approve-confirmed"));
  assert.deepEqual(log, [["approve-confirmed", "lease-30d", 7200, "test-password"]]);
  assert.equal(await page.evaluate(() => window.__mockLog.filter((x) => x[0] === "approve-lease").length), 0);
  assert.match(await page.locator("#toast-root").innerText(), /2 小时内免认证/);
  assert.deepEqual(errors, []);
  await context.close();
});

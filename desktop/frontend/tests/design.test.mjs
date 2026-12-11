// 设计验收回归：恢复码按住显示、导入只跳过出错文件、待批准每屏一个主按钮，以及顺手改的建议项。
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { launch, openApp, nav } from "./lib.mjs";

let browser;
before(async () => { browser = await launch(); });
after(async () => { await browser?.close(); });

const codesRow = '.f-row.codes-row';
const plainLeft = (page) => page.evaluate(() => ({
  revealed: document.querySelectorAll(".revealed, .hold.holding").length,
  plain: document.body.innerHTML.includes("demo-rc-"),
}));

async function openTotp(page) {
  await nav(page, "library");
  await page.click('.nav-item[data-nav="cat:totp"]');
  await page.click('[data-sel="github-2fa"]');
  await page.waitForSelector(`${codesRow} [data-hold=recovery]`);
}

test("两步验证详情：恢复码按住才显示，用过的标已用，松开、Tab 走开、锁库都清掉", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await openTotp(page);
  const row = page.locator(codesRow);
  assert.match(await row.innerText(), /8 个，用掉 2 个/);
  assert.equal(await row.locator(".real").textContent(), "");
  const hold = row.locator("[data-hold=recovery]");

  await hold.hover();
  await page.mouse.down();
  await page.waitForSelector(`${codesRow}.revealed`);
  const shown = await row.locator(".real").textContent();
  assert.equal(await row.locator(".real > span").count(), 8);
  assert.equal((shown.match(/（已用）/g) || []).length, 2);
  assert.ok(await row.locator(".real").isVisible());
  await page.mouse.up();
  assert.deepEqual(await plainLeft(page), { revealed: 0, plain: false }, "松开后恢复码还在");

  await hold.focus();
  await page.keyboard.down(" ");
  await page.waitForSelector(`${codesRow}.revealed`);
  await page.keyboard.press("Tab");
  await page.keyboard.up(" ");
  assert.deepEqual(await plainLeft(page), { revealed: 0, plain: false }, "Tab 走开后恢复码还在");

  await hold.focus();
  await page.keyboard.down(" ");
  await page.waitForSelector(`${codesRow}.revealed`);
  await page.evaluate(() => doLock());
  await page.waitForSelector("#page-lock.active");
  assert.deepEqual(await plainLeft(page), { revealed: 0, plain: false }, "锁库后恢复码还在");
  await page.keyboard.up(" ");
  assert.deepEqual(errors, []);
  await context.close();
});

test("两步验证：列表写验证码和恢复码，用掉 0 个不写，后端没有取值方法时说明去手机上看", async () => {
  let { page, context } = await openApp(browser, {});
  await openTotp(page);
  assert.match(await page.locator('[data-sel="github-2fa"] .t2').innerText(), /^验证码和 8 个恢复码，用掉 2 个$/);
  assert.equal(await page.locator('[data-sel="cloudflare-2fa"] .t2').innerText(), "验证码和 4 个恢复码");
  assert.match(await page.locator("#lib-detail").innerText(), /对应账号\s*demo-user，github\.com/);
  await context.close();

  ({ page, context } = await openApp(browser, {}));
  await page.evaluate(() => { delete window.go.main.App.RevealItem; });
  await nav(page, "library");
  await page.click('.nav-item[data-nav="cat:totp"]');
  await page.click('[data-sel="github-2fa"]');
  await page.waitForSelector(codesRow);
  assert.equal(await page.locator(`${codesRow} [data-hold]`).count(), 0);
  assert.match(await page.locator(codesRow).innerText(), /恢复码在手机上看/);
  await context.close();
});

test("导入第 1 步：一个文件读不了只跳过这个文件，位置保持勾选，扫描时带上跳过清单", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { fixture: "locerr" } });
  await nav(page, "import");
  await page.waitForSelector(".loc.err");
  const err = page.locator(".loc.err");
  assert.ok(await err.locator("input[type=checkbox]").isChecked(), "出错位置默认就被取消勾选了");
  assert.equal(await err.locator("[data-skip]").count(), 0);
  assert.equal(await err.locator("[data-skipfile]").innerText(), "跳过这个文件");
  assert.match(await page.locator(".wiz-foot").innerText(), /勾了 3 个位置/);
  await err.locator("[data-skipfile]").click();
  assert.equal(await page.locator(".loc.err").count(), 0);
  assert.equal(await page.locator(".loc").count(), 3);
  assert.ok(await page.locator("#loc1").isChecked());
  assert.match(await page.locator(".loc").nth(1).innerText(), /已跳过 D:\\code\\sellerpen\\\.env，其余文件照常扫/);
  assert.match(await page.locator(".wiz-foot").innerText(), /勾了 3 个位置/);
  await page.click("[data-act=scan]");
  await page.waitForSelector("#imp-seg");
  const scan = await page.evaluate(() => window.__mockLog.find((x) => x[0] === "scan"));
  assert.equal(scan[1].length, 3);
  assert.deepEqual(scan[2], ["D:\\code\\sellerpen\\.env"]);
  assert.deepEqual(errors, []);
  await context.close();
});

test("导入第 1 步：添加文件夹时保留后端返回的 bad_files、error、files 和 checked", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "import");
  await page.waitForSelector("[data-act=addfolder]");
  await page.evaluate(() => {
    window.go.main.App.ImportEnvPickFolder = async () => ({
      path: "E:\\bad-proj",
      desc: "2 个 .env 文件",
      files: 2,
      bad_files: ["E:\\bad-proj\\.env.local"],
      error: "其中 E:\\bad-proj\\.env.local 读不了：符号链接已拒绝",
      checked: true,
    });
  });
  await page.click("[data-act=addfolder]");
  await page.waitForSelector(".loc.err [data-skipfile]");
  assert.match(await page.locator(".loc.err").innerText(), /符号链接已拒绝/);
  assert.equal(await page.locator(".loc.err [data-skipfile]").innerText(), "跳过这个文件");
  assert.deepEqual(errors, []);
  await context.close();
});

test("导入第 1 步：后端只给得出整个位置的错时，按钮如实写这个位置不扫了和文件数", async () => {
  const { page, context } = await openApp(browser, {});
  await nav(page, "import");
  await page.waitForSelector("[data-act=scan]");
  await page.evaluate(async () => {
    window.go.main.App.ImportEnvLocations = async () => ({ locations: [
      { path: "C:\\demo\\a", desc: "3 个文件", checked: true },
      { path: "D:\\demo\\b", desc: "23 个文件", files: 23, error: "整个目录读不了" },
    ] });
    await loadLocations();
  });
  await page.waitForSelector(".loc.err");
  assert.equal(await page.locator(".loc.err [data-skip]").innerText(), "这个位置不扫了（23 个文件）");
  assert.equal(await page.locator(".loc.err input").isChecked(), false);
  await context.close();
});

test("待批准：多条请求时只有最先到期的那张是实心主按钮，蓝色高亮边框跟着主卡走，批完后主按钮落到下一张", async () => {
  const { page, errors, context } = await openApp(browser, { mock: { fixture: "multipending" } });
  await page.waitForFunction(() => document.querySelectorAll(".req-card").length === 3);
  const leads = () => page.evaluate(() => ({
    primary: [...document.querySelectorAll(".req-card")].filter((c) => c.querySelector(".approve-btn.primary")).map((c) => c.dataset.rid),
    soft: [...document.querySelectorAll(".req-card")].filter((c) => c.querySelector(".approve-btn.btn-soft")).map((c) => c.dataset.rid),
    leadCards: [...document.querySelectorAll(".req-card.lead")].map((c) => c.dataset.rid),
    focused: document.activeElement?.closest(".req-card")?.dataset.rid || "",
    focusVisible: [...document.querySelectorAll(".req-card")].filter((c) => c.matches(":focus-visible")).map((c) => c.dataset.rid),
    solid: [...document.querySelectorAll("#page-approve .btn")].filter((b) => getComputedStyle(b).backgroundColor === getComputedStyle(document.querySelector(".approve-btn.primary")).backgroundColor).length,
  }));
  const first = await leads();
  assert.deepEqual(first.primary, ["r2"]);
  assert.deepEqual(first.soft, ["r1", "r3"]);
  assert.deepEqual(first.leadCards, ["r2"]);
  assert.equal(first.focused, "r2", "初始焦点应落在最早到期的 r2，不再固定在第一张 r1 上");
  assert.deepEqual(first.focusVisible, ["r2"], "蓝色高亮边框应跟着主卡 r2 走，不能留在 r1 上");
  assert.equal(first.solid, 1);

  await page.click('.req-card[data-rid="r2"] .approve-btn');
  await page.waitForFunction(() => document.querySelectorAll(".req-card").length === 2);
  const second = await leads();
  assert.deepEqual(second.primary, ["r1"]);
  assert.deepEqual(second.leadCards, ["r1"]);
  await page.click('.req-card[data-rid="r3"] .approve-btn');
  await page.waitForFunction(() => document.querySelectorAll(".req-card").length === 1);
  const log = await page.evaluate(() => window.__mockLog.filter((x) => x[0] === "approve").map((x) => x[1]));
  assert.deepEqual(log, ["r2", "r3"]);
  const third = await leads();
  assert.deepEqual(third.primary, ["r1"]);
  assert.deepEqual(third.leadCards, ["r1"]);
  assert.deepEqual(errors, []);
  await context.close();
});

test("待批准：消费后端 r.card 统一安全模型，不可批卡片不渲染批准按钮", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await page.evaluate(async () => {
    const exp = new Date(Date.now() + 180e3).toISOString();
    window.go.main.App.Pending = async () => [
      {
        request_id: "c-malformed", item: "#ITEMS", mode: "write", delivery: "ephemeral", ttl: 300, expires_at: exp, requester: "cli",
        card: { kind: "malformed", title: "#ITEMS", delivery_kind: "memory", approvable: false, block_reason: "保留条目名格式不规范，已拒绝批准", highlights: [] },
      },
      {
        request_id: "c-ok", item: "OPENAI_API_KEY", mode: "write", delivery: "ephemeral", ttl: 300, expires_at: exp, requester: "cli",
        card: { kind: "single", title: "OPENAI_API_KEY", delivery_kind: "memory", lease_ttl: 3600, approvable: true, highlights: [] },
      },
    ];
    await refreshPending();
  });
  await page.waitForFunction(() => document.querySelectorAll(".req-card").length === 2);
  assert.equal(await page.locator('.req-card[data-rid="c-malformed"] .approve-btn').count(), 0);
  assert.match(await page.locator('.req-card[data-rid="c-malformed"]').innerText(), /保留条目名格式不规范，已拒绝批准/);
  assert.equal(await page.locator('.req-card[data-rid="c-ok"] .approve-btn.primary').count(), 1);
  assert.match(await page.locator('.req-card[data-rid="c-ok"]').innerText(), /1 小时/);
  assert.deepEqual(errors, []);
  await context.close();
});

test("核对页展开：后端提供 ImportEnvMore 时按需拉回其余行", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "import");
  await page.waitForSelector("[data-act=scan]");
  await page.evaluate(() => {
    window.go.main.App.ImportEnvMore = async (group, offset) => {
      if (group === "api") {
        return {
          group, total: 5, offset,
          rows: [{ var: "EXTRA_API_KEY_5", purpose: "按需拉回的第 5 条接口密钥", projects: 1, evidence: "proj/.env 第 9 行" }],
        };
      }
      return { group, total: 0, offset, rows: [], config: [] };
    };
    window.go.main.App.ImportEnvScan = async () => ({
      stats: { env_files: 1, key_files: 0, vars: 5, config: 0, sent: 0 },
      unsure: [],
      sorted: [{
        cat: "api", count: 5, rows: [
          { var: "API_1", purpose: "p1", projects: 1, evidence: "e1" },
          { var: "API_2", purpose: "p2", projects: 1, evidence: "e2" },
          { var: "API_3", purpose: "p3", projects: 1, evidence: "e3" },
          { var: "API_4", purpose: "p4", projects: 1, evidence: "e4" },
        ],
      }],
      config: { count: 0, rows: [] },
    });
  });
  await page.click("[data-act=scan]");
  await page.waitForSelector("#imp-seg");
  await page.click('[data-imptab="sorted"]');
  assert.equal(await page.locator('[data-more="api"]').innerText(), "展开其余 2 条");
  await page.click('[data-more="api"]');
  await page.waitForFunction(() => document.querySelector("#page-import").innerText.includes("EXTRA_API_KEY_5"));
  assert.doesNotMatch(await page.locator("#page-import").innerText(), /没逐条列出/);
  assert.deepEqual(errors, []);
  await context.close();
});

test("建议项：核对页展开数是总数减已显示，原 .env 保留一周，导入后列表有刚导入", async () => {
  const { page, errors, context } = await openApp(browser, {});
  await nav(page, "import");
  await page.waitForSelector("[data-act=ledger]");
  await page.click("[data-act=ledger]");
  await page.click("[data-act=payload-example]");
  await page.waitForSelector(".payload .m");
  assert.match(await page.locator(".sheet").innerText(), /这是示例，不是你的代码/);
  await page.keyboard.press("Escape");
  await page.click("[data-act=scan]");
  await page.waitForSelector("#imp-seg");
  await page.click('[data-imptab="sorted"]');
  assert.equal(await page.locator('[data-more="api"]').innerText(), "展开其余 19 条");
  await page.click('[data-more="api"]');
  assert.match(await page.locator("#page-import").innerText(), /另外 18 条没逐条列出，存入时一起收/);
  await page.click('[data-imptab="config"]');
  assert.equal(await page.locator('[data-more="__config"]').innerText(), "展开其余 35 个");
  await page.click("[data-act=store]");
  await page.waitForSelector(".done-mark");
  assert.match(await page.locator("#page-import").innerText(), /先保留一周/);
  await page.click("[data-act=tolib]");
  await page.waitForSelector('[data-sel="OPENAI_API_KEY"] .chip.ok');
  assert.equal(await page.locator('[data-sel="OPENAI_API_KEY"] .chip.ok').innerText(), "刚导入");
  await page.fill("#lib-q", "找不到的词");
  await page.waitForTimeout(100);
  assert.match(await page.locator("#lib-detail").innerText(), /没搜到匹配的凭据/);
  assert.deepEqual(errors, []);
  await context.close();
});

test("建议项：按住显示时按钮是主色浅底，悬停也不变灰；行号不加千分位", async () => {
  const { page, context } = await openApp(browser, { mock: { fixture: "worst" } });
  await nav(page, "library");
  const hold = page.locator("[data-hold=secret]").first();
  await hold.waitFor();
  await hold.hover();
  await page.mouse.down();
  await page.waitForSelector(".hold.holding");
  const bg = await page.evaluate(() => {
    const probe = document.createElement("span");
    probe.style.background = "var(--accent-quiet)";
    document.body.append(probe);
    const want = getComputedStyle(probe).backgroundColor;
    probe.remove();
    return { got: getComputedStyle(document.querySelector(".hold.holding")).backgroundColor, want };
  });
  assert.equal(bg.got, bg.want);
  await page.mouse.up();
  assert.match(await page.locator("#lib-detail").innerText(), /client\.ts:1284/);
  await context.close();
});

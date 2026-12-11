// 主内容区留白回归（条目 262）：窗口边距随宽度变、内容卡限宽居中、单列页自然高度且标题和内容对齐、
// 导入底栏跟着内容走、空库收成一张小卡、矮窗口先收竖向留白；窄窗口那套不受影响。
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { launch, openApp, nav } from "./lib.mjs";

let browser;
before(async () => { browser = await launch(); });
after(async () => { await browser?.close(); });

// 当前页内容卡相对内容区的位置，单列栏比内容高出多少（>1 即被撑满），工具条标题和内容列的左边。
const layout = (page) => page.evaluate(() => {
  const pg = document.querySelector(".page.active");
  const r = pg.getBoundingClientRect();
  const main = document.querySelector(".main").getBoundingClientRect();
  const pane = pg.querySelector(".page-pane, .wiz-body, #lib-list");
  const ps = pane && getComputedStyle(pane);
  const col = pg.querySelector(".pane-inner, .wiz-col");
  const h1 = pg.querySelector(".toolbar h1");
  return {
    w: Math.round(r.width), h: Math.round(r.height), mainW: Math.round(main.width), mainH: Math.round(main.height),
    centerOff: Math.round((r.left + r.right) / 2 - (main.left + main.right) / 2),
    slack: pane ? Math.round(pane.clientHeight - parseFloat(ps.paddingTop) - parseFloat(ps.paddingBottom) - pane.firstElementChild.getBoundingClientRect().height) : null,
    paneScroll: pane ? pane.scrollHeight - pane.clientHeight : null,
    titleL: h1 ? Math.round(h1.getBoundingClientRect().left) : null,
    contentL: col ? Math.round(col.getBoundingClientRect().left + parseFloat(getComputedStyle(col).paddingLeft)) : null,
  };
});
const shown = (page, sel) => page.evaluate((s) => { const el = document.querySelector(s); return !!el && el.getClientRects().length > 0; }, sel);

test("窗口四周边距随窗口宽在 12 到 20 之间", async () => {
  for (const [w, want] of [[960, 14.4], [1280, 19.2], [1920, 20]]) {
    const { page, context } = await openApp(browser, { width: w, height: 800 });
    const gap = await page.evaluate(() => parseFloat(getComputedStyle(document.querySelector(".app")).paddingRight));
    assert.ok(Math.abs(gap - want) < 0.5, `${w} 宽边距 ${gap}，应约 ${want}`);
    await context.close();
  }
});

test("大屏上凭据库是居中的 1280 宽工作区，不再铺满", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1920, height: 1080 });
  await nav(page, "library");
  const m = await layout(page);
  assert.equal(m.w, 1280);
  assert.ok(Math.abs(m.centerOff) <= 1, `偏了 ${m.centerOff}`);
  assert.ok(m.h >= m.mainH - 1, "工作区应撑满窗口高");
  assert.deepEqual(errors, []);
  await context.close();
});

for (const [w, h] of [[1920, 1080], [1280, 820], [960, 640]]) {
  test(`单列页 ${w}x${h}：待批准（有/空）、取一条凭据是自然高度的居中卡，标题和内容左边对齐`, async () => {
    for (const [key, fixture] of [["approve", "default"], ["approve", "empty"], ["request", "default"]]) {
      const { page, errors, context } = await openApp(browser, { width: w, height: h, mock: { fixture } });
      await nav(page, key);
      if (key === "approve" && fixture === "default") await page.waitForSelector(".req-card");
      const m = await layout(page);
      const tag = `${key}/${fixture} ${w}x${h}`;
      assert.ok(m.slack <= 1, `${tag} 内容下面空 ${m.slack}px`);
      assert.ok(m.h < m.mainH - 40, `${tag} 卡片撑满了窗口（${m.h}/${m.mainH}）`);
      assert.ok(m.w <= 824, `${tag} 卡宽 ${m.w}`);
      if (m.w < m.mainW) assert.ok(Math.abs(m.centerOff) <= 1, `${tag} 没居中，偏 ${m.centerOff}`);
      assert.ok(Math.abs(m.titleL - m.contentL) <= 1, `${tag} 标题 ${m.titleL} 和内容 ${m.contentL} 没对齐`);
      assert.deepEqual(errors, []);
      await context.close();
    }
  });
}

test("设备页内容长：卡片封顶到窗口高、只在卡里滚；大窗口下自然高度", async () => {
  for (const [w, h, capped] of [[1280, 820, true], [1920, 1080, false]]) {
    const { page, errors, context } = await openApp(browser, { width: w, height: h });
    await nav(page, "devices");
    await page.waitForSelector(".dev-row");
    await page.waitForTimeout(150);
    const m = await layout(page);
    assert.ok(m.slack <= 1, `${w}x${h} 内容下面空 ${m.slack}px`);
    if (capped) {
      assert.ok(Math.abs(m.h - m.mainH) <= 1, `${w}x${h} 卡片应封顶（${m.h}/${m.mainH}）`);
      assert.ok(m.paneScroll > 0, "内容长时应在卡里滚");
    } else assert.ok(m.h < m.mainH, `${w}x${h} 卡片撑满了窗口`);
    assert.ok(Math.abs(m.titleL - m.contentL) <= 1, `标题 ${m.titleL} 和内容 ${m.contentL} 没对齐`);
    assert.deepEqual(errors, []);
    await context.close();
  }
});

test("智能导入：第 1 步卡片自然高度、底栏紧跟内容、完整步骤条还在；核对页卡片封顶，底栏在卡片底部", async () => {
  for (const [w, h] of [[1280, 820], [960, 640]]) {
    const { page, errors, context } = await openApp(browser, { width: w, height: h });
    await nav(page, "import");
    await page.waitForSelector("[data-act=scan]");
    let m = await layout(page);
    assert.ok(m.slack <= 1, `${w}x${h} 第 1 步内容下面空 ${m.slack}px`);
    assert.ok(m.h < m.mainH, `${w}x${h} 第 1 步卡片撑满了窗口`);
    assert.ok(m.w <= 744, `卡宽 ${m.w}`);
    assert.ok(Math.abs(m.titleL - m.contentL) <= 1, `标题 ${m.titleL} 和内容 ${m.contentL} 没对齐`);
    assert.ok(await shown(page, ".steps"), "完整步骤条被换成了短文字");
    const footGap = await page.evaluate(() => {
      const body = document.querySelector(".wiz-body").getBoundingClientRect();
      return Math.round(document.querySelector(".wiz-foot").getBoundingClientRect().top - body.bottom);
    });
    assert.equal(footGap, 0, "底栏和内容之间隔着空白");
    await page.click("[data-act=scan]");
    await page.waitForSelector("#imp-seg");
    m = await layout(page);
    assert.ok(Math.abs(m.h - m.mainH) <= 1, `${w}x${h} 核对页卡片应封顶（${m.h}/${m.mainH}）`);
    const foot = await page.evaluate(() => {
      const pg = document.querySelector(".page.active").getBoundingClientRect();
      return Math.round(pg.bottom - document.querySelector(".wiz-foot").getBoundingClientRect().bottom);
    });
    assert.ok(foot <= 1, `核对页底栏离卡片底 ${foot}px`);
    assert.deepEqual(errors, []);
    await context.close();
  }
});

test("空库：整页一张居中小卡，没有空详情栏，工具条不重复导入、添加，只有一个主按钮", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1424, height: 860, mock: { fixture: "empty" } });
  await nav(page, "library");
  await page.waitForSelector("#lib-list .empty");
  assert.ok(await page.evaluate(() => document.getElementById("page-library").classList.contains("is-empty")));
  assert.equal(await shown(page, "#lib-detail"), false, "空库还显示详情栏");
  assert.equal(await shown(page, ".lib-top .tb-actions"), false, "工具条的导入、添加和空态按钮重复");
  const primaries = await page.evaluate(() => [...document.querySelectorAll("#page-library .btn-primary")].filter((b) => b.getClientRects().length).map((b) => b.textContent.trim()));
  assert.deepEqual(primaries, ["从 .env 导入"]);
  const m = await layout(page);
  assert.ok(m.w <= 560, `卡宽 ${m.w}`);
  assert.ok(Math.abs(m.centerOff) <= 1, `偏了 ${m.centerOff}`);
  assert.ok(m.slack <= 1 && m.h < m.mainH / 2, `空库卡片被撑高了（${m.h}/${m.mainH}）`);
  assert.deepEqual(errors, []);
  await context.close();
});

test("空库手动添加：卡里换成添加表单，取消回到空态；存进第一条后回到两栏凭据库", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1280, height: 820, mock: { fixture: "empty" } });
  await nav(page, "library");
  await page.click('#lib-list [data-act="add"]');
  await page.waitForSelector("#lib-detail .add-panel");
  assert.equal(await shown(page, "#lib-list"), false, "添加时空态还在");
  assert.ok(await shown(page, "#lib-detail .add-panel"));
  assert.equal(await shown(page, ".lib-top .tb-actions"), false);
  await page.click('.add-panel [data-act="add-cancel"]');
  await page.waitForSelector("#lib-list .empty");
  assert.equal(await shown(page, "#lib-detail"), false, "取消后又冒出空详情栏");
  assert.equal(await page.evaluate(() => document.getElementById("page-library").classList.contains("adding")), false);
  await page.click('#lib-list [data-act="add"]');
  await page.waitForFunction(() => document.activeElement?.id === "add-name");
  await page.keyboard.press("Escape");
  await page.waitForSelector("#lib-list .empty");
  assert.equal(await shown(page, "#lib-detail"), false, "Esc 关掉后又冒出空详情栏");
  await page.click('#lib-list [data-act="add"]');
  await page.selectOption("#add-cat", "api");
  await page.fill("#add-name", "FIRST_KEY");
  await page.fill("#add-secret", "demo-typed-value");
  await page.click("#add-save");
  await page.waitForSelector("#lib-q");
  const st = await page.evaluate(() => ({ cls: document.getElementById("page-library").className, detail: !!document.querySelector("#lib-detail").getClientRects().length }));
  assert.doesNotMatch(st.cls, /is-empty|adding/);
  assert.ok(st.detail, "有条目后详情栏应回来");
  assert.ok(await shown(page, ".lib-top .tb-actions"));
  assert.deepEqual(errors, []);
  await context.close();
});

test("默认窗口 1280x820：看一条密钥时详情栏不出滚动条", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1280, height: 820 });
  await nav(page, "library");
  await page.click('[data-sel="OPENAI_API_KEY"]');
  await page.waitForSelector("#lib-detail .d-head");
  await page.waitForTimeout(150);
  const over = await page.evaluate(() => { const d = document.getElementById("lib-detail"); return d.scrollHeight - d.clientHeight; });
  assert.ok(over <= 1, `详情栏多出 ${over}px`);
  assert.deepEqual(errors, []);
  await context.close();
});

test("窄窗口（≤760）那套不受影响：单列页铺满、工具条和内容内边距照旧", async () => {
  const { page, errors, context } = await openApp(browser, { width: 390, height: 844 });
  for (const key of ["approve", "request", "import"]) {
    await nav(page, key);
    const m = await page.evaluate(() => {
      const pg = document.querySelector(".page.active");
      const tb = getComputedStyle(pg.querySelector(".toolbar"));
      const inner = pg.querySelector(".pane-inner, .wiz-body");
      return { w: Math.round(pg.getBoundingClientRect().width), tbL: tb.paddingLeft, innerL: getComputedStyle(inner).paddingLeft };
    });
    assert.equal(m.w, 390, `${key} 窄窗口没铺满`);
    assert.equal(m.tbL, "16px", `${key} 工具条左内边距变了`);
    assert.equal(m.innerL, "16px", `${key} 内容左内边距变了`);
  }
  assert.deepEqual(errors, []);
  await context.close();
});

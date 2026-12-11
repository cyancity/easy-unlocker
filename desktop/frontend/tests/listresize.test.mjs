// 2026-12-11 负责人三处小改：列表字小一号、列表和详情之间的分割线可拖、每行名字下面显示备注小标题。
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { launch, openApp, nav } from "./lib.mjs";

let browser;
before(async () => { browser = await launch(); });
after(async () => { await browser?.close(); });

const hScroll = (page) => page.evaluate(() => [...document.querySelectorAll(".page.active, .page.active *")]
  .filter((el) => /auto|scroll/.test(getComputedStyle(el).overflowX) && el.scrollWidth > el.clientWidth + 1)
  .map((el) => `${el.id || el.className} ${el.scrollWidth}>${el.clientWidth}`));

const widths = (page) => page.evaluate(() => {
  const w = (s) => Math.round(document.querySelector(s).getBoundingClientRect().width);
  const sep = document.querySelector(".lib-split");
  return {
    list: w("#lib-list"), detail: w("#lib-detail"), left: w(".lt-left"), content: w("#page-library > .content"),
    now: +sep.getAttribute("aria-valuenow"), min: +sep.getAttribute("aria-valuemin"), max: +sep.getAttribute("aria-valuemax"),
    saved: localStorage.getItem("eu.listWidth"), keys: Object.keys(localStorage),
  };
});

async function drag(page, dx) {
  const b = await page.locator(".lib-split").boundingBox();
  const x = b.x + b.width / 2, y = b.y + b.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + dx / 2, y, { steps: 4 });
  await page.mouse.move(x + dx, y, { steps: 4 });
  await page.mouse.up();
}

test("列表字号：名字 14、名字下面的灰字 12，列表头、分组头 13；灰字用次要色", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1424, height: 860 });
  await nav(page, "library");
  const f = await page.evaluate(() => {
    const cs = (s) => getComputedStyle(document.querySelector(s));
    return {
      t1: cs("#lib-list .row .t1").fontSize, t2: cs("#lib-list .row .t2").fontSize, t3: cs("#lib-list .row .t3").fontSize,
      head: cs(".list-head .t").fontSize, group: cs(".group-head").fontSize,
      c2: cs("#lib-list .row .t2").color, c3: cs("#lib-list .row .t3").color, c1: cs("#lib-list .row .t1").color,
    };
  });
  assert.deepEqual([f.t1, f.t2, f.t3, f.head, f.group], ["14px", "12px", "12px", "13px", "13px"]);
  assert.equal(f.c3, f.c2, "备注和分类信息同一个次要色");
  assert.notEqual(f.c3, f.c1, "备注不该和名字同色");
  assert.deepEqual(errors, []);
  await context.close();
});

test("备注小标题：在名字下面、单行省略、没有备注就少一行；搜备注里的字能搜到", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1104, height: 720 });
  await nav(page, "library");
  const r = await page.evaluate(() => {
    const row = (name) => [...document.querySelectorAll("#lib-list .row")].find((x) => x.querySelector(".t1").textContent === name);
    const gh = row("GitHub 主账号"), router = row("家里路由器");
    const t3 = gh.querySelector(".t3"), cs = getComputedStyle(t3);
    return {
      order: [...gh.querySelector(".txt").children].map((c) => c.className),
      text: t3.textContent, ws: cs.whiteSpace, to: cs.textOverflow, lh: Math.round(t3.getBoundingClientRect().height),
      cut: t3.scrollWidth > t3.clientWidth,
      routerT3: !!router.querySelector(".t3"),
      hWith: Math.round(gh.getBoundingClientRect().height), hWithout: Math.round(router.getBoundingClientRect().height),
    };
  });
  assert.deepEqual(r.order, ["t1", "t3", "t2"], "备注在名字下面、分类信息上面");
  assert.match(r.text, /^管 easy-unlocker/);
  assert.equal(r.ws, "nowrap");
  assert.equal(r.to, "ellipsis");
  assert.equal(r.lh, 16, "备注只占一行，12px 字配 16 行高");
  assert.ok(r.cut, "长备注在 1104 宽下应被省略");
  assert.equal(r.routerT3, false, "没备注的不出空行");
  assert.equal(r.hWithout, 56, "两行的行高不变");
  assert.equal(r.hWith, 68, "多一行备注：20 + 16 + 16 + 上下内边距 16");

  await page.fill("#lib-q", "起草回信");
  await page.waitForTimeout(60);
  assert.deepEqual(await page.locator("#lib-list .row .t1").allTextContents(), ["OpenAI 接口密钥"]);
  await page.fill("#lib-q", "签一次性证书");
  await page.waitForTimeout(60);
  assert.deepEqual(await page.locator("#lib-list .row .t1").allTextContents(), ["SSH 证书签发 CA"]);
  assert.deepEqual(errors, []);
  await context.close();
});

for (const [w, h, def] of [[1104, 720, 300], [1424, 860, 340]]) {
  test(`分割线 ${w}x${h}：拖动有上下限、详情栏不出横向滚动、记住宽度只存一个数，双击回默认 ${def}`, async () => {
    const { page, errors, context } = await openApp(browser, { width: w, height: h });
    await nav(page, "library");
    const sep = page.locator(".lib-split");
    assert.equal(await sep.getAttribute("role"), "separator");
    assert.equal(await sep.getAttribute("aria-orientation"), "vertical");
    let m = await widths(page);
    assert.equal(m.list, def, "没拖过时是分档默认宽");
    assert.equal(m.now, def);
    assert.equal(m.min, 260);
    assert.equal(m.max, Math.min(520, m.content - 480), "最宽：不超过 520，详情栏至少留 480");
    assert.equal(m.saved, null);

    await drag(page, 600);
    m = await widths(page);
    assert.equal(m.list, m.max, "拖过头停在上限");
    assert.ok(m.detail >= 480, `详情栏 ${m.detail}`);
    assert.equal(m.left, m.list, "工具条左区跟着列表一起变宽");
    assert.equal(m.saved, String(m.list), "只存宽度数值");
    assert.deepEqual(m.keys, ["eu.listWidth"], "只存这一个键");
    assert.deepEqual(await hScroll(page), []);

    await drag(page, -600);
    m = await widths(page);
    assert.equal(m.list, 260, "拖过头停在下限");
    assert.equal(m.saved, "260");
    assert.deepEqual(await hScroll(page), []);

    await sep.focus();
    await page.keyboard.press("ArrowRight");
    assert.equal((await widths(page)).list, 276, "右键加 16");
    await page.keyboard.press("Shift+ArrowRight");
    assert.equal((await widths(page)).list, 340, "Shift 加 64");
    await page.keyboard.press("ArrowLeft");
    m = await widths(page);
    assert.equal(m.list, 324, "左键减 16");
    assert.equal(m.saved, "324");
    await page.keyboard.press("End");
    assert.equal((await widths(page)).list, m.max, "End 到最宽");
    await page.keyboard.press("Home");
    assert.equal((await widths(page)).list, 260, "Home 到最窄");
    await page.keyboard.press("ArrowRight");

    await page.reload();
    await page.waitForFunction(() => document.querySelector(".page.active"));
    await nav(page, "library");
    assert.equal((await widths(page)).list, 276, "重开后记得上次的宽度");

    await sep.dblclick();
    m = await widths(page);
    assert.equal(m.list, def, "双击回默认");
    assert.equal(m.saved, null, "回默认就不再存");
    assert.deepEqual(errors, []);
    await context.close();
  });
}

test("分割线：存的宽度在小窗口里被夹住，详情栏仍不出横向滚动；放大窗口后回到存的宽度", async () => {
  const { page, errors, context } = await openApp(browser, { width: 1424, height: 860 });
  await nav(page, "library");
  await drag(page, 600);
  const wide = (await widths(page)).list;
  assert.equal(wide, 520);
  for (const [w, h] of [[1280, 820], [1104, 720], [960, 640]]) {
    await page.setViewportSize({ width: w, height: h });
    await page.waitForTimeout(220);
    const m = await widths(page);
    assert.ok(m.detail >= 480 || m.list === 260, `${w}: 详情栏 ${m.detail}，列表 ${m.list}`);
    assert.equal(m.left, m.list, `${w}: 工具条左区和列表同宽`);
    assert.equal(m.saved, "520", "缩窗不改存的值");
    assert.deepEqual(await hScroll(page), [], `${w} 出现横向滚动`);
  }
  await page.setViewportSize({ width: 1424, height: 860 });
  await page.waitForTimeout(220);
  assert.equal((await widths(page)).list, 520);
  await page.setViewportSize({ width: 700, height: 800 });
  await page.waitForTimeout(220);
  assert.equal(await page.locator(".lib-split").isVisible(), false, "窄窗口没有分割线");
  assert.deepEqual(errors, []);
  await context.close();
});

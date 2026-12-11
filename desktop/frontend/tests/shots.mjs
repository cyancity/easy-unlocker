// 验收截图：三页 × 桌面 1280x800、1440x900（浅/深）× 窄屏 390x844，外加关键状态。
// 输出目录默认在仓库外（不提交截图），可用 SHOTS_DIR 改。每张图同时记录报错、溢出、小字和硬规检查。
import fs from "node:fs";
import path from "node:path";
import { launch, openApp, nav, overflowReport, minFontReport, g5Report } from "./lib.mjs";

const OUT = process.env.SHOTS_DIR || "/home/ubuntu/handoff-files/easy-unlocker-v2-impl-shots-r2";
fs.mkdirSync(OUT, { recursive: true });

const SIZES = [
  ["1280x800", 1280, 800, ["light", "dark"]],
  ["1440x900", 1440, 900, ["light", "dark"]],
  ["390x844", 390, 844, ["light", "dark"]],
];

const scan = async (p) => { await p.waitForSelector("[data-act=scan]"); await p.click("[data-act=scan]"); await p.waitForSelector("#imp-seg"); };
const restoreTo = (step) => async (p) => {
  await p.waitForSelector("[data-act=r-next]");
  if (step === 1) return;
  await p.click("[data-act=r-next]");
  await p.waitForSelector("[data-act=r-apply]");
  if (step === 3) return;
  await p.click("[data-act=r-apply]");
  await p.waitForSelector("#r-pw");
  if (step === 4) return;
  await p.fill("#r-pw", "demo-pass");
  await p.click("[data-act=r-unlock]");
  await p.waitForSelector("[data-act=r-bio]");
  if (step === 5) return;
  await p.click("[data-act=r-bio]");
  await p.waitForSelector(".done-mark");
};

const totp = async (p) => { await p.evaluate(() => navTo("cat:totp")); await p.click('[data-sel="github-2fa"]'); await p.waitForSelector(".codes-row"); };
const openDetail = async (p) => { if (await p.evaluate(() => isNarrow())) { await p.click('[data-sel="OPENAI_API_KEY"]'); await p.waitForSelector(".detail-sheet [data-hold]"); } };

// [文件名, 页面, mock, 准备动作]
const MAIN = [
  ["library", "library", {}, null],
  ["import-review", "import", {}, scan],
  ["restore-pick", "restore", {}, restoreTo(3)],
];
const EXTRA = [
  ["library-totp", "library", {}, totp],
  ["library-totp-codes", "library", {}, async (p) => { await totp(p); await p.locator("[data-hold=recovery]").hover(); await p.mouse.down(); await p.waitForSelector(".codes-row.revealed"); }],
  ["library-key", "library", {}, async (p) => { await p.click('.nav-item[data-nav="cat:key"]'); }],
  ["library-db", "library", {}, async (p) => { await p.click('.nav-item[data-nav="cat:db"]'); }],
  ["library-holding", "library", {}, async (p) => { await openDetail(p); await p.locator("[data-hold=secret]").first().hover(); await p.mouse.down(); await p.waitForSelector(".revealed"); }],
  ["library-detail", "library", {}, openDetail],
  ["library-copied", "library", {}, async (p) => { await p.click("[data-copy-secret=secret]"); }],
  ["library-search-empty", "library", {}, async (p) => { await p.fill("#lib-q", "找不到的词"); }],
  ["library-empty", "library", { fixture: "empty" }, null],
  ["library-loading", "library", { fixture: "loading" }, null],
  ["library-offline", "library", { fixture: "offline" }, async (p) => { await p.evaluate(() => refreshPending()); }],
  ["library-worst", "library", { fixture: "worst" }, null],
  ["library-huge", "library", { fixture: "huge" }, null],
  ["library-legacy-backend", "library", { caps: "legacy" }, null],
  ["import-1-locations", "import", {}, async (p) => { await p.waitForSelector("[data-act=scan]"); }],
  ["import-1-error", "import", { fixture: "locerr" }, async (p) => { await p.waitForSelector(".loc.err"); }],
  ["import-1-error-skipped", "import", { fixture: "locerr" }, async (p) => { await p.waitForSelector(".loc.err"); await p.click("[data-skipfile]"); }],
  ["import-1-example", "import", {}, async (p) => { await p.waitForSelector("[data-act=ledger]"); await p.click("[data-act=ledger]"); await p.click("[data-act=payload-example]"); await p.waitForSelector(".payload"); }],
  ["import-1-empty", "import", { fixture: "empty" }, async (p) => { await p.waitForSelector(".empty"); }],
  ["import-2-scanning", "import", { holdScan: true, scanStepMs: 200 }, async (p) => { await p.waitForSelector("[data-act=scan]"); await p.click("[data-act=scan]"); await p.waitForTimeout(1600); }],
  ["import-3-sorted", "import", {}, async (p) => { await scan(p); await p.click('[data-imptab="sorted"]'); await p.click("[data-ev]"); }],
  ["import-3-config", "import", {}, async (p) => { await scan(p); await p.click('[data-imptab="config"]'); }],
  ["import-payload", "import", {}, async (p) => { await scan(p); await p.click("[data-act=ledger]"); await p.click("[data-act=payload]"); await p.waitForSelector(".payload"); }],
  ["import-5-done", "import", {}, async (p) => { await scan(p); await p.click("[data-act=store]"); await p.waitForSelector(".done-mark"); }],
  ["import-legacy-backend", "import", { caps: "legacy" }, null],
  ["restore-1-start", "restore", { fixture: "unpaired" }, restoreTo(1)],
  ["restore-2-qr", "restore", { fixture: "unpaired" }, async (p) => { await p.click("[data-act=r-next]"); await p.fill("#pair-broker", "https://broker.example.com"); await p.click("[data-act=r-qr]"); await p.waitForSelector(".qr img"); }],
  ["restore-4-unlock", "restore", {}, restoreTo(4)],
  ["restore-4-error", "restore", {}, async (p) => { await restoreTo(4)(p); await p.fill("#r-pw", "wrong"); await p.click("[data-act=r-unlock]"); await p.waitForSelector("#r-pw-err"); }],
  ["restore-5-hello", "restore", {}, restoreTo(5)],
  ["restore-6-done", "restore", {}, restoreTo(6)],
  ["lock", null, { fixture: "locked" }, null],
  ["approve", "approve", {}, async (p) => { await p.waitForSelector(".req-card"); }],
  ["approve-multi", "approve", { fixture: "multipending" }, async (p) => { await p.waitForFunction(() => document.querySelectorAll(".req-card").length === 3); }],
  ["library-fresh", "import", {}, async (p) => { await scan(p); await p.click("[data-act=store]"); await p.waitForSelector(".done-mark"); await p.click("[data-act=tolib]"); await p.waitForSelector(".chip.ok"); }],
];

const browser = await launch();
const manifest = [];
async function shoot(name, pageKey, mock, prep, w, h, theme) {
  const { page, errors, context } = await openApp(browser, { width: w, height: h, theme, mock: Object.assign({ pollMs: 0 }, mock) });
  await page.waitForTimeout(300);
  if (pageKey && pageKey !== "restore") await nav(page, pageKey);
  if (pageKey === "restore" && mock.fixture !== "unpaired") await nav(page, "restore");
  if (prep) await prep(page);
  await page.waitForTimeout(450);
  const file = `${name}_${w}x${h}_${theme}.png`;
  await page.screenshot({ path: path.join(OUT, file) });
  const row = { file, errors, overflow: await overflowReport(page), smallText: await minFontReport(page), g5: await g5Report(page) };
  manifest.push(row);
  const bad = row.errors.length + row.overflow.length + row.smallText.length + row.g5.length;
  process.stdout.write(`${bad ? "FAIL" : "ok  "} ${file}${bad ? " " + JSON.stringify(row) : ""}\n`);
  await context.close();
}

for (const [name, key, mock, prep] of MAIN) {
  for (const [, w, h, themes] of SIZES) for (const t of themes) await shoot(name, key, mock, prep, w, h, t);
}
for (const [name, key, mock, prep] of EXTRA) {
  await shoot(name, key, mock, prep, 1440, 900, "light");
  if (["library-empty", "import-5-done", "restore-6-done", "lock", "library-worst", "approve-multi", "library-totp-codes"].includes(name)) await shoot(name, key, mock, prep, 1440, 900, "dark");
  if (["library-holding", "library-detail", "library-empty", "import-1-locations", "restore-4-unlock", "import-5-done", "restore-2-qr", "restore-6-done", "library-worst", "library-totp", "library-totp-codes", "import-1-error", "import-1-error-skipped", "approve-multi", "import-3-sorted"].includes(name)) await shoot(name, key, mock, prep, 390, 844, "light");
}
await browser.close();

const bad = manifest.filter((r) => r.errors.length + r.overflow.length + r.smallText.length + r.g5.length);
fs.writeFileSync(path.join(OUT, "manifest.json"), JSON.stringify({ total: manifest.length, failed: bad.length, shots: manifest }, null, 2));
console.log(`\n共 ${manifest.length} 张，失败 ${bad.length} 张；console.error/pageerror 合计 ${manifest.reduce((n, r) => n + r.errors.length, 0)}；水平溢出合计 ${manifest.reduce((n, r) => n + r.overflow.length, 0)}。目录 ${OUT}`);
process.exitCode = bad.length ? 1 : 0;

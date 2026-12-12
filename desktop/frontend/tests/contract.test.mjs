// 前端静态契约自检：资源完整、语法、行数、令牌纪律、安全边界、改动范围。
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const DIST = path.resolve(here, "../dist");
const read = (f) => fs.readFileSync(path.join(DIST, f), "utf8");
const files = fs.readdirSync(DIST);
const jsFiles = files.filter((f) => f.endsWith(".js"));
const cssFiles = files.filter((f) => f.endsWith(".css"));
const html = read("index.html");

test("index.html 引用的脚本和样式都在，dist 里没有没被引用的源文件", () => {
  const refs = [...html.matchAll(/(?:src|href)="([^"#]+\.(?:js|css))"/g)].map((m) => m[1]);
  for (const r of refs) assert.ok(files.includes(r), `缺文件 ${r}`);
  for (const f of [...jsFiles, ...cssFiles]) assert.ok(refs.includes(f), `${f} 没被 index.html 引用`);
});

test("所有 JS 能编译，没有语法错误", () => {
  for (const f of jsFiles) assert.doesNotThrow(() => new vm.Script(read(f), { filename: f }), f);
});

test("非测试 JS 源文件都不超过 500 行", () => {
  for (const f of jsFiles) {
    const n = read(f).split("\n").length;
    assert.ok(n <= 500, `${f} 有 ${n} 行`);
  }
});

test("图标都有定义", () => {
  const defined = new Set([...html.matchAll(/<symbol id="i-([a-z-]+)"/g)].map((m) => m[1]));
  const used = new Set();
  for (const f of jsFiles) for (const m of read(f).matchAll(/\bic\("([a-z-]+)"/g)) used.add(m[1]);
  for (const m of html.matchAll(/href="#i-([a-z-]+)"/g)) used.add(m[1]);
  for (const name of used) assert.ok(defined.has(name), `图标 ${name} 没定义`);
});

test("颜色只在 tokens.css 里出现，其他文件只用 CSS 变量", () => {
  const colorRe = /#[0-9a-fA-F]{3,8}\b|\b(?:rgb|rgba|hsl|hsla|oklch|oklab|lab|lch)\(/;
  for (const f of [...cssFiles, ...jsFiles]) {
    if (f === "tokens.css") continue;
    read(f).split("\n").forEach((line, i) => assert.ok(!colorRe.test(line), `${f}:${i + 1} 写了裸色值：${line.trim()}`));
  }
});

test("圆角和字号走令牌，除凭据库列表的次要字（13px、12px）外任何字号都不小于 14px", () => {
  for (const f of cssFiles) {
    if (f === "tokens.css") continue;
    read(f).split("\n").forEach((line, i) => {
      for (const m of line.matchAll(/border-radius:\s*([^;}]+)/g)) {
        const v = m[1].trim();
        assert.ok(/^(var\(--r-[a-z-]+\)|0|inherit)( (var\(--r-[a-z-]+\)|0))*$/.test(v), `${f}:${i + 1} 圆角没走令牌：${v}`);
      }
      for (const m of line.matchAll(/font-size:\s*([^;}]+)/g)) {
        assert.ok(/^var\(--fs-[a-z-]+\)$/.test(m[1].trim()), `${f}:${i + 1} 字号没走令牌：${m[1]}`);
      }
    });
  }
  const tokens = read("tokens.css");
  for (const m of tokens.matchAll(/--fs-([a-z-]+):\s*(\d+)px/g)) assert.ok(+m[2] >= ({ meta: 13, "row-sub": 12 }[m[1]] || 14), `字号令牌 ${m[0]} 太小`);
  // --fs-meta（列表头、分组头 13）和 --fs-row-sub（行里的灰字 12）只给凭据库列表用，别处不许用
  for (const f of cssFiles) if (f !== "tokens.css" && f !== "library.css") assert.doesNotMatch(read(f), /--fs-(meta|row-sub)\b/, `${f} 用了列表专用的小字`);
  for (const f of jsFiles) {
    for (const m of read(f).matchAll(/font(?:-size)?:\s*(\d+)px/g)) assert.ok(+m[1] >= 14, `${f} 里有 ${m[1]}px 的字`);
  }
});

test("前端硬规：外壳不可选、可点 pointer、禁用 not-allowed、减少动效、减少透明度", () => {
  const css = cssFiles.map(read).join("\n");
  assert.match(css, /body\s*\{\s*user-select:\s*none/);
  assert.match(css, /\.val[^{]*\{\s*user-select:\s*text/s);
  assert.match(css, /button[^{]*\{\s*cursor:\s*pointer/s);
  assert.match(css, /button:disabled[^{]*\{\s*cursor:\s*not-allowed/s);
  assert.match(css, /@media \(prefers-reduced-motion: reduce\)/);
  assert.match(css, /@media \(prefers-reduced-transparency: reduce\)\s*\{[^}]*background:\s*var\(--glass-solid\)/s);
  assert.doesNotMatch(css, /transition:\s*all/);
});

test("没有 console 输出、没有存储 API、没有 any", () => {
  for (const f of jsFiles) {
    const src = read(f);
    assert.doesNotMatch(src, /\bconsole\.(log|info|warn|error|debug)\b/, `${f} 有 console 输出`);
    // 唯一例外：splitter.js 用 localStorage 记列表宽度，只存这一个键、一个数字（负责人要求）
    const store = f === "splitter.js" ? src.replace(/\blocalStorage\.(getItem|removeItem)\(LW_KEY\)|\blocalStorage\.setItem\(LW_KEY, String\(Math\.round\(n\)\)\)/g, "") : src;
    assert.doesNotMatch(store, /\b(localStorage|sessionStorage|indexedDB)\b/, `${f} 用了浏览器存储`);
    assert.doesNotMatch(src, /:\s*any\b|\bas any\b/, `${f} 出现 any`);
  }
});

test("没有硬编码真实密钥、本机路径或原型里的假条数", () => {
  const all = [...jsFiles, ...cssFiles, "index.html"].map((f) => [f, read(f)]);
  for (const [f, src] of all) {
    assert.doesNotMatch(src, /\bsk-[A-Za-z0-9]{16,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY/, `${f} 像是含真实密钥`);
    assert.doesNotMatch(src, /[A-Z]:\\\\?Users\\\\?[a-z]|\/home\/[a-z]|\/Users\/[a-z]/i, `${f} 写死了本机路径`);
    assert.doesNotMatch(src, /真我|yolo|cyancity/i, `${f} 写死了原型里的设备名或账号`);
  }
  for (const f of jsFiles) {
    assert.doesNotMatch(read(f), /(?<![\d.])(86|91|126|132|1,284)\s*(条|个|段)/, `${f} 写死了原型里的条数`);
  }
});

test("不保留原型演示面板，也没有清空或改写 .env 的入口", () => {
  const all = [...jsFiles, "index.html"].map(read).join("\n");
  assert.doesNotMatch(all, /proto-panel|proto-toggle|原型面板/);
  assert.doesNotMatch(all, /(清空|删除|删掉|改写|覆盖)[^"`<\n]{0,6}\.env[^"`<\n]{0,8}(按钮|data-act)/);
  const bridge = read("bridge.js");
  const caps = [...bridge.matchAll(/^\s+\w+: "(\w+)",$/gm)].map((m) => m[1]);
  assert.ok(caps.length >= 10, "没读到 CAPS 映射");
  for (const c of caps) assert.doesNotMatch(c, /(Clear|Delete|Wipe|Rewrite|Remove).*Env|Env.*(Clear|Delete|Wipe|Rewrite|Remove)/, `${c} 像是清 .env 的方法`);
  assert.match(read("ledger.js"), /原 \.env 文件只读，不改不删/);
  assert.match(read("import.js"), /\.env 文件原样没动，里面的明文还在/);
});

test("待合并的后端方法都写进了 BRIDGE.md 且在 desktop/*.go 上真实导出", () => {
  const doc = fs.readFileSync(path.resolve(here, "../BRIDGE.md"), "utf8");
  const desktopDir = path.resolve(here, "../..");
  const goSrc = fs.readdirSync(desktopDir)
    .filter((f) => f.endsWith(".go") && !f.endsWith("_test.go"))
    .map((f) => fs.readFileSync(path.join(desktopDir, f), "utf8"))
    .join("\n");
  const caps = [...read("bridge.js").matchAll(/^\s+(\w+): "(\w+)",$/gm)];
  for (const [, key, method] of caps) {
    assert.ok(doc.includes("`" + method + "`"), `BRIDGE.md 没写 ${method}`);
    assert.ok(doc.includes(key), `BRIDGE.md 没写 CAPS 键 ${key}`);
    assert.ok(new RegExp(`func\\s*\\(\\w+\\s+\\*App\\)\\s+${method}\\s*\\(`).test(goSrc), `desktop/*.go 缺少 Wails 导出方法 ${method}`);
  }
});

test("非测试 Go 源文件都不超过 500 行", () => {
  const desktopDir = path.resolve(here, "../..");
  for (const f of fs.readdirSync(desktopDir).filter((x) => x.endsWith(".go") && !x.endsWith("_test.go"))) {
    const n = fs.readFileSync(path.join(desktopDir, f), "utf8").split("\n").length;
    assert.ok(n <= 500, `desktop/${f} 有 ${n} 行`);
  }
});

test("代码改动只在 desktop/ 里，双端对齐文档可同步（不碰 broker、worker、cli、android、ios 代码）", (t) => {
  let out;
  try {
    const base = execFileSync("git", ["merge-base", "HEAD", "origin/main"], { cwd: here, encoding: "utf8" }).trim();
    out = execFileSync("git", ["diff", "--name-only", base], { cwd: here, encoding: "utf8" })
      + execFileSync("git", ["ls-files", "--others", "--exclude-standard"], { cwd: path.resolve(here, "../../.."), encoding: "utf8" });
  } catch (e) {
    t.skip("没有 git 或 origin/main");
    return;
  }
  const changed = out.split("\n").map((s) => s.trim()).filter(Boolean);
  const docAllowed = (f) => ["SECURITY.md", "docs/PARITY.md", "docs/PROTOCOL.md"].includes(f) || f.startsWith("docs/wip/");
  for (const f of changed) assert.ok(f.startsWith("desktop/") || docAllowed(f), `改到了 desktop 与对齐文档以外：${f}`);
});

test("租约与落盘记录区只用 DOM API 渲染服务端字段，不拼 HTML", () => {
  const src = read("leases.js");
  assert.doesNotMatch(src, /\.innerHTML|\.outerHTML|insertAdjacentHTML|document\.write/, "leases.js 不许拼 HTML");
  assert.match(src, /textContent/);
  const approve = read("approve.js");
  assert.match(approve, /ApproveWithLease/, "审批卡要能带租约时长批准");
  assert.match(approve, /仅不写磁盘生效，随时可在「设备」页吊销/);
});

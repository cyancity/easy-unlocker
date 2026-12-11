"use strict";

// import.js：.env 智能导入向导（选位置、扫描、核对、加密存入、完成）。
// 扫描和核对只碰变量名；值到第 4 步才由后端在本机读一次。原 .env 文件只读，前端没有任何清空或改写入口。

// 键是 .env 变量名，可能叫 toString、constructor、__proto__，所以用无原型对象。
function dict() { return Object.create(null); }

const imp = {
  step: 1, locs: null, repos: null, locErr: "", stats: {}, stage: 0, review: null, tab: "unsure",
  decided: dict(), take: dict(), expanded: dict(), ev: dict(), result: null, scanning: false,
};
let scanSeq = 0;
const STEP_NAMES = ["选位置", "扫描", "核对", "加密存入"];
const STEP_SUBS = { 1: "选要扫描的位置", 2: "扫描变量名和代码里的用法", 3: "看一眼拿不准的几条", 4: "在本机读值并加密存入", 5: "导入完成" };
const SCAN_STAGES = ["files", "names", "config", "repos", "infer"];

function impReset() {
  Object.assign(imp, { step: 1, stats: {}, stage: 0, review: null, tab: "unsure", decided: dict(), take: dict(), expanded: dict(), ev: dict(), result: null, scanning: false });
}

function normLocation(l) {
  const badFiles = (Array.isArray(l.bad_files) ? l.bad_files : []).map(String).filter(Boolean);
  return {
    path: String(l.path || ""), desc: String(l.desc || ""), error: String(l.error || ""), files: +l.files || 0,
    badFiles, skipped: [], checked: l.checked !== false && (!l.error || badFiles.length > 0),
  };
}

async function loadLocations() {
  imp.locs = null;
  imp.locErr = "";
  try {
    const r = (await B.importLocations()) || {};
    imp.locs = (Array.isArray(r.locations) ? r.locations : []).map(normLocation);
    imp.repos = r.repos || null;
  } catch (e) {
    imp.locs = [];
    imp.locErr = errText(e);
  }
  if (page === "import") renderImport();
}

// 步骤条压成一行；内容区不到 760 宽时只写「第 3 步，共 4 步：核对」（CSS 容器查询切换）。
function stepsBar(cur) {
  return `<div class="steps-wrap"><ol class="steps" aria-label="第 ${cur} 步，共 4 步">${STEP_NAMES.map((n, i) => {
    const k = i + 1, cls = k < cur ? "done" : k === cur ? "on" : "";
    return `${i ? '<li class="step-sep" aria-hidden="true"></li>' : ""}<li class="step ${cls}"${k === cur ? ' aria-current="step"' : ""}><span class="n">${k < cur ? ic("check") : k}</span><span class="lbl">${n}</span></li>`;
  }).join("")}</ol><div class="steps-short" aria-hidden="true">第 ${cur} 步，共 4 步：<b>${STEP_NAMES[cur - 1]}</b></div></div>`;
}

// 路径部分用等宽字，夹在里面的中文说明用正文字体。
function monoPath(p) {
  return String(p || "").split(/([\u3000-\u303f\u4e00-\u9fff\uff00-\uffef]+(?:\s*[\u3000-\u303f\u4e00-\u9fff\uff00-\uffef]+)*)/)
    .map((seg, i) => (!seg ? "" : i % 2 ? `<span class="zh">${esc(seg)}</span>` : `<span class="mono">${esc(seg)}</span>`)).join("");
}

function step1Html() {
  if (!imp.locs) return `<h2>正在找 .env 文件</h2><p class="lead">只看文件名和位置，不打开文件。</p><span class="skel" style="height:160px;border-radius:var(--r-row)"></span>`;
  if (!imp.locs.length) {
    const pick = B.has("importPickFolder") ? `<button type="button" class="btn btn-primary" data-act="addfolder">${ic("plus")}添加文件夹</button>` : "";
    return `<div class="empty"><div><div class="ico">${ic("folder")}</div><h2>${imp.locErr ? "没能列出要扫的位置" : "这几个位置没找到 .env 文件"}</h2>
      <p>${imp.locErr ? esc(imp.locErr) : "换个文件夹试试，比如项目所在的盘。扫描时只读变量名。"}</p><div class="acts">${pick}</div></div></div>`;
  }
  let h = `<h2>从哪里收集？</h2><p class="lead">这台电脑上找到的位置，勾掉不想扫的。</p><div class="loc-list">`;
  imp.locs.forEach((l, i) => {
    const bad = !!l.error;
    const skipped = l.skipped.length ? `<div class="d">已跳过 ${l.skipped.length > 1 ? `${fmtNum(l.skipped.length)} 个读不了的文件` : `<span class="selectable">${esc(l.skipped[0])}</span>`}，其余文件照常扫。</div>` : "";
    const skipBtn = l.badFiles.length
      ? `<button type="button" class="btn btn-sm btn-ghost" data-skipfile="${i}">${l.badFiles.length > 1 ? `跳过这 ${fmtNum(l.badFiles.length)} 个文件` : "跳过这个文件"}</button>`
      : `<button type="button" class="btn btn-sm btn-ghost" data-skip="${i}">这个位置不扫了${l.files ? `（${fmtNum(l.files)} 个文件）` : ""}</button>`;
    h += `<div class="loc${bad ? " err" : ""}"><input type="checkbox" id="loc${i}" data-loc="${i}"${l.checked ? " checked" : ""}${bad ? ` aria-invalid="true" aria-describedby="loc-err${i}"` : ""}>
      <label for="loc${i}"><div class="p" title="${esc(l.path)}">${monoPath(l.path)}</div>${l.desc ? `<div class="d">${esc(l.desc)}</div>` : ""}${skipped}
      ${bad ? `<div class="errline" id="loc-err${i}">${ic("alert")}<span>${esc(l.error)}</span></div>` : ""}</label>
      ${bad ? skipBtn : ic("folder")}</div>`;
  });
  h += "</div>";
  if (B.has("importPickFolder")) h += `<button type="button" class="btn btn-sm btn-text add-folder" data-act="addfolder">${ic("plus")}添加文件夹</button>`;
  const r = imp.repos;
  if (r && (r.count || (r.roots && r.roots.length))) {
    const roots = Array.isArray(r.roots) ? r.roots.join(" 和 ") : "";
    h += `<p class="infer">${ic("code")}<span class="grow">推断用途时会搜 ${roots ? `<span class="selectable">${esc(roots)}</span> 里的 ` : ""}${fmtNum(r.count)} 个仓库。</span></p>`;
  }
  return h;
}

function step2Html() {
  const s = imp.stats;
  const stage = imp.stage;
  const items = [
    [s.env_files != null ? `找到 ${fmtNum(s.env_files)} 个 .env 文件和 ${fmtNum(s.key_files)} 个密钥文件` : "找 .env 文件和密钥文件", ""],
    [s.vars != null ? `读出 ${fmtNum(s.vars)} 个变量名` : "读变量名", "值没读"],
    [s.config != null ? `认出 ${fmtNum(s.config)} 个普通配置，留在 .env 不收` : "认出普通配置，留在 .env 不收", "端口、开关、地址这类"],
    [s.repos_total != null ? `在 ${fmtNum(s.repos_total)} 个仓库里找用法` : "在代码里找用法", s.repos_done != null ? `已查 ${fmtNum(s.repos_done)} 个` : ""],
    ["推断用途，按 6 类整理", ""],
  ];
  let h = `<h2>正在扫描</h2><p class="lead">可以离开这一页，扫完回来接着核对。</p><ol class="scan-list" aria-live="polite">`;
  items.forEach(([t, extra], i) => {
    const st = i < stage ? "done" : i === stage ? "run" : "wait";
    const mark = st === "done" ? ic("check") : st === "run" ? '<span class="spin" aria-hidden="true"></span>' : `<span aria-hidden="true">${i + 1}</span>`;
    h += `<li class="${st}"><span class="st">${mark}</span><span class="grow">${t}${extra ? `<span class="extra">，${extra}</span>` : ""}</span>${st === "run" ? '<span class="sr">进行中</span>' : ""}</li>`;
  });
  return h + "</ol>";
}

const catLabel = (k) => (k === "none" ? "不是凭据，不收" : catOf(k).name);
// 分段按钮用短名，一律不折行；全称放悬停提示。
const SHORT_CAT = { login: "账号密码", totp: "两步验证", api: "API 密钥", token: "令牌/推送", db: "数据库/云", key: "密钥/证书", none: "不收" };
const segLabel = (k) => SHORT_CAT[k] || catLabel(k);
const unsureList = () => (imp.review && Array.isArray(imp.review.unsure) ? imp.review.unsure : []);
const sortedList = () => (imp.review && Array.isArray(imp.review.sorted) ? imp.review.sorted : []);
const configInfo = () => (imp.review && imp.review.config) || { count: 0, rows: [] };
const sortedTotal = () => sortedList().reduce((n, g) => n + (+g.count || 0), 0);
const choiceOf = (u) => (u.var in imp.decided ? imp.decided[u.var] : (u.guess_cat || ""));

function importN() {
  let n = sortedTotal();
  unsureList().forEach((u) => { const c = choiceOf(u); if (c && c !== "none") n++; });
  return n + Object.keys(imp.take).length;
}

// 标题用后端总数；没展开时按钮写总数减已显示，展开后后端没给全的写明去向。
function moreHtml(open, rest, key, unit, fate) {
  if (rest <= 0) return "";
  if (!open) return `<button type="button" class="more-row" data-more="${esc(key)}">展开其余 ${fmtNum(rest)} ${unit}</button>`;
  return `<div class="ok-row"><div class="grow"><div class="why">另外 ${fmtNum(rest)} ${unit}没逐条列出，${fate}。</div></div></div>`;
}

function step3Html() {
  const unsure = unsureList();
  const untouched = unsure.filter((u) => !(u.var in imp.decided)).length;
  const rest = sortedTotal();
  let h = `<h2>${unsure.length && untouched ? `有 ${fmtNum(unsure.length)} 条拿不准，已经按猜的选好` : unsure.length ? "拿不准的都看过了" : "都认出来了"}</h2>
    <p class="lead">${unsure.length && untouched ? "看一眼对不对，不对就点别的。" : "可以存入了。"}</p>`;
  const cfg = configInfo();
  const tabs = [["unsure", "拿不准", unsure.length], ["sorted", "已整理", rest], ["config", "不收的配置", +cfg.count || 0]];
  h += `<div class="summary"><div class="seg" role="tablist" id="imp-seg" aria-label="核对范围">${tabs.map(([k, label, n]) =>
    `<button type="button" role="tab" data-imptab="${k}" aria-selected="${imp.tab === k}">${label}<span class="badge soft">${fmtNum(n)}</span></button>`).join("")}</div></div>`;
  if (imp.tab === "unsure") {
    if (!unsure.length) return h + `<p class="lead">这次没有拿不准的变量。</p>`;
    unsure.forEach((u, i) => {
      const c = choiceOf(u), touched = u.var in imp.decided;
      const lead = touched ? (c === "none" ? "你选了不收，留在 .env。" : `你选了“${catLabel(c)}”。`) : (u.guess_cat ? `猜的：${esc(u.guess)}` : esc(u.guess || "猜不出来，你认得吗？"));
      const allowed = (Array.isArray(u.options) ? u.options : []).filter((o) => o === "none" || CAT_KEYS.includes(o));
      const opts = allowed.length ? allowed : ["api", "token", "none"];
      h += `<div class="q-row${c === "none" ? " off" : ""}"><div class="vn selectable">${esc(u.var)}</div><div class="where">${esc(u.where)}</div><div class="guess">${lead}</div>
        <div class="seg" role="radiogroup" id="seg-q${i}" aria-label="${esc(u.var)} 放进哪一类">${opts.map((o) =>
          `<button type="button" role="radio" aria-checked="${c === o}" data-decide="${esc(u.var)}" data-to="${esc(o)}" title="${esc(catLabel(o))}">${esc(segLabel(o))}</button>`).join("")}</div></div>`;
    });
  } else if (imp.tab === "sorted") {
    sortedList().forEach((g) => {
      const rows = Array.isArray(g.rows) ? g.rows : [];
      const open = imp.expanded[g.cat];
      const total = Math.max(+g.count || 0, rows.length), shown = open ? rows.length : Math.min(3, rows.length);
      h += `<div class="cat-group"><div class="cat-group-head">${catTile(g.cat)}${catOf(g.cat).name}<span class="muted">${fmtNum(total)} 条</span></div>`;
      rows.slice(0, shown).forEach((r) => {
        const ev = imp.ev[r.var];
        h += `<div class="ok-row"><div class="grow"><div class="vn selectable">${esc(r.var)}</div><div class="why">${esc(r.purpose)}</div></div>
          <button type="button" class="btn btn-sm btn-text" data-ev="${esc(r.var)}" aria-expanded="${!!ev}">${ev ? "收起依据" : "看依据"}</button></div>`;
        if (ev) h += `<div class="ev"><div>${esc(r.evidence || "没有记下代码位置")}</div>${r.projects > 1 ? `<div>另有 ${fmtNum(r.projects - 1)} 个项目也在用</div>` : ""}</div>`;
      });
      h += moreHtml(open, total - shown, g.cat, "条", "存入时一起收");
      h += "</div>";
    });
  } else {
    const rows = Array.isArray(cfg.rows) ? cfg.rows : [];
    const open = imp.expanded.__config;
    const total = Math.max(+cfg.count || 0, rows.length), shown = open ? rows.length : Math.min(6, rows.length);
    h += `<div class="cat-group"><div class="cat-group-head">${ic("settings")}这些是普通配置，留在 .env<span class="muted">${fmtNum(total)} 个</span></div>`;
    rows.slice(0, shown).forEach((r) => {
      const taken = r.var in imp.take;
      h += `<div class="ok-row"><div class="grow"><div class="vn selectable">${esc(r.var)}</div><div class="why">${esc(r.why)}</div></div>
        <button type="button" class="btn btn-sm btn-text" data-take="${esc(r.var)}" aria-pressed="${taken}">${taken ? "已改成要收" : "这条要收"}</button></div>`;
    });
    h += moreHtml(open, total - shown, "__config", "个", "都留在 .env 不收");
    h += "</div>";
  }
  return h;
}

function step4Html() {
  return `<h2>正在加密存入</h2><p class="lead">值只在这台电脑的内存里读一次，读完马上加密。</p><ol class="scan-list">
    <li class="run"><span class="st"><span class="spin" aria-hidden="true"></span></span>在本机读值，加密写进凭据库</li>
    <li class="wait"><span class="st">2</span>把密文同步到手机</li></ol>`;
}

function step5Html() {
  const r = imp.result || {};
  const by = r.by_cat || {};
  let h = `<div class="done-mark draw" aria-hidden="true"><svg viewBox="0 0 24 24"><path d="M20 6 9 17l-5-5"/></svg></div>`;
  h += `<h2>${fmtNum(r.stored)} 条凭据已加密存进库</h2><p class="lead">`;
  h += r.duplicate ? `去重后新增 ${fmtNum(r.added)} 条，另外 ${fmtNum(r.duplicate)} 条库里本来就有、值也一样。` : `新增 ${fmtNum(r.added)} 条。`;
  h += `.env 文件原样没动，里面的明文还在。</p><div class="cat-counts">${catCounts(by)}</div>`;
  return h;
}

function unsupportedHtml() {
  return `<div class="empty"><div><div class="ico">${ic("scan")}</div><h2>这个版本还不能智能导入</h2>
    <p>桌面端升级后就能用：只读 .env 里的变量名，按代码里的用法写好中文用途再存进库，原 .env 文件不改。</p></div></div>`;
}

function footHtml() {
  const step = imp.step;
  if (step === 1) {
    if (!imp.locs || !imp.locs.length) return "";
    const n = imp.locs.filter((l) => l.checked).length;
    return `<span class="grow">勾了 ${fmtNum(n)} 个位置，扫描时只读变量名，不读值。</span><button type="button" class="btn btn-primary" data-act="scan"${n ? "" : " disabled"}>${ic("scan")}开始扫描</button>`;
  }
  if (step === 2) return `<span class="grow">扫描中，不读任何值。</span><button type="button" class="btn btn-ghost" data-act="cancelscan">停止扫描</button>`;
  if (step === 3) {
    const none = unsureList().filter((u) => !choiceOf(u)).map((u) => u.var);
    const note = none.length > 2 ? `${none[0]} 等 ${fmtNum(none.length)} 条还没选，先不收。` : none.length ? `${none.join("、")} 还没选，先不收。` : "拿不准的都放好了。";
    const n = importN();
    return `<button type="button" class="btn btn-ghost" data-act="back1">${ic("left")}上一步</button><span class="grow">${esc(note)}</span>
      <button type="button" class="btn btn-primary" data-act="store"${n ? "" : " disabled"}>${ic("lock")}加密存入 <span id="imp-n">${fmtNum(n)}</span> 条</button>`;
  }
  if (step === 4) return `<span class="grow">正在加密，别关窗口。</span>`;
  return `<span class="grow">原 .env 先保留一周，确认脚本都能从库里取到，再自己打开原文件删掉这些行。</span><button type="button" class="btn btn-primary" data-act="tolib">${ic("vault")}去凭据库看看</button>`;
}

function renderImport() {
  const root = $("page-import");
  const ok = B.has("importScan");
  const step = imp.step;
  const empty = ok && step === 1 && imp.locs && !imp.locs.length;
  const sub = !ok ? "等桌面端升级后可用" : empty ? "没找到 .env 文件" : STEP_SUBS[step];
  let body = !ok ? unsupportedHtml() : step === 1 ? step1Html() : step === 2 ? step2Html() : step === 3 ? step3Html() : step === 4 ? step4Html() : step5Html();
  const scroll = root.querySelector(".wiz-body")?.scrollTop || 0;
  const foot = ok ? footHtml() : "";
  // 单栏向导：步骤条下面一行去向说明，账本收进抽屉（点「看去向账本」才打开）。
  root.innerHTML = `<header class="toolbar glass"><div class="titles"><h1>智能导入 .env</h1><div class="sub">${sub}</div></div></header>
    <div class="wiz"><section class="card wiz-main" aria-label="导入步骤"><div class="wiz-body"><div class="wiz-col">${ok && !empty ? stepsBar(Math.min(step, 4)) + ledgerLine(step) : ""}${body}</div></div>
    ${foot ? `<div class="wiz-foot"><div class="wiz-col">${foot}</div></div>` : ""}</section></div>`;
  const wb = root.querySelector(".wiz-body");
  if (wb && scroll) wb.scrollTop = scroll;
  root.querySelectorAll(".seg[id]").forEach((sg) => moveLens(sg, sg.querySelector('[aria-selected="true"], [aria-checked="true"]'), "x"));
  renderNav();
}

function enterImport() {
  if (B.has("importScan") && imp.step === 1 && !imp.locs) loadLocations();
  renderImport();
}

async function startScan() {
  const seq = ++scanSeq;
  const chosen = imp.locs.filter((l) => l.checked);
  const paths = chosen.map((l) => l.path);
  const skipFiles = chosen.flatMap((l) => l.skipped);
  imp.step = 2; imp.stage = 0; imp.stats = {}; imp.scanning = true;
  renderImport();
  try {
    const review = (await B.importScan(paths, skipFiles)) || {};
    if (seq !== scanSeq) return;
    imp.review = review;
    imp.stats = Object.assign({}, imp.stats, review.stats || {});
    imp.step = 3; imp.tab = "unsure"; imp.decided = dict(); imp.take = dict();
  } catch (e) {
    if (seq !== scanSeq) return;
    toast(errText(e), true);
    imp.step = 1;
  }
  imp.scanning = false;
  if (page === "import") renderImport();
}

function onScanProgress(p) {
  if (!imp.scanning || !p) return;
  imp.stats = Object.assign({}, imp.stats, p);
  const i = SCAN_STAGES.indexOf(p.stage);
  if (i >= 0) imp.stage = Math.max(imp.stage, i);
  if (page === "import") renderImport();
}

async function store() {
  const decisions = dict();
  unsureList().forEach((u) => { decisions[u.var] = choiceOf(u) || "none"; });
  Object.keys(imp.take).forEach((v) => { decisions[v] = "take"; });
  imp.step = 4;
  renderImport();
  try {
    imp.result = (await B.importCommit(decisions)) || {};
    if (Array.isArray(imp.result.keys)) lib.fresh = new Set(imp.result.keys.map(String));
    imp.step = 5;
    state.importPending = await B.importPendingCount();
    loadItems();
  } catch (e) {
    toast(errText(e), true);
    imp.step = 3;
  }
  if (page === "import") renderImport();
}

function bumpCount() {
  const n = $("imp-n");
  if (!n || reduceMotion() || !n.animate) return;
  n.style.display = "inline-block";
  n.animate([{ transform: "translateY(60%)", opacity: 0 }, { transform: "translateY(0)", opacity: 1 }], { duration: 250, easing: "cubic-bezier(0.22, 1, 0.36, 1)" });
}

async function expandMore(group) {
  imp.expanded[group] = true;
  if (!B.has("importMore") || !imp.review) {
    renderImport();
    return;
  }
  try {
    if (group === "__config") {
      const cfg = configInfo();
      const rows = Array.isArray(cfg.rows) ? cfg.rows : [];
      const total = Math.max(+cfg.count || 0, rows.length);
      if (rows.length < total) {
        const res = (await B.importMore("__config", rows.length, Math.max(200, total - rows.length))) || {};
        const extra = Array.isArray(res.config) ? res.config : [];
        const seen = new Set(rows.map((r) => r.var));
        extra.forEach((r) => { if (r && r.var && !seen.has(r.var)) { seen.add(r.var); rows.push(r); } });
        imp.review.config = { count: Math.max(total, +res.total || 0, rows.length), rows };
      }
    } else {
      const grp = sortedList().find((g) => g.cat === group);
      if (grp) {
        const rows = Array.isArray(grp.rows) ? grp.rows : (grp.rows = []);
        const total = Math.max(+grp.count || 0, rows.length);
        if (rows.length < total) {
          const res = (await B.importMore(group, rows.length, Math.max(200, total - rows.length))) || {};
          const extra = Array.isArray(res.rows) ? res.rows : [];
          const seen = new Set(rows.map((r) => r.var));
          extra.forEach((r) => { if (r && r.var && !seen.has(r.var)) { seen.add(r.var); rows.push(r); } });
          grp.count = Math.max(total, +res.total || 0, rows.length);
        }
      }
    }
  } catch (e) {
    toast(errText(e), true);
  }
  if (page === "import") renderImport();
}

function bindImport() {
  const root = $("page-import");
  root.addEventListener("change", (e) => {
    const i = e.target.dataset.loc;
    if (i == null) return;
    imp.locs[+i].checked = e.target.checked;
    renderImport();
  });
  root.addEventListener("click", async (e) => {
    const t = e.target.closest("button");
    if (!t || t.disabled) return;
    const d = t.dataset;
    if (d.decide) { const before = importN(); imp.decided[d.decide] = d.to; renderImport(); if (importN() !== before) bumpCount(); return; }
    if (d.imptab) { imp.tab = d.imptab; renderImport(); return; }
    if (d.ev) { imp.ev[d.ev] = !imp.ev[d.ev]; renderImport(); return; }
    if (d.more) { await expandMore(d.more); return; }
    if (d.take) { const before = importN(); if (d.take in imp.take) delete imp.take[d.take]; else imp.take[d.take] = true; renderImport(); if (importN() !== before) bumpCount(); return; }
    if (d.skip) { imp.locs.splice(+d.skip, 1); renderImport(); return; }
    if (d.skipfile) { const l = imp.locs[+d.skipfile]; l.skipped = l.skipped.concat(l.badFiles); l.badFiles = []; l.error = ""; l.checked = true; renderImport(); return; }
    const a = d.act;
    if (a === "scan") startScan();
    else if (a === "cancelscan") { scanSeq++; imp.scanning = false; B.importCancel().catch(() => {}); imp.step = 1; renderImport(); }
    else if (a === "back1") { impReset(); renderImport(); }
    else if (a === "store") store();
    else if (a === "tolib") { lib.flash = `刚收进 ${fmtNum((imp.result || {}).added)} 条凭据，按 6 类放好了。`; impReset(); libSetCat("all"); goto("library"); }
    else if (a === "addfolder") {
      try {
        const f = await B.importPickFolder();
        if (f && f.path) { imp.locs.push(normLocation(f)); renderImport(); }
      } catch (err) { toast(errText(err), true); }
    } else if (a === "payload") openPayload();
    else if (a === "payload-example") openPayload(true);
    else if (a === "ledger") openLedger();
  });
  B.on("import:progress", onScanProgress);
}

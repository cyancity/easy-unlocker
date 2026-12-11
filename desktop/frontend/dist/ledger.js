"use strict";

// ledger.js：导入页的「去向账本」（一行说明加抽屉），以及「发给模型的原文」抽屉。
// 绿勾是已经发生的，空心圈是还没发生的；发给模型是唯一离开本机的东西，一直用琥珀色。

function ledgerRows(step) {
  const st = imp.stats || {};
  const done = step >= 5;
  const res = imp.result || {};
  const sent = st.sent || 0;
  const filesKnown = st.env_files != null;
  return [
    {
      st: step >= 3 ? "ok" : "todo",
      t: step >= 3 ? `读了 ${fmtNum(st.vars)} 个变量名` : step === 2 ? "正在读变量名" : "会读变量名",
      d: step >= 2 && filesKnown ? `来自 ${fmtNum(st.env_files)} 个 .env 和 ${fmtNum(st.key_files)} 个密钥文件，用来认出是哪类凭据。` : "只读名字，用来认出它是哪类凭据。",
      w: "第 2 步",
    },
    {
      st: "out",
      t: step >= 3 ? `发给模型 ${fmtNum(sent)} 段代码，已打码` : step === 2 ? `正在发给模型，已发 ${fmtNum(sent)} 段` : "会发给模型：变量名和用到它的代码行",
      d: "只发这些。代码行里像密钥的字符串先打码，值本身从不发出。",
      w: "第 2 步",
      btn: B.has("importPayload") && step >= 2 && sent > 0 ? `看原文，${fmtNum(sent)} 段` : B.has("importScan") && step <= 1 ? "看一段示例" : "",
      act: step <= 1 ? "payload-example" : "payload",
    },
    {
      st: done ? "ok" : "todo",
      t: done ? `在本机读了 ${fmtNum(res.read)} 个值，读完立刻加密` : "变量的值：到第 4 步才读",
      d: done ? "明文只在这台电脑的内存里停留，没写日志，没发给模型。" : "扫描和核对时一个都不读。你点了“加密存入”，才在本机读一次。",
      w: "第 4 步",
    },
    {
      st: done ? "ok" : "todo",
      t: done ? `写进本机加密库 ${fmtNum(res.stored)} 条` : "只写进本机加密库",
      d: done ? "同步到手机的是密文。" : "不写日志，不上传明文，同步到手机的是密文。",
      w: "第 4 步",
    },
    {
      st: "keep",
      t: "原 .env 文件只读，不改不删",
      d: done ? ".env 里的明文原样保留，没有清空。先保留一周，确认脚本都能从库里取到，再自己打开原 .env 删掉这些行。" : "导入后 .env 里的明文原样保留，不会自动清空，也不会改写原文件。",
      w: "全程",
    },
  ];
}

// 步骤条下面一行：一句话说清去向，点「看去向账本」打开抽屉看全部明细。
function ledgerLine(step) {
  const text = step >= 5 ? "导入完成，明文一直没离开这台电脑" : step >= 4 ? "值只在本机内存里读一次，读完马上加密" : "只读变量名，值到第 4 步才在本机读";
  return `<p class="ledger-line">${ic("shield")}<span class="grow">${text}</span><button type="button" class="btn btn-sm btn-text" data-act="ledger" aria-haspopup="dialog">${ic("book")}看去向账本</button></p>`;
}

function ledgerHtml(step) {
  const stateText = { ok: "已完成", out: "会离开本机", todo: "还没发生", keep: "全程保证" };
  const node = { ok: ic("check"), out: ic("send"), todo: "", keep: ic("file") };
  let h = `<p class="ledger-s">${step >= 5 ? "导入完成，明文一直没离开这台电脑。" : "这次导入碰了什么，都记在这里。"}</p><ol class="tl">`;
  ledgerRows(step).forEach((r) => {
    h += `<li class="lgr ${r.st}"><span class="node ${r.st}" aria-hidden="true">${node[r.st]}</span><div class="grow">
      <div class="tt">${r.t}<span class="sr">，${stateText[r.st]}</span></div><div class="dd">${r.d}</div><div class="when">${r.w}</div>
      ${r.btn ? `<button type="button" class="btn btn-sm btn-ghost" data-act="${r.act}">${ic("code")}${r.btn}</button>` : ""}</div></li>`;
  });
  return h + "</ol>";
}

// 去向账本抽屉：宽 420 的玻璃抽屉，里面的「看原文」「看一段示例」照常打开原文抽屉。
function openLedger() {
  const step = B.has("importScan") ? imp.step : 1;
  $("layer").innerHTML = `<div class="scrim drawer-scrim" id="scrim"><div class="sheet ledger-sheet glass thick float" role="dialog" aria-modal="true" aria-labelledby="lg-t">
    <div class="sheet-head"><h2 id="lg-t">去向账本</h2><button type="button" class="icon-btn" data-act="closelayer" aria-label="关闭">${ic("x")}</button></div>
    <div class="sheet-body ledger">${ledgerHtml(step)}</div></div></div>`;
  const sc = $("scrim");
  requestAnimationFrame(() => sc.classList.add("open"));
  sc.querySelector('[data-act="closelayer"]').focus();
}

function payloadLine(line) {
  if (typeof line === "string") return `<div>${esc(line)}</div>`;
  if (!Array.isArray(line)) return "";
  return `<div>${line.map((s) => (s && s.masked ? `<span class="m">${esc(s.t)}</span>` : esc(s && s.t))).join("")}</div>`;
}

// 扫描前给看的固定示例：不是用户的代码，只演示发出去的样子。
const PAYLOAD_EXAMPLE = {
  total: 1,
  sample: { var: "WEBHOOK_SECRET", blocks: [
    { where: "示例项目/push.ts 第 12 到 13 行", lines: ["const body = JSON.stringify(msg)", "const sig = hmac(process.env.WEBHOOK_SECRET, body)"] },
    { where: "示例项目/.env.example 第 3 行", lines: [[{ t: "WEBHOOK_SECRET=" }, { t: "••••••••（已打码）", masked: true }]] },
  ] },
  reply: { purpose: "给推送请求签名", category: "token" },
};

async function openPayload(example) {
  let data = PAYLOAD_EXAMPLE;
  if (!example) {
    try { data = await B.importPayload(); } catch (e) { toast(errText(e), true); return; }
  }
  const d = data || {};
  const sample = d.sample || {};
  const blocks = Array.isArray(sample.blocks) ? sample.blocks : [];
  const reply = d.reply || {};
  let body = example ? "<p>这是示例，不是你的代码。扫描时每个变量发给模型的就是这个样子：变量名加上用到它的几行代码，像密钥的字符串先打码（标黄），值本身不发。</p>"
    : `<p>一共 ${fmtNum(d.total)} 段，这里是其中 1 段，和发出去的一字不差。像密钥的字符串标黄，是打码后的样子。</p>`;
  body += `<div class="payload"><div class="c">变量名</div><div>${esc(sample.var)}</div>`;
  blocks.forEach((b) => {
    body += `<div class="c">出现在 ${esc(b.where)}</div>` + (Array.isArray(b.lines) ? b.lines.map(payloadLine).join("") : "");
  });
  body += "</div>";
  if (reply.purpose || reply.category) {
    const catName = CAT_KEYS.includes(reply.category) ? catOf(reply.category).name : "";
    body += `<p style="margin-top:14px">模型回来的是：${reply.purpose ? `用途“${esc(reply.purpose)}”` : ""}${reply.purpose && catName ? "，" : ""}${catName ? `分类“${catName}”` : ""}。</p>`;
  }
  $("layer").innerHTML = `<div class="scrim drawer-scrim" id="scrim"><div class="sheet glass thick float" role="dialog" aria-modal="true" aria-labelledby="pl-t">
    <div class="sheet-head"><h2 id="pl-t">${example ? "发给模型的样子（示例）" : "发给模型的原文"}</h2><button type="button" class="icon-btn" data-act="closelayer" aria-label="关闭">${ic("x")}</button></div>
    <div class="sheet-body">${body}</div></div></div>`;
  const sc = $("scrim");
  requestAnimationFrame(() => sc.classList.add("open"));
  sc.querySelector('[data-act="closelayer"]').focus();
}

function closeLayer() {
  $("layer").innerHTML = "";
  const b = document.querySelector('[data-act="ledger"], [data-act^="payload"]');
  if (b) b.focus();
}

function bindLayer() {
  $("layer").addEventListener("click", (e) => {
    if (e.target.id === "scrim" || e.target.closest('[data-act="closelayer"]')) { closeLayer(); return; }
    const b = e.target.closest('[data-act^="payload"]');
    if (b) openPayload(b.dataset.act === "payload-example");
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    if ($("scrim")) closeLayer();
    else if (lib.mDetail && page === "library") { lib.mDetail = false; renderLibDetail(); }
  });
}

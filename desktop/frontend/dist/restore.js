"use strict";

// restore.js：换机恢复与首次配对。从旧设备恢复、选最新一份、解锁、（可选）开启 Windows Hello、完成。
// 配对沿用 StartQRPair / PollQRPair / Pair，解锁沿用 Unlock；找多份库、从文件恢复、Windows Hello 按后端能力探测。

const rs = { step: 1, choice: "device", picks: null, pick: "", qr: "", qrErr: "", manual: false, err: "", recovery: false, pwShow: false, unlocked: null, src: null, busy: false };
let qrPoll = null;
const R_TOTAL = 5;

function restoreReset() {
  stopQr();
  Object.assign(rs, { step: 1, choice: "device", picks: null, pick: "", qr: "", qrErr: "", manual: false, err: "", recovery: false, pwShow: false, unlocked: null, src: null, busy: false });
}

function stopQr() {
  if (qrPoll) { clearInterval(qrPoll); qrPoll = null; if (A && A.CancelQRPair) A.CancelQRPair().catch(() => {}); }
}

function rOpt(attr, val, on, icon, title, chip, desc) {
  return `<button type="button" class="opt" role="radio" aria-checked="${on}" ${attr}="${esc(val)}"><span class="oi">${ic(icon)}</span><span class="grow"><span class="ot">${title}${chip || ""}</span><span class="od">${desc}</span></span><span class="radio" aria-hidden="true"></span></button>`;
}

function rStep1() {
  const opts = [["device", "devices", "从旧设备恢复", `<span class="chip ok">${ic("check")}推荐</span>`, "扫个码连上旧手机，自动找最新的一份。"]];
  if (B.has("restorePickFile")) opts.push(["file", "file", "导入备份文件", "", "Easy Unlocker 导出的加密备份。"]);
  let h = `<h2>这台电脑怎么开始？</h2><p class="lead">旧手机还在手边的话，选第一个，能拿到最新的库。</p><div role="radiogroup" aria-label="开始方式">`;
  opts.forEach((o) => { h += rOpt("data-rchoice", o[0], rs.choice === o[0], o[1], o[2], o[3], o[4]); });
  const lbl = rs.choice === "file" ? "导入备份文件" : "从旧设备恢复";
  return [h + "</div>", `<span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-next">${lbl}</button>`];
}

function rStep2() {
  const s = state.status || {};
  const back = `<button type="button" class="btn btn-ghost" data-act="r-back">${ic("left")}换个方式</button>`;
  const broker = `<div class="field-block"><label class="field-l" for="pair-broker">同步网关地址</label><input type="text" id="pair-broker" class="input mono" placeholder="https://broker.example.com" autocomplete="url" value="${esc(s.broker_url || "")}"></div>`;
  if (rs.manual) {
    const h = `<h2>输入手机上的配对码</h2><p class="lead">在旧手机的“设备”页生成一次性配对码，抄到这里。</p>${broker}
      <div class="field-block"><label class="field-l" for="pair-code">配对码</label><input type="text" id="pair-code" class="input mono" placeholder="XXXX-XXXX-XXXX-XXXX" autocomplete="off"></div>
      <div class="err-line" role="alert" ${rs.err ? "" : "hidden"}>${ic("alert")}<span>${esc(rs.err)}</span></div>`;
    return [h, `${back}<button type="button" class="btn btn-text" data-act="r-qrmode">改用扫码</button><span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-pair">配对</button>`];
  }
  if (!rs.qr) {
    const h = `<h2>先连上同步网关</h2><p class="lead">填你自己的同步网关地址，再用旧手机扫码，这台电脑就能接手。</p>${broker}
      <div class="err-line" role="alert" ${rs.qrErr ? "" : "hidden"}>${ic("alert")}<span>${esc(rs.qrErr)}</span></div>`;
    return [h, `${back}<button type="button" class="btn btn-text" data-act="r-manual">手动输配对码</button><span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-qr">${ic("qr")}生成配对码</button>`];
  }
  const h = `<h2>用旧手机扫这个码</h2><p class="lead">选“批准端”角色，这台电脑才能把库带过来。码几分钟内有效。</p>
    <div class="qr"><img src="${esc(rs.qr)}" alt="配对二维码"></div>
    <ol class="how-list"><li>在旧手机上打开 Easy Unlocker</li><li>进“设备”页，点“扫码配对”</li><li>对准上面这个码</li></ol>
    <div class="wait-line" role="status"><span class="spin" aria-hidden="true"></span>等旧手机扫码，扫好会自动进入下一步</div>`;
  return [h, `${back}<button type="button" class="btn btn-text" data-act="r-manual">手动输配对码</button><span class="grow"></span>`];
}

function pickChip(p, i, newest) {
  if (i === 0) return `<span class="chip ok">最新</span>`;
  if (newest != null && p.count != null && newest > p.count) {
    const diff = newest - p.count;
    return `<span class="chip ${diff > 10 ? "warn" : ""}">少 ${fmtNum(diff)} 条</span>`;
  }
  return "";
}

function rStep3() {
  const back = `<button type="button" class="btn btn-ghost" data-act="r-back">${ic("left")}上一步</button>`;
  if (!rs.picks) {
    return [`<h2>正在找你的旧库</h2><p class="lead">只找加密过的库，找到了也要你的主密码才能打开。</p><ol class="scan-list">
      <li class="done"><span class="st">${ic("check")}</span>连上旧手机</li><li class="run"><span class="st"><span class="spin" aria-hidden="true"></span></span>看同步网关上的密文副本</li><li class="wait"><span class="st">3</span>按更新时间排好</li></ol>`, `${back}<span class="grow"></span>`];
  }
  if (!rs.picks.length) {
    const file = B.has("restorePickFile") ? `<button type="button" class="btn btn-primary" data-act="r-file">${ic("file")}导入备份文件</button>` : "";
    return [`<div class="empty"><div><div class="ico">${ic("cloud")}</div><h2>连上了，但没找到旧库</h2><p>旧手机上的 Easy Unlocker 还没建过库，同步网关上也没有副本。${file ? "有备份文件的话可以从文件导入。" : "先在手机上建好库，再回来恢复。"}</p></div></div>`,
      `${back}<span class="grow"></span>${file}`];
  }
  const newest = rs.picks[0].count;
  let h = `<h2>选一份最新的库</h2><p class="lead">按更新时间排好了，默认选最新的，免得恢复到旧备份、少了条目。</p><div role="radiogroup" aria-label="选哪一份">`;
  rs.picks.forEach((p, i) => {
    const icon = p.kind === "device" ? "laptop" : p.kind === "file" ? "file" : "cloud";
    const bits = [p.updated_at ? `${fmtWhen(p.updated_at)} 更新` : "", p.count != null ? `${fmtNum(p.count)} 条` : ""].filter(Boolean).join("，");
    h += rOpt("data-rpick", p.id, rs.pick === p.id, icon, esc(p.label), pickChip(p, i, newest), bits || "加密副本");
  });
  return [h + "</div>", `${back}<span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-apply">用这一份恢复</button>`];
}

function rStep4() {
  const label = rs.recovery ? "恢复码" : "主密码";
  let h = `<h2>${rs.recovery ? "用恢复码解锁" : "输入主密码解锁"}</h2><p class="lead">${rs.recovery ? "建库时抄下的那串恢复码。" : "就是你在旧设备上建库时设的那个密码。"}只在这台电脑上用，不会上传。</p>`;
  h += `<label class="field-l" for="r-pw">${label}</label><div class="pw${rs.err ? " err" : ""}"><input id="r-pw" class="input${rs.recovery ? " mono" : ""}" type="${rs.pwShow ? "text" : "password"}" autocomplete="off"${rs.err ? ' aria-invalid="true" aria-describedby="r-pw-err"' : ""}>
    <button type="button" class="icon-btn" data-act="r-pwshow" aria-label="${rs.pwShow ? "隐藏" : "显示"}${label}">${ic(rs.pwShow ? "eyeoff" : "eye")}</button></div>`;
  h += rs.err ? `<div class="err-line" id="r-pw-err" role="alert">${ic("alert")}<span>${esc(rs.err)}</span></div>` : `<div class="hint-line">${rs.recovery ? "恢复码不区分大小写，空格可以不输。" : "忘了也没关系，可以用建库时抄下的恢复码。"}</div>`;
  return [h, `<button type="button" class="btn btn-ghost" data-act="r-back">${ic("left")}上一步</button><button type="button" class="btn btn-text" data-act="r-recovery">${rs.recovery ? "改用主密码" : "用恢复码解锁"}</button><span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-unlock"${rs.busy ? " disabled" : ""}>${ic("lock")}解锁</button>`];
}

function rStep5() {
  const h = `<h2>以后用 Windows Hello 解锁</h2><p class="lead">不用每次输主密码。Windows Hello 只在这台电脑上生效，不会上传。</p>
    <div class="bio"><span class="ring glass">${ic("finger")}</span></div><ul class="facts"><li>${ic("check")}批准脚本取用时，按一下就行</li><li>${ic("check")}主密码还能用，Windows Hello 不灵时输密码</li></ul>`;
  return [h, `<button type="button" class="btn btn-ghost" data-act="r-skipbio">先不用，每次输密码</button><span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-bio">${ic("finger")}开启 Windows Hello 解锁</button>`];
}

function rStep6() {
  const n = rs.unlocked != null ? rs.unlocked : state.items.length;
  const src = rs.src;
  const from = src ? `来自${esc(src.label)}${src.updated_at ? " " + fmtWhen(src.updated_at) + " " : ""}的版本，` : "";
  let h = `<div class="done-mark draw" aria-hidden="true"><svg viewBox="0 0 24 24"><path d="M20 6 9 17l-5-5"/></svg></div><h2>${fmtNum(n)} 条凭据已恢复</h2><p class="lead">${from}已经按 6 类整理好。</p>`;
  h += `<div class="cat-counts">${catCounts(countByCat(state.items))}</div>`;
  if (B.has("importScan")) {
    const t = state.importPending ? `这台电脑上还有 ${fmtNum(state.importPending)} 个 .env 变量没进库。` : "这台电脑上的 .env 也可以用智能导入扫一遍。";
    h += `<div class="notice neutral">${ic("scan")}<div class="grow">${t}</div><button type="button" class="btn btn-sm btn-ghost" data-act="r-import">智能导入</button></div>`;
  }
  return [h, `<span class="grow"></span><button type="button" class="btn btn-primary" data-act="r-done">${ic("vault")}打开凭据库</button>`];
}

function renderRestore() {
  const root = $("page-restore");
  const step = rs.step;
  const [body, foot] = [rStep1, rStep2, rStep3, rStep4, rStep5, rStep6][step - 1]();
  const inApp = state.status?.paired && !gated();
  const back = inApp && step !== 6 ? `<button type="button" class="btn btn-text" data-act="r-leave" aria-label="回到凭据库">${ic("left")}<span class="lbl">回到凭据库</span></button>` : "";
  root.innerHTML = `<div class="onb"><section class="onb-card glass thick float" aria-label="换机恢复">
    <div class="onb-top"><span class="brand-mark">${ic("lock")}</span><span class="grow brand-name">Easy Unlocker</span>${back}${step <= R_TOTAL ? `<span class="onb-progress">第 ${step} 步，共 ${R_TOTAL} 步</span>` : ""}</div>
    <div class="bar" aria-hidden="true"><i style="transform:scaleX(${step / 6})"></i></div>${body}<div class="onb-foot">${foot}</div></section></div>`;
  const pw = $("r-pw");
  if (pw) pw.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); rUnlock(); } });
}

function rGo(step) {
  rs.step = step;
  rs.err = "";
  renderRestore();
  if (step === 3 && !rs.picks) findVaults();
  const focus = document.querySelector("#page-restore input, #page-restore .btn-primary");
  if (focus && step !== 1) focus.focus();
}

async function findVaults() {
  try {
    let picks = [];
    if (B.has("restoreSources")) {
      picks = (await B.restoreSources()) || [];
    } else {
      const got = await A.SyncVault();
      const s = await refreshStatus();
      if (got || s.has_local_blob) picks = [{ id: "gateway", kind: "gateway", label: "同步网关上的密文副本", updated_at: s.synced_at, count: null }];
    }
    rs.picks = picks.map((p) => ({ id: String(p.id), kind: p.kind, label: String(p.label || "加密副本"), updated_at: p.updated_at || "", count: Number.isFinite(+p.count) && p.count != null ? +p.count : null }))
      .sort((a, b) => String(b.updated_at).localeCompare(String(a.updated_at)));
  } catch (e) {
    toast(errText(e), true);
    rs.picks = [];
  }
  rs.pick = rs.picks[0] ? rs.picks[0].id : "";
  if (page === "restore" && rs.step === 3) renderRestore();
}

async function afterPaired() {
  stopQr();
  const s = await refreshStatus();
  toast("配对成功");
  if (s.role !== "approver") { goto("request"); return; }
  rGo(3);
}

async function startQr() {
  const broker = ($("pair-broker")?.value || "").trim();
  if (!broker) { rs.qrErr = "先填同步网关地址"; renderRestore(); return; }
  rs.qrErr = "";
  try {
    rs.qr = await A.StartQRPair(broker);
    renderRestore();
    clearInterval(qrPoll);
    qrPoll = setInterval(async () => {
      try { if ((await A.PollQRPair()) === "paired") afterPaired(); }
      catch (e) { stopQr(); rs.qr = ""; rs.qrErr = "配对中断了，重新生成配对码再扫"; if (page === "restore") renderRestore(); }
    }, 2000);
  } catch (e) { rs.qrErr = errText(e); renderRestore(); }
}

async function manualPair(btn) {
  const broker = ($("pair-broker")?.value || "").trim();
  const code = ($("pair-code")?.value || "").trim();
  if (!broker || !code) { rs.err = "地址和配对码都要填"; renderRestore(); return; }
  btn.disabled = true;
  try { await A.Pair(broker, code); rs.err = ""; await afterPaired(); }
  catch (e) { rs.err = errText(e); renderRestore(); }
}

async function rUnlock() {
  const input = $("r-pw");
  const v = input ? input.value : "";
  if (!v) { rs.err = rs.recovery ? "还没输恢复码。" : "还没输主密码。输入你建库时设的密码，或者用恢复码解锁。"; renderRestore(); $("r-pw")?.focus(); return; }
  rs.busy = true;
  renderRestore();
  try {
    rs.unlocked = await unlockWithRetry(v);
    rs.busy = false;
    await refreshStatus();
    await loadItems();
    rGo((await B.bioAvailable()) ? 5 : 6);
  } catch (e) {
    rs.busy = false;
    const m = errText(e);
    rs.err = /密码|恢复码|password|decrypt|解/i.test(m) ? `${label4()}不对，库没有打开。注意大小写和输入法${rs.recovery ? "" : "，或者用恢复码解锁"}。` : m;
    renderRestore();
    $("r-pw")?.focus();
  }
}
const label4 = () => (rs.recovery ? "恢复码" : "主密码");

async function rApply() {
  const p = rs.picks.find((x) => x.id === rs.pick);
  rs.src = p || null;
  try {
    if (B.has("restoreApply")) await B.restoreApply(rs.pick);
    const s = await refreshStatus();
    if (s.vault_state === "unlocked" && !B.has("restoreApply")) { await loadItems(); rs.unlocked = state.items.length; rGo(6); return; }
    rGo(4);
  } catch (e) { toast(errText(e), true); }
}

function bindRestore() {
  const root = $("page-restore");
  root.addEventListener("click", async (e) => {
    const t = e.target.closest("button");
    if (!t || t.disabled) return;
    const d = t.dataset;
    if (d.rchoice) { rs.choice = d.rchoice; renderRestore(); return; }
    if (d.rpick) { rs.pick = d.rpick; renderRestore(); return; }
    const a = d.act;
    if (a === "r-next") {
      if (rs.choice === "file") { root.querySelector('[data-act="r-next"]').disabled = true; await pickFile(); return; }
      rGo(state.status?.paired ? 3 : 2);
    } else if (a === "r-back") {
      stopQr();
      rs.qr = ""; rs.manual = false;
      if (rs.step === 3) rs.picks = null;
      rGo(rs.step === 4 && rs.src && rs.src.kind === "file" ? 1 : rs.step === 3 && state.status?.paired ? 1 : Math.max(1, rs.step - 1));
    } else if (a === "r-qr") startQr();
    else if (a === "r-manual") { stopQr(); rs.qr = ""; rs.manual = true; rs.err = ""; renderRestore(); $("pair-code")?.focus(); }
    else if (a === "r-qrmode") { rs.manual = false; rs.err = ""; renderRestore(); }
    else if (a === "r-pair") manualPair(t);
    else if (a === "r-file") pickFile();
    else if (a === "r-apply") rApply();
    else if (a === "r-unlock") rUnlock();
    else if (a === "r-recovery") { rs.recovery = !rs.recovery; rs.err = ""; renderRestore(); $("r-pw")?.focus(); }
    else if (a === "r-pwshow") { const cur = $("r-pw").value; rs.pwShow = !rs.pwShow; renderRestore(); $("r-pw").value = cur; $("r-pw").focus(); }
    else if (a === "r-bio") { try { await B.bioEnable(); toast("已开启 Windows Hello 解锁"); rGo(6); } catch (err) { toast(errText(err), true); } }
    else if (a === "r-skipbio") rGo(6);
    else if (a === "r-import") { restoreReset(); goto("import"); }
    else if (a === "r-done" || a === "r-leave") { restoreReset(); libSetCat("all"); goto("library"); }
  });
}

async function pickFile() {
  try {
    const f = await B.restorePickFile();
    if (!f) { renderRestore(); return; }
    rs.src = { id: "file", kind: "file", label: String(f.label || "备份文件"), updated_at: f.updated_at || "", count: f.count ?? null };
    rGo(4);
  } catch (e) { toast(errText(e), true); renderRestore(); }
}

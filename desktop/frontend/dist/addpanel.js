"use strict";

// addpanel.js：凭据库「添加」面板，在详情栏原位打开，不另起浮层。
// 值是用户自己输入的：只在输入框里，保存、取消、锁库时连同面板移出 DOM，不写存储、不打日志。

const ADD_FIELDS = ["add-name", "add-user", "add-secret", "add-site", "add-purpose"];

// 每次打开、关闭、锁库都换一代；保存的结果回来时代次不对（面板已关、已锁库）就丢掉，不回写界面。
let addSeq = 0;

function addPanelHtml() {
  const a = lib.adding;
  const c = catOf(a.cat);
  const login = a.cat === "login";
  const opts = CATS.map((x) => `<option value="${x.k}"${x.k === a.cat ? " selected" : ""}>${x.name}</option>`).join("");
  const value = a.cat === "key"
    ? `<textarea id="add-secret" class="input mono area" rows="4" autocomplete="off" spellcheck="false" placeholder="粘贴私钥或证书全文"></textarea>`
    : `<div class="pw"><input type="password" id="add-secret" class="input" autocomplete="new-password" spellcheck="false"><button type="button" class="icon-btn" data-act="add-eye" aria-label="显示${c.secret}" title="显示${c.secret}">${ic("eye")}</button></div>`;
  const lock = a.saving ? " disabled" : "";
  const field = (id, label, input) => `<div class="af"><label class="f-label" for="${id}">${label}</label>${input}</div>`;
  return `<form class="add-panel" id="add-form" novalidate>
    <div class="d-head">${catTile(a.cat, true)}<div class="grow"><h2>添加凭据</h2><div class="meta">值在本机加密后存进库，同步到手机的是密文。</div></div></div>
    <div class="section add-fields">
      ${field("add-cat", "类型", `<div class="sel"><select id="add-cat" class="input"${lock}>${opts}</select>${ic("down")}</div>`)}
      ${field("add-name", "名称", `<input id="add-name" class="input" autocomplete="off" spellcheck="false" placeholder="${login ? "例如 github" : a.cat === "key" ? "例如 ssh-main" : "例如 OPENAI_API_KEY"}">`)}
      ${login ? field("add-user", "用户名", `<input id="add-user" class="input" autocomplete="off" spellcheck="false">`) : ""}
      ${field("add-secret", c.secret, value)}
      ${login ? field("add-site", "网址", `<input id="add-site" class="input" autocomplete="off" spellcheck="false" placeholder="例如 github.com">`) : ""}
      ${field("add-purpose", `用途<span class="opt-tag">选填</span>`, `<input id="add-purpose" class="input" autocomplete="off" placeholder="谁在什么时候用它">`)}
      <div class="err-line" id="add-err" role="alert" hidden>${ic("alert")}<span></span></div>
    </div>
    <div class="add-foot"><button type="submit" class="btn btn-primary" id="add-save"${lock}>${ic("check")}${a.saving ? "正在保存" : "保存"}</button><button type="button" class="btn btn-text" data-act="add-cancel"${lock}>取消</button></div>
  </form>`;
}

// 整页重绘（改窗口大小、轮询）会重建面板：先记下已填的，重建后填回去。
function addSnapshot() {
  if (!lib.adding || !$("add-form")) return null;
  const out = {};
  ADD_FIELDS.forEach((id) => { const el = $(id); if (el) out[id] = el.value; });
  return out;
}

function addRestore(snap) {
  if (!snap) return;
  ADD_FIELDS.forEach((id) => { const el = $(id); if (el && snap[id] != null) el.value = snap[id]; });
}

function setAddPressed(on) {
  const tb = document.querySelector('.lib-top [data-act="add"]');
  if (tb) tb.setAttribute("aria-pressed", on ? "true" : "false");
}

// dropAdd 只清添加状态和面板 DOM，不重绘：切页、点列表行、锁库时用。
function dropAdd() {
  addSeq++;
  lib.adding = null;
  setAddPressed(false);
  const el = $("lib-detail");
  if (el && el.querySelector(".add-panel")) el.innerHTML = "";
  libShape();
}

function openAdd() {
  addSeq++;
  lib.adding = { cat: lib.cat !== "all" ? lib.cat : "login", saving: false };
  lib.editNote = false;
  if (isNarrow()) lib.mDetail = true;
  renderLibPanes();
  setAddPressed(true);
  setTimeout(() => $("add-name")?.focus(), 30);
}

function closeAdd() {
  dropAdd();
  if (isNarrow()) lib.mDetail = false;
  renderLibPanes();
}

function addError(text) {
  const box = $("add-err");
  if (!box) return;
  box.hidden = !text;
  box.querySelector("span").textContent = text || "";
}

function nameTaken(name) {
  const n = name.toLowerCase();
  return state.items.find((it) => it.key.toLowerCase() === n || it.aliases.some((a) => a.toLowerCase() === n));
}

// 保存在途时锁住保存、类型、取消三处；整页重绘也按 lib.adding.saving 画成禁用。
function setAddSaving(on) {
  lib.adding.saving = on;
  ["add-save", "add-cat"].forEach((id) => { if ($(id)) $(id).disabled = on; });
  const cancel = document.querySelector('.add-panel [data-act="add-cancel"]');
  if (cancel) cancel.disabled = on;
  if ($("add-save")) $("add-save").lastChild.textContent = on ? "正在保存" : "保存";
}

async function submitAdd() {
  if (!lib.adding || lib.adding.saving) return;
  const v = (id) => ($(id) ? $(id).value : "");
  const name = v("add-name").trim();
  const secret = v("add-secret");
  const cat = lib.adding.cat;
  if (!name) { addError("先写个名称。"); $("add-name").focus(); return; }
  const dup = nameTaken(name);
  if (dup) { addError(`库里已经有「${dup.key}」，换个名称。`); $("add-name").focus(); return; }
  if (!secret.trim()) { addError(`${catOf(cat).secret}不能为空。`); $("add-secret").focus(); return; }
  addError("");
  let seq = addSeq;
  setAddSaving(true);
  const stale = () => seq !== addSeq || gated();
  try {
    const it = await B.addItem({ name, category: cat, secret, username: v("add-user").trim(), site: v("add-site").trim(), purpose: v("add-purpose").trim() });
    if (stale()) return;
    dropAdd();
    seq = addSeq; // 关面板是这次保存自己做的，换代后接着认这次结果；之后再锁库或重开面板仍会作废它
    lib.added.add(it.key || name);
    lib.q = "";
    if (lib.cat !== "all" && lib.cat !== cat) lib.cat = "all";
    if (isNarrow()) lib.mDetail = false;
    await loadItems();
    if (stale()) return;
    selectItem(it.key || name, true);
    renderLibrary();
    toast("已添加，值已加密存进库");
  } catch (e) {
    if (stale() || !lib.adding) return;
    setAddSaving(false);
    addError(errText(e));
  }
}

function addClick(t) {
  const a = t.dataset.act;
  if (a === "add") { if (lib.adding) $("add-name")?.focus(); else openAdd(); return true; }
  if (a === "add-cancel") { closeAdd(); return true; }
  if (a === "add-eye") {
    const inp = $("add-secret");
    const show = inp.type === "password";
    inp.type = show ? "text" : "password";
    t.setAttribute("aria-label", (show ? "隐藏" : "显示") + catOf(lib.adding.cat).secret);
    t.innerHTML = ic(show ? "eyeoff" : "eye");
    return true;
  }
  return false;
}

function bindAddPanel(root) {
  root.addEventListener("submit", (e) => {
    if (e.target.id !== "add-form") return;
    e.preventDefault();
    submitAdd();
  });
  root.addEventListener("change", (e) => {
    if (e.target.id !== "add-cat" || !lib.adding || lib.adding.saving) return;
    const snap = addSnapshot();
    lib.adding.cat = CAT_KEYS.includes(e.target.value) ? e.target.value : "login";
    $("lib-detail").innerHTML = addPanelHtml();
    addRestore(snap);
    $("add-cat").focus();
  });
  root.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && lib.adding && !lib.adding.saving && e.target.closest && e.target.closest(".add-panel")) closeAdd();
  });
}

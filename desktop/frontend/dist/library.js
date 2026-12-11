"use strict";

// library.js：凭据库页。玻璃工具条 + 实底列表；详情见 detail.js。数据全部来自后端，不写死条数。

const lib = { cat: "all", sel: "", q: "", mScreen: "home", mDetail: false, editNote: false, detail: null, flash: "", fresh: null, adding: null, added: new Set() };

function libSetCat(k) {
  lib.cat = CAT_KEYS.includes(k) ? k : "all";
  lib.q = "";
  lib.mScreen = lib.cat === "all" ? "home" : "list";
  lib.mDetail = false;
  const first = visibleItems()[0];
  if (lib.cat !== "all" && first) selectItem(first.key, true);
}

function pendingFor(key) {
  return state.pending.filter((r) => r.item === key || (Array.isArray(r.items) && r.items.some((x) => x.item === key)));
}

function visibleItems() {
  const q = lib.q.trim().toLowerCase();
  return state.items.filter((it) => {
    if (lib.cat !== "all" && it.cat !== lib.cat) return false;
    if (!q) return true;
    return [it.name, it.key, it.varName, it.purpose, it.purposeShort, catOf(it.cat).name, ...it.aliases]
      .join(" ").toLowerCase().includes(q);
  });
}

function rowSub(it) {
  let t = "", mono = false;
  if (it.cat === "api" || it.cat === "token") { t = it.varName; mono = !!t; }
  else if (it.cat === "login") t = [it.username, it.site].filter(Boolean).join("，");
  else if (it.cat === "totp" && it.recoveryTotal) t = `验证码和 ${fmtNum(it.recoveryTotal)} 个恢复码${it.recoveryUsed ? `，用掉 ${fmtNum(it.recoveryUsed)} 个` : ""}`;
  else if (it.cat === "db") { t = it.host || it.varName; mono = !it.host && !!t; }
  else if (it.cat === "key") t = it.keyType || it.keyPath;
  if (!t) t = it.aliases.join("、") || (!it.hasValue && it.hasNote && !rowNote(it) ? "只存了备注" : "");
  return t ? `<div class="t2${mono ? " mono" : ""}">${esc(t)}</div>` : "";
}

// 备注（用途）小标题：有短版用短版，否则用全文，CSS 单行省略；没有就不出这一行。
function rowNote(it) { return (it.purposeShort || it.purpose || "").replace(/\s+/g, " ").trim(); }

function rowChips(it) {
  if (pendingFor(it.key).length) return `<span class="chip warn">${ic("clock")}在等批准</span>`;
  const exp = expiryInfo(it.expiresAt);
  if (exp && exp.warn) return `<span class="chip warn">${ic("alert")}${esc(exp.text)}</span>`;
  if (lib.added.has(it.key)) return `<span class="chip ok">刚加</span>`;
  if (lib.fresh && lib.fresh.has(it.key)) return `<span class="chip ok">刚导入</span>`;
  return "";
}

function itemRow(it, noSel) {
  return `<button type="button" class="row" role="option" data-sel="${esc(it.key)}" aria-selected="${!noSel && !lib.adding && lib.sel === it.key}">${monoTile(it)}
    <span class="txt"><div class="t1">${esc(it.name)}</div>${rowNote(it) ? `<div class="t3">${esc(rowNote(it))}</div>` : ""}${rowSub(it)}</span><span class="side">${rowChips(it)}</span></button>`;
}

// 凭据库的工具条是内容卡的顶行：左边搜索框和列表栏同宽，右边「导入」「+ 添加」靠右。
// 桌面上不再写大标题（侧栏已经写着凭据库和条数），窄窗口仍显示标题和返回。
function libToolbar(mode) {
  const narrowHome = isNarrow() && lib.mScreen === "home";
  const title = lib.cat === "all" || narrowHome ? "凭据库" : catOf(lib.cat).name;
  const pend = state.pending.length;
  const sub = mode === "empty" ? "还没有凭据" : mode === "loading" ? "正在解开本机的加密库"
    : mode === "requester" ? "这台电脑是取凭据端" : mode === "error" ? "没读出凭据库"
    : `共 ${fmtNum(state.items.length)} 条${pend ? `，${fmtNum(pend)} 条在等你批准` : ""}`;
  const back = isNarrow() && lib.mScreen === "list" ? `<button type="button" class="icon-btn" data-act="mhome" aria-label="回到分类">${ic("left")}</button>` : "";
  const search = mode === "list" ? `<label class="search"><span class="sr">搜索凭据</span>${ic("search")}<input id="lib-q" type="search" placeholder="搜名字、变量名或用途" value="${esc(lib.q)}" autocomplete="off"></label>` : "";
  const canEdit = mode === "list" || mode === "empty";
  const imp = canEdit && B.has("importScan") ? `<button type="button" class="btn btn-sm btn-ghost" data-act="goimport" title="从这台电脑的 .env 收集">${ic("import")}<span class="lbl">导入</span></button>` : "";
  const add = canEdit && B.has("addItem") ? `<button type="button" class="btn btn-sm btn-primary" data-act="add" aria-pressed="${!!lib.adding}">${ic("plus")}<span class="lbl">添加</span></button>` : "";
  return `<header class="toolbar lib-top"><div class="lt-left">${back}<div class="titles"><h1>${title}</h1><div class="sub">${sub}</div></div>${search}</div><div class="tb-actions">${imp}${add}</div></header>`;
}

function libMode() {
  const s = state.status || {};
  if (s.vault_state !== "unlocked" && s.role !== "approver") return "requester";
  if (!state.itemsLoaded) return "loading";
  if (state.itemsError) return "error";
  return state.items.length ? "list" : "empty";
}

function emptyBlock(icon, title, text, acts) {
  return `<div class="empty"><div><div class="ico">${ic(icon)}</div><h2>${title}</h2><p>${text}</p><div class="acts">${acts || ""}</div></div></div>`;
}

function listHtml(mode) {
  const title = lib.cat === "all" ? "全部" : catOf(lib.cat).name;
  if (mode === "loading") {
    let h = `<div class="list-head"><span class="t">${title}</span></div><div class="rows" role="status" aria-busy="true" aria-label="正在载入">`;
    for (let i = 0; i < 8; i++) {
      h += `<div class="skel-row"><span class="skel" style="width:36px;height:36px;border-radius:var(--r-ctrl)"></span><span style="flex:1"><span class="skel" style="height:14px;width:${50 + (i * 13) % 35}%"></span><span class="skel" style="height:14px;width:${30 + (i * 17) % 40}%;margin-top:8px"></span></span></div>`;
    }
    return h + "</div>";
  }
  if (mode === "requester") {
    return emptyBlock("key", "凭据存在手机上", "这台电脑是取凭据端。要用哪条，就发起一次取用，在手机上批准。",
      `<button type="button" class="btn btn-primary" data-act="gorequest">${ic("key")}取一条凭据</button>`);
  }
  if (mode === "error") {
    return emptyBlock("alert", "没读出凭据库", "本机的加密库暂时读不出来，可以先同步一次再试。",
      `<button type="button" class="btn btn-ghost" data-act="retry">${ic("refresh")}重新读取</button>`);
  }
  if (mode === "empty") {
    const imp = B.has("importScan") ? `<button type="button" class="btn btn-primary" data-act="goimport">${ic("scan")}从 .env 导入</button>` : "";
    const add = B.has("addItem") ? `<button type="button" class="btn ${imp ? "btn-ghost" : "btn-primary"}" data-act="add">${ic("plus")}手动添加</button>` : "";
    return emptyBlock("vault", "库里还没有凭据", imp ? "从这台电脑的 .env 收进来最快，扫描时只读变量名。" : "手动添加一条，或者从旧设备把库恢复过来。",
      `${imp}${add}<button type="button" class="btn btn-ghost" data-act="gorestore">从旧设备恢复</button>`);
  }
  const list = visibleItems();
  const hint = lib.cat === "all" ? "" : ` · ${GROUPS.find((g) => g.g === catOf(lib.cat).g).name}`;
  let h = `<div class="list-head"><span class="t">${title} <span class="muted">${fmtNum(list.length)} 条${hint}</span></span></div>`;
  if (!brokerOnline) {
    const at = state.status?.synced_at ? fmtWhen(state.status.synced_at) : "";
    h += `<div class="notice warn" role="status">${ic("alert")}<div class="grow"><b>没连上同步网关。</b>现在显示的是本机副本${at ? "（" + esc(at) + " 同步）" : ""}，可以照常复制；新改动连上后再同步。</div><button type="button" class="btn btn-sm btn-ghost" data-act="sync">${ic("refresh")}重新连接</button></div>`;
  }
  if (lib.flash) h += `<div class="notice ok" role="status">${ic("check")}<div class="grow"><b>${esc(lib.flash)}</b></div></div>`;
  if (!list.length) {
    return h + `<div class="empty inline"><div><div class="ico">${ic("search")}</div><h2>没找到“${esc(lib.q)}”</h2><p>换个词试试，比如变量名、服务名或者用途里的字。</p><div class="acts"><button type="button" class="btn btn-ghost" data-act="clearq">清空搜索</button></div></div></div>`;
  }
  h += `<div class="rows" role="listbox" aria-label="凭据">`;
  if (lib.cat === "all" && !lib.q.trim()) {
    GROUPS.forEach((g) => catsIn(g.g).forEach((c) => {
      const items = list.filter((it) => it.cat === c.k);
      if (!items.length) return;
      h += `<div class="group-head" role="presentation">${catDot(c.k)}${c.name}<span>${fmtNum(items.length)}</span></div>`;
      items.forEach((it) => { h += itemRow(it); });
    }));
  } else list.forEach((it) => { h += itemRow(it); });
  return h + "</div>";
}

function mobileHomeHtml(mode) {
  if (!isNarrow() || mode !== "list") return "";
  const byCat = countByCat(state.items);
  let h = `<div class="m-home${lib.mScreen !== "home" ? " m-hide" : ""}">`;
  GROUPS.forEach((g) => {
    h += `<div class="m-sect">${g.name}</div><div class="tiles">`;
    catsIn(g.g).forEach((c) => {
      h += `<button type="button" class="tile" data-mcat="${c.k}"><span class="tile-top">${catTile(c.k)}<span class="num">${fmtNum(byCat[c.k])}</span></span><span class="tn">${c.name}</span></button>`;
    });
    h += "</div>";
  });
  const recent = state.items.filter((it) => it.lastUsedAt).sort((a, b) => b.lastUsedAt.localeCompare(a.lastUsedAt)).slice(0, 5);
  if (recent.length) {
    h += `<div class="m-sect" id="m-recent">最近用过</div><div class="card rows" role="listbox" aria-labelledby="m-recent" style="padding:6px">${recent.map((it) => itemRow(it, true)).join("")}</div>`;
  }
  return h + "</div>";
}

function ensureSelection() {
  const list = visibleItems();
  if (!list.length) { lib.sel = ""; lib.detail = null; return; }
  if (!list.some((it) => it.key === lib.sel)) selectItem(list[0].key, true);
}

function currentItem() {
  const base = state.items.find((it) => it.key === lib.sel);
  if (!base) return null;
  return lib.detail && lib.detail.key === base.key ? Object.assign({}, base, lib.detail, { cat: base.cat }) : base;
}

function selectItem(key, quiet) {
  lib.sel = key;
  lib.editNote = false;
  lib.detail = null;
  if (B.has("itemDetail")) {
    B.detail(key).then((d) => {
      if (!d || lib.sel !== key) return;
      lib.detail = d;
      if (page === "library") renderLibDetail();
    }).catch(() => {});
  }
  if (!quiet && page === "library") renderLibPanes();
}

function renderLibrary() {
  const root = $("page-library");
  const mode = libMode();
  const keep = addSnapshot();
  if (mode === "list") ensureSelection();
  const hideList = isNarrow() && lib.mScreen === "home" && mode === "list";
  root.innerHTML = libToolbar(mode) + `<div class="content">${mobileHomeHtml(mode)}
    <section class="card pane lib-list${hideList ? " m-hide" : ""}" id="lib-list" aria-label="凭据列表">${listHtml(mode)}</section>
    ${splitterHtml()}<section class="card pane detail lib-detail${isNarrow() && lib.mDetail ? " detail-sheet" : ""}" id="lib-detail" aria-label="凭据详情"></section></div>`;
  renderLibDetail(mode);
  addRestore(keep);
  lwSync();
  renderNav();
}

function renderLibPanes() {
  const mode = libMode();
  if (mode === "list") ensureSelection();
  const list = $("lib-list");
  if (!list) return renderLibrary();
  const scroll = list.scrollTop;
  list.innerHTML = listHtml(mode);
  list.scrollTop = scroll;
  renderLibDetail(mode);
  renderNav();
}

// 空库时整页收成一张小卡、只留空态（样式见 library.css）；从空库手动添加时再挂 adding，卡里只放表单。
function libShape(mode) {
  const root = $("page-library");
  root.classList.toggle("is-empty", (mode || libMode()) === "empty");
  root.classList.toggle("adding", !!lib.adding);
}

function renderLibDetail(mode) {
  const el = $("lib-detail");
  if (!el) return;
  mode = mode || libMode();
  libShape(mode);
  el.classList.toggle("detail-sheet", isNarrow() && lib.mDetail);
  document.body.style.overflow = isNarrow() && lib.mDetail ? "hidden" : "";
  if (mode === "loading") {
    el.innerHTML = `<div class="d-head"><span class="skel" style="width:44px;height:44px;border-radius:var(--r-row)"></span><span style="flex:1"><span class="skel" style="height:20px;width:40%"></span><span class="skel" style="height:14px;width:24%;margin-top:10px"></span></span></div><div class="section"><span class="skel" style="height:240px;border-radius:var(--r-inner)"></span></div>`;
    return;
  }
  if (lib.adding && (mode === "list" || mode === "empty")) {
    if (!el.querySelector(".add-panel")) el.innerHTML = addPanelHtml();
    return;
  }
  const it = mode === "list" ? currentItem() : null;
  const draft = lib.editNote ? $("note-ta")?.value : undefined;
  el.innerHTML = it ? detailHtml(it) : mode === "list" ? `<div class="empty"><div><p>${lib.q.trim() ? "没搜到匹配的凭据，换个词或清空搜索再看详情。" : "在左边选一条凭据看详情。"}</p></div></div>` : "";
  if (draft !== undefined && $("note-ta")) $("note-ta").value = draft;
}

function bindLibrary() {
  const root = $("page-library");
  root.addEventListener("input", (e) => {
    if (e.target.id !== "lib-q") return;
    lib.q = e.target.value;
    renderLibPanes();
  });
  root.addEventListener("click", (e) => {
    const t = e.target.closest("button, [data-sel]");
    if (!t || t.disabled) return;
    const d = t.dataset;
    if (d.sel) {
      if (lib.adding) dropAdd();
      selectItem(d.sel, true);
      if (isNarrow()) lib.mDetail = true;
      renderLibPanes();
      return;
    }
    if (d.mcat) { lib.cat = d.mcat; lib.mScreen = "list"; renderLibrary(); return; }
    if (d.act === "mhome") { lib.mScreen = "home"; lib.cat = "all"; renderLibrary(); return; }
    if (d.act === "mclose") { lib.mDetail = false; renderLibDetail(); return; }
    if (d.act === "clearq") { lib.q = ""; renderLibrary(); return; }
    if (d.act === "goimport") { goto("import"); return; }
    if (addClick(t)) return;
    if (d.act === "gorestore") { goto("restore"); return; }
    if (d.act === "gorequest") { goto("request"); return; }
    if (d.act === "goapprove") { goto("approve"); return; }
    if (d.act === "retry") { loadItems().then(renderLibrary); return; }
    if (d.act === "sync") { doSync(); return; }
    detailClick(t);
  });
  bindHold(root);
  bindAddPanel(root);
  bindSplitter(root);
}

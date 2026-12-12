// 测试和验收截图用的模拟 Wails 后端。只在 Playwright 里通过 addInitScript 注入，不进 dist/。
// 数据全部是演示用的假数据，值都是 demo 字样，不是任何真实密钥。
// 用 window.__EU_MOCK = { fixture, caps } 选场景：
//   fixture: default | empty | huge | worst | loading | offline | locked | unpaired | locerr | multipending
//   caps: all（含待合并的 2A/2B 新方法）| legacy（只有现有方法）
(function () {
  "use strict";
  const cfg = Object.assign({ fixture: "default", caps: "all", speed: 1 }, window.__EU_MOCK || {});
  const fx = cfg.fixture;
  const log = [];
  window.__mockLog = log;
  const now = Date.now();
  const ago = (min) => new Date(now - min * 60e3).toISOString();
  const wait = (ms) => new Promise((r) => setTimeout(r, ms * cfg.speed));
  const listeners = {};
  const emit = (name, data) => (listeners[name] || []).forEach((fn) => fn(data));
  window.__mockEmit = emit;

  window.runtime = {
    EventsOn(name, fn) { (listeners[name] = listeners[name] || []).push(fn); return () => {}; },
    ClipboardSetText(text) { log.push(["clipboard-set", text === "" ? "(空)" : "(非空)"]); return Promise.resolve(true); },
    Environment() { return Promise.resolve({ buildType: "production", platform: cfg.platform || "windows", arch: "amd64" }); },
    WindowIsMaximised() { return Promise.resolve(!!window.__mockMax); },
    WindowToggleMaximise() { window.__mockMax = !window.__mockMax; log.push(["win", "toggle-max"]); },
    WindowMinimise() { log.push(["win", "min"]); },
    WindowHide() { log.push(["win", "hide"]); },
  };

  const U = (project, path, line, machine) => ({ project, path, line, machine });
  let ITEMS = [
    { name: "OPENAI_API_KEY", title: "OpenAI 接口密钥", category: "api", vendor: "OpenAI", var_name: "OPENAI_API_KEY", tail: "f3a9", purpose: "Sellerpen 起草回信、yolo-panel 的助手调用 GPT 时用。三台机器的 .env 里都有，值相同，已合成一条。", purpose_source: "auto", usages: [U("sellerpen", "server/draft.ts", 18, "主力机"), U("yolo-panel", "agents/llm.ts", 44, "主力机"), U("easycolab-yolo", "notebooks/setup.py", 7, "小号机")], last_used_at: ago(40), last_used_note: "今天小号机取用，你在手机上批准了" },
    { name: "ANTHROPIC_API_KEY", title: "Anthropic 接口密钥", category: "api", vendor: "Anthropic", var_name: "ANTHROPIC_API_KEY", tail: "7c1e", purpose: "Orca 里的机器人和 yolo-panel 调用 Claude 时用。", purpose_source: "auto", usages: [U("yolo-panel", "agents/claude.ts", 12, "主力机")], last_used_at: ago(300) },
    { name: "GEMINI_API_KEY", title: "Gemini 接口密钥", category: "api", vendor: "Google", var_name: "GEMINI_API_KEY", tail: "2b80", purpose: "easycolab-yolo 里做图片识别的实验脚本用。", purpose_source: "auto", usages: [U("easycolab-yolo", "vision/run.py", 21, "小号机")], last_used_at: ago(60 * 24 * 3) },
    { name: "LINEAR_API_KEY", title: "Linear 接口密钥", category: "api", vendor: "Linear", var_name: "LINEAR_API_KEY", tail: "a04d", purpose: "同步任务卡片到看板的脚本用。", purpose_source: "user", usages: [U("yolo-panel", "sync/linear.ts", 5, "主力机")] },
    { name: "RESEND_API_KEY", title: "Resend 发信密钥", category: "api", vendor: "Resend", var_name: "RESEND_API_KEY", tail: "9e12", purpose: "Sellerpen 给卖家发验证邮件。", purpose_source: "auto", usages: [U("sellerpen", "server/mail.ts", 9, "主力机")] },
    { name: "FIRECRAWL_API_KEY", title: "Firecrawl 抓取密钥", category: "api", vendor: "Firecrawl", var_name: "FIRECRAWL_API_KEY", tail: "55f0", purpose: "调研脚本抓网页正文用。", purpose_source: "auto", usages: [U("yolo-panel", "research/crawl.ts", 30, "主力机")] },
    { name: "BRIDGE_WEBHOOK_SECRET", title: "小号微信桥接推送密钥", category: "token", var_name: "BRIDGE_WEBHOOK_SECRET", tail: "0d6b", scope: "给面板推送消息时签名", purpose: "小号机的微信桥接给 yolo-panel 推送消息时，用它算签名，面板用同一把校验。", purpose_source: "auto", usages: [U("wechat-bridge", "secondary/push.ts", 42, "小号机"), U("yolo-panel", "api/webhook.ts", 17, "主力机")] },
    { name: "CLOUDFLARE_API_TOKEN", title: "Cloudflare 部署令牌", category: "token", var_name: "CLOUDFLARE_API_TOKEN", tail: "e7a3", scope: "只能部署 Worker 和改 DNS", expires_at: new Date(now + 23 * 86400e3).toISOString(), purpose: "发布 Easy Unlocker 网关和面板 Worker 时用。", purpose_source: "auto", usages: [U("easy-unlocker", "worker/deploy.sh", 6, "主力机")] },
    { name: "GITHUB_TOKEN", title: "GitHub 发版令牌", category: "token", var_name: "GITHUB_TOKEN", tail: "31cc", scope: "读写 cyancity 下的仓库和发版", expires_at: new Date(now + 150 * 86400e3).toISOString(), purpose: "发版脚本上传安装包、自动开拉取请求时用。", purpose_source: "auto", usages: [U("easy-unlocker", "scripts/release.sh", 14, "主力机")] },
    { name: "SLACK_BOT_TOKEN", title: "Slack 机器人令牌", category: "token", var_name: "SLACK_BOT_TOKEN", tail: "8f02", scope: "发消息、读频道", purpose: "Orca 机器人在 Slack 里发消息用。", purpose_source: "auto", usages: [U("yolo-panel", "notify/slack.ts", 3, "主力机")] },
    { name: "DATABASE_URL", title: "Sellerpen 正式数据库", category: "db", var_name: "DATABASE_URL", host: "pg-sellerpen.internal", port: "5432", username: "sellerpen_app", database: "sellerpen", tail: "4a7d", purpose: "Sellerpen 线上服务读写订单和来信。原来是一整串连接地址，已拆成 5 项。", purpose_source: "auto", usages: [U("sellerpen", "server/db.ts", 4, "主力机")] },
    { name: "R2_BUCKET", title: "R2 存储桶", category: "db", var_name: "R2_ACCESS_KEY_ID", host: "demo.r2.cloudflarestorage.com", port: "443", username: "R2_ACCESS_KEY_ID", database: "eu-backups", tail: "b913", purpose: "Easy Unlocker 加密备份放在这里。4 个变量一起用，所以合成一套。", purpose_source: "auto", usages: [U("easy-unlocker", "worker/backup.ts", 22, "主力机")] },
    { name: "REDIS_URL", title: "面板 Redis 缓存", category: "db", var_name: "REDIS_URL", host: "redis.panel.internal", port: "6379", username: "default", database: "0 号库", tail: "c2e0", purpose: "yolo-panel 存会话和排队消息。", purpose_source: "auto", usages: [U("yolo-panel", "server/queue.ts", 8, "主力机")] },
    { name: "ssh-main", title: "主力机 SSH 密钥", category: "key", key_type: "ed25519 SSH 密钥", fingerprint: "SHA256:demoQm8x2Lp0", key_path: "~/.ssh/id_ed25519", purpose: "主力机登录各台服务器和推代码用。", purpose_source: "auto", usages: [U("服务器", "3 台服务器信任这把公钥", null, "主力机")] },
    { name: "ssh-ca", title: "SSH 证书签发 CA", category: "key", key_type: "ed25519 CA 私钥", fingerprint: "SHA256:demo7Tc1vZa9", key_path: "只在手机里", purpose: "手机批准 SSH 登录时用它签一次性证书。", purpose_source: "auto" },
    { name: "apns-key", title: "iOS 推送证书", category: "key", key_type: "APNs 推送密钥（.p8）", fingerprint: "Key ID demo8K2Q9", key_path: "ios/AuthKey.p8", purpose: "iOS 版 Easy Unlocker 推送待批准通知用。", purpose_source: "auto", usages: [U("easy-unlocker", "worker/apns.ts", 11, "主力机")] },
    { name: "github", title: "GitHub 主账号", category: "login", site: "github.com", username: "cyancity", has_note: true, purpose: "管 easy-unlocker、sellerpen 等仓库的主账号。", purpose_source: "user", last_used_at: ago(60 * 24) },
    { name: "cloudflare", title: "Cloudflare 控制台", category: "login", site: "dash.cloudflare.com", username: "cyancity", purpose: "管域名和网关 Worker。", purpose_source: "auto" },
    { name: "apple-dev", title: "Apple 开发者", category: "login", site: "developer.apple.com", username: "cyancity", purpose: "iOS 版签名和上架。", purpose_source: "auto" },
    { name: "router", title: "家里路由器", category: "login", site: "192.168.1.1", username: "admin", purpose: "", aliases: ["路由器"] },
    { name: "github-2fa", title: "GitHub 两步验证", category: "totp", recovery_total: 8, recovery_used: 2, username: "demo-user", site: "github.com", purpose: "登录 GitHub 主账号时的验证码，另存了 8 个备用恢复码。", purpose_source: "auto" },
    { name: "cloudflare-2fa", title: "Cloudflare 两步验证", category: "totp", recovery_total: 4, recovery_used: 0, purpose: "登录 Cloudflare 控制台的验证码。", purpose_source: "auto" },
    { name: "google-recovery", title: "Google 恢复码", category: "totp", recovery_total: 6, recovery_used: 1, purpose: "手机丢了时登录 Google 用，每个只能用一次。", purpose_source: "auto" },
  ].map((x) => Object.assign({ aliases: [], has_value: true, has_note: false }, x));

  if (fx === "empty") ITEMS = [];
  if (fx === "huge") {
    const base = ITEMS;
    ITEMS = [];
    for (let i = 0; i < 1284; i++) {
      const b = base[i % base.length], round = Math.floor(i / base.length);
      ITEMS.push(Object.assign({}, b, { name: round ? `${b.name}_${round + 1}` : b.name, title: round ? `${b.title} ${round + 1}` : b.title }));
    }
  }
  if (fx === "worst") {
    Object.assign(ITEMS[0], {
      title: "Shenzhen Brightway Outdoor Equipment Official Flagship Store 正式环境 OpenAI 接口密钥",
      var_name: "SHENZHEN_BRIGHTWAY_OUTDOOR_EQUIPMENT_FLAGSHIP_STORE_PRODUCTION_OPENAI_API_KEY",
      vendor: "OpenAI（经 Azure OpenAI 东亚区域转发）",
      purpose: "店铺客服自动起草回信、退货单 Rücksendungsbearbeitungsgebührenerstattung 字段翻译、夜间批量生成商品描述时都会用到它。五台机器的 .env 里都有，其中两台的值不一样，已经按最新的那台合成一条，旧值放进了历史版本。",
      usages: [U("shenzhen-brightway-outdoor-equipment-flagship-store-backend", "services/customer-support/automated-reply-drafting/providers/openai/client.ts", 1284, "主力机"), U("yolo-panel", "agents/llm.ts", 44, "主力机"), U("hyper-videos", "script/write.ts", 9, "Đặng Thị Ngọc Hân 的笔记本")],
    });
    ITEMS[1].title = "🚀 部署机器人密钥";
    ITEMS[2].title = "نور الهدى عبد الرحمن";
    Object.assign(ITEMS[3], { title: "Jo", purpose: "", usages: [] });
    ITEMS[7].expires_at = new Date(now - 3 * 86400e3).toISOString();
    ITEMS[7].scope = "部署全部 Worker、改所有域名的 DNS、读写 R2 存储桶、管理 Pages 项目、查看账单和审计日志";
    ITEMS[10].host = "pg-sellerpen-production-primary.cluster-demo.eu-central-1.rds.amazonaws.com";
  }

  let paired = fx !== "unpaired";
  let vaultState = fx === "locked" ? "locked" : fx === "unpaired" ? "none" : "unlocked";
  let polls = 0;
  const pending = fx === "empty" || fx === "unpaired" ? [] : [{
    request_id: "r1", item: "BRIDGE_WEBHOOK_SECRET", requester: "小号机", purpose: "小号微信桥接要用它签推送",
    mode: "", delivery: "ephemeral", ttl: 300, expires_at: new Date(now + 240e3).toISOString(), items: [],
  }];
  if (fx === "multipending") {
    pending.push(
      { request_id: "r2", item: "OPENAI_API_KEY", requester: "主力机终端", purpose: "跑一次翻译脚本", mode: "", delivery: "ephemeral", ttl: 300, expires_at: new Date(now + 90e3).toISOString(), items: [] },
      { request_id: "r3", item: "HF_TOKEN", requester: "小号机", purpose: "下载模型", mode: "", delivery: "ephemeral", ttl: 300, expires_at: new Date(now + 280e3).toISOString(), items: [] },
    );
  }
  const itemMeta = (x) => JSON.parse(JSON.stringify(x));
  const find = (name) => ITEMS.find((x) => x.name === name);
  const findCI = (name) => ITEMS.find((x) => x.name.toLowerCase() === String(name || "").trim().toLowerCase());
  const MOCK_SECRETS = new Map();
  const VALID_CATS = new Set(["login", "totp", "api", "token", "db", "key"]);
  const META_KEYS = ["title", "vendor", "var_name", "username", "site", "host", "port", "database", "scope", "expires_at", "fingerprint", "key_type", "key_path"];
  const VALUE_KEYS = new Set(["secret", "note", "recovery"]);
  const parseRecovery = (text) => String(text || "").split("\n").map((l) => l.trim()).filter(Boolean).map((line) => {
    const used = /(（已用）|\(used\)|\[used\])$/i.test(line);
    const code = used ? line.replace(/(（已用）|\(used\)|\[used\])$/i, "").trim() : line;
    return code ? { code, used } : null;
  }).filter(Boolean);
  const tailOf = (cat, secret) => {
    if (!secret || cat === "key" || cat === "totp" || /[\r\n]/.test(secret)) return "";
    const chars = Array.from(secret);
    return chars.length >= 8 ? chars.slice(-4).join("") : "";
  };
  const checkDup = (name, aliases, skipItem) => {
    const mine = [name, ...aliases].map((s) => s.toLowerCase());
    for (const other of ITEMS) {
      if (other === skipItem) continue;
      const labels = [other.name, ...(other.aliases || [])].map((s) => s.toLowerCase());
      if (mine.some((m) => labels.includes(m))) return `名字或别名与「${other.name}」重复`;
    }
    return "";
  };
  const cleanAliases = (name, rawList) => {
    const out = [];
    const seen = new Set([name.toLowerCase()]);
    for (const raw of rawList || []) {
      const a = String(raw || "").trim();
      if (!a) continue;
      const low = a.toLowerCase();
      if (seen.has(low)) continue;
      if (out.length >= 32) throw new Error("别名数量不能超过 32 个");
      seen.add(low);
      out.push(a);
    }
    return out;
  };

  const legacy = {
    ConsumeStartupNotice: () => Promise.resolve(""),
    CloseWindow: () => { log.push(["win", "close"]); return Promise.resolve(); },
    Version: () => Promise.resolve("v2.0.0-demo"),
    Status: () => Promise.resolve({
      paired, broker_url: paired ? "https://broker.example.com" : "", device_name: "主力机", role: "approver",
      vault_state: vaultState, vault_items: ITEMS.length, vault_id: "demo", synced_at: ago(25), has_local_blob: vaultState !== "none", version: "v2.0.0-demo",
    }),
    Pair: () => { paired = true; vaultState = "locked"; return legacy.Status(); },
    Unpair: () => Promise.resolve(),
    SyncVault: () => Promise.resolve(true),
    Unlock: async (v) => {
      await wait(200);
      if (v === "wrong") throw new Error("密码不对，解不开这个库");
      vaultState = "unlocked";
      return ITEMS.length;
    },
    Lock: () => { vaultState = "locked"; return Promise.resolve(); },
    Items: () => (fx === "loading" ? new Promise(() => {}) : Promise.resolve(ITEMS.map((x) => ({ name: x.name, aliases: x.aliases, has_value: x.has_value, has_note: x.has_note, ...(cfg.caps === "all" ? itemMeta(x) : {}) })))),
    CopyItem: (name, field) => { log.push(["copy", name, field]); return Promise.resolve(); },
    RequestValue: () => Promise.resolve("已复制到剪贴板"),
    Devices: () => Promise.resolve([
      { id: "d1", name: "主力机", role: "approver", last_used_at: ago(1), current: true },
      { id: "d2", name: "我的手机", role: "approver", last_used_at: ago(12) },
      { id: "d3", name: "小号机", role: "requester", last_used_at: ago(60 * 26) },
      { id: "d4", name: "构建服务器", role: "requester", last_used_at: ago(41) },
    ]),
    RevokeDevice: () => Promise.resolve(),
    RenameDevice: () => Promise.resolve(),
    Pending: () => (fx === "offline" ? Promise.reject(new Error("网关不可达")) : Promise.resolve(pending.slice())),
    Approve: (rid) => { const i = pending.findIndex((r) => r.request_id === rid); if (i >= 0) pending.splice(i, 1); log.push(["approve", rid]); return Promise.resolve(); },
    Deny: () => Promise.resolve(),
    StartQRPair: () => Promise.resolve("data:image/svg+xml;utf8," + encodeURIComponent(qrSvg())),
    PollQRPair: () => { polls++; if (polls >= 2) { paired = true; vaultState = "locked"; return Promise.resolve("paired"); } return Promise.resolve("waiting"); },
    CancelQRPair: () => Promise.resolve(),
  };

  const REVIEW = {
    stats: { env_files: 24, key_files: 6, vars: 132, config: 41, repos_total: 31, repos_done: 31, sent: 132 },
    unsure: [
      { var: "TOKEN", where: "scripts/old-sync.sh 第 12 行，作为请求头发给 sync.example.cn", guess: "像是旧同步脚本的访问令牌。", options: ["token", "api", "none"], guess_cat: "token" },
      { var: "SECRET_KEY", where: "sellerpen/api/settings.py 第 30 行，用来给登录 cookie 签名", guess: "像是签名用的密钥。", options: ["token", "api", "none"], guess_cat: "token" },
      { var: "PASS", where: "tools/backup.ps1 第 8 行，传给 7z 当压缩包密码", guess: "像是备份压缩包的密码。", options: ["login", "token", "none"], guess_cat: "login" },
      { var: "KEY", where: "只在 D:\\demo\\tmp\\.env 里出现，代码里没找到用法", guess: "猜不出来，你认得吗？", options: ["api", "token", "none"], guess_cat: "" },
      { var: "DB_PASS", where: "legacy/docker-compose.yml 第 21 行，给旧的 Postgres 容器", guess: "像是旧数据库的密码，会和同文件的主机、端口合成一套。", options: ["db", "login", "none"], guess_cat: "db" },
      { var: "APP_SECRET", where: "wechat-bridge/config.ts 第 5 行，公众号接口要的 AppSecret", guess: "像是公众号的接口密钥。", options: ["api", "token", "none"], guess_cat: "api" },
    ],
    sorted: [
      { cat: "api", count: 22, rows: [{ var: "OPENAI_API_KEY", purpose: "Sellerpen 起草回信、助手调用 GPT", projects: 3, evidence: "sellerpen/server/draft.ts 第 18 行" }, { var: "DEEPSEEK_API_KEY", purpose: "面板里的便宜模型兜底", projects: 1, evidence: "yolo-panel/agents/llm.ts 第 61 行" }, { var: "ELEVENLABS_API_KEY", purpose: "视频配音脚本", projects: 1, evidence: "hyper-videos/voice.ts 第 9 行" }, { var: "MISTRAL_API_KEY", purpose: "翻译脚本的备用模型", projects: 1, evidence: "sellerpen/server/translate.ts 第 40 行" }] },
      { cat: "token", count: 19, rows: [{ var: "BRIDGE_WEBHOOK_SECRET", purpose: "小号微信桥接给面板推送时签名", projects: 2, evidence: "wechat-bridge/secondary/push.ts 第 42 行" }, { var: "HF_TOKEN", purpose: "下载 Hugging Face 模型", projects: 1, evidence: "easycolab-yolo/models/pull.py 第 3 行" }] },
      { cat: "db", count: 9, rows: [{ var: "DATABASE_URL", purpose: "Sellerpen 线上库，拆成主机、端口等 5 项", projects: 1, evidence: "sellerpen/server/db.ts 第 4 行" }] },
      { cat: "key", count: 6, rows: [{ var: "id_ed25519", purpose: "主力机 SSH 登录服务器", projects: 0, evidence: "~/.ssh/id_ed25519" }] },
      { cat: "login", count: 3, rows: [{ var: "ADMIN_PASSWORD", purpose: "面板后台的管理员密码", projects: 1, evidence: "yolo-panel/server/auth.ts 第 15 行" }] },
      { cat: "totp", count: 2, rows: [{ var: "PANEL_TOTP_SEED", purpose: "面板后台登录的两步验证种子", projects: 1, evidence: "yolo-panel/server/auth.ts 第 22 行" }] },
    ],
    config: { count: 41, rows: [["PORT", "端口号"], ["NODE_ENV", "运行环境开关"], ["LOG_LEVEL", "日志详细程度"], ["BRIDGE_WEBHOOK_URL", "推送地址，不是密钥"], ["BRIDGE_WEBHOOK_SOURCE", "来源标识，不是密钥"], ["DEBUG", "调试开关"], ["TZ", "时区"]].map(([v, w]) => ({ var: v, why: w })) },
  };
  let scanCancelled = false;

  // 可吊销租约与落盘记录：只有元数据，没有 broker_share 和任何值。
  const later = (days) => new Date(now + days * 86400e3).toISOString();
  const L = (id, device_id, device_name, item, vault_item, field, days, use_count, last) => ({ id: id.padEnd(32, "0"), device_id, device_name, item, vault_item, field, mode: "no_disk", created_at: ago(60), expires_at: later(days), last_used_at: last ? ago(last) : "", use_count });
  let LEASES = fx === "empty" ? [] : [
    L("a1", "d3", "小号机", "OPENAI_API_KEY", "OPENAI_API_KEY", "password", 29.5, 14, 30),
    L("a2", "d3", "小号机", "hf", "HF_TOKEN", "password", 0.2, 2, 300),
    L("b1", "d4", "构建服务器", "DATABASE_URL", "DATABASE_URL", "note", 6.2, 0, 0),
  ];
  const DISK_WRITES = fx === "empty" ? [] : [
    { id: "e1", request_id: "q1", device_name: "构建服务器", item: "DATABASE_URL", path: "/srv/sellerpen/.env", env_key: "DATABASE_URL", status: "confirmed", approved_at: ago(42), written_at: ago(41), created_at: ago(41) },
    { id: "e2", request_id: "q2", device_name: "小号机", item: "RESEND_API_KEY", path: "D:\\code\\mailer\\.env", status: "unconfirmed", approved_at: ago(60 * 30), created_at: ago(60 * 30) },
  ];

  const next = {
    ItemDetail: (name) => Promise.resolve(itemMeta(find(name) || {})),
    RevealItem: (name, field) => {
      log.push(["reveal", name, field]);
      const it = find(name) || findCI(name) || {};
      const stored = MOCK_SECRETS.get(it.name);
      if (field === "recovery") {
        if (stored && stored.recovery) return Promise.resolve(stored.recovery.map((c) => Object.assign({}, c)));
        return Promise.resolve(Array.from({ length: it.recovery_total || 0 }, (_, i) => ({ code: `demo-rc-${String(i + 1).padStart(2, "0")}00-0000`, used: i < (it.recovery_used || 0) })));
      }
      if (stored) {
        const val = field === "note" ? stored.note : stored.secret;
        if (!val) return Promise.reject(new Error(field === "note" ? "这条没有备注内容" : "这条没有密码或密钥内容"));
        return Promise.resolve(val);
      }
      return Promise.resolve(field === "note" ? "演示备注，不是真实内容" : "demo-not-a-real-key-" + (it.tail || "0000"));
    },
    ClearClipboard: () => { log.push(["clipboard-clear"]); return Promise.resolve(); },
    SetItemPurpose: (name, text) => { const it = find(name); if (it) { it.purpose = text; it.purpose_source = "user"; } return Promise.resolve(); },
    AddItem: (input) => {
      if (vaultState !== "unlocked") return Promise.reject(new Error("库已锁上，请先解锁"));
      const inp = input || {};
      const name = String(inp.name || "").trim();
      if (!name || name.startsWith("#")) return Promise.reject(new Error("条目名不合法"));
      const category = String(inp.category || "").trim();
      if (!VALID_CATS.has(category)) return Promise.reject(new Error("无效的凭据类别"));
      const fields = inp.fields || {};
      for (const k of Object.keys(fields)) {
        if (!VALUE_KEYS.has(k) && !META_KEYS.includes(k)) return Promise.reject(new Error(`不支持的字段「${k}」`));
      }
      let aliases = [];
      if (Array.isArray(inp.aliases)) {
        try { aliases = cleanAliases(name, inp.aliases); } catch (e) { return Promise.reject(e); }
      }
      const dup = checkDup(name, aliases, null);
      if (dup) return Promise.reject(new Error(dup));
      const secret = String(fields.secret || "");
      const note = String(fields.note || "");
      const recovery = parseRecovery(fields.recovery);
      if (recovery.length > 256) return Promise.reject(new Error("恢复码条数不能超过 256 条"));
      if (!secret.trim() && !note.trim() && recovery.length === 0) return Promise.reject(new Error("密码、备注或恢复码至少填一项"));
      const meta = { name, aliases, category, has_value: secret !== "", has_note: note !== "", tail: tailOf(category, secret) };
      for (const k of META_KEYS) if (fields[k] && String(fields[k]).trim()) meta[k] = String(fields[k]).trim();
      if (recovery.length) { meta.recovery_total = recovery.length; meta.recovery_used = recovery.filter((c) => c.used).length; }
      if (inp.purpose != null && String(inp.purpose).trim()) { meta.purpose = String(inp.purpose).trim(); meta.purpose_source = "user"; }
      ITEMS.push(meta);
      MOCK_SECRETS.set(name, { secret, note, recovery: recovery.length ? recovery : null });
      log.push(["add-item", name, category]);
      emit("vault:changed");
      return Promise.resolve(itemMeta(meta));
    },
    UpdateItem: (targetName, input) => {
      if (vaultState !== "unlocked") return Promise.reject(new Error("库已锁上，请先解锁"));
      const existing = findCI(targetName);
      if (!existing) return Promise.reject(new Error("库里找不到这条凭据"));
      const inp = input || {};
      const nextName = inp.name != null && String(inp.name).trim() ? String(inp.name).trim() : existing.name;
      if (nextName.startsWith("#")) return Promise.reject(new Error("条目名不合法"));
      const nextCat = inp.category != null && String(inp.category).trim() ? String(inp.category).trim() : existing.category;
      if (nextCat && !VALID_CATS.has(nextCat)) return Promise.reject(new Error("无效的凭据类别"));
      let nextAliases;
      if (Array.isArray(inp.aliases)) {
        try { nextAliases = cleanAliases(nextName, inp.aliases); } catch (e) { return Promise.reject(e); }
      } else {
        nextAliases = (existing.aliases || []).filter((a) => a.toLowerCase() !== nextName.toLowerCase());
      }
      const dup = checkDup(nextName, nextAliases, existing);
      if (dup) return Promise.reject(new Error(dup));
      const fields = inp.fields || {};
      for (const k of Object.keys(fields)) {
        if (!VALUE_KEYS.has(k) && !META_KEYS.includes(k)) return Promise.reject(new Error(`不支持的字段「${k}」`));
      }
      const prevSec = MOCK_SECRETS.get(existing.name) || {
        secret: existing.has_value ? "demo-not-a-real-key-" + (existing.tail || "0000") : "",
        note: existing.has_note ? "演示备注，不是真实内容" : "",
        recovery: null,
      };
      const hasRecoveryField = Object.prototype.hasOwnProperty.call(fields, "recovery");
      const secret = Object.prototype.hasOwnProperty.call(fields, "secret") ? String(fields.secret || "") : prevSec.secret;
      const note = Object.prototype.hasOwnProperty.call(fields, "note") ? String(fields.note || "") : prevSec.note;
      const recovery = hasRecoveryField ? parseRecovery(fields.recovery) : (prevSec.recovery || []);
      if (recovery.length > 256) return Promise.reject(new Error("恢复码条数不能超过 256 条"));
      const hasExistingRecovery = !hasRecoveryField && (existing.recovery_total > 0);
      if (!secret.trim() && !note.trim() && recovery.length === 0 && !hasExistingRecovery) return Promise.reject(new Error("密码、备注或恢复码至少保留一项"));
      const oldName = existing.name;
      existing.name = nextName;
      existing.aliases = nextAliases;
      if (nextCat) existing.category = nextCat;
      existing.has_value = secret !== "";
      existing.has_note = note !== "";
      existing.tail = tailOf(existing.category, secret);
      for (const k of META_KEYS) {
        if (Object.prototype.hasOwnProperty.call(fields, k)) {
          const v = String(fields[k] || "").trim();
          if (v) existing[k] = v; else delete existing[k];
        }
      }
      if (Object.prototype.hasOwnProperty.call(fields, "recovery")) {
        if (recovery.length) { existing.recovery_total = recovery.length; existing.recovery_used = recovery.filter((c) => c.used).length; }
        else { delete existing.recovery_total; delete existing.recovery_used; }
      }
      if (inp.purpose !== undefined && inp.purpose !== null) {
        const p = String(inp.purpose).trim();
        if (p) { existing.purpose = p; existing.purpose_source = "user"; } else { delete existing.purpose; delete existing.purpose_source; }
      }
      if (oldName !== nextName) MOCK_SECRETS.delete(oldName);
      MOCK_SECRETS.set(nextName, { secret, note, recovery: recovery.length ? recovery : null });
      log.push(["update-item", targetName, nextName]);
      emit("vault:changed");
      return Promise.resolve(itemMeta(existing));
    },
    ImportEnvPendingCount: () => Promise.resolve(fx === "empty" ? 0 : 86),
    ImportEnvLocations: async () => {
      await wait(150);
      if (fx === "empty") return { locations: [], repos: { count: 0, roots: [] } };
      return {
        locations: [
          { path: "C:\\Users\\demo\\workspace\\.env", desc: "主力机共用的环境文件，48 个变量", checked: true },
          { path: "D:\\code 下各项目的 .env", desc: "23 个文件", files: 23, bad_files: fx === "locerr" ? ["D:\\code\\sellerpen\\.env"] : [], checked: true, error: fx === "locerr" ? "其中 D:\\code\\sellerpen\\.env 读不了：这个文件只允许管理员读。可以跳过它，或者用管理员身份重新打开 Easy Unlocker 再扫。" : "" },
          { path: "C:\\Users\\demo\\.ssh", desc: "6 个公私钥文件", checked: true },
        ],
        repos: { count: 31, roots: ["D:\\code", "C:\\Users\\demo\\workspace"] },
      };
    },
    ImportEnvPickFolder: () => Promise.resolve({ path: "E:\\projects", desc: "新加的文件夹" }),
    ImportEnvScan: async (paths, skip) => {
      log.push(["scan", paths, skip]);
      scanCancelled = false;
      const steps = [
        { stage: "files", env_files: 24, key_files: 6 },
        { stage: "names", vars: 132 },
        { stage: "config", config: 41 },
        { stage: "repos", repos_total: 31, repos_done: 19, sent: 74 },
        { stage: "infer", repos_done: 31, sent: 132 },
      ];
      for (const s of steps) { await wait(cfg.scanStepMs || 350); if (scanCancelled) throw new Error("已停止扫描"); emit("import:progress", s); }
      if (cfg.holdScan) await new Promise(() => {});
      await wait(200);
      return JSON.parse(JSON.stringify(REVIEW));
    },
    ImportEnvCancel: () => { scanCancelled = true; return Promise.resolve(); },
    ImportEnvPayload: () => Promise.resolve({
      total: 132,
      sample: { var: "BRIDGE_WEBHOOK_SECRET", blocks: [
        { where: "wechat-bridge/secondary/push.ts 第 41 到 43 行", lines: ["const body = JSON.stringify(msg)", "const sig = hmac(process.env.BRIDGE_WEBHOOK_SECRET, body)", 'headers["X-Signature"] = sig'] },
        { where: "yolo-panel/.env.example 第 9 行", lines: [[{ t: "BRIDGE_WEBHOOK_SECRET=" }, { t: "••••••••（已打码）", masked: true }]] },
      ] },
      reply: { purpose: "小号微信桥接给面板推送时签名", category: "token" },
    }),
    ImportEnvCommit: async (decisions) => { log.push(["commit", Object.keys(decisions).length]); await wait(cfg.commitMs || 600); return { read: 91, stored: 91, added: 86, duplicate: 5, keys: ["OPENAI_API_KEY", "ANTHROPIC_API_KEY"], by_cat: { api: 23, token: 21, db: 9, key: 6, login: 4, totp: 2 } }; },
    RestoreSources: async () => {
      await wait(cfg.findMs || 500);
      return [
        { id: "gw", kind: "gateway", label: "同步网关上的密文副本", updated_at: ago(60 * 24 * 2), count: 123 },
        { id: "pc", kind: "device", label: "旧电脑“主力机”", updated_at: ago(90), count: 126 },
        { id: "bak", kind: "file", label: "11 月 6 日的备份文件", updated_at: new Date(now - 35 * 86400e3).toISOString(), count: 112 },
      ];
    },
    RestoreFrom: () => Promise.resolve(),
    RestorePickFile: () => Promise.resolve({ label: "备份文件 demo.eu1", updated_at: ago(60 * 24 * 7), count: 112 }),
    BiometricAvailable: () => Promise.resolve(true),
    EnableBiometricUnlock: () => Promise.resolve(),
    ApproveWithLease: (rid, item, field, ttl) => { const i = pending.findIndex((r) => r.request_id === rid); if (i >= 0) pending.splice(i, 1); log.push(["approve-lease", rid, ttl]); return Promise.resolve(); },
    ApproveConfirmed: (rid, item, field, ttl) => { const i = pending.findIndex((r) => r.request_id === rid); if (i >= 0) pending.splice(i, 1); log.push(["approve-confirmed", rid, ttl]); return Promise.resolve(); },
    Leases: () => Promise.resolve(LEASES.slice()),
    RevokeLease: (id) => { log.push(["revoke-lease", id]); const n = LEASES.length; LEASES = LEASES.filter((l) => l.id !== id); return Promise.resolve(n - LEASES.length); },
    RevokeDeviceLeases: (dev) => { log.push(["revoke-device-leases", dev]); const n = LEASES.length; LEASES = LEASES.filter((l) => l.device_id !== dev); return Promise.resolve(n - LEASES.length); },
    DiskWriteEvents: () => Promise.resolve(DISK_WRITES.slice()),
  };

  function qrSvg() {
    let seed = 11, r = "";
    const rnd = () => { seed = (seed * 16807) % 2147483647; return seed / 2147483647; };
    const finder = (x, y) => `<rect x="${x}" y="${y}" width="7" height="7"/><rect x="${x + 1}" y="${y + 1}" width="5" height="5" fill="#fff"/><rect x="${x + 2}" y="${y + 2}" width="3" height="3"/>`;
    const inF = (x, y) => (x < 8 && y < 8) || (x > 16 && y < 8) || (x < 8 && y > 16);
    for (let y = 0; y < 25; y++) for (let x = 0; x < 25; x++) if (!inF(x, y) && rnd() > 0.52) r += `<rect x="${x}" y="${y}" width="1" height="1"/>`;
    return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 25 25" shape-rendering="crispEdges" fill="#1c1d22">${finder(0, 0)}${finder(18, 0)}${finder(0, 18)}${r}</svg>`;
  }

  window.go = { main: { App: Object.assign({}, legacy, cfg.caps === "all" ? next : {}) } };
})();

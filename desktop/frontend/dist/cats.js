"use strict";

// cats.js：6 类凭据分两组，以及分类色块、首字母块、按名字兜底归类。

const CATS = [
  { k: "login", name: "账号密码", g: "self", icon: "pass", secret: "密码" },
  { k: "totp", name: "两步验证与恢复码", g: "self", icon: "shield", secret: "验证码" },
  { k: "api", name: "API 密钥", g: "prog", icon: "code", secret: "密钥" },
  { k: "token", name: "访问令牌与推送密钥", g: "prog", icon: "ticket", secret: "令牌" },
  { k: "db", name: "数据库与云连接", g: "prog", icon: "db", secret: "密码" },
  { k: "key", name: "公私钥与证书", g: "prog", icon: "key", secret: "私钥" },
];
const CAT_KEYS = CATS.map((c) => c.k);
const GROUPS = [{ g: "self", name: "你自己登录用" }, { g: "prog", name: "给程序和脚本用" }];
const catOf = (k) => CATS.find((c) => c.k === k) || CATS[0];
const catsIn = (g) => CATS.filter((c) => c.g === g);

// 后端没给分类时按名字和别名兜底归类；后端给了 category 一律以后端为准。
const CLASSIFY_RULES = [
  ["key", /(^|[^a-z])(ssh|id_(rsa|ed25519|ecdsa|dsa))|\.(pem|p8|p12|pfx|key)$|private[_-]?key|signing[_-]?key|cert|证书|私钥|公钥/i],
  ["totp", /totp|otp[_-]?seed|2fa|mfa|recovery|backup[_-]?codes?|恢复码|两步验证|验证码/i],
  ["db", /database|postgres|mysql|maria|redis|mongo|sqlite|clickhouse|supabase|(^|_)db(_|$)|dsn|r2_|s3_|bucket|storage|conn(ection)?[_-]?str/i],
  ["token", /token|secret|webhook|bearer|jwt|session|hmac|bot|pat$|access[_-]?key/i],
  ["api", /api[_-]?key|apikey|(^|_)key$|^sk-|接口/i],
];
function classifyName(name, aliases) {
  const text = [name, ...(Array.isArray(aliases) ? aliases : [])].join(" ");
  for (const [k, re] of CLASSIFY_RULES) if (re.test(text)) return k;
  return "login";
}

const catTile = (k, lg) => { const c = catOf(k); return `<span class="cat-tile cat-${c.k}${lg ? " lg" : ""}" aria-hidden="true">${ic(c.icon)}</span>`; };
const catDot = (k) => { const c = catOf(k); return `<span class="cat-dot cat-${c.k}" aria-hidden="true">${ic(c.icon)}</span>`; };
const navDot = (k) => { const c = catOf(k); return `<span class="dot-cat cat-${c.k}" aria-hidden="true">${ic(c.icon)}</span>`; };
const monoTile = (it, lg) => `<span class="cat-tile mono-tile cat-${catOf(it.cat).k}${lg ? " lg" : ""}" aria-hidden="true">${esc(firstGlyph(it.name))}</span>`;

function countByCat(items) {
  const out = {};
  CAT_KEYS.forEach((k) => { out[k] = 0; });
  items.forEach((it) => { if (it.cat in out) out[it.cat]++; });
  return out;
}

function catCounts(byCat) {
  return CATS.filter((c) => byCat[c.k]).map((c) =>
    `<span class="cc">${catTile(c.k)}${c.name}<b>${fmtNum(byCat[c.k])}</b></span>`).join("");
}

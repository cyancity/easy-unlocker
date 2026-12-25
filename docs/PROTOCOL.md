# easy-unlocker 协议规范 v1

> Broker 的 HTTP 协议与载荷格式。Go broker（`broker/`）与 CF worker（`worker/`）是同一协议的两份实现——本文件是两者的共同契约，改动必须同步。
>
> **信任前提**：Broker 只转发密文，永不接触明文。它能看到的元数据见文末「Broker 视野」。

## 1. 角色与令牌

| 角色 | 凭据 | 能力 |
|---|---|---|
| 全局 pairing token | `Authorization: Bearer <token>` | 服务器管理员持有；配对 approver 上岗 + 直发请求（归入 `default` 租户） |
| approver 设备令牌 | `Authorization: Bearer <token>` | 拉 pending、做决定、配对码、设备管理、推送注册、vault 密文同步 |
| requester 设备令牌 | `Authorization: Bearer <token>` | 发起请求、2-of-2 租约在线换片与自吊销、落盘审计上报 |
| admin token | `X-Admin-Token: <token>` | 跨租户 pending 视图（运维） |
| 决策签名 | body `sig` | 一次性 HMAC，绑定单个 request_id + 决定方向（approve/deny 各一枚）。FCM 推送载荷携带，通知直达也能批 |

所有设备令牌 180 天有效，可随时被同租户 approver 撤销。

## 2. 租户模型

- **vault_id = 租户**：App 建库/首次解锁时本地生成 UUID，存进加密区（导出/导入沿用 = 换机同租户）。
- approver 经 `POST /v1/device/pair` 上岗时声明 `vault_id` 绑定租户；**该路径下同租户新 approver 上岗自动撤销旧 approver**（换机独占语义）。
- 配对码绑生成者的租户与角色；claim 后继承同租户。`role=approver` 的配对码配出第二个批准端（桌面/备用机），**不触发换机独占**——多 approver 是有意为之。
- **requester 不携带租户字段**——Broker 从其令牌反查，伪造不了。
- pending / decision / FCM / 设备列表 / 撤销 / 改名全部按租户过滤；老设备记录（无 tenant 字段）归 `default`。
- admin token 视野跨租户（P2 开源后视情况收敛）。

## 3. 端点

### 公共

| 端点 | 说明 |
|---|---|
| `GET /healthz` | `{status: "ok"}` |
| `GET /v1/version` | `{version: "vYYYY.MM.DD[-n]"}` — release tag，CLI 更新检查用 |

### 请求方（requester）

| 端点 | 认证 | 说明 |
|---|---|---|
| `POST /v1/request` | requester 令牌 或 pairing token | **长轮询**：挂到批准/拒绝/超时/断开。body = `Request`，响应 = `Response`（全局 pairing token 禁止签发可吊销租约） |
| `POST /v1/leases/{id}/unlock` | requester 设备令牌（禁 pairing token） | `{item, field?, delivery:"ephemeral", purpose?}` → `200 {lease_id, broker_share, expires_at, mode:"no_disk"}` / `404` / `429`。2-of-2 在线换片；严校 tenant/device_id/item/field/ephemeral/未过期；每设备 60 次/分限流 |
| `POST /v1/leases/{id}/self-revoke` | requester 设备令牌 | `{}` → `200 {status:"ok", revoked:0\|1}`。本机主动销毁对应服务端 `broker_share` |
| `POST /v1/audit/disk-write` | requester 设备令牌 | `{request_id, path, env_key?, written_at?}` → `200 {status:"ok", event_id}` / `403`。凭一次性落盘票据上报真实路径，入库 7 天并触发 `kind=disk_write` 推送 |
| `GET /v1/vault/intake-key` | requester 或 approver 设备令牌 | → `{intake_pub, updated_at}` / `404`。读取本租户写入入口公钥；它只是公钥，但必须按租户隔离，且客户端应本地 pin 后拒绝被 Broker 替换 |
| `GET /v1/device/pending` | — | requester 不能用（401，approver 专属） |

### 批准方（approver）

| 端点 | 认证 | 说明 |
|---|---|---|
| `GET /v1/device/pending` | approver | 本租户 pending 列表（PendingView[]） |
| `POST /v1/decision/{id}` | approver **或** body `sig` | `{decision: "approve"\|"deny", decision_kind?, sig?, payload?, lease_grants?}` → `{status:"accepted"}`。`mode=put` 的 approve 必须显式带 `decision_kind="put_receipt"`（非 put 与 deny 禁止携带；显式空串/null/非字符串一律 400，不等价于缺省），让不懂 put 的旧批准端 fail-closed，不能把读取密文误交回写入请求。嵌套 `lease_grants[]` 的键名同样大小写敏感并拒绝未知键。带 `lease_grants` 时仅允许 `decision="approve"` + approver 设备令牌（禁 `sig`）+ `pending.mode="write"|"put"` + `pending.delivery="ephemeral"` + `pending.item!="#items"` + `pending.device_id!=""` + `v2.` 密封载荷 + `1..16` 条 + `1..2592000s`（单租户活跃上限 256，单设备上限 64）；批准落盘请求（`mode="write"` 且 `delivery!="ephemeral"`）自动签发一次性 5 分钟落盘票据并排 30 秒未回报兜底闹钟 |
| `POST /v1/audit/vault-write` | approver 设备令牌 | `{request_id, item, field, action:"added", vault_item_id?, vault_rev, requester_device_id?, requester_device_name?, written_at?}` → `200 {status:"ok", event_id}` / `400` / `409` / `429`。批准端在**新增条目**入库后上报元数据审计；不得携带值、文件名或内容。`request_id` 幂等（重试返回原 event、不重复推送），但同一 ID 携带不同 `item`/`field`/`vault_item_id`/`vault_rev` 返回 `409`；Broker 交叉核验 vault 已存在、`vault_rev<=当前 rev`、请求设备属于本租户并用设备表 canonical name 覆盖上报名，`written_at` 不得超前服务端 5 分钟；每设备每租户 30 次/分。目前只接受 `added`，覆盖仍走手机批准 |
| `GET /v1/leases` | approver | 可选 `?device_id=` → `{leases:[...]}`。返回本租户活跃租约元数据，**永不返回 `broker_share`** |
| `POST /v1/leases/revoke` | approver | `{id?, device_id?, vault_item_id?, all?}` → `{status:"ok", revoked}`。至少提供一个选择器，立即永久销毁匹配租约的 `broker_share` |
| `GET /v1/device/disk-write-events` | approver | → `{events:[...]}`。返回本租户最近 7 天最多 50 条落盘审计事件（倒序） |
| `GET /v1/device/disk-write-events/{id}` | approver | → `DiskWriteEvent` / `404`。单条落盘审计事件详情（供推送后台拉取与详情页） |
| `GET /v1/device/vault-write-events` | approver | → `{events:[...]}`。返回本租户最近 7 天最多 200 条保险库新增写入审计事件（倒序）；存储上限不是写入审批配额。`request_id` 幂等索引另外保留 7 天、每租户最多 1000 条，避免事件列表驱逐后重复推送 |
| `GET /v1/device/vault-write-events/{id}` | approver | → `VaultWriteEvent` / `404`。单条保险库新增写入审计详情（供推送后台拉取与详情页） |
| `POST /v1/device/pair` | pairing token | `{name, vault_id?}` → `{device_token, name}`。approver 上岗入口 |
| `POST /v1/device/pair-code` | approver | `{role?: "requester"\|"approver"}` → `{code, expires_at}`（10 分钟，一次性）。省略 role = `requester`；`approver` 码配出批准端设备（桌面/第二台手机），不触发换机独占 |
| `GET /v1/device/devices` | approver | → `{devices: [{id,name,role,created_at,expires_at,last_used_at?,current}]}` |
| `POST /v1/device/revoke` | approver | `{id}` → `{status:"ok",removed}`。撤销自己 = 登出；**原子级联销毁**该设备名下全部租约与 `broker_share` |
| `POST /v1/device/rename` | approver | `{id, name}` → `{status:"ok",renamed}` |
| `POST /v1/device/renew` | approver（本机） | `{}` → `{status:"ok",expires_at}`，再延 180 天 |
| `POST /v1/device/push-token` | approver | `{token}` → `{status:"ok"}`，注册 FCM token |
| `GET /v1/vault` | approver | 本租户整库密文 → `{blob, wrap?, rev, updated_at}`；未同步过返回 404。可带 `?since_rev=<n>`：库的 `rev` 仍等于 n 时返回 `304 Not Modified`（无响应体），否则照常 200；n 不是非负整数返回 400 |
| `POST /v1/vault` | approver | `{blob, wrap?, expected_rev?}` → `{status:"ok", rev, updated_at}`（`updated_at` 是这次落库时间，RFC3339，与随后 `GET` 返回的一致）。opaque 密文，broker 不解码；请求体 ≤2MiB。`wrap` 若出现必须是字符串，`expected_rev` 若出现必须是 0 到 2^53−1 的整数，否则 400 且不写入。带 `expected_rev` 时必须等于当前 `rev`（还没有库时为 0），不等返回 `409 {status:"conflict", message, rev}` 且不写入；不带则按老行为整份覆盖 |
| `PUT/POST /v1/vault/intake-key` | approver | `{intake_pub, replace?}` → `{intake_pub, updated_at}`。登记本租户确定性写入入口公钥；`intake_pub` 必须是 canonical rawURL base64 的 32 字节非低阶 X25519 公钥。请求体严格 JSON 且 ≤4KiB（大小写键名不同或超限尾随数据均 400）。同键重写幂等；覆盖不同已有公钥必须显式 `replace:true`，否则 `409 {status:"conflict"}`。首次登记与显式替换都写 Broker 审计事件（仅记录设备/租户/公钥指纹，不记录密钥材料）。requester 只能用上面的 GET 读取，不能替换 |
| `POST /v1/pair/offer` | approver | `{session, pub, name, role?}` → `{status:"ok"}`。QR 配对的手机半拍：在**本租户**下建一个设备，把 `{device_token, role, name, intake_pub?}` 用 `pub`（桌面 X25519 公钥）密封后挂到 session 上；`intake_pub` 在当前租户已注册时携带，供新设备首轮 pin，5 分钟有效、取一次即焚。省略 role = `approver` |
| `POST /v1/device/join-link` | approver | `{rotate?: bool}` → `{join_id, created_at}`。每租户同时只保留一个有效加入链接；Broker 仅持久化 `SHA-256(join_id)` |
| `DELETE /v1/device/join-link` | approver | → `{ok:true}`，立即作废当前加入链接 |
| `GET /v1/device/join-requests` | approver | 本租户待处理的设备加入申请列表 `[{id, session, pub, broker_nonce, name, remote_ip, received_at, expires_at}]` |
| `POST /v1/device/join-requests/{id}` | approver | `{decision: "approve"\|"deny", pub?}` → `{ok:true}`。批准时 `pub` 必须与申请记录里的公钥一致（防止中间人替换），Broker 签发 `requester` 令牌，把 `{device_token, role, name, intake_pub?}` 用 `pub` 密封挂到 `session` 上（沿用申请的 10 分钟 TTL、取一次即焚） |

### vault 版本号（rev）

- `rev` 是租户级单调递增整数，每次成功 `POST /v1/vault` 加一。没有库时视为 0，第一次写入后为 1；升级前落盘的老库没有 `rev`，读出时按 1 算。
- 乐观锁：写方先 `GET` 拿到 `rev`，在本地解密、合并、重新加密后带 `expected_rev` 上传。期间若有别的设备写过，Broker 返回 409 和当前 `rev`，写方必须重新拉取合并，不得强行覆盖。
- 向后兼容：不带 `expected_rev` / `since_rev` 的老客户端（`v2026.12.10` 及更早）行为不变，仍是整份覆盖与整份读取，只是响应多一个 `rev` 字段。
- 上传时必须原样带回 `wrap`：Broker 会用请求里的 `wrap` 覆盖旧值，漏传会让手机的密码解锁失效。

### vault 明文里的同步字段

以下字段在 `vault.eu1` 解密后的明文 JSON 里，Broker 看不到，各端按同一规则读写，用于条目级合并：

- `items[].updated_at`：该条目最后一次被改动的时间，Unix epoch 毫秒整数（≥0）。任何一端新增或改动条目时写入 `max(当前毫秒, 原 updated_at + 1)`，保证单调递增；缺省按 0 处理。
- 顶层 `deleted`：墓碑表 `{ "<item id>": <删除时的 Unix epoch 毫秒> }`。删除条目时把它的 `id` 记进来。某一端重新写入这个 `id` 的条目时，必须把它从 `deleted` 里移除。按 `updated_at` 与墓碑合并的具体规则以 Android 同步实现为准，各端照它对齐。
- `items[].origin`：可选。`"dotenv"` 表示条目由 `easyGet import-env` 创建；`import-env --on-conflict overwrite` 只覆写带这个标记、按主名命中、且只有一栏有值的条目，经别名命中或手工条目一律跳过并在账本里写明命中了哪条。
- 需要跨端覆盖旧值的元数据键，清空一个逻辑字段组时必须对整组键写 JSON 空串 `""` 覆盖，不得删键，也不得只写本地已存在的子集；例如 `purpose` / `purpose_short` / `purpose_source` 是一组。条目级合并会补回败方独有键，删键或漏写都会让旧值复活。
- 非空写 `purpose` 时必须同时写 `purpose_short`；短用途取全文第一句，规则与 Android `ItemMeta.firstSentence` 一致，并由共享夹具 `internal/protocol/testdata/purpose_first_sentence_parity.json` 锁定跨端一致性。
- 端上必须原样保留自己不认识的字段（条目内与顶层都是），否则跨端往返会丢数据。
- Go 版在同一把锁内比较并写入，落盘失败回滚内存；worker 版在 Durable Object 的 `storage.transaction` 内比较并写入。

### 设备配对（无凭据入口）

| 端点 | 认证 | 说明 |
|---|---|---|
| `POST /v1/pair/claim` | — | `{code, name}` → `{device_token, name, role, expires_at}`。response `role` 即配对码里烧录的角色 |
| `GET /v1/pair/offer/{session}` | — | → `{envelope}`（v2 boxpayload 密封的 grant JSON）；无 offer/已过期返回 404。**响应只有密文**——拍到 QR 也拿不到令牌 |
| `POST /v1/pair/join` | — | `{join_id, session, pub, name}` → `{status: "pending", expires_at, broker_nonce}`。按 `join_id` 哈希查租户并建 10 分钟待批申请（附 128-bit 随机 `broker_nonce` 绑定校验码，防止离线撞码），触发 `kind=join` 推送（无通知栏直批签名）；限流：单链接最多 3 条并发待批、单链接 10 次/小时、单 IP 10 次/小时，超限返回 429 |
| `GET /v1/pair/join/{session}` | — | → `{status: "pending"\|"approved"\|"denied"\|"expired", envelope?}`。`approved` 时返回密封 grant 并**读一次即焚**（批准后 5 分钟未取走亦自动过期销毁） |

#### QR 配对时序（手机扫桌面）

1. 桌面生成一次性 X25519 密钥对 + 随机 session，QR 内容为 `{"v":1,"kind":"eu-pair","broker":"<url>","s":"<session>","k":"<X25519 pub>","n":"<桌面名>"}`
2. 手机扫码 → 校验 `kind` 与 broker 一致性 → `POST /v1/pair/offer`
3. 桌面轮询 `GET /v1/pair/offer/{session}` → `boxpayload.Open` 出 `{device_token, role, name, intake_pub?}` → 落本地配置（并同步写 easyGet 配置）

QR 本身不含任何凭据；令牌只经密封信道到桌面私钥持有者。session 是 offer 的 AAD，重放到别的会话解不开。

### 运维

| 端点 | 认证 | 说明 |
|---|---|---|
| `GET /v1/admin/pending` | `X-Admin-Token` | 全租户 pending 视图 |
| `POST /v1/admin/forget-device` | `X-Admin-Token` | （worker 版）删除指定设备 |

## 4. 线格式

### `Request`（POST /v1/request）

```json
{
  "item":            "条目名（必填，≤256B）",
  "mode":            "write | sign | put（必填）",
  "purpose":         "用途说明，批准页显示（必填，≤4KB）",
  "ttl":             60,
  "target":          "write 模式的目标路径提示（≤4KB）",
  "requester":       "user@host（≤512B）",
  "delivery":        "file | ephemeral（默认 file；仅 write 有意义）",
  "seal_public_key": "一次性 X25519 公钥，rawURL base64",
  "public_key":      "（sign 必填）authorized_keys 行格式的 SSH 公钥",
  "ssh_user":        "（sign）证书 principal",
  "cert_ttl":        "（sign）证书有效期秒，≤86400；0 = 签发方默认",
  "request_key":     "客户端幂等键（≤128B，可空）",
  "items":           "（#bundle 必填，1..16 条）[{env, item, field?}]，env 须匹配 ^[A-Za-z_][A-Za-z0-9_]*$ 且不重复",
  "put_payload":     "（mode=put 必填）密封给租户 intake_pub 的 v2 boxpayload，≤192KiB；Broker 只转发密文",
  "lease_ttl":       "可选，租约秒数（0 = 仅这次；未传 lease_mode 时上限 MaxLeaseTTLSeconds=28800；lease_mode=revocable 时上限 MaxRevocableLeaseTTLSeconds=2592000）",
  "lease_mode":      "可选，仅允许 \"revocable\"（2-of-2 可吊销租约，须配合 delivery=ephemeral）"
}
```

校验要点：`item`/`purpose` 必填；`ttl` 1 ≤ x ≤ broker `--max-ttl`（默认 1h）；`mode=sign` 强制 `public_key` + `seal_public_key` 且禁止 `lease_ttl > 0` 与 `lease_mode`；`item="#items"` 是 list 握手的保留名且禁止 `lease_ttl > 0` 与 `lease_mode`；`delivery != "ephemeral"`（落盘写入）硬禁 `lease_ttl > 0` 与 `lease_mode`（服务端返回 400）；`item="#bundle"` 是批量请求保留名（强制 `mode=write`、`delivery=ephemeral`、`seal_public_key` 与非空 `items`，且禁止通过通知栏 `sig` 直批）；`mode=put` 是写入保险库请求（外层 `item` 复用入库名约束：非空、无首尾空白/控制/格式字符、≤200 字节、不能以 `#` 开头；禁止 target/field/sign 字段、禁止 `lease_ttl`/`lease_mode`、强制 `delivery=ephemeral`、`request_key` 至少 16 字节且不得含控制/格式字符或首尾空白、`put_payload` 为 `v2.` 信封、`seal_public_key` 必填用于密封回执，且同样禁止通知栏 approve `sig` 直批）。非 put 请求禁止携带 `put_payload`。

请求体上限：普通请求仍 ≤64KiB；只有合法 `mode=put` 可以到 256KiB。`value` 的 128KiB 是明文硬上限，不等于所有 128KiB 文本都一定能装进信封：JSON 转义会膨胀，客户端必须在密封前按实际 `put_payload` 长度预检 192KiB 信封上限并给出本地错误。

常数区分：保留 `MaxLeaseTTLSeconds = 28800`（8 小时）给老版不可吊销内存租约，阻止未传 `lease_mode="revocable"` 的老客户端申请超长租约；新增 `MaxRevocableLeaseTTLSeconds = 2592000`（30 天），仅在 `lease_mode="revocable"`、`LeaseGrant` 与携带 `lease_id` 的 `BundlePayload` 路径生效。

#### 批量与租约密封载荷（`BundlePayload`）

`#bundle` 响应与带租约的单条批准响应，将以下 JSON 作为明文交给 `v2.` boxpayload 密封：

```json
{
  "v": 1,
  "kind": "bundle",
  "items": [
    { "env": "OPENAI_API_KEY", "item": "openai", "field": "password", "value": "...", "lease_id": "32位小写十六进制（可选，revocable 租约时必填）" }
  ],
  "lease_ttl": 7200
}
```

校验要点：批准端只能保持或缩短 `lease_ttl`（`0 <= response.lease_ttl <= request.lease_ttl`）；无 `lease_id` 时 `lease_ttl` 上限 28800，含合法 `lease_id` 时 `lease_ttl` 须在 `1..2592000` 且条目间 `lease_id` 不重复；CLI 解包时严格校验 `v==1`、`kind=="bundle"`、env 名格式与 `lease_ttl` 上界，绝不把非法载荷原样当密文或凭据落盘。

#### 保险库写入载荷（`PutPayload` / `PutReceipt`）

`mode=put` 的 `put_payload` 明文是以下 JSON，密封对象不是本次请求回话公钥，而是租户级写入入口公钥 `intake_pub`：

```json
{
  "v": 2,
  "kind": "put",
  "item": "android-google-services",
  "aliases": ["google-services.json"],
  "category": "key",
  "field": "note",
  "value": "...",
  "created_at": 1700000000,
  "filename": "google-services.json",
  "content_type": "application/json",
  "on_conflict": "fail | skip | overwrite",
  "origin": "agent-put",
  "seal_public_key": "一次性回执 X25519 公钥，rawURL base64，必须与外层请求同名字段一致"
}
```

版本：`v2` 起 `seal_public_key` 绑定进密封载荷，批准端（桌面与 Android）要求其非空且与外层请求 `seal_public_key` 完全一致，否则拒绝且不写库；`v1` 载荷被批准端明确拒绝（旧 CLI 会收到笼统的拒绝结果，不会静默入库）。

校验要点：`value` 必填且不能是纯空白、合法 UTF-8、无 NUL、≤128KiB；`created_at` 是必填 Unix 秒，批准端解封后必须额外拒绝偏离本机时间超过 ±300 秒的 payload；`category` 仅 `login|totp|api|token|db|key`（对齐 vaultwrite 的六类），`field` 仅 `password|note`；`on_conflict` 仅 `fail|skip|overwrite`；`aliases` 至多 8 条且用 Unicode `EqualFold` 语义与主名/彼此去重；写入已有条目时非空列表是完整替换列表，字段省略或为空表示保留原 aliases（首版不提供清空全部 aliases 的 put 语义）；`filename` 若出现必须是不含路径分隔符的普通 basename；键名大小写严格、未知字段一律拒绝。明文只在 CLI 与已解锁批准端内存中出现，绝不进命令行参数、日志、Broker 或推送。

`intake_pub` 由批准端从 `vault_key` 与 `vault_id` 确定性派生：

```
intake_priv = HKDF-SHA256(ikm = vault_key,
                          salt = "easy-unlocker/v1/intake-x25519/",
                          info = vault_id)[32]
intake_pub  = X25519(intake_priv, basepoint)
```

`put` 信封的 HKDF info/AAD 绑定串是 `easy-unlocker/v1/put/<request_key>`，而不是服务器分配的 request_id；这让 CLI 可以一次提交请求，同时防止 Broker 把同一密文绑到另一笔 `request_key` 重放。批准端必须用 PendingView 里的 `request_key` 作为同一绑定串解封，并且必须拒绝 `put_payload.item` 与外层 `request.item` 不一致的请求（防 Broker/审批页显示名混淆）。这只是绑定，不是完整防重放：批准端还必须执行 `created_at` ±300 秒 freshness 检查，Broker 也按 `(tenant, request_key)` 在终态后 15 分钟拒绝再次创建相同 put pending（换一台同租户设备重放同样 409）。

`intake_pub` 的分发遵循 TOFU/pin：配对码兑换、扫码配对 grant 与 join grant 能带则带；老机器首次 GET 后本地保存。之后若 Broker 返回不同公钥，客户端必须 fail-closed，绝不能自动换 pin。easyGet 把 pin 放在配置目录的 `intake.json`，按 `(broker, device_token)` 派生的 scope 隔离，并在每次 put 时用 stderr 显示 6 位指纹供核对。注意配对 grant 只是分发便利——现有协议里 Broker 是 grant 的生成者，因此它不能单独充当抗主动恶意 Broker 的信任根；首次 pin 的高保证路径仍是在批准端核对 6 位指纹。指纹算法：SHA-256(`easy-unlocker/v1/intake-fingerprint/` || raw_public_key)，取前 32 bit 大端整数 mod 1,000,000，按 `000 000` 两组显示；测试向量公钥 `asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4` 的指纹是 `077 405`。

`mode=put` 批准后返回的是密封给请求 `seal_public_key` 的 `PutReceipt`（不含任何凭据值）：

```json
{
  "v": 1,
  "kind": "put_receipt",
  "item": "android-google-services",
  "field": "note",
  "action": "added | updated | skipped",
  "vault_rev": 7
}
```

`lease_id` 与 `lease_ttl` 不属于合法 put receipt；出现任一字段都必须拒绝。`action` 必须服从密封 payload 里的 `on_conflict`：`fail` 只允许 `added`，`skip` 只允许 `added|skipped`，`overwrite` 只允许 `added|updated`；请求方必须拒绝违反该矩阵或条目/字段不匹配的回执。批准端提交该 receipt 的 approve decision 必须带 `decision_kind="put_receipt"`；没有该能力标记的旧批准端会被 Broker 以 400 拒绝，避免把读取密文误当 put 回执。`mode=put` 一律不得携带 `lease_ttl`/`lease_mode`，Broker 也不得在 put 决定里接受 `lease_grants`：存入本身绝不顺带签发租约，后续读取如需租约必须走正常读取审批与指纹确认。

批准端自动写入必须使用 `internal/vaultwrite.Commit`（带 `expected_rev` 的事务式新增/更新路径）；离线同步用的 `vaultwrite.Merge` 会为解决冲突而重命名/抢占条目，严禁作为 agent 自动写入路径。

#### 幂等续等（request_key）

长轮询可能被代理 CONNECT 超时、断网、Wi-Fi 切换掐断。客户端给请求一个随机 `request_key` 后：

- Broker 按 (request_key, tenant, device_id) 索引 pending；同租户、同发起设备、同 mode/item 带同 key 重发 → **续等原请求**（`request_reattached`），不重推 FCM，手机上不出现第二条。跨设备同 key 互不命中；同设备同 key 但 mode/item 不同返回 `409 conflict`，不能串请求
- 客户端连接断开 → pending 标 `detached` 进 **15s 重连宽限期**（`request_detached`）；宽限期内未续才真取消（`request_cancelled`），手机待批准随之消失
- `mode=put` 进入终态（批准/拒绝/失败/过期/取消）后，Broker 额外保留 `(tenant, request_key)` 15 分钟；窗口内同 key 再创建直接 `409 conflict`，即使换成同租户另一台 requester 设备也不能把已消费密文重放成新 pending。活跃 pending 的幂等续等仍按 `(tenant, device_id, request_key)` 隔离。合法客户端每次 put 都必须新生成随机 key
- 老客户端（无 request_key）行为不变：断开即取消。新客户端打老 Broker：重发会开新单重推——兼容但不优雅
- CLI 行为：`Client.Request` 自动生成 key 并在传输错误时 1.5s 间隔重发直到 TTL；`--no-proxy`/`EASYGET_NO_PROXY` 可绕开环境代理直连

### `Response`（长轮询返回）

```json
{ "status": "approved | denied | expired | failed",
  "mode": "write|sign|put",
  "payload": "v2.<b64 密文>",
  "request_id": "…",
  "message": "失败原因（可选）",
  "leases": [{ "id": "32hex", "item": "openai", "field": "password", "broker_share": "b64url-32B", "expires_at": "RFC3339" }] }
```

HTTP 码：approved→200，denied→403，expired→408，failed→503。`leases` 仅在本次批准签发了可吊销租约时出现一次，其中 `broker_share` 为 256-bit 随机片（按 `(tenant, device_id, item, requested_field)` 覆盖同键旧租约）。

### `PendingView`（GET /v1/device/pending 元素）

Request 全字段（含 `lease_mode`、`put_payload`；`request_key` 仅在 mode=put 时随 pending 暴露，因为它是解封绑定 nonce）+ `request_id`、`received_at`、`expires_at`、`state`（waiting/deciding/…）、`device_id`/`device_name`（发起方设备）。`put_payload` 在这里是给批准端解封的 opaque 密文；**响应 payload 与 broker_share 不在其中**——批准时才产出。

### 决策签名

`sig = HMAC-SHA256(decisionKey, "easy-unlocker/v1/decision/" + request_id + "/" + decision)`。approve/deny 各一枚，单次使用，claim 后该请求进 `deciding` 状态不再接受第二次。FCM 推送载荷携带两枚 sig——通知里的直达批准路径走的就是它。

## 5. 密封载荷（应用层加密）

### `v2.` boxpayload（现役）

```
key   = HKDF-SHA256( X25519(eph_priv, seal_pub), info = request_id )
ct    = AES-256-GCM(key, nonce12, plaintext, aad = request_id)
wire  = "v2." + b64url( eph_pub[32] | nonce[12] | ct )
```

批准端（手机或桌面）用请求里的 `seal_public_key` 封；只有持有对应一次性私钥的 CLI 进程能开。读取/签名响应的 request_id 进 HKDF 和 AAD 双重绑定，换 request 重放失败。`mode=put` 方向相反：CLI 用租户 `intake_pub` 封写入载荷，绑定串为 `easy-unlocker/v1/put/<request_key>`；批准端回执才恢复使用 `seal_public_key` + request_id 的常规方向。

### `v1.` securepayload（兼容路径）

`key = HKDF(pairing_token, request_id)` → AES-GCM。老 CLI 不传 `seal_public_key` 时走这条——此时**服务端 mock store 或手机本地都可能产出**（视部署形态），信任面比 v2 宽。新请求一律 v2。

## 6. sign 模式（SSH 证书）

`mode=sign` 时批准端把选中条目当 **OpenSSH CA 私钥**用：

1. CLI 生成 ed25519 一次性身份 + `seal_public_key`，请求带 `public_key`/`ssh_user`/`cert_ttl`
2. 批准页展示：登录用户、证书有效期、公钥指纹、选哪条 CA
3. 批准后批准端本地签出 OpenSSH user cert（principals=[ssh_user]，5 个 `permit-*` 扩展，生效时间回拨 120s 抗时钟偏差），证书本体走 boxpayload 密封回去；桌面端批准前须当场重新输入库密码复验
4. **CA 私钥永不离开批准端**；Broker 和 CLI 只见证书

## 7. 推送与轮询

- approver 注册 `push-token` 后，新请求触发 FCM：`{request_id, approve_sig, deny_sig}`，**只发同租户设备**；`#bundle` 与 `mode=put` 请求不携带 `approve_sig`（禁用通知栏直批）
- 推送式接入触发 FCM：`{kind: "join", join_request_id, gateway}`（不向 FCM 传设备名或来源 IP），无通知栏直批签名，用户点进 App 核对 6 位 SAS 校验码（`SHA-256("eu-join/v2" | session | pub | broker_nonce)` 前 6 位十进制）后生物识别批准；同一链接下出现相同校验码或相同设备名的多条申请时，手机端显示警告提示
- 落盘审计触发 FCM（方案 N2）：**data-only 高优推送**（`android.priority = "HIGH"`，不带 `notification` 块），`data` 仅含 `{kind: "disk_write", event_id, gateway}`，**零敏感路径/条目名/设备名经过 Google FCM**，由手机端凭 `GET /v1/device/disk-write-events/{id}` 拉取详情；每租户 10 次/分推送限流（超限事件仍入库）；落盘批准后 30 秒内若 CLI 未回报，Broker 闹钟自动生成 `status="unconfirmed"` 兜底事件并推送
- 保险库新增写入审计同样触发 **data-only 高优推送**，`data` 仅含 `{kind: "vault_write", event_id, gateway}`；详情只能由 approver 凭 `GET /v1/device/vault-write-events/{id}` 拉取。每租户直推上限 10 次/分：超限事件仍完整入库，并随已收到的告警入口/详情列表合并呈现，不用 HIGH 优 FCM 逐条轰炸；审计事件按 7 天/每租户 200 条保留
- 无 FCM 时 App 前台 3s 轮询 `GET /v1/device/pending` 与 `GET /v1/device/join-requests` 兜底

## 8. Broker 视野（威胁模型）

**看得到**：item 名、批量请求的 `items`（env 名、条目名、栏名提示）、`lease_ttl`/`lease_mode`、租约元数据（条目/栏位/设备/过期时间/使用次数）与 256-bit `broker_share`、落盘审计记录（设备名/条目名/落盘路径/env_key/时间）、保险库新增写入审计记录（写入/请求设备、条目名、栏位、vault item id/rev、时间）、purpose、target 路径、`put_payload` 密文与其长度、requester 字符串、mode、设备名/id、推送接入申请的设备名/来源 IP/临时公钥、租户 UUID、时间戳、推送 token、vault 密文 blob 的存在/大小/更新时间（内容不可读，恢复码与解锁密码永不出端）。
**看不到**：任何条目值、批量密封包里的明文值、`put_payload` 解封后的写入明文、请求端本地租约密文与 `local_share`（Broker 仅有 `broker_share` 在信息论上无法解开任何明文）、CA 私钥、证书明文（v2 密封后）、推送接入的 `join_id` 明文（仅存 SHA-256 哈希）与密封后的设备令牌、vault 内容。
**能作恶**：拖延/丢弃请求、发假推送（但没有有效 sig 就批不了东西；伪 approver 也只能批到假 pending）。机密性不依赖 broker 诚实。

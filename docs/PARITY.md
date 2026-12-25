# 双端需求树（Android / iOS / Broker / CLI）

> 功能增删改时必须同步本表——这是双端对齐的唯一事实源。iOS 已合并 main（`6c81e18`）。
>
> 图例：✅ 已实现 / 🚧 半成品（stub 或部分）/ ❌ 未实现 / ➖ 不适用

## 协议面（Broker）

| 能力 | Go broker | CF worker | 备注 |
|---|---|---|---|
| env 请求 → 批准 → 密封交付（boxpayload） | ✅ | ✅ | |
| list 模式（#items 手选） | ✅ | ✅ | |
| 批量请求与租约字段（`#bundle`、`items`、`lease_ttl`） | ✅ | ✅ | 禁用通知栏 `sig` 直批；两端校验与 `PendingView` 一致 |
| 第三期：2-of-2 可吊销 30 天租约（`lease_mode=revocable`、`lease_grants`、`/v1/leases/*`、设备撤销级联、60/分限流） | ✅ | ✅ | `MaxLeaseTTLSeconds=28800` 保留给老内存租约，`MaxRevocableLeaseTTLSeconds=2592000` 仅用于可吊销租约；`GET /v1/leases` 永不返回 `broker_share`；Go broker 与 CF worker 已对齐 |
| 第三期：落盘禁租约硬校验与落盘审计推送（`dw_ticket`、`/v1/audit/disk-write`、`/v1/device/disk-write-events*`、30s 未回报兜底、data-only FCM `kind=disk_write`） | ✅ | ✅ | D1=方案 I（落盘禁租约+每次指纹+审计推送），D2=方案 N2（data-only 高优 FCM，零敏感路径过 Google）；Go broker 与 CF worker 已对齐 |
| 保险库新增写入审计推送（`/v1/audit/vault-write`、`/v1/device/vault-write-events*`、data-only FCM `kind=vault_write`） | ✅ | ✅ | 仅 Broker 传输/存储与推送通道；批准端写入后上报 `added` 元数据，无值/文件名/内容；严格 JSON/UTF-8 上限/`vault_rev` 整数词形一致；按 `request_id` 幂等且冲突 409，事件 7 天/200 条、幂等索引 7 天/1000 条；30 次/设备/分上报限流、10 次/租户/分推送上限；桌面/Android 写入侧接入待后续 PR |
| 推送式接入（`join-link`、`pair/join`、`join-requests`、429 限流、FCM `kind=join`） | ✅ | ✅ | `join_id` 仅存 SHA-256 哈希；批准绑定 `pub`；grant 读一次即焚 |
| sign 模式（`public_key`/`ssh_user`/`cert_ttl`） | ✅ | ✅ | 手机端签 OpenSSH 证书 |
| 请求方指定放哪栏（`field`：`password`/`note`） | ✅ | ✅ | 请求方只给建议，批准页仍可切栏；空 = 批准端自己定（有密码放密码，没密码放备注） |
| 设备角色（approver/requester） | ✅ | ✅ | |
| 配对码（pair-code → claim） | ✅ | ✅ | 绑租户+角色；claim 响应回 `role` |
| vault 密文同步 `GET/POST /v1/vault` | ✅ | ✅ | 租户内 opaque blob，≤2MiB；Go 版落 `data/vaults.json`，worker 落 DO storage |
| vault `rev` 乐观锁（`expected_rev` → 409）与 `since_rev` 增量检查（→ 304） | ✅ | ✅ | 不带参数的老客户端照旧整份覆盖；老库读出按 `rev=1`；见 PROTOCOL.md「vault 版本号」 |
| `mode=put` 请求线格式与大小上限（`put_payload` ≤192KiB、put 请求体 ≤256KiB、普通请求 ≤64KiB） | ✅ | ✅ | 共享 `internal/protocol/testdata/put_parity.json`；put 强制 ephemeral、`request_key` 绑定与 receipt `seal_public_key`；外层 item/request_key 的空白、控制/格式字符与长度规则一致 |
| vault 写入入口公钥 `GET/PUT/POST /v1/vault/intake-key` 与配对 grant 分发 | ✅ | ✅ | 同租户 requester 可 GET；仅 approver 可替换；strict JSON + limit+1，异键覆盖必须 `replace:true` 否则 409，登记/替换写审计；Go 落 `<vaultFile>.intake-keys.json`，worker 落 DO storage；pair offer 与 join grant 在已注册时携带 `intake_pub` |
| `mode=put` pending 转发、密封 receipt、禁通知栏 approve sig、禁止 put 租约请求与 `lease_grants` | ✅ | ✅ | Broker 不解密，无法区分新增/覆盖，因此 approve 必须进批准端并显式携带 `decision_kind="put_receipt"`；显式空串/null/非字符串双端 400，不懂 put 的旧批准端 fail-closed；deny sig 仍可用；嵌套 `lease_grants` 键名双端严格一致；存入绝不顺带签租约 |
| `mode=put` `request_key` 跨设备隔离与终态防重放 | ✅ | ✅ | 活跃 pending 幂等键按 `(tenant, device_id, request_key)`；跨设备同 key 互不可见，同设备换 mode/item 409；put 终态防重放按 `(tenant, request_key)` 保留 15 分钟，跨设备重放也 409，`PutPayload.created_at` 由批准端再做 ±300 秒 freshness 检查 |
| QR 配对 `POST+GET /v1/pair/offer` | ✅ | ✅ | 密封 grant（X25519+HKDF+AES-GCM，session 作 AAD），5min TTL 取一次即焚；worker 侧走 WebCrypto |
| 设备列表/撤销/续期 | ✅ | ✅ | 租户内；时间字段两端都是 RFC3339（worker 早先透传 epoch 毫秒，已对齐） |
| 设备改名 `POST /v1/device/rename` | ✅ | ✅ | 租户内，approver |
| `GET /v1/version`（release tag 上报） | ✅ | ✅ | worker 报 wrangler vars 的 `CLI_VERSION`，发版后需同步 |
| **多租户（vault_id）** | ✅ | ✅ | 同租户 approver 独占；老记录归 default |
| FCM 推送 | ✅ | ✅ | 按租户过滤 |
| 审计带 tenant | ✅ | ✅ | |

## App 功能面

| 能力 | Android | iOS | 备注 |
|---|---|---|---|
| 建库/解锁（指纹+密码+恢复码） | ✅ | ✅ | 恢复码仅建库时展示一次供手动抄写/导出并勾选确认，不再自动写外部 Documents 或明文文件；新建库（及恢复码无密码解锁、Android `.eu1` 导入）确认恢复码后默认串联「生物识别封存 + 设置解锁密码」（可显式点「稍后设置密码」跳过并提示在设置补设）；密码/恢复码/导入解锁缺少生物识别封存时自动弹出生物识别授权并立即封存，失败或取消绝不静默吞错且提供清晰提示与一键「立即启用」入口；锁屏页按真实可用状态动态呈现主入口（生物识别 → 密码 → 恢复码），未启用封存时不误导展示生物识别主按钮；升级启动检测到旧明文文件只停用自动读取并置顶提醒，经用户查看/导出并显式确认后才清零删除；查看/清理旧明文恢复码在已解锁后也必须验身（有解锁密码先验旧密码或强指纹，没密码先过系统锁屏，均用仓库颁发的一次性凭证、锁库即作废）；所有查看入口（旧密码、强指纹、系统锁屏、没密码没锁屏直接放行）统一在后台逐文件核对旧恢复码能否用当前库文件自己的盐和参数解开当前库（钥匙与明文清零、只读），只显示能解开当前库的那条，解不开则不显示、不许删并提示「这份旧恢复码属于以前的库，不属于当前的库」；核对期间横幅显示「正在核对…」并防重复点击；external 与 internal 两份逐一核对，删除只删核对通过的文件，不属于当前库的文件保留并提示「有旧恢复码文件不属于当前的库，未删除，请核对后手动处理」；系统锁屏状态按三态判断，先看 KeyguardManager.isDeviceSecure：明确 false 算没设锁屏（无视 canAuthenticate 的 1/12 等错误码）才维持带说明的直接放行，true 时需 canAuthenticate 成功才 AVAILABLE，取不到服务/报错/不明一律 UNKNOWN 不放行并提示稍后再试；锁着时维持原解锁/本机认证路径；写解锁密码成功只关闭发起请求的同一弹层并如实读仓库 hasPassword，不关用户新开的弹层；iOS 敏感目录排除 iCloud 备份、生物识别按硬件自适应 |
| 条目 CRUD/搜索 | ✅ | ✅ | |
| 批准闭环（env/list/sign 三模式） | ✅ | ✅ | 请求卡均含还原命令块（commandLine）；落盘请求（delivery 非 ephemeral）醒目标注「会写到磁盘」和目标路径，强制每次生物识别确认，禁止租约/密码兜底/批量绕过 |
| 批量审批（`#bundle` 逐项勾选/选条目/切栏 + 租约缩短） | ✅ | ❌ | iOS 显示「批量请求请在 Android 上批准」护栏，仅允许拒绝 |
| 第三期：30 天可吊销租约审批/管理与落盘推送告警（`disk_write_v1`） | ❌ | ❌ | Android 待 PR 3C 实现；iOS 暂未排期，老版 iOS 忽略未知字段保持单次审批兼容 |
| 推送式接入（加入链接管理 + 6 位 SAS 审批卡） | ✅ | ❌ | 禁止通知栏直批，App 内核对 SAS 后生物识别批准；iOS 不轮询 `join-requests` |
| 请求方指定的栏作为默认（`field`） | ✅ | ✅ | 请求方用 `--field password|note` 点名；批准页仍可切栏。值在备注里的条目不必每次手切 |
| 自动上锁时间可选（立即/1/5/15 分钟/直到关闭 App，默认直到关闭 App；不做手机锁屏即锁）+ 手动锁上 | ✅ | ❌ | 从最后一个界面退到后台开始计时（单调时钟，深睡用闹钟兜底，库锁着不挂闹钟；转屏也起表但多给 5 秒，转到一半断掉照样到点锁）；解锁态只在进程内存，划掉/被杀/重启必重新解锁；弹层持锁、选文件、转屏的宽限不叠加，合计最多 2 分钟；锁库统一清条目、表单、弹层、配对码、敏感剪贴板，每步互不牵连，飞行中的请求回来也不会带出锁屏或写回已清内容；远端 401 解绑（任一网关，只认 Broker 的 JSON `unauthorized`，门户页 HTML 401 不算）或换密钥立即锁一次并提示；落盘、签出任何租约（含老式最长 8 小时不可吊销租约）、覆盖已有条目每次强生物识别；放宽自动上锁（含改回「直到关闭 App」）也必须先过一道验证：有可用指纹时只认强生物识别，这台手机没有可用指纹时改用保险库解锁密码（走解锁页同一条校验；验证途中取消、锁库或换目标档位不生效），收紧不用，升级后第一次读到的默认值不算放宽、不弹验证；设置页更换/清除已有解锁密码前必须验证旧密码或强指纹（恢复码不能绕过旧密码；无可用强指纹时只认旧密码），无密码首次设置前需强指纹、系统锁屏或恢复码（建库/导入/恢复码解锁引导流程不挡），验证与写入在仓储层连着完成、中途锁库作废；写密码包先锁外算好新包（Argon2id + AES-GCM），回锁内核对取消/当前钥匙/解锁代次/password.wrap 未被并发改过后，再写同目录临时文件、fsync、原子改名替换（失败清理临时文件、旧包原样保留），不改 `password.wrap` v1 格式与同步协议。iOS 未排期 |
| 批准页就地新建条目 | ✅ | ✅ | 选择面板首行「新建条目…」+ 空库直开；名称预填请求 item；保存按 requestId 自动选中，仍需手动批准；弹层开着持库锁防切后台打断 |
| sign 批准页（登录用户/有效期/公钥指纹/选 CA） | ✅ | ✅ | |
| 编辑页一键生成 CA 私钥填备注 | ✅ | ✅ | |
| 详情页识别私钥→展示 CA 公钥 | ✅ | ✅ | |
| 多网关（配对/切换/改名/移除） | ✅ | ✅ | 网关改名为本地标签 |
| 设备列表跟随当前网关 | ✅ | ❌ | Android 设备按网关存（`devicesByPairing`），切网关即时反映，设置页不再留旧网关的条数 |
| 设备页跨网关视图（按网关分组 + 任一台撤销） | ✅ | ❌ | Android 一台一组列全部已配网关的设备 |
| 前台多网关待批准（轮询所有已配网关 + 角标） | ✅ | ❌ | Android 非当前网关 10s 一轮，网关行与待批准页给「切过去」入口 |
| 网关配对携带 vault_id | ✅ | ✅ | |
| 库初始化生成 vault_id + 导出/导入沿用 | ✅ | ✅ | 老库解锁时补写并落盘 |
| 设备管理：列表（只读） | ✅ | ✅ | |
| 配对码角色选择（requester / 桌面批准端） | ✅ | ❌ | Android 设备页两个按钮；`approver` 码不触发换机独占 |
| 扫码配对桌面（CameraX + ML Kit） | ✅ | ❌ | 设备页「扫码配对桌面」→ 校验 kind/broker → `POST /v1/pair/offer` |
| vault 密文上传同步 | ✅ | ❌ | 开库/保存/导入后自动推 `POST /v1/vault`；尚未带 `expected_rev`、也不拉取合并，仍是整份覆盖（见下方已知问题 4） |
| 设备管理：配对码/撤销/续期 | ✅ | ✅ | |
| 设备管理：改名 | ✅ | ✅ | /v1/device/rename |
| 推送：FCM / APNs | ✅ | ❌ | iOS APNs 未接入：个人团队无 Push capability，轮询兜底；待付费账号验真 |
| 密码批准兜底（无指纹时） | ✅ | ✅ | 仅限不落盘且不签租约（选「仅这次」）的请求；落盘或签租约强制走生物识别确认（iOS 目前不签租约） |
| 批准记录（筛选 + 详情页） | ✅ | ✅ | 详情页字段 via/field/took_ms/command_line 两端一致；iOS via 细分 faceid/touchid/opticid |
| 导出密文备份 / 导入（含 Bitwarden） | ✅ | 🚧 | Android 导出（保存到文件/分享）+ .eu1 整库导入 + Bitwarden 导入全通；iOS 有导出和 Bitwarden 导入，缺 .eu1 导入 |
| 库文件安全写入与导入/新建崩溃恢复 | ✅ | ➖ | Android `vault.eu1` 改为同目录临时文件 + fsync + 内容校验 + 原子改名，改名前失败清理临时文件且旧库原样；`save()` 写前必须用当前钥匙实际解开盘上库、缺文件或钥匙不匹配不写不换盐；`create()`/`save()`/`importBytes()` 共用同目录两阶段事务标记（pending/committed），只清哈希仍等于旧包的 `password.wrap`/`vault.wrap` 且确认删掉，旧包删不掉保留标记下次启动/保存前重试；保存前标记收尾不成功直接报错不写库；导出前校验结构并用当前钥匙实解（空/坏/截断不导出不上传，同步归 Failed 不归 Rejected），导出先校验成功再打开目标文件；损坏/空库解锁提示「密码库文件损坏」并停在解锁页，改名提交后收尾出错锁库并提示用新库恢复码重新解锁；老库格式和同步协议不变。iOS 未做 |
| FLAG_SECURE 截屏保护 | ✅ | ➖ | iOS 原生截屏行为不同 |

## CLI

| 能力 | 状态 |
|---|---|
| env / list / sign 请求 | ✅ |
| `easyGet mcp` 本地 stdio MCP 服务 | ✅ | stdio stdout 只承载 newline-delimited JSON-RPC，诊断走 stderr；六个工具的响应都不含明文：`credentials_list`（条目名/别名、缓存新旧、本机活跃租约元数据）、`credentials_request`（租约优先、缺失走一次批量审批，返回 5 分钟一次性不透明句柄，租约句柄不留明文、执行时在线换片）、`credentials_exec`（argv 直跑禁 shell 与吐值命令，子进程只给最小白名单环境加注入项，环境变量/私有临时目录挂载，输出对注入秘密及其 base64/hex/URL/JSON 转义与倒序变体脱敏；威胁模型：批准 exec 等同批准该命令访问凭据，命令名单与脱敏只减少意外泄露、无沙箱）、`credentials_write_file`（落盘走 delivery=file 每次手机批 + 落盘审计如实回报）、`credentials_put`（仅工作区内文件或 `EU_MCP_` 前缀 env 来源、无 value 参数、MCP 永不删来源）、`credentials_fill`（回环桥填充白名单结果） |
| `--write-env-key <KEY>`（`.env` 单键原子更新） | ✅ | 配合 `--write-to <path>` 使用，保留原文件其它行与注释，临时文件 + 原子替换（Windows 用 `MoveFileEx`），私有权限/ACL；`delivery=file` 每次必经手机确认且禁用 `--lease` |
| `--field password\|note`（点名放哪栏） | ✅ | 请求方的建议，批准端可改；空 = 批准端按「有密码放密码、没密码放备注」自己定 |
| `--ssh-user`/`--cert-ttl`/`--identity` | ✅ |
| `pair --code`（绑租户） | ✅ | 设备名默认 `user@host`（可用 `--name` 覆盖），手机设备页显示的就是它；grant 携带 `intake_pub` 时同步写入本机 pin |
| 显式传租户 | ➖ 设计上不需要（token 反查） |
| `version` 子命令 + ping 报新版本 | ✅ | 版本经 release.sh `-X main.version=$TAG` 注入；`env/ssh/list` 成功后一天一次静默检查（`~/.config/easy-unlocker/.version-check`） |
| Windows 原生配置 / 文件 / `--exec` | ✅ | NTFS 私有 ACL，保护失败则停止写入；cmd 语法，临时载体与 `--mount-as` 只进 KnownFolder 推导的系统每用户临时根（不读 TMP/TEMP），子进程树由 Job Object 回收并在退出后删除；支持 PowerShell/.NET 文件读取。`version` / `--version` 不依赖配置 |
| 项目清单批量运行（`.easyget` + `easyGet run`） | ✅ | 向上查找 `.easyget`，合并一次 `#bundle` 请求，直接 `exec` 注入多环境变量（不经 shell）；条目可声明本地 `mount=<filename>`，在 OS 控制的私有临时根还原真实文件名、环境变量改为该路径（Linux 优先校验过的 `/run/user/<uid>`，macOS `confstr`，Windows KnownFolder；均忽略 TMPDIR/TMP/TEMP）；Unix 进程组/Windows Job Object 清理子进程树，退出后尽力零化并删目录，下次挂载清扫 dead-PID 孤儿目录（mount 是 requester-local metadata，不进 wire） |
| 本机内存租约（`agent` / `lease ls\|revoke` / `--lease` / 配置 `lease`） | ✅ | Unix 走私有目录 AF_UNIX（Linux `SO_PEERCRED` / macOS `LOCAL_PEERCRED` 同 uid）；Windows 经 `SIO_AF_UNIX_GETPEERPID` 校验对端进程 Token SID；租约读写失败明确报错并回退正常审批；默认仅这次，配置 `lease = 2h` 才启用；只存内存不落盘 |
| 推送式接入（`easyGet join`、`install.sh --join`、`install.ps1 -Join`） | ✅ | 本地计算 6 位 SAS，轮询密封 grant 后无损写入配置；grant 携带 `intake_pub` 时同步写入本机 pin |
| `.env` 批量导入（`easyGet import-env <file>`） | ✅ | 仅限负责人主力机：需 approver 令牌（`EASY_UNLOCKER_APPROVER_TOKEN`）和库的解锁密码。源文件只读打开、导入后原样保留；`internal/dotenv` 严格解析（引号、注释、`export`、BOM、CRLF，拒绝非法键名/控制符/超过 1MiB）；本地解密合并后重新加密，带 `expected_rev` 上传，409 只提示不覆盖；`--dry-run` 只打印去向账本（键名、6 类分组建议 login/totp/api/token/db/key，对齐 v2 设计稿分类色、新增/更新/未变/跳过），任何输出都不含值；冲突策略 `--on-conflict skip\|overwrite\|fail`，`.env` 内重复键不分大小写；overwrite 只改带 `origin:"dotenv"` 的单栏条目，不经别名、不碰手工条目，单行与多行互换时清空另一栏；写入条目带单调 `updated_at` 并清掉对应 `deleted` 墓碑；FIFO 等非普通文件直接拒绝不阻塞 |
| `easyGet put`（agent 自助写入保险库） | ✅ | 只能从 `--from-file`/`--stdin`/`--from-env` 读值，刻意无 `--value`；本机 pin/校验 intake 公钥并显示 6 位指纹，`intake.json` 私有权限/非软链/目录锁保护，`--expect-intake-fingerprint` 可在首次 pin 和发送密文前强制核对；put payload 端到端密封、receipt 只含元数据；默认 `--on-conflict fail`，`skip` 不删源文件，`overwrite` 留给批准端手机生物识别；`--delete-source` 仅在 confirmed added/updated 后保持原句柄、校验文件身份/未变字节/非硬链接并在同一句柄零化+fsync 后删除（CoW/SSD 上为尽力删除），清理失败退出 2；put 永不签租约，后续读取走正常审批；成功后无损更新本地 items 名缓存，任何 stdout/stderr 不含值；本行只表示 CLI 客户端完成，批准端自动写入仍待 Desktop/Android PR |
| `easyGet capture`（浏览器取回写入） | 🚧 | 首个切片支持 selector：agent 先把 agent-owned Ego Lite 页面导航到精确 origin，命令校验页面归属/唯一可见元素/导航守卫，经一次性 127.0.0.1 nonce 桥把值直接送入端到端加密 put；明文不进 argv/stdout/stderr/日志/模型上下文，stdout 只有 status/item/mode/filename/bytes/field/action/vault_rev 或白名单错误码；支持 `--filename`/`--content-type`/`--field`/`--category`/`--aliases`/`--on-conflict`/intake 指纹核对，成功后更新本地 items 名缓存；download 流捕获与 MCP `credentials_capture` 留后续小切片 |

## Desktop（Wails，Windows/macOS）

| 能力 | 状态 | 备注 |
|---|---|---|
| 配对码配对（requester / approver 皆可） | ✅ | 填 broker + 手机上的一次性码；仅 requester 角色同步写入 easyGet 配置，approver 令牌绝不写入 CLI 配置（升级后首次启动自动清理旧残留并弹窗提示） |
| QR 配对（生成码 + 轮询 offer） | ✅ | 一次性 X25519 密钥对；密封 grant 解出令牌，轮询 2s，5min TTL；手动输码仍兜底 |
| 发起 write 请求（GUI 当 requester） | ✅ | 批准结果进剪贴板，不落盘 |
| 待批准轮询 + 批准/拒绝（approver） | ✅ | 3s 轮询；`ephemeral` 与 `#items` 请求解锁态即可批准；落盘请求（`delivery != "ephemeral"`）、SSH 签名、会签出租约的批准每次必须当场重新输入库密码复验（无密码包裹的库在桌面端 fail-closed 回手机端），对齐手机端每次强确认；含落盘标记的批量请求仍拒绝批准；批准卡展示 `delivery`/`target`/`lease_ttl`/`items`；单条与批量租约均封装为 `BundlePayload`，可吊销租约逐项签发；明文库读取全在锁内防锁屏竞态 |
| vault 密文同步下载 + 本地解锁 | ✅ | 密码 wrap 先试，恢复码兜底；明文只活内存；`desktop.json` 与 `vault-cache.json` 写入时和启动时均调用 `HardenPrivateFile` 设私有 ACL |
| 条目浏览 + 复制 | ✅ | 只列名字/形状；值只在复制时过内存 |
| 设备列表/撤销/改名（approver） | ✅ | |
| 解除本机配对（登出） | ✅ | 撤销自己 + 清本地配置/vault 缓存 |
| 单机离线模式 | ✅ | 不配 broker 就只本地——库密文可手动放 `vault-cache.json` |
| Windows 安装/开始菜单/App Paths/自启动 | ✅ | `scripts/install-desktop.ps1`（可 `-Uninstall`）；单实例锁（二次启动唤起既有窗口）；PerMonitorV2 DPI manifest（`desktop/rsrc_windows_*.syso`） |
| sign 模式批准 | ✅ | 桌面 Go 端在本地签发 OpenSSH 用户证书（选中条目的备注/密码栏是 CA 私钥，证书与手机端 `SshCert.signUser` 同形状，CA 私钥不离开本机内存）；签名批准须当场重输库密码复验 |
| `#bundle` 批量请求护栏 | ✅ | 桌面可批准 `ephemeral` 批量请求（逐项按请求栏位封包；带租约时须重输库密码，含落盘标记的批量仍拒绝）；iOS 仍显示「批量请求请在 Android 上批准」护栏 |
| 推送式接入审批（`join-requests`） | ❌ | 仅 Android 支持；桌面不轮询 `join-requests` |

## 已知问题 TODO（双端通用）

1. ~~可重连长轮询~~ ✅ **已实现**（`feat/reconnectable-request`）：`request_key` 幂等键 + detached 15s 宽限期 + CLI 自动重连；`--no-proxy`/`EASYGET_NO_PROXY` 直连开关
2. ~~前台多网关不可见~~ ✅ **Android 已实现**（`fix/gateway-device-ux`）：watch 循环每 10s 顺带轮询其它已配网关的 pending 数，网关行显示「N 条待批准」、待批准页给提示卡，点「切过去」会切网关并把请求直接展开。**没有加 `FirebaseMessagingService`**——前台发现由轮询覆盖，后台仍靠系统通知栏 + 点击切网关；iOS 未做，见下方缺口
3. **一台机器在多个网关上的残留记录**：CLI 只能存一个网关（`~/.config/easy-unlocker/config` 单 broker），换网关后旧网关仍留着这台机器的设备记录；requester 无权列/撤设备，所以 CLI 自己清不掉。当前靠 App 设备页跨网关撤销（Android 已支持）或 180 天自然过期
4. **手机端还是整份覆盖**：`easyGet import-env` 上传后，Android 下次保存仍不带 `expected_rev` 地整份覆盖，会冲掉电脑端导入的条目。Android 目前也不从 Broker 拉库，所以导入的条目暂时只有桌面端（它会拉取）看得到。要等 Android 改为「拉取 → 按条目合并 → 带 `expected_rev` 上传」后，手机才能收到导入结果、双向同步才不丢条目

## 当前 iOS 对齐缺口

1. **APNs 推送未接入**：个人免费团队不支持 Push capability，开发包摘 `aps-environment`；代码路径（pushToken 上报 + 1s/3s 轮询兜底）在但通道未验真，待付费开发者账号。
2. 设备列表不跟随当前网关（`switchPairing` 不清 `devices`）、无跨网关设备视图、只轮询当前网关的待批准——三项 Android 已做，iOS 未做。
3. 编辑/删除条目、sign 证书 UI 流程、恢复码抄写的 UITest 用例未覆盖（crypto 层已对拍验证）。
4. `#bundle` 批量审批卡片、本机租约缩短选择器与推送式接入（加入链接 / `join-requests` 审批）尚未在 iOS 实现；当前已加 `#bundle` 护栏（提示改用 Android 批准，仅允许拒绝）。

## 已知交互差异（低优先级，不强制对齐）

- 拒绝请求后：iOS 出「已拒绝」结果页；安卓 toast + 回条目页。
- 待批准刷新：iOS 下拉刷新；安卓靠 tab 点按刷新 + 离线横幅重试。

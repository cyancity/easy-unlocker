# 桌面前端与 Go 后端的绑定契约（v2 界面）

前端是 `dist/` 下的手写 HTML/CSS/JS，通过 Wails 绑定 `window.go.main.App` 调后端。
`dist/bridge.js` 是唯一的适配层：已有方法直接用；下表「待合并」的方法按名字探测，
探测不到就隐藏入口或退回已有能力，不影响配对、解锁、批准。后端 2A/2B 合并时，
方法名或字段名和这里不一致，只改 `bridge.js` 里的 `CAPS` 映射和 `normItem`，页面代码不动。

## 已有方法（main 上就有，前端直接用）

`Status`、`Pair`、`Unpair`、`StartQRPair`、`PollQRPair`、`CancelQRPair`、`SyncVault`、`Unlock`、`Lock`、
`Items`、`CopyItem`、`RequestValue`、`Pending`、`Approve`、`Deny`、`Devices`、`RevokeDevice`、`RenameDevice`、
`ConsumeStartupNotice`。事件：`vault:locked`、`pending:new`。

窗口：`CloseWindow`（无入参、无返回）。Windows 自绘标题栏的关闭键调它，和系统关闭一样只把窗口收进托盘，真退出走托盘「退出」；`chrome.js` 直接调，没有时退回 Wails 运行时的 `WindowHide`。

## 待合并的方法（前端已做特征检测）

| CAPS 键 | Go 方法 | 入参 | 返回 | 没有时前端怎么办 |
|---|---|---|---|---|
| itemDetail | `ItemDetail` | name | 条目元数据（同下） | 只用 `Items` 给的字段 |
| reveal | `RevealItem` | name, field（secret、note 或 recovery） | 明文字符串；recovery 返回 `[{code, used}]` 或按行分隔的字符串 | 不显示「按住显示」；恢复码行写「恢复码在手机上看」 |
| clearClipboard | `ClearClipboard` | 无 | 无 | 30 秒后用 Wails 运行时把剪贴板写空 |
| setPurpose | `SetItemPurpose` | name, text | 无 | 不显示「改用途」 |
| addItem | `AddItem` | `input`（见下「手动添加/编辑凭据」） | 新条目元数据（同下，永不含明文值） | 不显示「手动添加」入口 |
| updateItem | `UpdateItem` | targetName（原主名）, `input`（见下；未传的 `fields` 键保留原值，传 `""` 清空） | 更新后的条目元数据（同下，永不含明文值） | 不显示「编辑凭据」入口 |
| importPending | `ImportEnvPendingCount` | 无 | 整数 | 侧栏不挂徽标 |
| importLocations | `ImportEnvLocations` | 无 | `{locations:[{path,desc,checked,error,files,bad_files[]}], repos:{count,roots[]}}`；`bad_files` 是该位置里读不了的文件，有它时前端只跳过这些文件，没有时只能整个位置不扫 | 导入页显示「这个版本还不能智能导入」 |
| importPickFolder | `ImportEnvPickFolder` | 无 | `{path,desc}` 或 null | 不显示「添加文件夹」 |
| importScan | `ImportEnvScan` | paths[], skipFiles[]（用户选了跳过的文件） | 核对数据（见下），扫描完成才返回 | 同 importLocations |
| importMore | `ImportEnvMore` | group（6 类名或 `"__config"`）, offset, limit | `{group, total, offset, rows[] \| config[]}`（只读分页拉回其余核对行，绝不含明文值） | 展开后只显示首次返回的行并说明其余去向 |
| importCancel | `ImportEnvCancel` | 无 | 无 | 只在前端停止等待 |
| importPayload | `ImportEnvPayload` | 无 | `{total, sample:{var, blocks:[{where, lines}]}, reply:{purpose, category}}` | 账本不显示「看原文」 |
| importCommit | `ImportEnvCommit` | `{变量名: 分类 \| "none" \| "take"}` | `{read, stored, added, duplicate, by_cat, keys[]}`；`keys` 可选，是这次新增的条目名，凭据库列表给它们挂「刚导入」 | 同 importLocations |
| restoreSources | `RestoreSources` | 无 | `[{id, kind(device\|gateway\|file), label, updated_at, count}]` | 调 `SyncVault`，只列「同步网关上的密文副本」一份 |
| restoreApply | `RestoreFrom` | id | 无 | 直接进入解锁 |
| restorePickFile | `RestorePickFile` | 无 | `{label, updated_at, count}` 或 null | 不显示「导入备份文件」 |
| bioAvailable | `BiometricAvailable` | 无 | bool | 只要有 bioEnable 就当可用 |
| bioEnable | `EnableBiometricUnlock` | 无 | 无 | 跳过 Windows Hello 这一步 |
| approveLease | `ApproveWithLease` | requestID, item, field, leaseTTL（秒，0 = 仅这次；可吊销请求只能取卡片 `lease_options` 里的档位） | 无；可吊销且 >0 时后端生成 32 位小写十六进制 `lease_id`，同时写进 E2E 密封的 `BundlePayload` 和 `lease_grants` | 审批卡不显示免认证时长，照旧调 `Approve`（可吊销请求只放这一次） |
| approveConfirmed | `ApproveConfirmed` | requestID, item, field, leaseTTL（秒，-1 = 不选时长），password（刚输入的库密码） | 无；落盘、SSH 签名、会签出租约（结果租约 >0）的批准必须走这条，后端在封包前复验密码包裹，无密码包裹 fail-closed；前端在这些卡上渲染密码框，选租约 >0 时才显示 | 后端不支持时密码框点击批准会报错并提示，卡片仍可拒绝 |
| leases | `Leases` | 无 | `[{id, device_id, device_name, item, vault_item, field, mode, created_at, expires_at, last_used_at, use_count}]`（永不含 `broker_share`） | 设备页不显示「已授权租约」 |
| revokeLease | `RevokeLease` | id（32 位小写十六进制） | 实际吊销条数 | 同 leases |
| revokeDeviceLeases | `RevokeDeviceLeases` | deviceID | 实际吊销条数（设备本身不撤销） | 同 leases |
| diskWrites | `DiskWriteEvents` | 无 | `[{id, request_id, device_name, item, path, env_key, status(confirmed\|unconfirmed), approved_at, written_at, created_at}]`，最近 7 天最多 50 条 | 设备页不显示「近期落盘记录」 |

事件：`import:progress`，载荷 `{stage(files\|names\|config\|repos\|infer), env_files, key_files, vars, config, repos_total, repos_done, sent}`，字段可缺省；`vault:changed`，库内容变了时前端重拉条目。

## 待批卡片（`Pending` 每条的 `card`）

`kind`、`title`、`delivery_kind`（memory 或 disk）、`target`、`lease_ttl`、`bundle_items`、`approvable`、`block_reason`、`highlights`、`requires_fresh_password`（落盘、SSH 签名、带租约的批量/老式租约批准须先输库密码走 `ApproveConfirmed`）。
可吊销租约（第三期）新增：`revocable`（仅不落盘的单条或批量请求且请求带 `lease_mode="revocable"` 时为 true）、
`lease_options[{ttl, label}]`（`0` 仅这次、`7200`、`28800`、`2592000`，只给不超过请求方上限的档位）。
落盘请求（`delivery != "ephemeral"`）、SSH 签名、`#items` 永远没有 `lease_options`；前端只认整数秒档位，文字按秒数重算。

## 条目元数据（`Items` / `ItemDetail`，只有名字和形状，不含值）

现有字段：`name`、`aliases`、`has_value`、`has_note`。v2 新增（都可缺省）：
`category`（login、totp、api、token、db、key；缺省时前端按名字兜底归类）、`title`、`vendor`、`var_name`、
`tail`（值的末 4 位，用于打码显示）、`purpose`、`purpose_short`、`purpose_source`（auto 或 user）、
`usages[{project, path, line, machine}]`、`last_used_at`、`last_used_note`、`expires_at`、`scope`、
`site`、`username`、`host`、`port`、`database`、`fingerprint`、`key_type`、`key_path`、`recovery_total`、`recovery_used`。

## 手动添加/编辑凭据（`AddItem` / `UpdateItem`）

入参 `input` 结构：

```json
{
  "name": "条目主名（AddItem 必填；UpdateItem 留空保持原名，支持改名）",
  "category": "login | totp | api | token | db | key（AddItem 必填；UpdateItem 留空保持原类别）",
  "aliases": ["可选别名（UpdateItem 省略或 null 保留原别名，[] 清空）"],
  "fields": {
    "secret": "主凭据值（单值或多行，如密码/密钥/令牌/TOTP 种子/私钥）",
    "note": "备注或多行文本（如整份 JSON 凭据文件、PEM 证书等，原样保留换行）",
    "recovery": "两步验证恢复码（按行分隔，可带 (used) / （已用） 后缀）",
    "title": "展示标题",
    "vendor": "服务商",
    "var_name": "环境变量名（api/token/db）",
    "username": "用户名（login/totp/db）",
    "site": "网站（login/totp）",
    "host": "主机（db）",
    "port": "端口（db）",
    "database": "库名（db）",
    "scope": "权限范围（token）",
    "expires_at": "过期时间 ISO 字符串（token）",
    "fingerprint": "公钥指纹（key）",
    "key_type": "密钥类型（key）",
    "key_path": "文件路径（key）"
  },
  "purpose": "用途备注（可选；UpdateItem 省略或 null 保留原用途，\"\" 清空；非空时自动标 purpose_source=\"user\"）"
}
```

规则与边界：
- 仅接受上表白名单字段，未知键直接拒绝；条目名与别名禁止控制字符及不可见格式字符（如零宽字符）；`aliases` ≤ 32 个（大小写不敏感去重）；`secret`/`note`/`recovery` 单项上限 512 KiB（`recovery` ≤ 256 条），其余元数据字段为单行且 ≤ 500 字符，`purpose` ≤ 1000 字符；整库加密密文 ≤ 2 MiB；三类值字段至少填一项（更新后至少保留一项）。
- 锁库或非批准端直接拒绝（fail-closed）；同步途中锁库或切库会中止并不覆写新库；远端换密钥时自动锁库并触发 `vault:locked`。
- 主名与别名不区分大小写查重，撞名明确报错不覆盖；更新不存在的 `targetName` 报错。
- 后端重加密整包并带 `expected_rev` 推送，409 冲突时拉取最新远端并在其上重放本次变更后重试一次（保留远端密钥轮换与删除墓碑，不复活已删条目），仍冲突报错不覆盖。成功后触发 `vault:changed`，返回 `itemMeta`（永不含字段明文值，字段值不进日志）。

## 核对数据（`ImportEnvScan` 的返回）

```
{
  stats:  { env_files, key_files, vars, config, sent },
  unsure: [{ var, where, guess, options: [分类或 "none"], guess_cat }],
  sorted: [{ cat, count, rows: [{ var, purpose, projects, evidence }] }],
  config: { count, rows: [{ var, why }] }
}
```

`ImportEnvPayload` 的 `lines` 每行是字符串，或 `[{t, masked}]` 片段数组；`masked` 片段由后端打好码，前端原样显示并标黄。

## 边界（前端保证）

- 值只在「按住显示」期间放进界面，松开、焦点移走、窗口失焦或切到后台都立即清空；不写 `localStorage`，不打印日志。
- 复制走 `CopyItem`，「取一条凭据」走 `RequestValue`，值都不经过前端；两者都在 30 秒后清空剪贴板。
- 锁库（手动或 `vault:locked`）时立即清掉界面上的明文、详情和列表；锁库和解除配对前，没到点的剪贴板清空任务马上执行。
- 导入核对里后端给的分类一律按 6 类白名单过滤后才进 DOM。
- 导入只读 `.env`，前端没有任何清空、改写、删除 `.env` 的入口；完成页和账本明确写「原 .env 明文原样保留」。

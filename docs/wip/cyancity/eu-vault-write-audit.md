# vault_write data-only 审计推送（交接）

分支 `cyancity/eu-vault-write-audit`。这是 put/自动写入链路前面的小型双 Broker 传输 PR，不包含 Desktop/Android 写入侧接入。

## 已完成

- 新增 `POST /v1/audit/vault-write`：仅 approver 设备可上报；只接受 `action:"added"` 的元数据（request/item/field/vault_rev/双方设备与时间），不接受值、文件名、内容或未知字段。
- 新增 `GET /v1/device/vault-write-events` 与 `GET /v1/device/vault-write-events/{id}`：仅同租户 approver 可读，7 天保留、每租户最多 200 条。这个上限只是审计存储保留，不是新增写入配额。
- Go broker 把事件并入既有私有 `leases.json` 快照；CF worker 用 DO storage `vwe:` 前缀。两端 `request_id` 幂等索引独立于事件列表（7 天、每租户最多 1000 条）：重试返回原 `event_id`、不重复推送；同 ID 不同 `item`/`field`/`vault_item_id`/`vault_rev` 返回 `409`。
- 元数据校验已修复审查发现的短路：可选字段只要不是严格空串，就先做 UTF-8 字节上限和 `Cc`/`Cf` 扫描，再拒绝纯空白/控制/BiDi 值；`request_id` 与 `item` 一样拒首尾空白。
- Broker 交叉核验上报：租户必须已有 vault 且 `vault_rev <= 当前 rev`；`requester_device_id` 必须是本租户未过期 requester，显示名以设备表 canonical name 为准；`written_at` 不得超前服务端 5 分钟。
- 端点限流：每设备每租户 30 次/分；FCM 直推每租户 10 次/分。超限事件仍完整入库，在详情列表合并呈现，不再无界 HIGH 优推送轰炸。
- Go broker 读体改为 `limit+1` 后严格拒绝超 64 KiB body，并用严格大小写 JSON 键；CF worker 按 UTF-8 字节计算 64 KiB 上限，并扫描 `vault_rev` 原始词形，双端都拒绝 `1.0`/`1e2`。
- FCM `kind=vault_write` 与 `disk_write` 一样是纯 data-only 高优推送，payload 只有 `{kind,event_id,gateway}`，没有 notification 块，条目名和设备名不经过 Google。
- `docs/PROTOCOL.md` 与 `docs/PARITY.md` 已同步。

## 没做、要接着做

- Desktop put 自动新增写入后调用 `/v1/audit/vault-write`；overwrite 仍必须手机生物识别批准，不由 Broker 推断。
- Android put 解密/写入/回执后做同样的审计上报与推送详情展示。
- App 目前还不认识 `kind=vault_write`；接入时要按 `event_id` 拉详情，不能期待推送里带条目名。

## 验证

最新一轮完整验证命令和原始结果会在 PR 描述/审查回复里更新；当前本地已通过：

- `go test ./internal/protocol ./broker -count=1`：PASS
- `go vet ./internal/protocol ./broker`：PASS（无输出）
- `gofmt -l broker internal/protocol`：PASS（无输出）
- `cd worker && npm test`：28/28 PASS
- `cd worker && npm run typecheck` 等价 `tsc --noEmit`：PASS
- Go/worker 共享 `internal/protocol/testdata/vault_write_audit_parity.json`：覆盖未知字段、`updated` 拒绝、必填 `field`、`#` 保留命名空间、200 字节条目名边界、控制/格式字符、纯空白可选字段、NUL/BiDi、`request_id` 首尾空白、`+24:00`/`+23:60` 非法 offset、`0000/0001/1900/2000` 闰年边界。

## 实现注记

- `written_at` 双端走严格 RFC3339/RFC3339Nano：不接受小写 `z`、溢出日历日或数值非法 offset；worker 侧手算闰年，绕开 JS `Date.UTC` 对 `0000`–`0099` 年份的 1900 偏移。
- Broker 只能审计「批准端声称已新增」的元数据，无法从 opaque vault 密文独立证明写入内容；因此端上集成时必须把审计上报当作入库收尾的必要步骤按 `request_id` 重试，覆盖操作仍必须走手机批准，不能借这个端点记录。
- Go 写盘失败会回滚新事件/幂等索引并恢复本次容量裁剪掉的事件；CF worker 依赖 DO transaction 的原子回滚。

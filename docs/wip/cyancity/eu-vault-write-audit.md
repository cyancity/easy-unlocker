# vault_write data-only 审计推送（交接）

分支 `cyancity/eu-vault-write-audit`。这是 put/自动写入链路前面的小型双 Broker 传输 PR，不包含 Desktop/Android 写入侧接入。

## 已完成

- 新增 `POST /v1/audit/vault-write`：仅 approver 设备可上报；只接受 `action:"added"` 的元数据（request/item/field/vault_rev/双方设备与时间），不接受值、文件名、内容或未知字段。
- 新增 `GET /v1/device/vault-write-events` 与 `GET /v1/device/vault-write-events/{id}`：仅同租户 approver 可读，7 天保留、每租户最多 50 条。这个上限只是审计存储保留，不是新增写入配额。
- Go broker 把事件并入既有私有 `leases.json` 快照；CF worker 用 DO storage `vwe:` 前缀。两端 `request_id` 幂等：重试返回原 `event_id`，不重复推送。
- FCM `kind=vault_write` 与 `disk_write` 一样是纯 data-only 高优推送，payload 只有 `{kind,event_id,gateway}`，没有 notification 块，条目名和设备名不经过 Google。新增写入告警不设推送配额，避免刷屏压住后续告警。
- `docs/PROTOCOL.md` 与 `docs/PARITY.md` 已同步。

## 没做、要接着做

- Desktop put 自动新增写入后调用 `/v1/audit/vault-write`；overwrite 仍必须手机生物识别批准，不由 Broker 推断。
- Android put 解密/写入/回执后做同样的审计上报与推送详情展示。
- App 目前还不认识 `kind=vault_write`；接入时要按 `event_id` 拉详情，不能期待推送里带条目名。

## 验证

- `go test ./internal/protocol ./broker -count=1`：PASS（`internal/protocol 0.018s`、`broker 4.535s`）
- `go vet ./internal/protocol ./broker`：PASS（无输出）
- `gofmt -l broker internal/protocol`：PASS（无输出）
- `cd worker && npm run typecheck`：PASS
- `cd worker && npm test`：27/27 PASS
- Go/worker 共享 `internal/protocol/testdata/vault_write_audit_parity.json`：覆盖未知字段、`updated` 拒绝、必填 `field`、`#` 保留命名空间、200 字节条目名边界、控制/格式字符、`+24:00`/`+23:60` 非法 offset、`0000/0001/1900/2000` 闰年边界。

## 实现注记

- `written_at` 双端走严格 RFC3339/RFC3339Nano：不接受小写 `z`、溢出日历日或数值非法 offset；worker 侧手算闰年，绕开 JS `Date.UTC` 对 `0000`–`0099` 年份的 1900 偏移。
- Broker 只能审计「批准端声称已新增」的元数据，无法从 opaque vault 密文独立证明写入内容；因此端上集成时必须把审计上报当作入库收尾的必要步骤按 `request_id` 重试，覆盖操作仍必须走手机批准，不能借这个端点记录。

# WIP: agent 凭据写入协议与双 Broker（分支: cyancity/eu-put-protocol）

## 需求与意图
让已绑定机器上的 agent 能把单条/文件型凭据端到端加密写入保险库：Broker 只见密文，新增条目免人工批准并给手机审计推送，覆盖已有条目必须进 App 生物识别确认。本 PR 只落地协议面、Go broker 与 CF worker 双实现，不改 CLI/Desktop/Android 审批界面。

## 上下文与依赖
- 原始基准：`origin/main` f6e88db；上游 `internal/vaultwrite` 与 Desktop AddItem/UpdateItem 已合入 57dca03，后续 PR rebase 后复用，不在本 PR 修改 `internal/vaultwrite`。
- 双实现规则：Go broker 与 CF worker 同步；协议文档与 `docs/PARITY.md` 同步。

## 当前状态
- [x] `mode=put` 请求线格式、`PutPayload`/`PutReceipt`、128KiB 原文 / 192KiB 信封 / 256KiB put 请求体上限与 strict JSON；`PutPayload.created_at` 必填，批准端 freshness 窗口为 ±300 秒。
- [x] `internal/vaultfile.DeriveIntakeKey`（HKDF 静态测试向量）。
- [x] `/v1/vault/intake-key` 双实现：同租户 requester GET，approver PUT/POST；Go 持久化到 `<vaultFile>.intake-keys.json`，worker 落 DO storage；公钥要求 canonical base64url 且非低阶点。严格键名与 limit+1；异键覆盖必须 `replace:true`，首次登记/显式替换写审计。
- [x] pending 转发 `put_payload` + request_key（仅 put 暴露），put 禁 approve sig 直批，密封 receipt 回传，`lease_grants` 资格扩展到 mode=put。
- [x] `mode=put` approve 必须显式携带 `decision_kind="put_receipt"`；不懂 put 的旧 Android/iOS 即使把卡片误显示成读取，Broker 也会拒绝其决策，防止已有明文被误交给写入请求方。
- [x] `request_key` 活跃 pending 幂等键严格按 `(tenant, device_id, request_key)`：Worker 不再跨设备劫持 pending；同设备同 key 换 mode/item 返回 409。put 终态防重放改按 `(tenant, request_key)`，双 Broker 15 分钟内拒绝同 key 跨设备重放。
- [x] pair offer 与 join request 的 E2E grant 在租户已有 intake key 时携带 `intake_pub`，作为首轮 pin 输入（不是抗主动恶意 Broker 的独立信任根）；高保证首 pin 仍必须核对 6 位指纹，CLI 侧预钉住在后续 PR。
- [x] Go broker 与 worker 单测/parity fixture；worker typecheck。
- [x] 已 rebase 到含 57dca03 的当前 main。
- [x] 第二轮审查修复：`DecodeDecisionJSON` 对嵌套 `lease_grants` 严格键名/大小写一致；显式空串/null/非字符串 `decision_kind` 双端 fail-closed；补 Go broker 跨设备重放、嵌套键与 decision_kind 回归。
- [x] 第二轮修复已推送；相关 Go/worker 本地测试通过，Windows CI 已在修复 head 通过。

## 下一步（接手指南）
先跑 `git status` 确认分支；Go 测试用 docker 镜像 `eu-go-test:local`，重命令套 `/home/ubuntu/handoff-files/heavy.sh`；worker 测试在 `worker/` 下 `npm test` 与 `npm run typecheck`（本机 npm remote tarball 被禁时可临时 symlink 其它 worktree 的相同 lockfile node_modules，勿提交）。

## 决策记录
- 2026-12-11: `mode=put` 复用客户端随机 `request_key` 作为 boxpayload 绑定，避免为拿 request_id 增加两阶段协议。
- 2026-12-11: 所有 `mode=put` 禁止通知栏 approve sig 直批；新增条目的“免批准”由后续批准端自动写入器完成，Broker 不解密也无法区分新增/覆盖。
- 2026-12-11: `seal_public_key` 在 put 中必填，但用途不是接收凭据明文，而是接收不含 value 的 `PutReceipt`（action/vault_rev），让 `--on-conflict skip` 有明确回执。安全审查后明确：put 不携带租约请求、receipt 不含租约字段，Broker 也不接受 put 的 `lease_grants`。
- 2026-12-11: 新增写入的“中转”不另做 W2 收件箱/配额：复用现有长轮询 pending 与 `request_key` 幂等重连，由在线 Desktop/Android 自动写入器处理；Go broker 重启或无人上线时仍会丢/超时，这是有意的简单取舍，后续 PR 描述需写明。
- 2026-12-11: `kind=vault_write` data-only 审计推送不在本协议 PR 里做，避免继续膨胀；紧随其后的 broker 小 PR 先落地双端事件与推送接口，再由批准端写入集成调用。
- 2026-12-11: 主动恶意 Broker 的 intake TOFU 不能被“Broker 自己签发的配对 grant”根除；本 PR 只做显式覆盖保护、审计与文档化威胁边界，真正高保证路径是人工核对 6 位指纹/预钉住。批准端未来实现 put 写入时必须调用 `ValidatePutPayloadFreshness`、在内存中保留近期已消费 `request_key` 防重放，并使用带 `expected_rev` 的 `vaultwrite.Commit`，不能用离线 `vaultwrite.Merge`。
- 2026-12-12: 第二轮审查把 put 终态防重放从 `(tenant, device_id, request_key)` 收紧为 `(tenant, request_key)`。合法客户端本来就每次生成随机 key，跨设备没有正当复用场景；这样同租户换设备也无法在批准端 freshness 窗口内重放同一密封信封。活跃 pending 的幂等续等仍按设备隔离，避免跨设备劫持。

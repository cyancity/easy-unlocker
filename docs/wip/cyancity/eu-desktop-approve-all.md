# 桌面端补齐批准能力（交接）

分支 `feat/desktop-approve-all`。负责人 12-13 定：桌面端也要能批准（此前落盘、批量、SSH 签名三类只能在手机上批准，桌面端只能拒绝）。Broker 接口不变，桌面端本就是 approver 设备，只改桌面端判定、批准入口与确认方式。

## 已完成

- `desktop/card.go`：`classifyPending` 放行三类请求——落盘单条（`delivery != ephemeral`）、`#bundle`（ephemeral）、`mode=sign`；新增 `requires_fresh_password` 卡片字段。含落盘标记的批量请求仍拒绝（对齐手机端 `isBatchAllowed`）。
- 高风险批准要新鲜确认：落盘、SSH 签名、任何会签出最终租约（>0）的批准都必须走新入口 `ApproveConfirmed`，在封包前用刚输入的库密码重新解密码包裹并与内存 vault key 常量时间对照（`verifyFreshVaultPassword`）。无密码包裹（只用恢复码开的库）在桌面端 fail-closed，回手机端批准。旧入口 `Approve` / `ApproveWithLease` 对高风险直接拒绝，不留后门。
- 批量批准：`buildBundleApprovedValue` 逐项按请求方点名栏位（或默认栏位）封进 `BundlePayload`；可吊销租约逐项签发 `lease_grants`，档位与单条一致（桌面端不提供批量租约缩短选择，按请求上限批准；要缩短可回手机端或选「仅这次」需改走旧入口不可达——当前前端批量卡按请求上限批准）。
- SSH 签名：新增 `desktop/sshcert.go`，用选中条目备注/密码栏里的 OpenSSH ed25519 CA 私钥在本地签发用户证书（回拨 120s、5 个 permit 扩展、`easy-unlocker/<request_id>` KeyId），与手机端 `SshCert.signUser` 同形状；CA 私钥不离开本机内存。
- 前端 `frontend/dist/approve.js`：签名卡显示批准按钮 + CA 条目选择 + 密码框；落盘卡显示批准按钮 + 密码框；批量卡显示批准按钮（带租约时密码框）；选租约时长后密码框随 >0 显隐。未确认的旧后端卡片（无 `card` 字段）前端回退判定同步新规则。
- `docs/PARITY.md`、`docs/PROTOCOL.md` §6、`SECURITY.md` 已同步新口径。

## 没做、要接着做

- `mode=put` 批准端自动写入仍未在桌面端落地（put 请求在桌面端仍是 unknown_mode 拒绝批准），与本 PR 无关，维持现状单独排期。
- 推送式接入（`join-requests`）桌面端轮询/审批仍未做，仅 Android。
- 批量请求在桌面端没有租约缩短选择器（按请求上限批准，新鲜密码确认）；手机端有逐项勾选/切栏/缩短，桌面端策略不同但均为显式确认后整单放行。

## 验证

- `cd desktop && go test ./...`：PASS（本地 Windows）。新增 `approve_highrisk_test.go` 用假 broker + 固定库夹具走完整链：落盘批准后请求方密钥开信封拿到值、拒绝路径下发 deny、批量打包两项值与栏位、签名证书经 `cli.VerifyCertificate` 验过、错密码/无密码包裹/未确认均零下发。
- `cd desktop/frontend && npm test`：86 条中 84 过、1 条旧测试已按新流程更新后通过；原 1 条 Windows 路径写法（`new URL().pathname`）已改 `fileURLToPath`。最终以 PR CI 为准。
- `go vet ./...`（desktop）：PASS。

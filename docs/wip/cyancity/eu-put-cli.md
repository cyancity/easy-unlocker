# WIP: easyGet put CLI 核心（分支: cyancity/eu-put-cli）

## 需求与意图
让已配对机器上的 agent 能把单条或文件型凭据安全写入保险库：值绝不进 argv/stdout/日志/聊天上下文，Broker 只见密封 `put_payload`；新增条目由批准端自动写入，覆盖已有条目必须手机生物识别；成功后只输出元数据。基线是 PR `cyancity/eu-put-protocol` 的 HEAD（协议与双 Broker 已在本分支祖先中）。

## 当前状态
- [x] `easyGet put <item>` 命令与三种安全输入：`--from-file` / `--stdin`（拒绝交互 TTY）/ `--from-env`（校验环境变量名）；刻意不提供 `--value`，来源文件按 Unix `O_NOFOLLOW`/Windows reparse 检查打开，拒绝 FIFO/软链/目录。
- [x] `cli.SubmitPut`：本地生成并保留 `request_key`，用 pinned `intake_pub` 按 `easy-unlocker/v1/put/<request_key>` 密封 payload，复用现有幂等长轮询，解 `seal_public_key` 回执并严格校验 item/field/action 与 `on_conflict` 矩阵；未申请租约时收到租约元数据会 fail-closed。
- [x] intake pin：配置目录 `intake.json`，按 `(broker, device_token)` scope 隔离；pair-code/QR join grant 已携带 `intake_pub` 时立即 pin；老设备首次 put GET 后 pin；每次 put 都重新 GET 做一致性比对，同 scope 换 key fail-closed。`intake.json` 读取使用私有权限 + 非软链校验，写入走目录锁与私有原子替换，防止并发 pin 互相覆盖。
- [x] 每次 put 发请求前在 stderr 显示 6 位 intake fingerprint；高保证路径是在批准端核对后用 `--expect-intake-fingerprint "000 000"` 显式校验；指纹不匹配时未 pin 的 key 不落盘，且任何写入密文都不会提交。
- [x] `--field` 默认 `auto`：多行、合法 JSON object/array 或超过 256 字节入 `note`，短单行入 `password`。
- [x] `--on-conflict` 默认 `fail`；`overwrite` 只把意图交给批准端，CLI 不自行降级。
- [x] 成功后更新 `items.json` 名缓存；`aliases` 省略时保留已有缓存 alias，与协议“overwrite 省略 aliases=保留”的语义一致。
- [x] 单元/端到端测试：pin、低阶点拒绝、mismatch fail-closed、Go broker 真实端到端 put/receipt、receipt 元数据/conflict 动作不一致拒绝、命令行 stdout/stderr 不含明文、FIFO 不阻塞、skip/deny 不改源文件。
- [x] `docs/PROTOCOL.md` 与 `docs/PARITY.md` 已同步。

## 关键取舍
- 本 PR 只放核心安全写入链路；`--delete-source` 安全删除拆分出去做下一个 stacked PR。原拟的存入即签租约在安全审查后已取消：put 永不顺带签租约。核心仍包含 intake pin、跨平台安全文件打开和命令层，非测试实现约 680 行，继续硬拆会把同一条安全信任链切碎，故在此明确说明体量取舍。
- `intake.json` 不是保密文件（里面是公钥），但仍写 0600、拒绝软链和非私有权限，并和 pairing token/lease 文件处在同一本地信任边界；配置目录也必须保持 0700/私有 ACL。
- 配对 grant 分发只是 TOFU 便利：当前协议中 Broker 参与 grant 生成，因此它不是抗主动恶意 Broker 的独立信任根；指纹人工核对才是高保证路径。CLI 对同 scope 换 key 一律失败，不做自动迁移。
- pin 按 `(broker, device_token)` 隔离；重新配对得到新 device token 等同一次新的信任建立，必须重新核对指纹。
- 不做交互式“是否信任这个新 key”提示：agent 场景里这种提示容易变成习惯性 yes；安全结果是 fail-closed，恢复要求用户人工删除/重置 pin。
- 文件内容必须 UTF-8，因为当前 `PutPayload` 是 JSON 文本；二进制文件凭据不在本 PR 支持。
- `--mount-as` 的 exec 挂载不放进本 PR。

## 测试方式
宿主没有 Go，统一用 docker 镜像：

```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli/...
```

重跑更广测试时按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`。

## 接手注意
- 本分支是 stacked branch：base 目前不是 main，而是 `cyancity/eu-put-protocol`。PR 打开时要么等协议 PR 合并后 rebase 到 main，要么把 base 明确设为协议分支。
- 不要改 `internal/vaultwrite`；Desktop/Android 批准端后续必须复用它做真正入库。
- 不要把真实凭据写进测试、日志或 PR 文本；测试里的 `dummy-*` 字符串都是假值。

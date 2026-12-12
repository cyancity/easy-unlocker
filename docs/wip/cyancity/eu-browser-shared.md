# WIP: fill/capture 共用浏览器桥与脚本层（分支: cyancity/eu-browser-shared）

## 需求与意图
在不改变 `easyGet fill` 行为的前提下，把后续 `easyGet capture` 也需要复用的安全传输与浏览器守卫抽成共享层，避免反向捕获复制一份 127.0.0.1 nonce 桥、Ego task-space 归属校验、导航守卫和 loopback-only POST 代码。

## 当前状态
- [x] `browserBridgeCore` 共用单用 loopback 桥：32B nonce、精确 Host、拒绝任何 Origin header、POST-only、超时、认证失败熔断、一次成功/关闭后 exactly-once shutdown。
- [x] 安全审查第 1 轮修复：构造/启动分离避免半初始化 handler；consume commit 后迟到的 timeout 回调绝不 `server.Close()` 成功响应；nonce 校验、方向校验和状态迁移重新放入同一临界区；fill secret 清零后保留 backing array 供断言检查。
- [x] fill 保留方向特定校验：frame origin、唯一匹配、元素类型/password/OTP 策略、secret JSON 响应与清零。公开 `FillBridge`/`Fill`/`FillCommandRunner` API 保持兼容。
- [x] `browser_common.mjs` 共用 Ego page/task-space 归属解析、origin/DOM origin、frame 解析、导航守卫、metadata-only emit、node:http loopback POST。
- [x] `browser_scripts.go` 共用脚本 bundle 写入、file URL 构造、子进程 64KiB stdout/stderr 上限、严格最终状态行解析；Unix/Windows 进程清理 helper 改成 browser 命名。
- [x] 纯重构，不新增用户可见命令，不改 broker/protocol/worker。

## 关键取舍
- 这是 `easyGet capture` 的前置 stacked PR；单独看不增加功能，但能把 capture PR 聚焦到反向提取、校验与 put 入库。
- `FillCommandRunner` 变成共享 `BrowserCommandRunner` 的 alias，调用方不需要改代码。
- nonce 临时文件仍沿用 `.easyget-fill-nonce-*` 文件名，避免在纯 refactor PR 中改变运维排查/测试约定；后续如需要可单独改名。
- `postLoopback` 的 body 所有权已写清：非敏感 metadata 可传 string；敏感 capture plaintext 必须传 caller-owned Buffer 并设 `sensitiveBody`，helper 同步复制、settle 后清内部副本，调用方仍负责清原始 Buffer。

## 测试方式
```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli ./cli/cmd/easyget
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go vet ./cli/...
node --check cli/browser_common.mjs
node --check cli/fill_inject.mjs
```

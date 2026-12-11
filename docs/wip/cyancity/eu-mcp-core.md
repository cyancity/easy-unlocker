# WIP: easyGet mcp 本地 stdio MCP 核心（分支: cyancity/eu-mcp-core）

## 需求与意图
给支持 MCP 的本地 agent 一个安全的 Easy Unlocker 入口。首个切片只落地零第三方依赖的 stdio JSON-RPC 服务骨架和 metadata-only `credentials_list`：可以让 agent 发现条目名、别名、缓存新旧和本机活跃租约，但绝不返回凭据明文。执行、受控落盘、写入和 fill 工具拆成后续小切片。

## 当前状态
- [x] `cli.ServeMCP`：newline-delimited JSON-RPC 2.0 over stdio，支持 MCP `2024-11-05` / `2025-03-26` / `2025-06-18` 版本协商、`initialize`、`ping`、`tools/list`、`tools/call`；notification 不产生响应；单帧 1 MiB 上限；stdout 只写 MCP 帧。
- [x] `easyGet mcp` 子命令：复用现有 config/broker/token/requester 设置；拒绝位置参数；server 诊断与 main 的 denied/expired 提示走 stderr。
- [x] `credentials_list`：严格 JSON 入参（只允许 `refresh`/`purpose`，拒绝 null/type confusion/未知字段）；`refresh=false` 只读本机 `items.json`；`refresh=true` 走现有 `#items` 手机审批、解析失败立刻丢弃不落盘不回显。
- [x] 返回结构只含元数据：items、aliases、fetched_at、cache_missing/cache_age/stale/refreshed、active_leases（id/item/field/scope_dir/expires_at/remaining_seconds）。测试断言不含租约明文或 broker_share。
- [x] 单元/集成测试覆盖初始化、工具列表/调用、notification framing、工具错误映射、坏 JSON/超大帧、cache missing/stale、refresh 成功写缓存、错误载荷零回显、stdout 只含 JSON-RPC 帧。
- [x] `docs/PARITY.md` CLI 表已登记为 🚧 首切片。
- [x] 第一轮安全审查修复：非法/null JSON-RPC id 一律拒绝且错误帧只回 `id:null`；顶层信封和 `tools/call` params 改严格大小写/未知键解析；`refresh=true` 保留调用方 ctx 可被 signal/cancel 打断；ServeMCP 扫描循环改为读 goroutine + 逐帧确认通道，SIGTERM/SIGINT/DeadlineExceeded 在 stdin 保持打开时也能立即返回；未知工具与本地缓存文件系统错误使用固定文案。

## 关键取舍
- 这是「核心 + list」切片，不假装已经完成方案中的六个工具；help 与 tool description 都明确当前边界，避免 agent 误以为能执行或写入。
- MCP 不是本机权限边界：同用户进程本来就能读 `items.json` 和 `leases.enc`。真正的边界仍是手机审批、broker 零知识与租约文件私有权限；本切片的新增攻击面控制在“不新增任何明文出口”。
- `refresh=true` 复用现有 `#items` 长轮询，不新增 broker/worker 协议或权限，因此没有 Go broker/CF worker 双实现变更。
- 测试里的 sentinel 全是假值；不要把真实 token/凭据写进测试或 PR 文案。

## 测试方式
宿主没有 Go，统一用 docker 镜像；重任务按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`：

```sh
docker run --rm -v "$PWD":/src -v /tmp/eu-go-cache/go:/go -v /tmp/eu-go-cache/build:/root/.cache/go-build -w /src eu-go-test:local go test -count=1 ./cli ./cli/cmd/easyget
```

## 后续切片
1. `credentials_request` + `credentials_exec`：不透明进程内 ref、argv 直跑、禁 shell/显式回显命令、输出实时脱敏、私有临时挂载。
2. `credentials_write_file` / `credentials_put` / `credentials_fill`：逐个薄封装现有受批路径，禁止 `value` 入参。
3. `credentials_capture`：等待 `easyGet capture` 反向捕获桥落地后挂入。

# WIP: easyGet put 安全删除与随写租约（分支: cyancity/eu-put-cli-extras）

## 需求与意图
在 `cyancity/eu-put-cli` 核心写入链路之上补两个操作闭环：`--delete-source` 让 agent 入库后清理本地源文件，`--grant-lease` 让刚写入的凭据可以立刻走现有 2-of-2 可吊销不落盘租约使用。两者都不能改变核心安全边界：明文只在内存中，Broker 只见密文，skip/deny/timeout/冲突不得触发删除。

## 当前状态
- [x] `--delete-source` 仅限 `--from-file`；只有 receipt 确认为 `added/updated` 后才重读比对源文件；内容未变化才执行零化覆盖、fsync、close、unlink，等待期间被改写则保留。
- [x] 源文件删除复用跨平台普通文件检查：Unix 拒绝最终 symlink/FIFO/目录，Windows 拒绝 reparse point 并二次校验打开句柄。
- [x] `skipped`、deny、错误回执或超时都不会删除源文件；删除失败只在 stderr 警告，不否认已经完成的入库。
- [x] `--grant-lease <duration>` 仅使用 `lease_mode=revocable`；receipt 租约不得超过请求 TTL，skip 不得带租约。
- [x] 批准端签发 lease 后，CLI 用本机已有原文写入现有 no-disk lease store；lease 保存失败降级为警告，不撤回已确认入库。
- [x] 端到端覆盖 delete-source、skip/deny 保留源文件、lease 密文可查找、stdout/stderr 不含明文。

## 关键取舍
- 应用层零化在 CoW/SSD/带快照文件系统上只是尽力清理，不等于物理介质销毁；help 与 PR 文案必须明示。
- 不提供强制覆盖错误处理或交互确认：危险动作由显式 flag 与批准端 receipt 共同约束，agent 场景不做容易误答的交互 prompt。
- lease 是体验优化而非入库成功条件：批准端可以缩短或不签发，CLI 必须如实警告并回退正常审批路径。

## 测试方式

```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli/...
```

重跑更广测试时按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`。

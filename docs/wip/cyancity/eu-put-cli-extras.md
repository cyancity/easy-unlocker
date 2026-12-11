# WIP: easyGet put 源文件清理（分支: cyancity/eu-put-cli-extras）

## 需求与意图
在 `cyancity/eu-put-cli` 核心写入链路之上补 `--delete-source`：agent 入库确认后可以尽力清理本地源文件。安全审查后明确砍掉原 `--grant-lease` 设计：存入一律不准顺带签租约，后续读取如需租约必须走正常读取审批与指纹确认。

## 当前状态
- [x] `--delete-source` 仅限 `--from-file`；只有 receipt 确认为 `added/updated` 后才尝试清理，`skipped`、deny、错误回执或超时都保留源文件。
- [x] 初次读取后保持原文件句柄并记录 `(dev, ino, ctime)` / NTFS `(volume, file index, creation time)` 身份，防止等待审批期间路径替换与 inode/file index 复用混淆。
- [x] 删除前在同一打开句柄上复核身份与完整字节；Unix 用父目录 fd + `openat`/`unlinkat`，拒绝最终 symlink、FIFO、目录与直接父目录 symlink；Windows 用 `CreateFileW` + `FILE_FLAG_OPEN_REPARSE_POINT` 校验打开句柄，并用 handle 级 delete disposition。
- [x] `nlink/NumberOfLinks > 1` 直接拒绝覆零并保留所有路径；清理失败返回退出码 2，成功入库的元数据仍打印在 stdout。
- [x] Unix `O_NONBLOCK` 覆盖读/写打开，FIFO 不会卡死；协议、CLI、Go broker、worker 均禁止 mode=put 租约请求、receipt 租约字段和 decision `lease_grants`。
- [x] 回归覆盖 FIFO 非阻塞、硬链接保留、父目录 symlink、同字节替换文件、改动文件不删、成功删除、put 租约请求/授权拒绝与 stdout/stderr 不含明文。

## 关键取舍
- 应用层零化在 CoW/SSD/带快照文件系统上只是尽力清理，不等于物理介质销毁；help 与 PR 文案必须明示。
- 不提供交互确认：危险动作由显式 flag 与批准端 receipt 共同约束，agent 场景不做容易误答的交互 prompt。
- 文件在等待期间被改动后再改回原内容也会因 ctime/创建身份变化而拒绝删除；这是刻意 fail-closed，避免把并发写入误当未变化。

## 测试方式

```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli/... ./cli/cmd/easyget ./internal/protocol ./broker
cd worker && npm test
```

重跑更广测试时按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`。

# WIP: easyGet 私有临时文件挂载（分支: cyancity/eu-mount-as）

## 需求与意图
文件型凭据（例如 `google-services.json`）经常不能只靠环境变量或 `/dev/fd/3`：SDK/Gradle/CLI 可能要求真实文件名或扩展名。本分支给 `easyGet env --exec`、`easyGet run` 与 `.easyget` 增加私有临时挂载，仍保持 ephemeral delivery：不写项目目录、不放宽 `--write-to` 的每次审批规则。

## 当前状态
- [x] 新增 `--mount-as <filename>`；启用后被绑定的环境变量（默认 `EASYGET_SECRET`，可用 `--env-name` 改名）携带挂载文件路径而不是原始值，`EASYGET_SECRET_FD` 在 mount 模式下直接指向同一个挂载文件，避免 Windows 上再复制一份明文临时载体。
- [x] `.easyget` / `--items` 支持本地尾选项 `mount=<filename>`，可与 `field=note` 任意顺序组合；该元数据用 `json:"-"` 留在 requester 本地，不进入 `#bundle` wire JSON，Broker/批准端无 schema 变化。
- [x] 挂载目录由系统临时目录创建并加固：Unix 0700、Windows 当前用户私有 ACL；每个文件 0600/私有 ACL，保留请求的安全 basename。
- [x] 文件名拒绝路径分隔符、Windows 保留设备名、尾部点/空格、控制/格式字符与重复大小写折叠文件名，避免跨平台路径穿透和写坏目录。
- [x] 子进程结束后先尽力零化挂载文件再删除整个私有目录；cleanup 幂等，子进程留下额外 artifact 也一并删除。
- [x] `RunWithSecret` 与 `RunCommandWithEnv` 改为 signal-aware wait：SIGINT/SIGTERM 先转发/等待子进程（2 秒后兜底 kill），让父进程 defer 有机会清理挂载，再按 130/143 返回。

## 关键取舍
- 挂载路径不是长期稳定路径；需要固定项目路径（例如必须放在 `app/google-services.json`）时仍走 `--write-to`，保持每次手机批准和落盘审计。
- 启用 mount 后环境变量不再携带原值，是为了避免大 JSON/私钥同时出现在 `/proc/<pid>/environ` 与文件里；仍能经 `EASYGET_SECRET_FD` 读取原字节。
- `mount=` 是本地执行细节，不发给 Broker/批准端；批准端仍只看到 item/field/ephemeral delivery，减少协议与双 Broker 变更面。
- 零化是应用层 best-effort；CoW/SSD/快照文件系统可能保留物理残片，且如果子进程留下仍在运行的孙进程，已 unlink 的 fd 在 Unix 上仍可能被该孙进程持有。

## 测试方式

```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli/...
```

重跑更广测试时按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`。

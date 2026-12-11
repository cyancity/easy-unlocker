# WIP: easyGet 私有临时文件挂载（分支: cyancity/eu-mount-as）

## 需求与意图
文件型凭据（例如 `google-services.json`）经常不能只靠环境变量或 `/dev/fd/3`：SDK/Gradle/CLI 可能要求真实文件名或扩展名。本分支给 `easyGet env --exec`、`easyGet run` 与 `.easyget` 增加私有临时挂载，仍保持 ephemeral delivery：不写项目目录、不放宽 `--write-to` 的每次审批规则。

## 当前状态
- [x] 新增 `--mount-as <filename>`；启用后被绑定的环境变量（默认 `EASYGET_SECRET`，可用 `--env-name` 改名）携带挂载文件路径而不是原始值，`EASYGET_SECRET_FD` 在 mount 模式下直接指向同一个挂载文件，避免 Windows 上再复制一份明文临时载体。
- [x] `.easyget` / `--items` 支持本地尾选项 `mount=<filename>`，可与 `field=note` 任意顺序组合；该元数据用 `json:"-"` 留在 requester 本地，不进入 `#bundle` wire JSON，Broker/批准端无 schema 变化。
- [x] 挂载根不再读 `TMPDIR`/`TMP`/`TEMP`：Linux 优先使用校验过 owner/非软链/0700 的 `/run/user/<euid>` 并回退硬编码 `/tmp`，macOS 用 `/usr/bin/getconf DARWIN_USER_TEMP_DIR`（confstr 等价入口）并回退 `/tmp`，Windows 用 `SHGetKnownFolderPath(FOLDERID_LocalAppData)/Temp` 且拒绝 reparse point；解析后再 fail-closed 确认不在当前工作目录或 `~/Downloads` 内。
- [x] 挂载目录名包含 `<pid>-<rand>`。每次新建挂载前清扫同 owner、PID 已消亡的 orphan `.easyget-mount-*` 树；活动 PID 与软链目录不动。
- [x] Unix 目录 0700、文件 0600；Windows 当前用户私有 ACL。文件名拒绝路径分隔符、Windows 保留设备名、尾部点/空格、控制/格式字符与重复大小写折叠文件名。
- [x] 子进程结束后恢复被 chmod 的目录/文件权限，普通文件尽力零化，拒绝 hardlink 原地覆零，FIFO/软链不跟随且 `O_NONBLOCK` 不卡死；单个失败不阻断其他文件与最终 `RemoveAll`，残留会向 stderr 告警。写入中途失败也走同一棵树的尽力零化清理。
- [x] Unix 捕获 SIGINT/SIGTERM/SIGHUP/SIGQUIT，子进程独立 process group，转发与兜底强杀都作用到 `-pid` 全组；被信号杀死的孩子映射为 `128+signal`（例如 SIGKILL=137）。Windows 以 `CREATE_SUSPENDED` 启动后立即装入 `KILL_ON_JOB_CLOSE` Job Object 再恢复主线程，保证孙进程不能逃出回收范围。
- [x] `easyGet run` 为 mount 临时构造的 `[]byte(value)` 在 `MountSecrets` 返回后立即清零；原字符串形态仍受 Go 内存模型限制，不声称完全擦除。

## 关键取舍
- 挂载路径不是长期稳定路径；需要固定项目路径（例如必须放在 `app/google-services.json`）时仍走 `--write-to`，保持每次手机批准和落盘审计。
- 启用 mount 后环境变量不再携带原值，是为了避免大 JSON/私钥同时出现在 `/proc/<pid>/environ` 与文件里；仍能经 `EASYGET_SECRET_FD` 读取原字节。
- `mount=` 是本地执行细节，不发给 Broker/批准端；批准端仍只看到 item/field/ephemeral delivery，减少协议与双 Broker 变更面。
- 零化是应用层 best-effort；CoW/SSD/快照文件系统可能保留物理残片。hardlink 存在时宁可保留其他路径内容，也绝不原地覆零破坏它。
- PID 复用只会让 orphan 清扫保守跳过，不会误删活动目录；后续挂载还会重试。

## 测试方式

```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli/... ./cli/cmd/easyget
GOOS=windows GOARCH=amd64 go test -c ./cli ./cli/cmd/easyget
```

重跑更广测试时按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`。

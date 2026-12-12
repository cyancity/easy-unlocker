# 安全政策

## 报告漏洞

**不要**在公开 issue 里报告安全漏洞。

请通过 GitHub 私有漏洞报告私下报告：仓库页面 → Security → Report a vulnerability

请在报告中说明：受影响组件（cli / broker / worker / android / ios）、复现路径、影响评估。预期 72 小时内收到确认回复。

## 威胁模型

### 设计目标

敏感值（API key、私钥、密码、SSH CA 私钥）**永不进入**：Agent 上下文、对话记录、shell 历史、日志、Broker 存储与内存。

- 手机是唯一的批准平面和明文出口。
- Broker 只转发请求元数据与密封载荷——**broker 不可信也能保住机密性**（见下）。
- SSH CA 私钥只在手机本地，签发短寿命 OpenSSH 用户证书。

### 信任边界

| 组件 | 能看到 | 不能看到 |
|---|---|---|
| Broker | 条目名、用途、目标路径、请求方标识、设备名、租户 UUID、时间戳、FCM token | 条目值、CA 私钥、证书明文（v2 密封）、库内容 |
| Agent / CLI 宿主 | 批准后的值（按设计交付到子进程或文件，或在显式批准的租约期内驻留本机 `easyGet agent` 内存） | 未批准的任何内容、库其余条目 |
| 手机 | 一切（它是明文唯一出口） | — |
| 配对码/令牌持有者 | 其角色允许的操作面 | 其他租户的任何存在性 |

### 恶意 Broker 能做什么

拖延、丢弃、伪造 pending。**机密性不依赖 broker 诚实**（Broker 无法解开手机发出的 `v2.` 密文，也看不到库内容）；可用性与发送方真实性仍受 Broker 约束——`v2.` boxpayload 采用匿名临时 X25519 密封（仅用请求方一次性公钥，不含批准端长期签名），因此完全被攻破的恶意 Broker 理论上可以用请求方公钥自行封装假值返回（见下方已知限制）。

### 本机内存租约（`easyGet agent`）威胁模型

当用户显式配置 `lease`（如 `lease = 2h`）或传 `--lease` 且手机端批准非零租约时长时，`easyGet agent` 将已批准条目缓存在本机用户态进程内存中：

- **传输与访问边界**：Unix 使用私有权限目录（非符号链接、属主 UID 一致、`0700`）内的 AF_UNIX socket（`0600`），服务端与客户端在连接前均校验目录和 socket 权限，保护失败即拒绝启动或连接；Linux 通过 `SO_PEERCRED`、macOS 通过 `LOCAL_PEERCRED` 双向校验对端 UID 与当前用户一致；Windows 校验目录与 socket 的私有 NTFS ACL 并拒绝重解析点。
- **不落盘且仅限子进程投递**：租约值不写入任何文件、不进入 `lease.log` / stdout / stderr；进程退出、注销、休眠回收或重启后即清零；支持 `easyGet lease revoke` 随时撤销。只有把值交给子进程的方式（`easyGet run`、`easyGet env --exec`）会读写租约，`--write-to` 等落盘方式一律跳过租约并要求每次强确认（手机端指纹 / 桌面端当场重输库密码复验，桌面端无密码包裹时 fail-closed 回手机端）。
- **跨配置与目录私有性隔离**：租约按 `SHA-256(broker_url | pairing_token)` 隔离，不同配置文件或 `--broker`/`--token` 覆盖后互不命中；`easyGet agent` 在启动和每次接受连接时复检配置目录私有性，发现权限放宽即清空全部内存租约并退出，`lease ls`/`revoke` 遇到不可信目录时非零退出。
- **不在防线内**：与当前用户同 UID 的恶意本地进程或 root 用户理论上可访问同一本机 socket 或读取进程内存。`--lease-scope here` 仅用于防止意外跨项目复用，不是安全边界（`cwd` 由客户端自报且同 UID 进程可自行 `chdir`）。需要单次隔离时保持默认「仅这次」（`lease = 0`）或在手机审批时缩短为「仅这次」。

### 已知限制

- v1 securepayload（无 seal_public_key 的兼容路径）的机密性依赖 pairing token 不泄露——新请求一律 v2。
- `v2.` boxpayload 采用匿名临时 X25519（未对发送方做长期私钥签名），发送方归属依赖 Broker 租户鉴权、`request_id` / `session` AAD 绑定，以及推送接入流程中手机端核对 6 位 SAS 并将 `pub` 回传 Broker 钉死。
- pairing token 是「开租户」能力：持 token 者可用任意 vault_id 上岗并踢掉该租户原 approver（DoS 面）——Phase 2 计划 per-user 邀请码收敛。
- FCM 推送通道把 request_id + 决策 sig 交给 Google 基础设施——sig 是一次性的，泄露窗口即请求 TTL。`#bundle` 批量请求与推送接入（`kind=join`）禁用通知栏直批，不附带批准 sig，必须进入 App 核对后生物识别确认。
- `easyGet fill` 依赖 `ego-browser` 每次 `nodejs` 调用使用独立运行时；若未来改为常驻共享运行时需重新评估。

## 支持的版本

仅 main 分支最新 release 受支持。安全修复直接进 main 并随下一个 release 发布。

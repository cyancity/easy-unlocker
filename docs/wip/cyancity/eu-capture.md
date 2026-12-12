# WIP: easyGet capture 浏览器取回（分支: cyancity/eu-capture）

## 需求与意图
给 agent 一个和 `easyGet fill` 对称的反向安全原语：agent 先自己把 agent-owned Ego Lite 页面导航到凭据展示页，仓库内受测代码再把页面中唯一可见的 selector 值送入端到端加密 `put`。明文不得进入 argv、stdout、stderr、日志或模型上下文；站点登录/点击路径不进仓库。

首个 PR 只做 selector 切片。download 流捕获和 MCP `credentials_capture` 拆后续小切片，避免把 fill 公共层重构、浏览器脚本、桥接和 put 入库 trust chain 压进一个难审查的大 PR。

## 当前状态
- [x] 抽出 `browserBridgeCore`：fill/capture 共用 127.0.0.1 单用桥、32B nonce、Host/Origin 防 DNS 重绑定、超时、三次认证失败熔断、一次成功后关闭；fill 原有方向特定校验保持不变。
- [x] 抽出 `browser_common.mjs` 与脚本/子进程公共 helper：Ego task space 归属校验、page origin/DOM origin、导航守卫、loopback-only POST、私有 script bundle 与白名单 JSON 输出解析。
- [x] `CaptureBridge`：反向接收恰好一个 UTF-8 无 NUL、非空、≤128KiB 的捕获体；metadata 走 base64url JSON header，严格拒绝未知/大小写错误键、错误 mode、非唯一 match、origin mismatch、非法 filename；成功后立即关闭桥，`Take` 只有一次地移交字节所有权。
- [x] `easyGet capture <item> --origin <url> --selector <css> --space-id <id> --for ...`：selector 是首个切片的隐式模式；支持 `--page`、`--filename`、`--content-type`、`--field auto|password|note`、`--category`、`--aliases`、`--on-conflict`、`--expect-intake-fingerprint`、常见 broker/token/proxy/config flags。
- [x] 捕获后复用 `cli.SubmitPut`：put payload 的 `origin` 是 `browser-capture:<exact-origin>`，覆盖/新增批准语义与普通 put 完全一致；put 永不签租约；成功后只输出白名单 metadata JSON 并更新本机 items 名缓存。
- [x] stdout/stderr 不回显 ego-browser 子进程原始输出；结果 JSON 不包含 captured value。测试用 sentinel 验证 stdout、error、result 不泄露。
- [x] 单元测试覆盖桥的一次性/超时/熔断/严格 metadata/坏 body/origin mismatch、runner 端到端 mock submit、真实 Go broker + intake key + sealed put/receipt 链路、命令层 config/nonce file/browser_common/workdir 清理和 items cache。
- [x] 新增 opt-in `egolite_e2e` fixture：真实 ego-browser 页面 selector 捕获成功入 sealed put、重定向拒绝且 stdout/stderr 零 sentinel；当前环境只做 tagged compile，实机运行需要有 ego-browser 的机器。
- [x] `docs/PARITY.md` CLI 表、`skills/easy-unlocker/SKILL.md` 已按 selector 切片同步。

## 关键取舍
- selector 切片不写 captured plaintext 到任何文件；workDir 只含 config、nonce file 和脚本，沿用 fill 的 0700 临时目录/私有文件模式。download 切片才需要 OS-controlled private temp root 与 CDP download path 双保险。
- 值必须合法 UTF-8 且不含 NUL，因为现有 `PutPayload` 是 JSON 文本；二进制文件凭据当前明确不支持，不做网站-specific 解密/解压。
- 非测试实现体量略高于最初 420-480 行目标：其中相当部分是 fill/capture 共用安全传输和浏览器守卫的抽取。继续硬拆会把同一条「浏览器 → 一次性桥 → 密封 put」信任链切碎；download 仍另开后续切片。
- `PutInput.Value` 现有 put API 使用 Go string，和普通 `easyGet put` 一样无法承诺 Go  heap 上所有副本都可零化；capture 保证桥内 `[]byte`、子进程 stdout/stderr buffer 与 runner持有的明文切片按所有权清零，但不重写已合并的 put API。
- 无 broker/CF worker 协议变更；`mode=put` 继续禁止外层 target/field/租约。审批端能解密封 payload 后看到 `origin=browser-capture:<origin>`。
- 测试里的 sentinel 全是假值；不要把真实 token/凭据写进测试或 PR 文案。

## 测试方式
宿主没有 Go，统一用 docker 镜像；重任务按仓库约定套 `/home/ubuntu/handoff-files/heavy.sh`：

```sh
docker run --rm -v "$PWD":/src -w /src eu-go-test:local go test -count=1 ./cli ./cli/cmd/easyget
node --check cli/browser_common.mjs
node --check cli/fill_inject.mjs
node --check cli/capture_extract.mjs
go test -tags egolite_e2e -run "^$" ./cli/cmd/easyget
```

## 后续切片
1. download 流捕获：CDP `Browser.setDownloadBehavior` 定向到 OS-controlled private temp root、Playwright `download` 流直传、`download.delete()`、绝不落 `~/Downloads`、artifact path 必须位于私有目录内。
2. `credentials_capture` MCP 工具：薄封装 capture，不增加任何明文返回路径。

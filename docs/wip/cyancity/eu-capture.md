# WIP: easyGet capture 浏览器取回（stacked slices）

## 需求与意图
给 agent 一个和 `easyGet fill` 对称的反向安全原语：agent 先导航到凭据展示页，仓库内受测代码再把唯一可见的 selector 值送入端到端加密 `put`。明文不得进入 argv、stdout、stderr、日志或模型上下文。

这个 stacked slice 在 `CaptureBridge` 之上加入 selector runner 和浏览器提取脚本；CLI wiring、E2E 和文档收尾分后续小 PR。download 与 clipboard 不在本组切片内。

## 当前状态
- [x] `CaptureBridge` 严格接收一次性捕获体与 metadata（上一 slice）。
- [x] `Capture` runner 校验 item/purpose/origin/selector/space/put metadata，私有 workdir 只写 config、nonce file 和脚本，不回显 ego-browser 原始 stdout/stderr。
- [x] `capture_extract.mjs` 校验 agent-owned page、精确 origin、导航守卫、唯一可见元素；值只 POST 到 loopback bridge。
- [x] 捕获后通过注入的 `CaptureSubmitter` 进入现有 put trust chain；结果只含白名单 metadata。
- [x] 单元测试覆盖 runner mock submit、category inference 前置校验和子进程输出零回显。

## 后续切片
1. `easyGet capture` CLI wiring 与 agent skill/PARITY。
2. sealed put 集成、Ego Lite tagged E2E fixture 与最终交接文档。

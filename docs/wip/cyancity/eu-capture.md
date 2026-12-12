# WIP: easyGet capture 浏览器取回（stacked slices）

## 需求与意图
给 agent 一个和 `easyGet fill` 对称的反向安全原语：agent 先导航到凭据展示页，仓库内受测代码再把唯一可见的 selector 值送入端到端加密 `put`。明文不得进入 argv、stdout、stderr、日志或模型上下文。

首个 stacked slice 只落地 `CaptureBridge` 传输/校验原语；runner、CLI、E2E 和文档收尾分后续小 PR。download 与 clipboard 不在本组切片内。

## 当前状态
- [x] `CaptureBridge` 复用共享单用 loopback transport，接收恰好一个 UTF-8 无 NUL、非空、≤128KiB 的捕获体。
- [x] metadata 走 base64url JSON header，严格拒绝未知/大小写错误键、错误 mode、非唯一 match、origin mismatch、非法 filename。
- [x] 成功后立即关闭桥，`Take` 只有一次地移交字节所有权；超时/拒绝/关闭会尽力清零未取走字节。
- [x] 单元测试覆盖一次性、超时、熔断、严格 metadata、坏 body 和 origin mismatch。

## 后续切片
1. capture runner + selector extraction script。
2. `easyGet capture` CLI wiring 与 agent skill/PARITY。
3. sealed put 集成、Ego Lite tagged E2E fixture 与最终交接文档。

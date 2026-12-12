# WIP: easyGet capture 浏览器取回（stacked slices）

## 需求与意图
给 agent 一个和 `easyGet fill` 对称的反向安全原语：agent 先导航到凭据展示页，仓库内受测代码再把唯一可见的 selector 值送入端到端加密 `put`。明文不得进入 argv、stdout、stderr、日志或模型上下文。

这个 stacked slice 把已有 capture runner 暴露成 `easyGet capture` CLI，并同步 agent-facing 使用约束；sealed put 集成、Ego Lite tagged E2E fixture 与最终交接文档在下一小 PR。download 与 clipboard 不在本组切片内。

## 当前状态
- [x] `easyGet capture <item> --origin <url> --selector <css> --space-id <id> --for ...`。
- [x] 支持 `--page`、`--filename`、`--content-type`、`--field auto|password|note`、`--category`、`--aliases`、`--on-conflict`、`--expect-intake-fingerprint` 与常见 broker/token/proxy/config flags。
- [x] stdout 只输出 whitelist JSON；stored/skipped 后更新本机 items 名缓存。
- [x] `skills/easy-unlocker/SKILL.md` 与 `docs/PARITY.md` 已登记 selector-only 边界。

## 后续切片
1. sealed put 集成测试、Ego Lite tagged E2E fixture 与最终交接文档。

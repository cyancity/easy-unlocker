# WIP: Desktop mode=put 批准端写入（分支: cyancity/eu-desktop-put-approval）

## 需求与意图
让已解锁的桌面批准端接住 `easyGet put`：新增条目按负责人拍板免人工批准自动入库并向手机发审计推送；`skip` 不落库只回 skipped receipt；`fail` 冲突明确拒绝；覆盖已有条目一律不在桌面放行，留给 Android 手机指纹批准。

## 安全边界
- 桌面只用解锁后内存中的 `vault_key + vault_id` 派生 intake 私钥；requester 永远拿不到 vault key 或 approver 令牌。
- put payload 只在内存解开；不入日志、不进 stdout、不给前端。审批回执只含 item/field/action/vault_rev。
- 新增入库后上报 `/v1/audit/vault-write` 的 metadata-only 审计（无 value、filename、content_type）。
- 桌面不实现覆盖批准：这不是能力缺失的妥协，而是「覆盖必须手机生物识别」的刻意边界。

## 当前状态
- [x] 解锁后自动登记/轮换租户 `intake_pub`（异键替换显式 `replace:true`）。
- [x] 后台 pending 轮询自动处理 mode=put，按 request_id 防重入；put 不再弹桌面通知打扰。
- [x] 新增自动调用 shared `vaultwrite` 入库，保留 category/aliases/filename/content_type/origin metadata，随后上报审计并密封 `put_receipt`。
- [x] `skip` 返回 metadata-only skipped receipt；`fail` 冲突、坏信封、过期 payload、item mismatch 拒绝；overwrite 留给手机。
- [ ] 本地/CI 全量 Desktop 测试与 Windows 编译。

## 取舍
- `on_conflict=fail` 的冲突目前以 deny 结束请求；协议首版没有 conflict receipt action，不为一处 UX 扩大 wire schema。
- 审计上报失败不会回滚已写入的 vault（也无法回滚）；Broker request_id 幂等吸收正常重试，桌面只记录无敏感信息失败事实。

# WIP: Android mode=put 批准端写入（分支链: cyancity/eu-android-put-*）

## 需求与意图
让 Android 批准端接住 `easyGet put`：全新条目按负责人拍板免人工批准自动入库，并立刻收到 metadata-only 审计推送；`skip` 不落库只回 skipped receipt；`fail` 冲突明确拒绝；覆盖/修改已有条目必须每次用新鲜强生物识别在手机上确认，成功后吊销该条目旧租约再回执。

## 分支与依赖
这条链叠在 Android v2 改版链 `cyancity/android-redesign-5e-auth` 上，因为待批准页、设置页和库同步代码正在那条链里整体替换；不按旧 UI 重写一遍再制造冲突。当前拆分：

1. `cyancity/eu-android-put-wire`：X25519 box 解封、intake key 派生/登记、strict put payload 与 pending 线格式。
2. `cyancity/eu-android-vault-write-sync`：`expected_rev` 写入提交、409 合并重放、legacy broker fail-closed、vault-write audit data-only 推送接收。
3. `cyancity/eu-android-put-processor`：自动新增、skip/fail、覆盖写入、租约吊销、audit-before-receipt 与内存 completion 幂等恢复。
4. `cyancity/eu-android-put-approval-ui`：后台自动处理、待批准卡 preview/动作、通知/深链入口的强生物识别门禁。

## 安全边界
- put value 只在解锁后的批准端内存里出现；不进日志、通知、剪贴板、UiState、Broker 明文字段或 receipt。
- payload 用 `easy-unlocker/v1/put/<request_key>` 绑定解封；receipt 用 request_id 绑定回请求方一次性 `seal_public_key`，approve 必须显式携带 `decision_kind="put_receipt"`。
- 审计事件和推送只含 item/field/action/vault_rev/设备元数据；没有 value、文件内容或 filename。锁屏公开通知不显示设备/条目。
- 覆盖只走 `processApproved`；该入口在 ViewModel 里 fail-closed 要求 `via == biometric`，密码、PIN、通知栏或自动后台路径都不能放行。
- completion 按 pairing+vault+request 分区并绑定 request_key、密封 payload SHA-256、vault_id 与 item/field，落盘到私有 journal（`put-completions.json`，24 小时/128 条修剪）：vault commit 后、audit/receipt 完成前进程重启，重试逐项对齐绑定后才续发回执，换 payload 直接拒绝；`request_key` 终态消费仍有内存集合，重启窗口由 Broker 的 15 分钟终态防重放与 journal 共同覆盖。

## 关键语义
- 覆盖时非空 aliases 是完整替换列表；空/省略表示保留原 aliases。
- 提交不在本地先生效：先按 `expected_rev` 推远端，409 就重拉、CRDT 合并、在合并后的明文上重放 mutation，远端接受后才采纳本地明文。老 Broker 不报 rev 时 put mutation 在上传前 fail-closed。
- 自动路径先在当前本地明文上预检已有条目冲突：覆盖等待手机时不会每次轮询都同步/上传无关本地改动；若本地视图陈旧，最终 mutation 仍会在预提交合并后重判。
- vault commit 后顺序固定：added 先上报 vault-write 审计；updated 先吊销该 vault_item_id 的租约（旧租约若缺 vault_item_id，再按条目名列表逐条按 id 吊销）；二者完成后才发送密封 receipt。audit/receipt 网络失败用 completion（内存+journal）恢复，不二次写库；审计/回执/吊销遇网关永久拒绝（400/403/404/409，审计 409 视为已上报）清 completion 停止重试。卡片「存入/覆盖」标签基于本地列表仅供预读，处理器以合并后最新明文重判为准。
- 合并结果里如果目标值已不在（并发编辑获胜），不发送成功 receipt，留在暂态重试/人工处理，避免把并未生效的写入确认给 agent。

## 测试方式
在 `android/` 下用宿主脚本（会注入 x86 JDK/qemu 与 heavy 槽位）：

```sh
/home/ubuntu/eu-gradle.sh --x86 :app:testDebugUnitTest   --tests 'io.github.cyancity.easyunlocker.crypto.BoxPayloadTest'   --tests 'io.github.cyancity.easyunlocker.crypto.IntakeKeyTest'   --tests 'io.github.cyancity.easyunlocker.data.PutProtocolTest'   --tests 'io.github.cyancity.easyunlocker.data.PutWireTest'   --tests 'io.github.cyancity.easyunlocker.data.PutApprovalProcessorTest'   --tests 'io.github.cyancity.easyunlocker.DiskWriteNotificationTest'
/home/ubuntu/eu-gradle.sh --x86 :app:testDebugUnitTest :app:assembleDebug
```

## 接手注意
- 不要把这条链 rebase 到旧 main Android UI 上；先等 v2 改版链落地或按 coordinator 指示普通级联合并。
- 不要恢复 `android.util.Base64`：本地 JVM/Robolectric 单测没有 Android framework 实现，wire 层使用 `java.util.Base64` URL-safe/no-padding，同时保留标准 base64 解码兼容。
- 不要把 filename/content/value 加进 audit、推送 data payload、通知或 receipt。

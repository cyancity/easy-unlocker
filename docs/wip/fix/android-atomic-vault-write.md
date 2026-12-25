# android-atomic-vault-write（YW #78）

## 目标
Android 端 `vault.eu1` 所有落盘路径改为安全原子写；导入/新建中途被杀可恢复；空/坏/截断库不导出、不上传；保留 #98/#100 的密码包提交、换库令牌、覆盖确认与旧恢复码核对逻辑。不改 vault.eu1 / password.wrap 格式、同步协议，不动 HistoryStore / PairingStore / KeystoreWrap.wrap 的另单待办。

## 实现要点
- `VaultRepository.kt`
  - `create()`、`save()`、`persist()` 统一走 `encodeVaultBytes` + `stageVaultBytes` + `replaceStagedVault`：同目录 `vault.eu1.<随机>.tmp` 写入 + flush + `fd.sync`，校验临时文件内容与预期字节一致后 `renameTo` 原子替换，目录 fsync 失败按 `PasswordWrap` 约定吞掉；失败清理临时文件，旧文件不动；启动/写入前清理自己的残留 `.tmp`。
  - `save()`：先收尾残留导入标记（收尾失败直接报错不写库）；要求 `vault.eu1` 存在；解析并校验结构后**用当前内存钥匙实际解密 + 宽松解码**盘上库，解不开/不存在不写、不新建、不换盐；写入沿用盘上 salt/ops/memKiB。
  - `create()`/`importBytes()` 共用两阶段导入标记 `vault.import.pending`（原子写，记录 old/new vault SHA-256 和旧 password.wrap / vault.wrap SHA-256）：先写 pending -> 原子改名新库 -> 改 committed -> 只清当前哈希仍等于旧哈希的旧密码/指纹包 -> 确认都处理完再删标记。改名提交后后续致命错误立即 `lock()` 清内存钥匙并抛 `VaultImportCommittedException`（提示固定「已导入，请用新库的恢复码重新解锁」）。
  - 启动构造恢复：pending+当前==old（含首次安装 old=无）只删标记保留旧包；pending+当前==new 或 committed 只按旧包哈希清并删标记；新旧都对不上只删标记不动认证包；`consumeRecoveredImportCommitted()` 给 ViewModel 一次性补网关待确认标记。旧==新时保留旧认证包。
  - `exportIfUnlocked()` / `exportBytes()`：校验非空、`VaultCodec.parseFile` 字段/base64 长度合法，解锁态再用当前钥匙实际解密并 `decodePlain(strict=false)`；坏内容抛 `VaultFileCorruptedException`（「密码库文件损坏」）。`mergeRemote()` 本地快照不合格直接抛错（VaultSync 归 `Failed`），不再返回 `Rejected`。
- `AppViewModel.kt`：启动消费 `recoveredImportCommitted` 补 `markAllGatewaysPending()`；导入/新建捕获 `VaultCommittedException` 时标记网关待确认、切回解锁页并显示固定提示。
- `MainActivity.kt`：保存导出和分享导出都先 `vm.exportVault()` 校验成功后，才打开/写入目标文件。
- `PasswordWrap.kt` / `KeystoreWrap.kt`：补 `contentDigest()` / `clearAndVerify()`，清理旧认证包后确认文件真被删掉；测试可注入删除失败。

## 测试
- 新增 `android/app/src/test/java/.../data/VaultStorageSafetyTest.kt`（20 例）：丢失库文件不换盐、钥匙不匹配拒写、写一半/临时文件损坏/目录 fsync 失败、导入各类失败旧库旧认证不动、首次安装/普通导入崩溃各阶段与重启恢复、旧包删不掉保存被拒及恢复、标记删除失败后新密码不被旧标记清掉、改名失败后旧密码仍可用、committed 标记在库哈希再变后仍按旧包哈希清、坏/空/截断/篡改内容不导出不上传且同步 Failed、老库升级、库文件消失新建后网关只走覆盖确认不静默覆盖。
- 新增 `android/app/src/test/java/.../VaultStorageUiSafetyTest.kt`（4 例）：损坏库提示「密码库文件损坏」且原文件字节不变、提交后出错锁界面并显示「已导入，请用新库的恢复码重新解锁」、缺库进 Setup、启动恢复补网关待确认。
- 先红后绿：`saveWithMissingVaultFileMustNotCreateNewSaltVault` 在未修代码上先跑失败（`expected java.lang.Exception to be thrown, but nothing was thrown`），修后通过。
- 全量验证：`ANDROID_HOME=/home/yolooo/Android/Sdk ./gradlew :app:testDebugUnitTest :app:assembleDebug --offline --rerun-tasks` 通过，26 个测试类共 268 例（原 244 + 新 24）0 失败，Debug APK 62,097,816 字节。

## 未验证 / 后续
- 未在真机/模拟器上做 UI 手工点击和真实崩溃注入；只做了单测与 Robolectric。
- 未发新版、未合并主分支；分支待双人复审。
- 另行待办：`KeystoreWrap.wrap` 非原子写、`HistoryStore`/`PairingStore` 非原子写、`README` 提到的其他非库文件。

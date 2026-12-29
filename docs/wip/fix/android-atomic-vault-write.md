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
- 全量验证：`./gradlew :app:testDebugUnitTest :app:assembleDebug --offline --rerun-tasks` 通过，26 个测试类共 290 例（原 244 + 首轮新 24 + 复审整改新 22）0 失败，Debug APK 62,097,816 字节。

## 未验证 / 后续
- 未在真机/模拟器上做 UI 手工点击和真实崩溃注入；只做了单测与 Robolectric。
- 未发新版、未合并主分支；分支待双人复审。
- 另行待办：`KeystoreWrap.wrap` 非原子写、`HistoryStore`/`PairingStore` 非原子写、`README` 提到的其他非库文件。

## 复审整改（#1600 必改 4 条 + A-F）
- **写 committed 失败/收尾未完成（必改 1）**：解锁（恢复码/密码/指纹）、导出、同步前都先尽力按 `vault.import.pending` 收尾一次，失败不挡恢复码解锁；`pending + 当前库 == newVaultSha` 即使补写 committed 失败也按已提交继续清旧包。旧密码/旧指纹打不开当前库统一报「这个密码或指纹打不开当前密码库，请改用恢复码解锁」，只有文件空/截断/坏 JSON/字段坏才报「密码库文件损坏」。标记未清完或坏标记隔离后，导出与同步（`exportIfUnlocked`/`mergeRemote`/`passwordWrapJson`）都不带本机密码包；解锁/同步收尾清包后刷新界面 `hasPassword`/`canFingerprint`。
- **空盐备份（必改 2）**：`importBytes` 改用严格的 `parseVaultFileOrThrow`，盐为空或只有空格都在替换前拒绝，原库字节不变。
- **新建覆盖（必改 3）**：`create()` 锁内第一步发现 `vault.eu1` 已存在直接拒绝（「密码库已存在，不能覆盖新建」）；两条旧测试改为各自新目录/清空沙箱。
- **导入输错恢复码（必改 4）**：改报「恢复码不对，或备份文件已损坏」，不再透出英文 GCM 错误；恢复码解锁失败改中性提示「恢复码不对，或密码库文件已损坏」。
- **A**：老库补 `vault_id` 落盘失败不再挡住打开，内存先带新 id，下次解锁/保存再补写。
- **C**：坏标记分两类——内容坏（坏 JSON/缺字段/非法 state）改名隔离为 `vault.import.pending.quarantine-*.bad`；读不出保留原标记下次再试。两类都放行保存，都不自动清密码包/指纹包；隔离/读不出期间不外传密码包，用户重设或清除密码后解除。正常 pending/committed 标记收尾失败仍报错拒绝保存，保持原约束。
- **D**：用恢复码打开的库若旧密码仍能解开旧密码包但钥匙不同，`changePasswordWithOldPassword` 允许重设为当前库密码（否则无强指纹用户无法改密码）。
- **E**：解密/解析路径不再捕 `Throwable`，内存不足（`OutOfMemoryError`）不当成文件损坏；只捕 `Exception`。
- **F**：PR 正文移除本机家目录路径。
- 新增测试 22 例（仓储 18 + 界面 4）：改名临时文件消失仍保旧库（防「先删再写」退化）、改名失败重启旧密码可用、密码/指纹坏文件提示、恢复码输错提示（解锁/导入/界面）、空盐备份拒绝、四种新建覆盖场景、重复导入保留旧凭证、新旧哈希对不上不动凭证、导入尾部失败锁库、写 committed 失败不重启的旧密码/指纹提示+新恢复码+旧包清理+空网关空密码包+已有正确包不变、同步前收尾与抑制密码包、老库补 id 写失败仍打开、OOM 不报损坏、坏标记隔离/隔离失败/读不出、恢复码打开后旧密码重设、提交后界面 hasPassword 刷新。

## 已知问题 / 另单
- 真机、真实断电、真实指纹、真机双窗口、真实网关仍待发版前真机清单验证；保存变慢约 15%–50% 也放真机清单。
- 损坏页加「从备份恢复」、解锁中库文件消失提示、本地库坏时同步先验本地：另开单，不在本次。
- `KeystoreWrap.wrap`、`HistoryStore`、`PairingStore` 非原子写：另单。

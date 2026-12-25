# 放宽自动上锁：没指纹时改用解锁密码

状态：PR 已开，等 CI + 审查。基分支 `main`，分支 `fix/android-autolock-loosen-password-fallback`。

## 背景

#95 给主干补了「放宽自动上锁必须先验一次指纹」。但设备没有可用指纹时，它只弹一句「请先在系统设置里录入指纹」就拒绝——这类用户永远改不了档位。设计师定：没有可用指纹时改用保险库解锁密码验证。

## 目标行为

| 场景 | 行为 |
| --- | --- |
| 有可用指纹 | 与 #95 完全一致：先 `BiometricPrompt`（`requireBiometric = true`），过了才落地；文案与弹出时机不变 |
| 没有可用指纹 | 弹解锁密码框：标题「放宽自动上锁」、说明「改成「<目标档位名>」前先输一次解锁密码」、按钮「确认」「取消」 |
| 取消 / 输错 | 档位不变；输错时**弹层里**亮出「密码不对，请再试一次」（再用键盘一输入就清掉），框开着让重输。不用 Toast：主机端到端验收里 Toast 被弹层盖住，四帧截图都看不到 |
| 输对 | 生效，写 `VaultSession.autoLock.timeout` + `SharedPreferences`，重开 App 仍是新档位 |
| 改严 / 点同一档 | 立即生效，不弹任何验证 |

原来那句「放宽自动上锁要先验一次指纹，请先在系统设置里录入指纹」删了。

## 实现

- `data/AutoLock.kt`：新增 `AutoLockProof`（NONE / BIOMETRIC / PASSWORD，`of(via)` 只把 via 映成 BIOMETRIC 或 NONE）和 `AutoLockChanger`——改档位的唯一入口，纯逻辑、不碰 Android。`proofFor` 定这次要过哪道：不更宽 → NONE；有可用指纹 → BIOMETRIC；没有 → PASSWORD（`PASSWORD` 只是告诉界面去要解锁密码，**不是能过闸的凭据**）。`blockedReason` 只认指纹，永远不放行 `PASSWORD`；密码那道走 `passwordError`，验过之后由 VM 直接落地。
- `data/BiometricCheck.kt`：「有没有可用强指纹」只此一处判断，VM 的闸和 `MainActivity` 的指纹弹层共用同一个 authenticators 和同一个函数，避免一边说有、一边说没有导致静默不弹。
- `AppViewModel.kt`：`autoLockChange` 用 `current = state.autoLock`、`hasBiometric = BiometricCheck`、`verifyPassword = repo.verifyPassword(it)` 接线。`setAutoLock(value, via)` 只把 via 映成指纹或无，闸不过只 toast、不动值；密码验过后直接 `commitAutoLock`，不经 `blockedReason`。新增 `autoLockProofFor`、`askAutoLockPassword`、`cancelAutoLockPassword`、`confirmAutoLockPassword`（密码在后台线程校验，结果回主线程落地）。若界面说指纹用不了、闸这边却还看到可用指纹，`askAutoLockPassword` 会 toast 一句而不是静默什么都不做。`UiState.autoLockPasswordTarget` 只放目标档位，密码不进 state；`scrubForLock` 会清掉它。
- `MainActivity.kt`：`onAutoLock` 按 `vm.autoLockProofFor(choice)` 分三路；`confirmBiometric` 新增 `onMissingBiometric`，只有传了它的调用方（就是这处）在没指纹时改走别的路，其他 `requireBiometric` 调用（覆盖条目、签租约、落盘）行为不变。
- `ui/SettingsPanes.kt` / `ui/AppScreen.kt`：`AutoLockPasswordSheet` 与它的弹层、返回键处理。错误字是弹层自己的常驻行（`error` 参数），输入框同步标红；密码只活在 Compose 的 `remember` 里（不是 `rememberSaveable`），交出去后立刻清空。
- `VaultSession.resetForTests()`：单测每个用例要一块新库、一套新的上锁计时，进程级单例得能重来。
- `app/build.gradle.kts`：加 Robolectric 4.14.1 + `androidx.test:core`，`unitTests.isIncludeAndroidResources = true`——这单要真跑 `AppViewModel`（SharedPreferences、主线程回调），不能只测纯函数。

## 密码校验复用了什么

`VaultRepository.verifyPassword`（`android/app/src/main/java/io/github/cyancity/easyunlocker/data/VaultRepository.kt:160`，实现见 `:160-172`）：拿密码解一层 `password.wrap`（Argon2id + AES-GCM），再和内存里的库钥匙做 `MessageDigest.isEqual` 常数时间比对。批准页的密码兜底用的也是它。没有另存密码、没有存哈希、没有明文比对。

## 没指纹又没设解锁密码

开一个永远输不对的框没有意义：`askAutoLockPassword` 直接提示「这台手机没有可用指纹，也还没设解锁密码：先到设置里设一个解锁密码」，不动档位。

## 限流

这个 App 的解锁页本来就没有连续输错限流（全仓库没有 attempts / 冷却相关代码），密码这条路也就沿用现状：不限。`noRateLimitToday` 用 5 次连错后仍可输对来钉住这个事实，将来加了限流这条测试会失败提醒改这里。

## 安全审查修复（按审查意见补齐）

- **换/清/首次设置解锁密码强制验身（封死无指纹下覆写密码绕过放宽自动上锁与 `approveRequestWithPassword`）**：
  - 移除 `VaultRepository` 与 `AppViewModel` 上无验身的裸 `setPassword` / `clearPassword`；
  - 更换/清除已有解锁密码：必须验旧密码或强指纹（忘了旧密码可通过强指纹清除后重设）；**恢复码不能绕过旧密码**（换/清界面不再提供恢复码入口，仓储层同样拒绝），无可用强指纹时只认旧密码；系统锁屏绝不可用于更换或清除已有密码；
  - 尚未设密码的首次设置：须通过**强指纹**、**系统锁屏**（无锁屏设备 fail-closed 不放行）或**恢复码**；
  - `approveRequestWithPassword` 校验途中锁库（哪怕随后重新解锁）作废，不再拿旧校验结果去批准；
  - `completeOnboardingWithPassword` 仅限 `Screen.SetupSecurity` 且尚未设密码时放行，已有密码必须走验证；
  - 建库 / 导入 `.eu1` / 恢复码解锁无密码库后的 `Screen.SetupSecurity` 引导流程（`completeOnboardingWithPassword`）由 `VaultRepository.setInitialPasswordInOnboarding` 单独放行，并在设完、跳过或锁库时立即撤回授权；
  - 验证与写入在 `VaultRepository` 层原子衔接，引入 `unlockEpoch` 与一次性 `PasswordOsAuthChallenge`（不靠外部 `via` 字符串传凭据），中途锁库、取消或验错绝不写 `password.wrap`、绝不触发 `pushVaultQuiet()`；
  - `password.wrap` v1 JSON 格式与 `VaultSyncer` 多设备同步协议完全不变。
- **放宽自动上锁异步竞态修复**：
  - `confirmAutoLockPassword` 落地前同时校验 `repo.isUnlocked()`、`lockGen`、`autoLockPasswordTarget == target` 以及请求序号 `autoLockPasswordReqSeq`；验证途中取消、锁库或换目标档位一律静默丢弃。

## 复审修复（第二轮）
- **必改 1：已解锁后查看/清理旧明文恢复码也必须验身**：`RecoveryStorage.evaluateLegacyAccess` 不再因 `isUnlocked` 直接放行——有密码先验旧密码或强指纹，没密码先验系统锁屏（device credential），没有可用系统认证（无锁屏）才维持带 `noLockscreenNote` 的直接放行；锁着时的老路径不变。新增仓库一次性凭证 `LegacyRecoveryChallenge`（绑定 repo 实例、类型、`unlockEpoch`，外部无法伪造，成功/失败/取消即 consumed，锁库作废），仓库亲自按凭证读出旧恢复码；`AppViewModel.openLegacyRecoveryMigration(authVia)`（只信 via 字符串的旧入口）移除，`readLegacyRecoveryForMigration` 改为 `internal readLegacyRecoveryAfterVerifiedAccess`；已解锁有密码时新增 `LegacyRecoveryAuthSheet` 小弹层（旧密码明文只活在弹层里，强指纹走强指纹挑战），错误提示在弹层内。导入/恢复码解锁/onboarding 流程未动。
- **必改 2：密码包锁外算、回锁内校验 + 原子写**：`PasswordWrap` 拆出 `encrypt`（只算 v1 JSON，派生密钥清零，不碰盘）与 `writeContent`（同目录临时文件 → flush/fsync → 原子改名，失败清理临时文件，旧文件原样保留）；`changePasswordWithOldPassword`、`setInitialPasswordInOnboarding`、`changePasswordWithRecoveryCode`、`changePasswordWithOsAuth` 四处共用：锁内取当前钥匙副本+解锁代次+`password.wrap` 摘要，锁外跑 Argon2id/恢复码派生/新包计算，回锁内再查 `shouldCommit()`、钥匙同一把、代次与包摘要未变才原子写入。`clear` 路径仍只在锁内做 `shouldCommit()` 检查后删文件。
- **顺手改**：删除已有密码时走不到的 RECOVERY_CODE 换/清分支及回调链（`clearPasswordWithRecoveryCode`、`onClearWithRecoveryCode` 等），保留首次设置的恢复码入口；已有密码的 KDoc/subtitle/报错文案去掉“可用恢复码验证”，加“忘了旧密码：先导出密文备份，再导入它并填恢复码，即可重设。”并由 `PasswordSheetTest` 断言；补 `approveRequestWithPassword` 途中锁库、自动上锁取消后重选同档位等测试。

## 复审修复（第三轮）
- **必改：没密码没锁屏直接放行前核对旧恢复码属于当前库**：新增 `VaultRepository.verifyRecoveryCodeForCurrentVault` / `legacyRecoveryBelongsToCurrentVault`（只读，用当前 `vault.eu1` 自己的盐、ops、memKiB 派生后实际解密，钥匙与明文清零，不写盘不改库）。`AppViewModel.openLegacyRecoveryWithoutAuth` 在后台线程核对：通过才打开旧恢复码弹层；解不开则弹层保持关闭、`legacyRecoveryCodeRevealed` 为空、只提示「这份旧恢复码不属于当前的库」，也不允许删除；回主线程前核对锁库代次/库状态未变。已解锁和锁着两种「没密码没锁屏」都走这一条。导入/恢复码解锁/onboarding 流程未动。
- **锁屏状态三态**：`BiometricCheck` 新增 `DeviceCredentialStatus`（AVAILABLE / NOT_SET_UP / UNKNOWN）与 `deviceCredentialStatus`，只有系统明确返回 `BIOMETRIC_ERROR_NONE_ENROLLED` 才是 NOT_SET_UP；其余错误码、状态不明和抛异常都是 UNKNOWN。`RecoveryStorage.evaluateLegacyAccess` 改收三态，新增 `REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED`；`AppViewModel.deviceCredentialStatus` 可注入，直接放行只认 NOT_SET_UP，UNKNOWN 时提示「暂时无法确认系统锁屏状态，请稍后再试」且不放行（MainActivity 同步处理）。原有 `deviceCredentialAvailable` 基于三态实现，行为不变（只认 AVAILABLE）。
- **写成功如实显示**：换密/清密/恢复码设密/指纹或系统锁屏设密的 `main.post` 里，写盘成功（`res == true`）不再因锁库代次或弹层序号直接 return，改为如实更新 `hasPassword`、收掉弹层、清错误/busy 并提示「已更新/已清除/已设置」；`pushVaultQuiet()` 仍只在仍解锁且未换代次时立即做（已锁库则留到下次开库 `openVault` 的 `syncVault`）。失败路径仍按原逻辑：仍解锁且弹层序号匹配才在弹层里报错，否则只 toast；`res == false`（取消未写入）不提示成功。
- **测试补强**：新增 `VaultRepository.preparedWrapGateForTest`（新包算完、回锁内提交前调用），取消/重试用例改在真的算完之后取消；`approveRequestWithPasswordLockDuringVerificationDoesNotApprove` 改为真正选好条目 + 本机假网关，先验证对照组真能批准成功，再测校验途中锁库不批准、哪怕随后重解锁；新增 `AppViewModel.passwordWriteDoneGateForTest` 复现写成功后、提示前取消/锁库。
- **顺手**：`PasswordWrap.writeContent` 入口清理同目录残留的 `password.wrap.*.tmp`；删除只剩测试在用的 `RecoveryStorage.resolveLegacyMigrationDecision`（及 `LegacyMigrationDecision`、`AUTH_*` 常量），把有意义的锁着状态断言迁到 `evaluateLegacyAccess`。

## 复审修复（第四轮）
- **必改 1：归属核对接入所有查看路径并逐文件核对**：仓库新增 `VaultRepository.readVerifiedLegacyRecoveryForCurrentVault()`，返回 `LegacyRecoveryVerificationResult(code, verifiedPaths, foreignPaths)`；external 与 internal 两份旧明文文件逐一读取，各自用当前 `vault.eu1` 文件自己的盐、ops、memKiB 派生后实际解密验证（复用 `codeUnlocksVault`，派生钥匙与明文清零、只读不写盘）；`readLegacyRecoveryAfterVerifiedAccess` 改为只返回核对通过的 code，不再裸读第一份非空；`legacyRecoveryBelongsToCurrentVault` 改走同一方法。`AppViewModel` 四条入口（旧密码 `submitLegacyRecoveryOldPassword`、强指纹/系统锁屏 `confirmLegacyRecoverySystemAuth`、没密码没锁屏 `openLegacyRecoveryWithoutAuth`；原 `openLegacyRecoveryAfterVerifiedAuth` 移除）统一在后台线程调用它，回主线程落地前核对 `lockGen`、`legacyRecoveryReqSeq`（pending 存下发起时 seq）、解锁态及密码/指纹状态，防止锁库/换库/取消后旧结果落地。两份内容不同时只显示能解开当前库的那条；`deleteLegacyRecoveryFiles` 对每份文件重新核对后再逐一清零删除，只删核对通过的文件，不属于当前库或删除失败的保留并列入 `foreignPaths`/`legacyRecoveryForeignPaths`，界面在弹层与提示里说明「有旧恢复码文件不属于当前的库，未删除，请核对后手动处理」；归属失败统一提示「这份旧恢复码属于以前的库，不属于当前的库」。
- **必改 2：用 KeyguardManager.isDeviceSecure 判锁屏三态**：`BiometricCheck.deviceCredentialStatus` 先读 `KeyguardManager.isDeviceSecure`：明确 false 直接 `NOT_SET_UP`（不管 canAuthenticate 回 1/12 等错误码，修复安卓 12 起 PreAuthInfo 顺序变化导致没设锁屏一直提示稍后再试）；明确 true 再要求 `canAuthenticate` 返回 `BIOMETRIC_SUCCESS` 才 `AVAILABLE`，其余/失败 → `UNKNOWN`；取不到 KeyguardManager 服务或抛错 → `UNKNOWN`（fail-closed）。纯函数注入点 `deviceCredentialStatusFrom(keyguardSecure, canAuthenticateResult)` 与 `deviceCredentialStatusOf(keyguardSecure, query)`；`deviceCredentialAvailable` 等原有用法行为不变。
- **顺手改**：
  1. `landPasswordWriteSuccess(gen, seq, toast)` 只有仍解锁且 `lockGen`、`passwordSheetReqSeq` 与发起请求一致且弹层还开着，才关闭弹层并清 error/busy；用户已关掉/新开弹层或中途锁库时只照常更新 `hasPassword` 与提示，不动新弹层状态。
  2. `hasPassword` 不再由调用方写死 true/false，`landPasswordWriteSuccess` 与引导设密成功等处直接读 `repo.hasPassword()`。
  3. `legacyRecoveryChecking` 接到界面：横幅按钮核对期间显示「正在核对…」并禁用点击，另显示「正在核对旧恢复码是否属于当前的库，请稍候…」；VM 与 MainActivity 入口在核对中防重复触发。
  4. 归属失败文案统一为「这份旧恢复码属于以前的库，不属于当前的库」（替换原「这份旧恢复码不属于当前的库」）。

## 验证
- 第四轮：`cd android && ANDROID_HOME=/home/yolooo/Android/Sdk ./gradlew :app:testDebugUnitTest :app:assembleDebug --offline --rerun-tasks`：`BUILD SUCCESSFUL`，230 个用例全过，`tests=230 failures=0 errors=0 skipped=0`，`app-debug.apk` 62,015,896 字节。本轮新增 `LegacyRecoveryOwnershipTest`（5 个：导入 B 并设密码后旧密码/强指纹/系统锁屏已解锁/锁着四条路径都拿不到 A 的旧恢复码且旧文件字节不变、不能删；external 错 internal 对只显示并只删 internal；external 对 internal 错只显示并只删 external；两份都不对不显示不删、两份都对全显示全删；写密码成功不关用户新开的弹层且照常提示并更新 hasPassword）；新增 `LegacyRecoveryBannerTest`（2 个：核对中显示「正在核对…」且点击被禁用/吞掉，空闲可点）；改写 `RecoveryStorageTest.deviceCredentialStatusIsThreeStateAndNeverTreatsErrorsAsNoLockscreen` 覆盖 isDeviceSecure false + 1/12 等码 → NOT_SET_UP、true + 成功 → AVAILABLE、true + 失败 → UNKNOWN、null/抛错 → UNKNOWN；更新 `PasswordChangeSecurityTest` 旧文案断言为「这份旧恢复码属于以前的库，不属于当前的库」。
- 第三轮：`cd android && ANDROID_HOME=/home/yolooo/Android/Sdk ./gradlew :app:testDebugUnitTest :app:assembleDebug --offline --rerun-tasks`：`BUILD SUCCESSFUL`，223 个用例全过，`tests=223 failures=0 errors=0 skipped=0`，`app-debug.apk` 61,999,512 字节。
- 第三轮新增/改写用例：`PasswordChangeSecurityTest` 22 个（新增 `legacyRecoveryDirectPathRejectsCodeFromAnotherVaultWhenUnlockedOrLocked`、`legacyRecoveryDirectPathAllowsOwnCodeAndRejectsUnknownLockStatus`、`passwordChangeCancelledAfterNewWrapPreparedDoesNotReportSuccess`、`passwordWriteSuccessStillShownWhenLockedOrCancelledBeforeMainCallback`；改写 `approveRequestWithPasswordLockDuringVerificationDoesNotApprove`、`passwordChangeCancelledWhileComputingNewWrapLeavesWrapUntouched`、`passwordChangeCancelledThenRetriedDoesNotWriteStalePreparedWrap`、`unlockedLegacyRecoveryRequiresVerificationAndNeverTrustsAuthViaString`）；`RecoveryStorageTest` 14 个（新增 `deviceCredentialStatusIsThreeStateAndNeverTreatsErrorsAsNoLockscreen`，三态覆盖 `evaluateLegacyAccess`，删掉 `resolveLegacyMigrationDecision` 的断言）。反向验证：把「直接放行前核对属于当前库」临时去掉，`legacyRecoveryDirectPathRejectsCodeFromAnotherVaultWhenUnlockedOrLocked` 立刻转红；把批准途中的锁库/请求仍在校验去掉，`approveRequestWithPasswordLockDuringVerificationDoesNotApprove` 立刻转红。
- 上一轮记录（已并入上面的总数）：218 个用例全过，`failures=0`。
- 本轮新增用例：`PasswordChangeSecurityTest` 增加 7 个（`autoLockCancelThenRetrySameTargetOldRequestIgnoredNewRequestApplies`、`approveRequestWithPasswordLockDuringVerificationDoesNotApprove`、`passwordChangeCancelledWhileComputingNewWrapLeavesWrapUntouched`、`passwordChangeCancelledThenRetriedDoesNotWriteStalePreparedWrap`、`passwordChangeLockedWhileComputingNewWrapDoesNotApplyEvenAfterReunlock`、`passwordWrapWriteFailureKeepsOldWrapIntact`（注入临时文件失败/改名前失败 + 非 root 只读目录）、`unlockedLegacyRecoveryRequiresVerificationAndNeverTrustsAuthViaString`）；`RecoveryStorageTest` 增加 2 个（`legacyRecoveryOldPasswordChallengeIsOneTimeAndNeverReusable`、`legacyRecoverySystemAuthChallengesBindKindStateAndLock`），并更新旧行为的断言；`PasswordSheetTest` 断言“忘了旧密码”提示文案。
- 上一轮记录（已并入上面的总数）：195 个用例全过，`failures=0`（含新加的弹层层级用例）。
- 新增 `AutoLockPasswordSheetTest`（2 个，Robolectric + Compose UI test）：弹层层级里真能查到「密码不对，请再试一次」那行字，没错时不显示。之前它在 state 之外、走 Toast，已经被端到端验收判过。
- 新增 `AutoLockLoosenPasswordFallbackTest`（11 个，Robolectric，真 `AppViewModel` + 真 `VaultRepository`）：无指纹时问密码、取消不变、输错时错误字和弹层同时在且不靠 Toast、再输入清掉错误字、错后输对生效、输对后新开 VM 仍读到新档位、改严不弹验证、有指纹时只认指纹（密码/设备锁屏/空手都被拒且不开密码框）、`setAutoLock(更宽, VIA_PASSWORD)` 晃不过闸、密码不进 state 也不落盘、无指纹无密码时的提示。
- 改前红：新 API 还不存在，编译直接失败（`Unresolved reference: autoLockProofFor / confirmAutoLockPassword / AutoLockProof …`），见 PR 描述。
- 反向验证：把接线临时改成 `verifyPassword = { true }`，4 个用例立刻转红（输错不再被拒），说明测试真的在走密码校验，不是自证。
- 与本次无关的老毛病：`VaultSyncTest` 偶尔挂 `org.bouncycastle.crypto.InvalidCipherTextException: mac check in GCM failed`（每次挂的用例不同，在未改动的 4b6ecde 基线上也能复现，约三次一次），本单不处理。

## 没做的

- 没起模拟器、没做 UI 手点验收（本机是负责人主机，模拟器禁用；按安排由虚拟机上的同事做）。
- 密码框的视觉细节（间距、字号）照搬设置页 `PasswordSheet` 的写法，没有视觉评审。
- iOS 没动。

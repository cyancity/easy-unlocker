# 自动上锁「放宽要验指纹」移植到主干

状态：PR 已开，等 CI + 审查。基分支 `main`，分支 `fix/android-autolock-loosen-biometric`。

## 背景

主干上设置页的「自动上锁」选完直接生效（`AppViewModel.setAutoLock`），把锁库时间改长、改成「直到关闭 App」都不用验证。这道闸只在安卓改版堆顶分支 `cyancity/android-redesign-5e-auth`（PR #71）里：放宽前要按一次指纹，收紧不用。

## 本次做的事

- 从 `main` 拉新分支，按 #71 的写法把这唯一一道闸移植过来，代码尽量逐字一致，改版分支以后合进 `main` 时少冲突。
- `data/AutoLock.kt`：加 `AutoLockTimeout.isLooserThan`（`millis` 为空即「直到关闭 App」算最松），并把 `DEFAULT` 的注释补上「升级后第一次读到的默认值不算放宽、不弹验证」。主干已有的 `detailFooter` 不动（那是改版的界面改动，不属于这道闸）。
- `AppViewModel.kt`：`setAutoLock(value, via)` 先过 `autoLockBlockedReason(from, to, via)`，被拒就只弹提示不落地；`via` 由界面在指纹通过后传进来。
- `MainActivity.kt`：设置页 `onAutoLock` 选到更松的一档时先 `confirmBiometric(requireBiometric = true, strongMissing = …)`，通过后才调 `vm.setAutoLock(choice, via)`；收紧或点同一档直接生效。
- 指纹不可用：沿用应用里其他敏感操作的现成做法（`requireBiometric = true` + `strongMissing`），提示「放宽自动上锁要先验一次指纹，请先在系统设置里录入指纹」后不动原值，没有另造规则。
- 测试：搬来 #71 的 `data/AutoLockLoosenTest.kt`（枚举层），另加 `AutoLockBiometricGateTest.kt`（ViewModel 层：没按指纹放宽被拒、按过指纹放行、收紧直接生效、设备密码/密码不算指纹、点同一档与升级默认值不拦）。
- `docs/PARITY.md` 那一行补上这条闸。

## 验证

- `./gradlew :app:testDebugUnitTest --offline`：180 个用例全过，`failures=0`。
- 与 #71 的关系：同一道闸，#71 是改版堆顶分支里的版本；改版合入 `main` 时以 #71 为准，这单只保证主干先有闸。

## 没做的

- 没合并 PR，没碰改版那组分支。
- 没在模拟器上手点一遍（纯逻辑 + 编译验证；指纹弹窗走的是应用里已有的 `confirmBiometric` 路径）。

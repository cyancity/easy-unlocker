# Windows 起模拟器不再把终端拽到前台

状态：PR 已开，等 CI + 审查。基分支 `main`，分支 `feat/android-emu-start-windows`。

## 问题

负责人投诉：Windows Terminal 最小化着还被反复拉到前台。抓到是 `android-sdk` 的 `emulator.exe`。

原因：`emulator.exe` / `adb.exe` 是控制台程序。从没有控制台的上下文（Git Bash 的 `nohup`、agent 的命令工具）拉起时，Windows 会给它新建一个控制台窗口；默认终端是 Windows Terminal 的话，这个新控制台就会把终端唤到前台。`-no-window` 只管模拟器画面，管不了控制台。

## 改了什么

- 新增 `android/scripts/emu-lib.ps1`：用 `CreateProcess` + `CREATE_NO_WINDOW` 起子进程，
  进程连控制台都不分配，所以不存在能抢焦点的窗口；stdout/stderr 写到日志文件（没有就给 NUL）。
  只把日志这一个句柄放进继承白名单（`PROC_THREAD_ATTRIBUTE_HANDLE_LIST`）——否则模拟器会继承
  调用方的 stdout 管道并且一直握着，`cmd | tail` 这类调用永远等不到 EOF（这是开发中实际踩到的坑，
  第一版会挂住不返回）。adb 也走同一条隐藏路径（它自己还会 fork adb server）。
- 新增 `android/scripts/emu-start.ps1`：`-Avd` / `-Port` / `-Sdk` / `-TimeoutSec` / `-NoWait`。
  参数带 `-no-window -no-audio -no-boot-anim -no-snapshot-save -gpu host -cores 2 -memory 2048`，
  等 `sys.boot_completed`，打印 GLES 行确认走的是宿主 GPU。PID 写 `%TEMP%\easy-unlocker-emu-<port>.pid`，
  日志写 `%TEMP%\easy-unlocker-emu-<port>.log`。端口已有别人的模拟器时直接报错，不动它。
- 新增 `android/scripts/emu-stop.ps1`：只认上面那个 PID 文件，`adb -s emulator-<port> emu kill` 优雅停，
  超时才按该 PID 杀进程树；没有 PID 文件就什么都不做（不会误伤别人的 5554 / 5556）。
- `scripts/emulator.sh`：Windows（MSYS/MINGW/CYGWIN）上 `start` / `stop` 转交给这两个 ps1，
  老入口也不会再走 `nohup`。
- `AGENTS.md`、`docs/AGENTS-SETUP.md`：写清只准用脚本、不准 nohup / 直接 `emulator.exe`、
  按自己的 PID 停别人的不许动；并写入「主机 YOLO 不许跑模拟器」的现行规定（见下）。

## 整机只许一个模拟器、用完即关、不抢焦点不发声（负责人 2026-12-13 补）

- `emu-start.ps1` 起之前先看 `adb devices` 和 `emulator.exe` / `qemu-*` 进程：已经有模拟器（不管是谁的）
  就直接拒绝并列出它，要排队就 `-WaitSec <秒>`（默认 0，直接拒）。不会为了自己起去停别人的。
- 用完立即 `emu-stop.ps1 -Port <同一端口>` 按自己的 PID 关掉，不留后台。
- 自验 / 验收脚本一律不许抢焦点、不许发声：模拟器固定带 `-no-window -no-audio`，外层进程也不分配控制台。
- 当下整机的模拟器名额给 #95（自动上锁指纹闸）验收用，其他任务不抢。

## 自验（本机，2026-12-13 07:15 前后，主机被封模拟器之前）

前台窗口用 `user32!GetForegroundWindow` + `GetWindowTextW` + 进程名读，另起一个隐藏采样进程每 2 秒采一次。

```
[fg] before-emu-start  hwnd=0x30F1E78 pid=12416 proc=Cindy title=Cindy
[fg] after-emu-start   hwnd=0x30F1E78 pid=12416 proc=Cindy title=Cindy
[fg] after-adb-shell   hwnd=0x30F1E78 pid=12416 proc=Cindy title=Cindy
[fg] after-emu-stop    hwnd=0x30F1E78 pid=12416 proc=Cindy title=Cindy
```

启动 + boot + 3 次隐藏 adb shell + 3 次直接 `adb.exe` shell + 停，全程采样 29 个点，全部是同一条：
`hwnd=0x30F1E78 pid=12416 proc=Cindy title=Cindy`（`uniq -c` 只有一个结果）。模拟器 32 秒 boot 完成，
`GLES:` 行是 `Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 3070/PCIe/SSE2)`，
用的是宿主 GPU，不是 SwiftShader。直接调 `adb.exe` 在这台机器上这次也没弹窗，所以没有另做 adb 包装脚本，
脚本内部的 adb 调用已经是隐藏方式。

另外用同一套隐藏方式起一个子进程读 `GetConsoleWindow()`，返回 `0`：证明子进程没有分配控制台，
也就没有能被 Windows Terminal 接管的窗口（比只看前台窗口更硬）。

## 主机封模拟器（2026-12-13 07:31 发现）

`C:\Users\yolo\workspace\.tools\android-sdk\emulator` 被王牌管家改名成 `emulator.blocked-on-host`，
里面 `README-BLOCKED.txt` 写：负责人定安卓模拟器和 UI 验收一律不许在主机 YOLO 上跑，只许在
`testvm-win11` 或 `omini` 上跑；恢复要负责人或豆包同意。没有动它，也没有把它改回来。

这解释了自验之后的所有启动失败：本机 SDK 已经没有 `emulator.exe`，脚本会退到
`%TEMP%\android-sdk` 那个残缺 SDK，起出来的进程无声退出。已在 `Resolve-EuSdk` 里加了
`emulator.blocked-on-host` 检测：碰到就直接报「这台机器不许起安卓模拟器」并说明恢复条件，
不再悄悄换一个残缺 SDK。`scripts/emulator.sh` 的 Windows 转交路径也验证过会报同一句。

## 主机硬门（2026-12-13 负责人定，王牌要求落地）

模拟器和 UI 验收只许在测试虚拟机 `testvm-win11` 或 `omini` 上跑，主机 YOLO 上一律不许。
已经落到脚本里的硬门（没有绕过参数）：

- `android/scripts/emu-start.ps1`：`$env:COMPUTERNAME -ieq 'YOLO'` 就打印原因 + `exit 1`，
  在解析 SDK / 起进程之前。
- `scripts/emulator.sh start`：同样机器名直接拒（`stop` / `status` / `shell` 不拦）。
- `scripts/e2e-phone.sh`（adb UI 验收驱动库）：在主机上一 source 就拒。
- 自检 `android/scripts/check-emu-gate.ps1`：只调门、不起模拟器；在主机上跑应得 PASS，
  非主机打印跳过并 exit 0。主机上原始输出：

```
--- emu-start 原始输出 ---
这台机器（YOLO）不许起安卓模拟器：负责人 2026-12-13 定，模拟器和 UI 验收只在测试虚拟机 testvm-win11 或 omini 上跑。本脚本不会在这里启动任何进程。
--- emu-start 退出码：1 ---
PASS: 主机 YOLO 上 emu-start.ps1 立刻拒绝（exit=1），没起任何模拟器进程。
```

## 没做的

- 前台窗口自验按王牌要求不做了（等虚拟机修好再说），不在主机上验任何前台读数。
- 只一个模拟器的拒绝分支：只在“检测”层面验过（造一个叫 `qemu-system-x86_64.exe` 的假进程，
  `Get-EuEmulatorOccupancy` 能报出名字 + pid，收掉后回到 0）；没有真起第二个模拟器去试拒绝
  （主机已封，而且起第二个本身就违反这条规矩）。
- 没在 `testvm-win11` / `omini` 上跑过（主机被封，这台机器没有别的 Windows 目标）；封禁后没有完整
  boot 过一次（封禁前的完整 boot 用的就是同一个 ps1），封禁后只验到“正确报错、不起进程”。
- 没有碰 5554 / 5556。自验只用 5558，验完按自己的 PID 文件停掉。自验期间那两台消失了，不是本单停的
  （我只对自验端口的 PID 文件动手）；时间上和主机封模拟器前后脚，到底属于封禁执行还是它们自己的
  负责人，从这边无法确认。

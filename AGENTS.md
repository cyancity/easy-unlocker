# easy-unlocker — Agent 指引

编码助手入口：[`docs/AGENTS-SETUP.md`](docs/AGENTS-SETUP.md)（安装、配置、构建、发布全流程）。

要点速记：

- 禁止把 pairing token、恢复码、密钥写进对话/commit/日志；取凭据走 `easyGet`，不落盘。
- 不在 main 上改代码；新功能开 `.worktree/<slug>` 分支。
- 双端规则：功能/协议改动必须同步 [`docs/PARITY.md`](docs/PARITY.md)（双端需求树）。
- Broker 双实现（Go + CF worker）必须同改，见 `docs/PLAN.md` 坑16。
- 分支开发维护 `docs/wip/` 交接文档。
- 安卓模拟器和 UI 验收不许在主机 YOLO 上跑（负责人 2026-12-13 定：只在测试虚拟机 `testvm-win11` 或 `omini` 上跑，原因：主机上跑模拟器会打满 CPU、抢走焦点）。本机 SDK 里的 `emulator` 已改名 `emulator.blocked-on-host`，从机制上禁止在这里起模拟器，别改回来；要恢复得负责人或豆包同意。
- 脚本里已经上了硬门：`COMPUTERNAME` 是 `YOLO` 时 [`android/scripts/emu-start.ps1`](android/scripts/emu-start.ps1)、`scripts/emulator.sh start`、`scripts/e2e-phone.sh` 一律打印原因并直接退出，没有绕过参数。主机上允许跑的自检只有 `android/scripts/check-emu-gate.ps1`（只验这道门，不起模拟器，应该 PASS）。
- 在允许的 Windows 机器上起模拟器（[`android/scripts/emu-start.ps1`](android/scripts/emu-start.ps1)，`-Avd`/`-Port`；必带 `-gpu host`，SwiftShader 是 CPU 软渲染会把宿主 CPU 打满）——不准 `nohup`、不准直接调 `emulator.exe`：emulator.exe / adb.exe 是控制台程序，从没有控制台的上下文（Git Bash 的 nohup、agent 工具）拉起时 Windows 会新建一个控制台窗口，默认终端是 Windows Terminal 就把终端从后台拽到前台——`-no-window` 只管模拟器画面，管不了控制台。
- 整机同时只许一个模拟器（负责人 2026-12-13）：`emu-start.ps1` 发现已有模拟器（不管是谁起的）直接拒绝，要排队就加 `-WaitSec <秒>`；不许为了自己起而停别人的。用完立即 `emu-stop.ps1 -Port <同一端口>` 按自己的 PID 关掉，不留后台。自验 / 验收脚本不许抢焦点、不许发声（模拟器固定 `-no-window -no-audio`）。

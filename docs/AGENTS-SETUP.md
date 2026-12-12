# Agent 安装与配置

> 本文给编码助手。人读项目说明请看仓库根 [`README.md`](../README.md)。
>
> **禁止**：把 pairing token、恢复码、密钥、`google-services.json`、FCM 服务账号写进对话、commit、日志或 `--for` 以外的命令输出。取 token 时用命令替换，不要 `cat` 后回显。
>
> **不要做**（除非用户这轮明确要求）：改 `main`、部署/重启 Broker、改 `Notifications.CHANNEL_ID`（当前 `unlock_v2`）、改 Broker 协议或密码学、给 iOS、接 Bitwarden/autofill。
>
> **双端规则**：Android/iOS 双端并行开发。任何功能面或协议面的增删改，必须同 commit 或紧随更新 [`PARITY.md`](PARITY.md)（双端需求树）——一端先做了就标对面缺口，保证 iOS 追进度时能看到差距。Broker 双实现（Go + CF worker）同理，见 PLAN.md 坑16。

Broker 用你部署的那台（自建见 [`DEPLOY.md`](DEPLOY.md)），本文统一写 `https://broker.example.com`。新功能在仓库内 `.worktree/<slug>` 开分支，不要直接改 `main`。

---

## 1. 装 `easyGet`

### 1.1 直接下 release（**默认走这条**）

不要为了拿一个二进制去 clone + 编译。每次 main 合并都会打 release。

```bash
os=$(uname -s | tr 'A-Z' 'a-z')
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
curl -L -o /tmp/easyGet "https://github.com/cyancity/easy-unlocker/releases/latest/download/easyGet-${os}-${arch}"
install -m 755 /tmp/easyGet ~/.local/bin/easyGet
easyGet --help          # 英文说明；能打出来即为当前版本
```

指定版本把 `latest/download` 换成 `download/<tag>`。

Windows 原生环境使用 PowerShell 安装，不要运行上面的 `uname` / `install` 命令：

```powershell
$installer = Join-Path $env:TEMP 'easy-unlocker-install.ps1'
Invoke-WebRequest 'https://raw.githubusercontent.com/cyancity/easy-unlocker/main/scripts/install.ps1' -OutFile $installer
powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installer
& (Join-Path $env:LOCALAPPDATA 'Programs\easy-unlocker\easyGet.exe') --version
```

安装脚本下载 `easyGet-windows-amd64.exe` 或 `easyGet-windows-arm64.exe`，优先放到用户 PATH，避免仍然调用旧目录里的二进制。新开的终端才能看到持久 PATH 更新。需要确认时用 `Get-Command easyGet -All`，只检查命令路径，不读取配置内容。源码维护者可传 `-BinaryPath <已构建的 exe>`。

`v2026.09.16` 及更早的 Windows 二进制缺少原生支持，会报 `cannot read easy-unlocker config`，`--exec` 也不可用。先更新二进制，不要把配置改成公开可读来规避错误。

同一 release 里还有 `broker-linux-arm64`（部署用）、`easy-unlocker-debug.apk`（手机用）、`easy-unlocker-desktop-windows-amd64/arm64.exe`（桌面端）、`SHA256SUMS`（校验）。

#### 桌面客户端（Windows）

```powershell
$installer = Join-Path $env:TEMP 'eu-desktop-install.ps1'
Invoke-WebRequest 'https://raw.githubusercontent.com/cyancity/easy-unlocker/main/scripts/install-desktop.ps1' -OutFile $installer
powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installer            # 装 + 开始菜单快捷方式 + App Paths + 卸载项
powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installer -Startup  # 同上，另加登录自启动（托盘常驻推荐）
```

装完开始菜单搜 `easy-unlocker` 打开，`Win+R` 输 `easy-unlocker` 也行；卸载加 `-Uninstall`（配置与库缓存保留在 `%APPDATA%\easy-unlocker`）。要点：

- **必须 `-tags desktop,production` 构建**（`go build` 裸编会弹 Wails 错误框）；版本号 `-ldflags -X main.version=<tag>` 注入，`easy-unlocker.exe --version` 可查。
- **DPI manifest 在 `desktop/rsrc_windows_{amd64,arm64}.syso`**（PerMonitorV2 + 图标）。没它进程是 DPI-unaware，高缩放屏上位图拉伸、布局错位。改图标/manifest 后用 `rsrc` 重生成两个 syso 并提交。
- 源码本地构建：`(cd desktop && go build -trimpath -tags desktop,production -ldflags "-H windowsgui" -o easy-unlocker.exe .)`；前端无构建步骤（`frontend/dist` 手写 `index.html`/`style.css`/`ui.js`/`app.js`/`approve.js`）。

装完照 2 节写配置。手机装 APK：

```bash
curl -L -o /tmp/easy-unlocker.apk "https://github.com/cyancity/easy-unlocker/releases/latest/download/easy-unlocker-debug.apk"
adb install -r /tmp/easy-unlocker.apk    # 装完杀掉 App 再打开
```

### 1.2 从源码编译（改代码时）

需要本机 Go。二进制 **不要提交**（`dist/` 已 gitignore）。

```bash
cd <repo>
make build
# 或：
go build -trimpath -o dist/easyGet ./cli/cmd/easyget
```

确认是当前源码编出来的（旧二进制没有 `seal_public_key`，手机会报「没有传输公钥」）：

```bash
./dist/easyGet ping
# 未配置时会连默认 127.0.0.1:8787，失败也没关系，至少二进制能跑
```

可选：`./scripts/install.sh` 会把 `easyGet` 装到 `~/.local/bin/easyGet`，并写配置。需要环境变量 `EASY_UNLOCKER_BROKER_URL` 和 `EASY_UNLOCKER_PAIRING_TOKEN`。它还会往**当前工作目录**的 `AGENTS.md` 追加一段「需要凭据时只调用 easyGet」——那是给**调用方项目**的，不是本仓库的本文。

再可选：`EASYGET_SKILL_DIR=<skills 目录> ./scripts/install.sh` 会顺手把 `skills/easy-unlocker/SKILL.md` 装进去（如 `~/.claude/skills`、`~/.config/devin/skills`）——给按 skill 描述自动触发的 agent 用，装了它，agent 在「需要凭据」的场景会主动想到 easyGet。

### 1.3 发版（维护者）

**main 每次合并后跑一次**，否则别的机器只能现场编译：

```bash
bash scripts/release.sh            # 打当天 tag vYYYY.MM.DD，同日再打是 -2、-3
bash scripts/release.sh --no-apk   # 更新 CLI / Broker，原样复用上一版 APK
```

会交叉编译 `easyGet`（darwin/linux/windows × arm64/amd64）、`broker-linux-arm64`、APK，附 `SHA256SUMS`，用 `gh release create` 发布。要求：在 main、工作区干净、与 origin 一致、`gh` 已登录；打 APK 还要求 `android/app/google-services.json` 与 `android/local.properties` 存在。`--no-apk` 从上一版下载已有 APK 并在说明中标注来源，避免 `latest/download/easy-unlocker-debug.apk` 失效；首次发版必须构建 APK。

不在 CI 里做的原因：APK 必须带 `google-services.json`（gitignore），且 CI 的 debug 签名与你本机不同，`adb install -r` 会签名冲突。

---

## 2. 配置 CLI

`easyGet` 读配置的顺序：`--config` → 环境变量 `EASY_UNLOCKER_CONFIG` → `~/.config/easy-unlocker/config`。环境变量会覆盖文件：

| 变量 | 作用 |
|---|---|
| `EASY_UNLOCKER_BROKER_URL` | 你的 Broker，如 `https://broker.example.com` |
| `EASY_UNLOCKER_PAIRING_TOKEN` | 配对令牌，只存在本机 |
| `EASY_UNLOCKER_REQUESTER` | 可选；默认本机用户名@主机名 |
| `EASY_UNLOCKER_ALLOW_HTTP` | 可选；设为 `1` 才允许非本机的 `http://` Broker（默认只接受 https，本机 127.0.0.1/localhost 除外） |

Broker 地址必须是 `https://`；`http://` 只对本机地址放行，否则设备令牌会明文过网。

Unix 配置文件权限必须是 `0600`（其它用户位必须为 0，否则 `easyGet` 拒绝读取），目录建议 `0700`。Windows 使用 NTFS ACL，`pair` 自动设置私有权限；读取时允许当前用户、SYSTEM 和 Administrators，拒绝其它主体的访问授权。不要对 Windows 配置套用 Unix mode 位。

```bash
umask 077
mkdir -p ~/.config/easy-unlocker
chmod 700 ~/.config/easy-unlocker

# pairing token：在你部署 Broker 的 .env 里。只在自己终端取值，不要打印、不要贴进对话
# 推荐写法：手机 App 生成配对码，走 easyGet pair（见下）；下面是手动写配置的兜底
umask 077
cat > ~/.config/easy-unlocker/config <<EOF
broker_url=https://broker.example.com
pairing_token=<你的 pairing token>
EOF
chmod 600 ~/.config/easy-unlocker/config

./dist/easyGet ping
# 成功：正常：Broker 可达
```

更省事的路：不用手动搬 pairing token——在手机 App → 设置 → 设备 中，可以生成 10 分钟配对码走 `easyGet pair --broker <url> --code <码>`，也可以复制「推送式加入链接」直接在新机器上跑：

```bash
easyGet join https://broker.example.com/j/<join_id>
# 或安装并接入一步完成：
./scripts/install.sh --join https://broker.example.com/j/<join_id>
```

终端会显示 6 位校验码（SAS），在手机 App 核对一致并生物识别批准后，`easyGet` 会自动把 `broker_url` 和 `pairing_token` 无损写入配置（保留已有的 `requester`、`lease` 等键）。Windows 可用 `install.ps1 -Join https://broker.example.com/j/<join_id>`。

配置文件还支持可选 `lease` 键（默认关闭，即每次都「仅这次」），例如 `lease = 2h`（支持 `0`/`15m`/`2h`/`8h`），或按次传 `--lease <duration>`。批准后的租约值仅驻留本机 `easyGet agent` 内存（Unix 走私有目录 AF_UNIX + Linux `SO_PEERCRED` / macOS `LOCAL_PEERCRED` 同 UID 校验，Windows 走私有目录 ACL，不落盘），可用 `easyGet lease ls` 查看、`easyGet lease revoke --all` 撤销。`--lease-scope here` 仅作为防止误跨项目复用的护栏，并非安全边界（`cwd` 由客户端上报且同 UID 进程可自由 `chdir`）。

### 项目多条目批量运行（`.easyget` + `easyGet run`）

项目需要多条密钥时，在项目根写一份 `.easyget` 清单（不含任何密文，可入库）：

```ini
OPENAI_API_KEY = openai
DEPLOY_KEY = deploy field=note
```

运行 `easyGet run --for '跑项目集成测试' -- pytest` 时，`easyGet` 向上查找 `.easyget`，优先复用未过期的本机内存租约，只对缺失项发起一次 `#bundle` 批量请求，批准后直接把多条环境变量注入子进程（不经 shell）。

token 拿不到时停下来问用户，不要扫全盘找。

### 发一条请求

`--for` 必需，并且**必须选一种放出方式**：`--write-to`（落盘）或 `--exec`（不落盘），二者互斥。默认 TTL 300 秒，上限 3600。

```bash
# 1) 落盘：整文件写入（会留在本机）
./dist/easyGet env MY_API_KEY \
  --write-to /tmp/easy-unlocker.env \
  --for '说明用途' \
  --ttl 3600

# 1b) 落盘单键更新：只原子更新 .env 里的指定键，原样保留其它行与注释
./dist/easyGet env WEBHOOK_SECRET \
  --write-to /path/to/app/.env \
  --write-env-key WEBHOOK_SECRET \
  --for '更新本地桥接配置中的 Webhook 密钥'

# 2) 不落盘：值只交给子进程
./dist/easyGet env MY_SERVICE_TOKEN \
  --exec 'python run.py' \
  --for '跑一次性脚本'
```

**怎么选**（手机批准页会把后果写给你看，用户据此确认）：

| 情形 | 用哪个 |
|---|---|
| 程序从环境变量读密钥；跑完就不要了 | `--exec`（不落盘） |
| 需要给程序一个**文件路径**（oci 的 `key_file`、`ssh -i` 这类） | `--exec` + `$EASYGET_SECRET_FD` |
| 确实要整文件落盘留在本机 | `--write-to`（会落盘，覆盖整个文件） |
| 只需要更新已有 `.env` 里的单个键 | `--write-to <path> --write-env-key <KEY>`（会落盘，临时文件+原子替换、私有权限、保留其它行，每次必经手机确认且不支持 `--lease`） |
| 私钥类（PEM、私钥文件） | 优先 `--exec`；非要落盘时让用户知道 |

**值在备注里还是密码里**：每条凭据分两栏——「密码」放短值（token、密码），「备注」放长文本（SSH 私钥、整段 `.env`）。不给 `--field` 时批准端自己挑：有密码放密码，没密码放备注。

值明明存在备注里、却因为同一条目还填了密码而放错了栏，用 `--field` 点名：

```bash
./dist/easyGet env MY_SERVICE_TOKEN \
  --field note \
  --exec 'python run.py' \
  --for '跑一次性脚本'
```

`--field` 只接受 `password`（短值）或 `note`（长文本）。它只是一张建议——批准页上照样能切栏，放出去的是哪一栏用户看得见。

`--exec` 里子进程能拿到：

| 变量 | 内容 |
|---|---|
| `EASYGET_SECRET` | 值的本体；用 `--env-name MY_KEY` 可改名 |
| `EASYGET_SECRET_FD` | Unix 为 `/dev/fd/3` 匿名 fd；Windows 为当前用户私有的临时文件路径，子进程结束后删除。给必须吃文件路径的工具 |
| `EASYGET_ITEM` | 这次的条目名 |

`--exec` 会**原样透传子进程退出码**。Unix 写入临时载体后立即 unlink；Windows 在子进程启动前关闭写句柄，保留私有文件供 PowerShell、.NET、Python 等程序读取，退出后删除。异常终止或断电可能留下 Windows 临时载体。两种平台均不承诺物理磁盘没有残留块。

Windows 的 `--exec` 使用 `cmd.exe` 语法，变量写成 `%EASYGET_SECRET_FD%`。外层使用 PowerShell 不会改变这件事。需要 PowerShell 时把代码写入 `.ps1`，再显式调用：

```powershell
easyGet env MY_API_KEY --env-name MY_API_KEY --exec 'python run.py' --for '运行一次性脚本'
easyGet env MY_API_KEY --exec 'powershell.exe -NoProfile -File job.ps1' --for '运行 PowerShell 脚本'
```

`job.ps1` 内用 `$env:EASYGET_SECRET` 或 `$env:EASYGET_SECRET_FD`，不要在外层提前展开凭据变量。Windows 路径可直接传给 `--write-to`，无需转换为 `/mnt/c/...`。

落盘时成功只打印 `已完成`，值在 `--write-to` 文件里（Unix `0600` / Windows 私有 ACL；配合 `--write-env-key <KEY>` 时仅原子更新该键并保留原文件其余行）。不要 `cat` 该文件到对话。

拒绝 / 过期 / 失败：非零退出。`easyGet` 发起请求时携带幂等键 `request_key`，代理或网络中途掐断长轮询后会在 Broker 的 15 秒断线宽限期内自动重连续等原请求，不会在手机端重复弹窗；若代理空闲超时频繁掐线且本机可直连 Broker，可加 `--no-proxy`（或 `EASYGET_NO_PROXY=1`）。

条目名只是请求提示，不必和库里名称相同；对不上时用户在手机上手选。

### 不知道条目名时

`easyGet list` 打本机缓存的条目名（只有名字和别名，没有任何值），不需要批准、不联网。stdout 一行一条、别名跟在括号里；缓存时间和陈旧提示走 stderr。

```bash
./dist/easyGet list
# my-api-key (OPENAI_API_KEY)
# my-service-token
```

**缓存是告示牌，不是账本。** 手机上的库才是唯一权威，它随时可能加过、删过、改过名：

- 用户口头给你的名字，**直接请求**。名字不在名单里**不等于**条目不存在，不要据此回「没有这个条目」。
- 要一份新的用 `easyGet list --refresh`。那是一次真请求：手机会弹通知、要一次指纹，所以别每次取用前都刷。
- 缓存文件 `~/.config/easy-unlocker/items.json`（`0600`，与 `config` 同目录，跟随 `--config` / `EASY_UNLOCKER_CONFIG`）。删掉它不影响取件。
- `#items` 是刷新名单用的保留条目名，不能当条目名或别名。

> **`--refresh` 需要新版 App。** 老 App 不认识 `#items`，会把它当普通请求渲染，用户手选一条凭据点了批准就会放出一条真值；CLI 会把这种情况认出来并拒绝——**不落盘、不打印**，只报错，但那次批准白费了。先升级手机上的 App 再用 `--refresh`；只读缓存的 `easyGet list` 没有这个前提。

### SSH 登录（短时证书）

```bash
./dist/easyGet ssh my-ssh-ca --for '登录服务器跑诊断'
# 手机批准 → 证书 + 临时身份落 ~/.ssh/
ssh -i ~/.ssh/easy-unlocker-my-ssh-ca user@host
```

- `<ca-item>` 是库里**当 CA 用的那条条目**（备注/密码栏里是一把 OpenSSH ed25519 私钥），不是目标主机名；对不上照旧手选。
- 手机签的是**证书**，CA 私钥永远不出手机；目标机要先把 CA 公钥写进 `TrustedUserCAKeys`。
- `--ssh-user`（默认本机用户名）指定登录账号；`--cert-ttl`（默认 300，上限 86400）指定证书有效期。**证书只在 SSH 握手那一刻校验**——已建立的会话不会因为证书过期而断开，`--cert-ttl` 是「批准后多久内要发起登录」的窗口，不是会话最长时长。
- 证书不是秘密但 CA 私钥是：不要 `cat` 任何私钥文件。

> **`easyGet ssh` 需要新版 App。** 老 App 会把 sign 请求当普通放出渲染——用户若手选到 CA 条目点批准，**CA 私钥本身会被封出去**。升级 App 前不要跑这个命令。

---

## 3. 构建并安装 App

### 3.1 Android

包名：`io.github.cyancity.easyunlocker`。用 Android Studio **打开 `android/` 目录**（不是仓库根）。JDK 17，minSdk 28。

锁屏通知需要 `android/app/google-services.json`（gitignore）：Firebase 控制台里加一个**包名等于 `io.github.cyancity.easyunlocker`** 的 Android 应用，下载的 json 放这个位置。包名对不上 `processDebugGoogleServices` 会直接报错；缺这个文件 App 仍能用，但没有后台/锁屏通知，只能前台轮询。详见 [`FCM.md`](FCM.md)，**不要把 JSON 贴进对话或提交**。

```bash
test -s android/app/google-services.json && echo 'google-services: present'
```

`android/local.properties` 也 gitignore，内容一行即可：

```
sdk.dir=/Users/<you>/Library/Android/sdk
```

命令行构建：

```bash
cd android
./gradlew :app:assembleDebug
adb devices -l
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

覆盖安装后请用户杀掉再打开一次。APK 和 `dist/` 都不入库。

**模拟器（Windows 宿主）**：主机 YOLO 上**不许**起模拟器（负责人 2026-12-13 定：只在测试虚拟机 `testvm-win11` 或 `omini` 上跑，因为在主机上会打满 CPU、抢焦点）；本机 SDK 里的 `emulator` 已改名 `emulator.blocked-on-host`，从机制上禁止——别改回来。

脚本里已经上了硬门：`$env:COMPUTERNAME` 是 `YOLO` 时，`android/scripts/emu-start.ps1`、`scripts/emulator.sh start` 会直接打印原因并退出 1，没有绕过参数；`scripts/e2e-phone.sh`（adb UI 验收驱动库）在主机上一 source 也直接拒。主机上可以跑的自检：

```powershell
# 只验这道门，不起模拟器；期望输出 PASS、exit 0
powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/check-emu-gate.ps1
```

在允许的 Windows 机器上用 [`android/scripts/emu-start.ps1`](../android/scripts/emu-start.ps1)，别手敲 emulator 命令，也别用 `nohup`。

```powershell
# 起（整机已经被别人占着时直接拒绝；要排队加 -WaitSec 600）
powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/emu-start.ps1 -Avd eu_test -Port 5558
# 用完马上停（只停自己的 PID 文件，不误伤别人）
powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/emu-stop.ps1 -Port 5558
```

整机同时只许一个模拟器（负责人 2026-12-13）：`emu-start.ps1` 会先看 `adb devices` 和
`emulator.exe` / `qemu-*` 进程，已经有模拟器（不管是谁的）就拒绝并列出它；不许为了自己起而停别人的，
要排队就加 `-WaitSec <秒>`。用完立即 `emu-stop.ps1` 关掉，不留后台。自验 / 验收脚本不许抢焦点、
不许发声（模拟器固定带 `-no-window -no-audio`）。

为什么不再 `nohup emulator ...`：`emulator.exe` / `adb.exe` 是控制台程序，从没有控制台的
上下文（Git Bash 的 nohup、agent 的命令工具）拉起时 Windows 会为它新建一个控制台窗口，
默认终端是 Windows Terminal 的话就会把终端（哪怕最小化着）拽到前台。`-no-window` 只关
模拟器自己的画面，关不掉这个控制台。脚本用 `CreateProcess` + `CREATE_NO_WINDOW` 起进程，
连控制台都不分配；PID 写在 `%TEMP%\easy-unlocker-emu-<port>.pid`，日志写在
`%TEMP%\easy-unlocker-emu-<port>.log`。`scripts/emulator.sh` 在 Windows 上也已转交给这套脚本。

必须带 `-gpu host`：SwiftShader 是 CPU 软渲染，冷启动能把宿主 CPU 打满
（实测峰值 421% 单核）。`-cores 2` 把峰值压到 240% 单核。起来后确认一行：

```
GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 3070/...)
```

看到 NVIDIA 才算走通宿主 GPU。宿主加速靠 WHPX（`emulator -accel-check` 报 usable），
所以 x86_64 镜像不是纯软件模拟。

没装过 SDK 的话（Windows）：

```bash
# cmdline-tools 解压到 $ANDROID_SDK_ROOT/cmdline-tools/latest
sdkmanager "platform-tools" "platforms;android-35" "build-tools;35.0.0"
sdkmanager "emulator" "system-images;android-35;google_apis;x86_64"
avdmanager create avd -n eu_test -k "system-images;android-35;google_apis;x86_64" --device pixel_6
# 改 AVD 配置：hw.cpu.ncore=2 / hw.ramSize=2048M / hw.gpu.mode=host
```

### 3.2 iOS

bundle id：`io.github.cyancity.easyunlocker`。最低部署 iOS 17。

```bash
cd ios
python3 generate-project.py     # 扫描目录重生成 project.pbxproj；加了源码文件后重跑一次
open EasyUnlocker.xcodeproj     # 用 Xcode 打开
```

`DEVELOPMENT_TEAM` 默认留空——真机构建时在 Signing & Capabilities 里选你自己的 Team；模拟器不需要。真机第一次装要信任开发者证书。APNs 推送代码在但个人免费团队没有 Push capability，没接也没验过；App 开着时靠轮询兜底。

UI 测试：`EasyUnlockerUITests`（`ios/EasyUnlocker.xctestplan`）。测试里的 broker 常量默认 `127.0.0.1:8787`（模拟器走宿主机回环）；真机验收改成跑测试 Broker 那台机器的 LAN IP。真机注意「保存密码」系统弹窗和 sheet 焦点残留，现有用例里都有处理样例。

### 3.3 第一次使用（指导用户，不要代填 token）

1. 创建库：恢复码只在创建页展示一次，由用户自己抄写、复制或导出到安全位置（不再自动写入 Documents 明文文件）。日常指纹，不要让用户把恢复码发给你。
2. 添加一条凭据（名称可与 `easyGet` 的 item 不同）。
3. 设置 → 配对：Broker 填你的 `https://broker.example.com`；pairing token 让用户在**自己终端**从 Broker `.env` 里取，不要经聊天转发。
   - 设备分两种角色：用 pairing token 配对的（手机）是 **approver**，能批准、管设备；用配对码 `easyGet pair` 换来的（CLI 机器）是 **requester**，只能发起请求。CLI 机器不要用 pairing token 直连，配对码换令牌才是最小权限。
4. Android 端收不到推送时排查：通知权限、电量策略「无限制」、允许自启动——部分 ROM 默认杀后台，杀掉 App 后锁屏收不到 FCM。

通知渠道 id 是 `unlock_v2`。声音和锁屏可见性创建后改不了，**不要换 id**。

设置里还有：批准后自动关闭（默认 3 秒关掉 App）、批准记录（只在本机，不存密钥）。

---

## 4. 冒烟（有手机时）

1. App 开在前台。
2. 电脑跑第 2 节的 `easyGet env`。
3. 手机渐入待批准；对不上则手选 → 批准并放出 → 指纹。
4. 终端 `已完成`，不要读目标文件内容。
5. 设置 → 批准记录里应有一条「已放行」。

锁屏路径：杀掉 App、锁上屏幕，再发 `easyGet`；应出现「easy-unlocker / 有一条待批准的请求」。

---

## 5. 相关文件

| 文件 | 给谁 |
|---|---|
| [`README.md`](../README.md) | 人 |
| 本文 | Agent 装 CLI / App |
| [`P1-APP.md`](P1-APP.md) | 需求真源 |
| [`FCM.md`](FCM.md) | Firebase 控制台步骤 |
| [`DEPLOY.md`](DEPLOY.md) | 仅当用户要求部署 Broker |
| [`android/README.md`](../android/README.md) | Studio 打开方式（短） |
| [`ios/README.md`](../ios/README.md) | Xcode 构建方式（短） |

# emu-start.ps1 —— Windows 主力机上唯一允许的安卓模拟器启动方式。
#
# 为什么要这个脚本：emulator.exe / adb.exe 是控制台程序。从没有控制台的上下文
# （Git Bash 的 nohup、agent 的命令工具）直接拉起，Windows 会为它新建一个控制台
# 窗口，默认终端是 Windows Terminal 时就把终端拽到前台——最小化着的窗口也会被
# 反复拉起来。`-no-window` 只管模拟器画面，管不了控制台。
#
# 这个脚本用 CreateProcess + CREATE_NO_WINDOW 起模拟器（见 emu-lib.ps1），
# 进程连控制台都不分配，不会有任何终端窗口冒出来。
#
# 用法（PowerShell）：
#   powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/emu-start.ps1 -Avd eu_test -Port 5554
#   powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/emu-start.ps1 -Avd eu_test -Port 5558 -NoWait
#   ... -WaitSec 600（排队等前面那个退出；默认 0 = 直接拒绝）
#
# 整机同时只许一个模拟器（负责人 2026-12-13）。已经有一个在跑（不管谁的）就拒绝启动，
# 并列出它的设备 / 进程；要排队就加 -WaitSec。不得为了自己起而停别人的。
#
# 不得发声、不得抢焦点：参数固定带 -no-audio -no-window，进程也不分配控制台。
#
# 停：只用 emu-stop.ps1 -Port <同一个端口>（用完马上停，不留后台）。它只按这个端口
# 自己的 PID 文件停，不会误伤别人的模拟器。别人的模拟器不许停。
#
# 输出：日志在 %TEMP%\easy-unlocker-emu-<port>.log，PID 文件在 %TEMP%\easy-unlocker-emu-<port>.pid。

[CmdletBinding()]
param(
    [string]$Avd = 'eu_test',
    [int]$Port = 5554,
    [string]$Sdk = '',
    [int]$TimeoutSec = 300,
    [string]$LogPath = '',
    [int]$WaitSec = 0,
    [switch]$NoWait
)

# 输出统一走 UTF-8：agent 把 stdout 落成文件时不会变成 GBK 乱码。放在门之前，
# 因为门自己也要打人看得懂的中文。
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

# 主机 YOLO 上一律不许起模拟器（负责人 2026-12-13 定：模拟器和 UI 验收只在测试虚拟机
# testvm-win11 或 omini 上跑）。这是机器级禁令，没有绕过参数；不管传什么参数都先拒掉。
if ($env:COMPUTERNAME -ieq 'YOLO') {
    Write-Output "这台机器（$env:COMPUTERNAME）不许起安卓模拟器：负责人 2026-12-13 定，模拟器和 UI 验收只在测试虚拟机 testvm-win11 或 omini 上跑。本脚本不会在这里启动任何进程。"
    exit 1
}

. (Join-Path $PSScriptRoot 'emu-lib.ps1')

$Sdk = Resolve-EuSdk -Sdk $Sdk
$emulator = Get-EuEmulatorPath -Sdk $Sdk
if (-not $LogPath) { $LogPath = Join-Path $env:TEMP "easy-unlocker-emu-$Port.log" }
$pidFile = Get-EuPidFile -Port $Port
$serial = "emulator-$Port"

# 同一个端口已经由本脚本起过：复用，不再起第二个。
$existing = Read-EuPidFile -Port $Port
if ($existing -and $existing.pid) {
    $proc = Get-Process -Id $existing.pid -ErrorAction SilentlyContinue
    if ($proc) {
        Write-Output "$serial 已在跑（pid=$($existing.pid), avd=$($existing.avd)），复用。"
        Write-Output "日志：$($existing.log)"
        return
    }
    Remove-Item $pidFile -ErrorAction SilentlyContinue
}

# 端口上已经有模拟器（不是本脚本起的）：不动它。
# 整机同时只许一个模拟器（负责人 2026-12-13）：有人占着就拒绝，除非显式 -WaitSec 等着。
$deadline = (Get-Date).AddSeconds($WaitSec)
while ($true) {
    $running = @(Get-EuEmulatorOccupancy -Sdk $Sdk)
    if ($running.Count -eq 0) { break }
    if ($WaitSec -le 0 -or (Get-Date) -ge $deadline) {
        throw "整机同时只许一个模拟器：现在有 $($running -join '、') 在跑。等对方用完自己停（emu-stop.ps1 -Port <端口>），别停别人的；要排队就加 -WaitSec <秒>。"
    }
    Write-Output "等前面的模拟器退出（现有 $($running -join '、')），最多再等 $([int]((($deadline - (Get-Date)).TotalSeconds))) 秒……"
    Start-Sleep -Seconds 10
}

$arguments = @(
    '-avd', $Avd,
    '-port', "$Port",
    '-no-window',
    '-no-audio',
    '-no-boot-anim',
    '-no-snapshot-save',
    '-gpu', 'host',        # SwiftShader 是 CPU 软渲染，会把宿主 CPU 打满
    '-cores', '2',
    '-memory', '2048'
)
$emuArgs = ($arguments | ForEach-Object { '"' + $_ + '"' }) -join ' '

$emuPid = [EuEmu.Native]::StartHidden($emulator, $emuArgs, $Sdk, $LogPath)
$stamp = (Get-Date).ToString('s')
$record = [ordered]@{
    pid       = $emuPid
    port      = $Port
    serial    = $serial
    avd       = $Avd
    exe       = $emulator
    log       = $LogPath
    startedAt = $stamp
}
($record | ConvertTo-Json) | Set-Content -Encoding UTF8 $pidFile
Write-Output "起了 $Avd：$serial pid=$emuPid（无可见控制台）"
Write-Output "日志：$LogPath"
Write-Output "PID 文件：$pidFile"

if ($NoWait) {
    Write-Output "没等 boot 完成（-NoWait）。停的时候用 emu-stop.ps1 -Port $Port。"
    return
}

$deadline = (Get-Date).AddSeconds($TimeoutSec)
$booted = $false
while ((Get-Date) -lt $deadline) {
    if (-not (Get-Process -Id $emuPid -ErrorAction SilentlyContinue)) {
        $tail = if (Test-Path $LogPath) { Get-Content -Tail 20 $LogPath } else { @() }
        Remove-Item $pidFile -ErrorAction SilentlyContinue
        throw "模拟器进程退出了（pid=$emuPid）。日志尾部：`n$($tail -join "`n")"
    }
    $boot = (Invoke-EuAdb -Sdk $Sdk -Arguments @('-s', $serial, 'shell', 'getprop', 'sys.boot_completed')).Trim()
    if ($boot -eq '1') { $booted = $true; break }
    Start-Sleep -Seconds 5
}

if (-not $booted) {
    Write-Warning "等了 $TimeoutSec 秒还没 boot 完成。进程还在（pid=$emuPid），日志看 $LogPath；不要的话用 emu-stop.ps1 -Port $Port 停。"
    return
}

Write-Output "boot 完成：$serial"
# 确认真的走宿主 GPU，不是退回软渲染。
$gles = Invoke-EuAdb -Sdk $Sdk -Arguments @('-s', $serial, 'shell', 'dumpsys', 'SurfaceFlinger')
($gles -split "`n" | Where-Object { $_ -match '^GLES:' } | Select-Object -First 1) | Write-Output
Write-Output "停：powershell -NoProfile -File android/scripts/emu-stop.ps1 -Port $Port"

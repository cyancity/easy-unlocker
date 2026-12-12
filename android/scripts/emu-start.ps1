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
#
# 端口要求：先跑 `adb devices` 看哪些端口已经在用，别抢别人的（本机常见 5554 / 5556
# 是别人起的）。同一 AVD 已经在跑时用别的端口起会失败，换一个空闲 AVD。
#
# 停：只用 emu-stop.ps1 -Port <同一个端口>。它只按这个端口自己的 PID 文件停，
# 不会误伤别人的模拟器。别人的模拟器不许停。
#
# 输出：日志在 %TEMP%\easy-unlocker-emu-<port>.log，PID 文件在 %TEMP%\easy-unlocker-emu-<port>.pid。

[CmdletBinding()]
param(
    [string]$Avd = 'eu_test',
    [int]$Port = 5554,
    [string]$Sdk = '',
    [int]$TimeoutSec = 300,
    [string]$LogPath = '',
    [switch]$NoWait
)

. (Join-Path $PSScriptRoot 'emu-lib.ps1')

# 输出统一走 UTF-8：agent 把 stdout 落成文件时不会变成 GBK 乱码。
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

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

# 端口上已经有模拟器（不是本脚本起的）：不动它，换个端口。
$devices = Invoke-EuAdb -Sdk $Sdk -Arguments @('devices')
if ($devices -match "(?m)^$([regex]::Escape($serial))\s") {
    throw "$serial 已经有模拟器在跑（不是这个脚本起的）。别停它，换一个空闲 -Port，或换 -Avd。"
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

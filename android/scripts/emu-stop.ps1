# emu-stop.ps1 —— 只停 emu-start.ps1 按 PID 文件起的那一个模拟器。
#
# 只认 %TEMP%\easy-unlocker-emu-<port>.pid：没有这个文件就什么都不动，
# 绝不按“当前连着的模拟器”去 kill（那会误伤别人起的 5554 / 5556）。
#
# 用法：
#   powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/emu-stop.ps1 -Port 5554
#
# 步骤：先 adb emu kill（优雅，模拟器自己收尾），20 秒没退再按 PID 杀掉该进程树。

[CmdletBinding()]
param(
    [int]$Port = 5554,
    [string]$Sdk = '',
    [int]$TimeoutSec = 20
)

. (Join-Path $PSScriptRoot 'emu-lib.ps1')

# 输出统一走 UTF-8：agent 把 stdout 落成文件时不会变成 GBK 乱码。
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

$pidFile = Get-EuPidFile -Port $Port
$serial = "emulator-$Port"
$record = Read-EuPidFile -Port $Port

if (-not $record -or -not $record.pid) {
    Write-Output "没有 $serial 的 PID 文件（$pidFile）：这台不是本脚本起的，不动。"
    return
}

$emuPid = [int]$record.pid
$proc = Get-Process -Id $emuPid -ErrorAction SilentlyContinue
if (-not $proc) {
    Remove-Item $pidFile -ErrorAction SilentlyContinue
    Write-Output "$serial 已经不在跑（pid=$emuPid）。清掉 PID 文件。"
    return
}

if ($proc.ProcessName -ne 'emulator') {
    Remove-Item $pidFile -ErrorAction SilentlyContinue
    Write-Output "PID 文件里的 pid=$emuPid 现在是 $($proc.ProcessName)，不是模拟器；不动，只清 PID 文件。"
    return
}

$Sdk = Resolve-EuSdk -Sdk $Sdk
$null = Invoke-EuAdb -Sdk $Sdk -Arguments @('-s', $serial, 'emu', 'kill')

$deadline = (Get-Date).AddSeconds($TimeoutSec)
while ((Get-Date) -lt $deadline) {
    if (-not (Get-Process -Id $emuPid -ErrorAction SilentlyContinue)) { break }
    Start-Sleep -Milliseconds 500
}

if (Get-Process -Id $emuPid -ErrorAction SilentlyContinue) {
    # 优雅退不掉就按这个 PID 杀进程树（/T 只覆盖它的子进程，qemu 也在里面）。
    $null = Invoke-EuAdb -Sdk $Sdk -Arguments @('-s', $serial, 'emu', 'kill')
    $taskkill = Join-Path $env:SystemRoot 'System32\taskkill.exe'
    $tail = Join-Path $env:TEMP "easy-unlocker-taskkill-$Port.log"
    $null = [EuEmu.Native]::StartHidden($taskkill, "/T /F /PID $emuPid", $env:TEMP, $tail)
    Start-Sleep -Seconds 2
    Remove-Item $tail -ErrorAction SilentlyContinue
}

Remove-Item $pidFile -ErrorAction SilentlyContinue
if (Get-Process -Id $emuPid -ErrorAction SilentlyContinue) {
    Write-Warning "$serial（pid=$emuPid）还活着；日志见 $($record.log)。"
} else {
    Write-Output "已停 $serial（pid=$emuPid）。"
}

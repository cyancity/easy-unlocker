# check-emu-gate.ps1 —— 自检：被禁的主机上 emu-start.ps1 必须立刻拒绝退出，且不起任何模拟器进程。
#
# 跑法（在主机 YOLO 上跑是允许的：它只调 emu-start 的门，不会起模拟器）：
#   powershell -NoProfile -ExecutionPolicy Bypass -File android/scripts/check-emu-gate.ps1
#
# 退出码：0 = 符合预期（被禁主机上正确拒绝 / 允许的主机上跳过），1 = 不符合。

[CmdletBinding()]
param(
    [string]$Avd = 'zs_test',
    [int]$Port = 5558
)

$ErrorActionPreference = 'Stop'
# 自己打的中文和摘下来的子进程输出都按 UTF-8 处理，agent 那边不变成 GBK 乱码。
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
$hostName = $env:COMPUTERNAME

function Get-EmulatorProcessCount {
    return @(Get-Process -Name emulator, qemu-system-x86_64-headless, qemu-system-x86_64 -ErrorAction SilentlyContinue).Count
}

if ($hostName -ine 'YOLO') {
    Write-Output "跳过：$hostName 不是被禁的主机 YOLO，emu-start.ps1 应该正常可用。"
    exit 0
}

$startScript = Join-Path $PSScriptRoot 'emu-start.ps1'
$before = Get-EmulatorProcessCount

$output = & powershell -NoProfile -ExecutionPolicy Bypass -File $startScript -Avd $Avd -Port $Port 2>&1
$code = $LASTEXITCODE
$text = ($output | Out-String).Trim()

$after = Get-EmulatorProcessCount

Write-Output '--- emu-start 原始输出 ---'
Write-Output $text
Write-Output "--- emu-start 退出码：$code ---"

$problems = @()
if ($code -ne 1) { $problems += "退出码是 $code，应该是 1" }
# 认门自己的话，别被别的拒绝（比如 SDK 里 emulator.blocked-on-host）蒙混过关。
if ($text -notmatch '只在测试虚拟机 testvm-win11 或 omini 上跑') { $problems += '没打印这道门的拒绝原因' }
if ($after -gt $before) { $problems += "起了模拟器进程（$before -> $after）" }

if ($problems.Count -gt 0) {
    Write-Output ('FAIL: ' + ($problems -join '；'))
    exit 1
}

Write-Output "PASS: 主机 $hostName 上 emu-start.ps1 立刻拒绝（exit=$code），没起任何模拟器进程。"
exit 0

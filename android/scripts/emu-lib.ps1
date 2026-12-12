# emu-lib.ps1 —— Windows 上无可见控制台地起模拟器和 adb 的共用底层。
#
# 为什么需要它：emulator.exe / adb.exe 是控制台程序。从没有控制台的上下文
# （Git Bash 的 nohup、agent 的命令工具）直接拉起时，Windows 会给它新建一个
# 控制台窗口；默认终端是 Windows Terminal 的话，那个窗口会把终端拽到前台。
# `-no-window` 只管模拟器的画面，管不了这个控制台。
#
# 这里用 CreateProcess + CREATE_NO_WINDOW 起进程：进程连控制台都不分配，
# 根本不会有窗口可拽。stdout/stderr 指到日志文件（不给就指到 NUL），
# 所以模拟器的输出照旧能留下来看。
#
# 被 emu-start.ps1 / emu-stop.ps1 dot-source，不单独跑。

$ErrorActionPreference = 'Stop'

if (-not ('EuEmu.Native' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;

namespace EuEmu
{
    public static class Native
    {
        [StructLayout(LayoutKind.Sequential)]
        private struct SECURITY_ATTRIBUTES
        {
            public int nLength;
            public IntPtr lpSecurityDescriptor;
            public int bInheritHandle;
        }

        [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
        private struct STARTUPINFO
        {
            public int cb;
            public string lpReserved;
            public string lpDesktop;
            public string lpTitle;
            public int dwX;
            public int dwY;
            public int dwXSize;
            public int dwYSize;
            public int dwXCountChars;
            public int dwYCountChars;
            public int dwFillAttribute;
            public int dwFlags;
            public short wShowWindow;
            public short cbReserved2;
            public IntPtr lpReserved2;
            public IntPtr hStdInput;
            public IntPtr hStdOutput;
            public IntPtr hStdError;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct PROCESS_INFORMATION
        {
            public IntPtr hProcess;
            public IntPtr hThread;
            public int dwProcessId;
            public int dwThreadId;
        }

        [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        private static extern bool CreateProcessW(
            string lpApplicationName,
            StringBuilder lpCommandLine,
            IntPtr lpProcessAttributes,
            IntPtr lpThreadAttributes,
            bool bInheritHandles,
            int dwCreationFlags,
            IntPtr lpEnvironment,
            string lpCurrentDirectory,
            ref STARTUPINFOEX lpStartupInfo,
            out PROCESS_INFORMATION lpProcessInformation);

        [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        private static extern IntPtr CreateFileW(
            string lpFileName,
            uint dwDesiredAccess,
            uint dwShareMode,
            ref SECURITY_ATTRIBUTES lpSecurityAttributes,
            uint dwCreationDisposition,
            uint dwFlagsAndAttributes,
            IntPtr hTemplateFile);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool SetFilePointerEx(IntPtr hFile, long liDistanceToMove, out long lpNewFilePointer, uint dwMoveMethod);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool CloseHandle(IntPtr hObject);

        private const uint GENERIC_WRITE = 0x40000000;
        private const uint FILE_SHARE_READ = 0x00000001;
        private const uint FILE_SHARE_WRITE = 0x00000002;
        private const uint OPEN_ALWAYS = 4;
        private const uint FILE_ATTRIBUTE_NORMAL = 0x80;
        private const int STARTF_USESHOWWINDOW = 0x00000001;
        private const int STARTF_USESTDHANDLES = 0x00000100;
        private const short SW_HIDE = 0;
        private const int CREATE_NO_WINDOW = 0x08000000;
        private const int CREATE_NEW_PROCESS_GROUP = 0x00000200;

        [StructLayout(LayoutKind.Sequential)]
        private struct STARTUPINFOEX
        {
            public STARTUPINFO StartupInfo;
            public IntPtr lpAttributeList;
        }

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool InitializeProcThreadAttributeList(IntPtr lpAttributeList, int dwAttributeCount, int dwFlags, ref IntPtr lpSize);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool UpdateProcThreadAttribute(
            IntPtr lpAttributeList,
            uint dwFlags,
            IntPtr Attribute,
            IntPtr lpValue,
            IntPtr cbSize,
            IntPtr lpPreviousValue,
            IntPtr lpReturnSize);

        [DllImport("kernel32.dll")]
        private static extern void DeleteProcThreadAttributeList(IntPtr lpAttributeList);

        private const int EXTENDED_STARTUPINFO_PRESENT = 0x00080000;
        private const int PROC_THREAD_ATTRIBUTE_HANDLE_LIST = 0x00020002;

        // 返回新进程的 PID。进程不分配控制台，所以不会有任何终端窗口冒出来。
        // 句柄只继承输出目标那一个：调起方的 stdout 管道（比如 Git Bash 的 tail）
        // 不能被带过去，否则子进程（模拟器）一直握着管道不放，调用方永远等不到 EOF。
        public static int StartHidden(string exe, string args, string workDir, string logPath)
        {
            var sa = new SECURITY_ATTRIBUTES();
            sa.nLength = Marshal.SizeOf(sa);
            sa.bInheritHandle = 1;

            string sink = string.IsNullOrEmpty(logPath) ? "NUL" : logPath;
            IntPtr sinkHandle = CreateFileW(sink, GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, ref sa, OPEN_ALWAYS, FILE_ATTRIBUTE_NORMAL, IntPtr.Zero);
            if (sinkHandle == new IntPtr(-1))
                throw new Win32Exception(Marshal.GetLastWin32Error(), "打不开输出目标: " + sink);
            // 接着上一轮日志往下写，不从头覆盖。
            long end;
            SetFilePointerEx(sinkHandle, 0, out end, 2);

            IntPtr attrSize = IntPtr.Zero;
            InitializeProcThreadAttributeList(IntPtr.Zero, 1, 0, ref attrSize);
            IntPtr attrList = Marshal.AllocHGlobal(attrSize);
            IntPtr handleArray = Marshal.AllocHGlobal(IntPtr.Size);
            try
            {
                if (!InitializeProcThreadAttributeList(attrList, 1, 0, ref attrSize))
                    throw new Win32Exception(Marshal.GetLastWin32Error(), "初始化句柄白名单失败");
                Marshal.WriteIntPtr(handleArray, sinkHandle);
                if (!UpdateProcThreadAttribute(
                        attrList, 0, (IntPtr)PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
                        handleArray, (IntPtr)IntPtr.Size, IntPtr.Zero, IntPtr.Zero))
                    throw new Win32Exception(Marshal.GetLastWin32Error(), "设置句柄白名单失败");

                var si = new STARTUPINFOEX();
                si.StartupInfo.cb = Marshal.SizeOf(si);
                si.StartupInfo.dwFlags = STARTF_USESHOWWINDOW | STARTF_USESTDHANDLES;
                si.StartupInfo.wShowWindow = SW_HIDE;
                si.StartupInfo.hStdInput = sinkHandle;
                si.StartupInfo.hStdOutput = sinkHandle;
                si.StartupInfo.hStdError = sinkHandle;
                si.lpAttributeList = attrList;

                var cmdline = new StringBuilder();
                cmdline.Append('"').Append(exe).Append('"');
                if (!string.IsNullOrEmpty(args)) cmdline.Append(' ').Append(args);

                PROCESS_INFORMATION pi;
                bool ok = CreateProcessW(
                    exe,
                    cmdline,
                    IntPtr.Zero,
                    IntPtr.Zero,
                    true,
                    CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP | EXTENDED_STARTUPINFO_PRESENT,
                    IntPtr.Zero,
                    workDir,
                    ref si,
                    out pi);
                int err = Marshal.GetLastWin32Error();
                if (!ok)
                    throw new Win32Exception(err, "起不来: " + exe);
                CloseHandle(pi.hThread);
                CloseHandle(pi.hProcess);
                return pi.dwProcessId;
            }
            finally
            {
                DeleteProcThreadAttributeList(attrList);
                Marshal.FreeHGlobal(handleArray);
                Marshal.FreeHGlobal(attrList);
                CloseHandle(sinkHandle);
            }
        }
    }
}
'@
}

# SDK 位置：-Sdk > ANDROID_SDK_ROOT > ANDROID_HOME > 本机几个常见目录。
# Git Bash 传进来的 /c/... 形式先转成 C:\...，否则 emulator 认不得。
function ConvertTo-EuWinPath {
    param([string]$Path)
    if ($Path -match '^/([a-zA-Z])/(.*)$') {
        return ($matches[1].ToUpper() + ':\' + ($matches[2] -replace '/', '\'))
    }
    return $Path
}

function Resolve-EuSdk {
    param([string]$Sdk = '')

    $candidates = @($Sdk, $env:ANDROID_SDK_ROOT, $env:ANDROID_HOME,
        (Join-Path $env:LOCALAPPDATA 'Android\Sdk'),
        (Join-Path $env:USERPROFILE 'workspace\.tools\android-sdk'),
        (Join-Path $env:TEMP 'android-sdk'))

    # 主机被封了模拟器时直接说清楚，不惄惄换一个残缺 SDK 起（那种会無声退出）。
    foreach ($candidate in $candidates) {
        if (-not $candidate) { continue }
        $blocked = Join-Path (ConvertTo-EuWinPath $candidate) 'emulator.blocked-on-host'
        if (Test-Path $blocked) {
            throw "这台机器不许起安卓模拟器：$blocked 存在（负责人定：模拟器只在 testvm-win11 / omini 上跑；恢复要负责人或豆包同意，把目录改回 emulator）。"
        }
    }

    foreach ($candidate in $candidates) {
        if ($candidate -and (Test-Path (Join-Path (ConvertTo-EuWinPath $candidate) 'emulator\emulator.exe'))) {
            return (Resolve-Path (ConvertTo-EuWinPath $candidate)).Path
        }
    }
    throw "找不到 Android SDK（emulator\emulator.exe）。设 ANDROID_SDK_ROOT，或传 -Sdk。"
}

function Get-EuAdbPath {
    param([string]$Sdk)
    $adb = Join-Path $Sdk 'platform-tools\adb.exe'
    if (-not (Test-Path $adb)) { throw "找不到 adb: $adb" }
    return $adb
}

function Get-EuEmulatorPath {
    param([string]$Sdk)
    $emu = Join-Path $Sdk 'emulator\emulator.exe'
    if (-not (Test-Path $emu)) { throw "找不到 emulator: $emu" }
    return $emu
}

function Get-EuPidFile {
    param([int]$Port)
    return (Join-Path $env:TEMP "easy-unlocker-emu-$Port.pid")
}

function Read-EuPidFile {
    param([int]$Port)
    $path = Get-EuPidFile -Port $Port
    if (-not (Test-Path $path)) { return $null }
    try { return (Get-Content -Raw -Encoding UTF8 $path | ConvertFrom-Json) } catch { return $null }
}

# 整机同时只许一个模拟器：返回正在跑的（adb 设备 + 进程两条线索，任一命中就算）。
function Get-EuEmulatorOccupancy {
    param([string]$Sdk)
    $found = @()
    try {
        $devices = Invoke-EuAdb -Sdk $Sdk -Arguments @('devices')
        $found += @($devices -split "`n" | Where-Object { $_ -match '^(emulator-\d+)\s+' } | ForEach-Object { $matches[1] })
    } catch { }
    foreach ($p in @(Get-Process -Name emulator, qemu-system-x86_64-headless, qemu-system-x86_64 -ErrorAction SilentlyContinue)) {
        $found += "$($p.ProcessName)(pid=$($p.Id))"
    }
    return @($found | Where-Object { $_ })
}

# adb 也走隐藏方式：它自己还会 fork 出 adb server，一样是控制台程序。
# 调用方拿到的就是 adb 的原样输出（stdout+stderr 合一）。
function Invoke-EuAdb {
    param(
        [string]$Sdk,
        [string[]]$Arguments = @(),
        [int]$TimeoutSec = 60
    )
    $adb = Get-EuAdbPath -Sdk $Sdk
    $stamp = [guid]::NewGuid().ToString('N')
    $out = Join-Path $env:TEMP "easy-unlocker-adb-$stamp.out"
    $quoted = ($Arguments | ForEach-Object { '"' + ($_ -replace '"', '\"') + '"' }) -join ' '
    try {
        $procId = [EuEmu.Native]::StartHidden($adb, $quoted, $env:TEMP, $out)
        $proc = Get-Process -Id $procId -ErrorAction SilentlyContinue
        if ($proc) { $null = $proc.WaitForExit($TimeoutSec * 1000) }
        if ($proc -and -not $proc.HasExited) { Stop-Process -Id $procId -Force -ErrorAction SilentlyContinue }
        if (Test-Path $out) { return (Get-Content -Raw -Encoding UTF8 $out) }
        return ''
    } finally {
        Remove-Item $out -ErrorAction SilentlyContinue
    }
}

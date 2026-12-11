//go:build windows

package main

import (
	"os"
	"syscall"
	"time"
	"unsafe"
)

// getlantern/systray 用 LoadImage(LR_DEFAULTSIZE) 读托盘图标，拿到的是大图标尺寸（100% 时 32px），
// 再由任务栏缩到 16px，边缘发糊。这里在它放好图标之后，按任务栏当前 DPI 的小图标边长
// 从 ICO 里取原生尺寸那张，用 NIM_MODIFY 换上去。
//
// 任务栏重启（explorer 崩溃重开）时 systray 会用它自己的图标重新登记，
// 缩放比例改了也要换尺寸：每隔几秒看一眼任务栏窗口和 DPI，变了就重新换。

var (
	shell32                      = syscall.NewLazyDLL("shell32.dll")
	procShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
	procFindWindowExW            = user32.NewProc("FindWindowExW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	procGetSystemMetricsForDpi   = user32.NewProc("GetSystemMetricsForDpi")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
)

const (
	systrayUID   = 100 // getlantern/systray 登记托盘图标时固定用的 uID
	smCxSmIcon   = 49
	nimModify    = 0x1
	nifIcon      = 0x2
	trayRecheck  = 3 * time.Second
	iconResVer   = 0x00030000
	lrDefaultClr = 0
)

// 和 Win32 NOTIFYICONDATAW 同布局（与 systray 内部那份一致）。
type notifyIconDataW struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Timeout         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUIDItem        struct {
		Data1 uint32
		Data2 uint16
		Data3 uint16
		Data4 [8]byte
	}
	BalloonIcon uintptr
}

func keepTrayIconSharp(ico []byte) {
	go func() {
		var taskbar, cur uintptr
		size := 0
		for {
			tb := findWindow(0, "Shell_TrayWnd")
			s := traySmallIconSize(tb)
			if tb != 0 && (tb != taskbar || s != size) {
				if h := setTrayIconExact(ico, s); h != 0 {
					if cur != 0 {
						procDestroyIcon.Call(cur)
					}
					cur, taskbar, size = h, tb, s
				}
			}
			time.Sleep(trayRecheck)
		}
	}()
}

// traySmallIconSize 是任务栏所在屏幕的小图标边长：100% 时 16，150% 时 24，以此类推。
func traySmallIconSize(taskbar uintptr) int {
	if taskbar != 0 && procGetDpiForWindow.Find() == nil && procGetSystemMetricsForDpi.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(taskbar); dpi != 0 {
			if n, _, _ := procGetSystemMetricsForDpi.Call(smCxSmIcon, dpi); n != 0 {
				return int(n)
			}
		}
	}
	if n, _, _ := procGetSystemMetrics.Call(smCxSmIcon); n != 0 {
		return int(n)
	}
	return 16
}

// iconFromICO 按 size 边长从 ICO 取一张建 HICON，失败返回 0。调用方负责 DestroyIcon。
func iconFromICO(ico []byte, size int) uintptr {
	data, _, err := icoEntry(ico, size)
	if err != nil {
		return 0
	}
	h, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 1, iconResVer, uintptr(size), uintptr(size), lrDefaultClr)
	return h
}

// setTrayIconExact 把本进程的 systray 图标换成 size 边长的原生图。成功返回新 HICON。
func setTrayIconExact(ico []byte, size int) uintptr {
	wnd := ownSystrayWindow()
	if wnd == 0 {
		return 0
	}
	h := iconFromICO(ico, size)
	if h == 0 {
		return 0
	}
	nid := notifyIconDataW{Wnd: wnd, ID: systrayUID, Flags: nifIcon, Icon: h}
	nid.Size = uint32(unsafe.Sizeof(nid))
	if ok, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid))); ok == 0 {
		procDestroyIcon.Call(h)
		return 0
	}
	return h
}

// ownSystrayWindow 找本进程里 systray 建的隐藏窗口（窗口类 SystrayClass）。
func ownSystrayWindow() uintptr {
	pid := uint32(os.Getpid())
	var after uintptr
	for {
		w := findWindow(after, "SystrayClass")
		if w == 0 {
			return 0
		}
		var owner uint32
		procGetWindowThreadProcessID.Call(w, uintptr(unsafe.Pointer(&owner)))
		if owner == pid {
			return w
		}
		after = w
	}
}

func findWindow(after uintptr, class string) uintptr {
	p, err := syscall.UTF16PtrFromString(class)
	if err != nil {
		return 0
	}
	w, _, _ := procFindWindowExW.Call(0, after, uintptr(unsafe.Pointer(p)), 0)
	return w
}

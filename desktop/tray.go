//go:build windows || linux

package main

import (
	"time"

	"github.com/getlantern/systray"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// tray 常驻 Windows/macOS 系统托盘。菜单：打开（拉回窗口）/ 退出（真退出）。
// getlantern/systray 在 Windows 上跑 goroutine 即可（darwin 走独立文件禁用）。
func (a *App) runTray() {
	systray.Run(func() {
		systray.SetTooltip("easy-unlocker")
		systray.SetIcon(trayICO)
		keepTrayIconSharp(trayICO) // 放在 SetIcon、SetTooltip 之后：它们会用 systray 自己的图标重设一遍
		mOpen := systray.AddMenuItem("打开", "显示主窗口")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("退出", "退出 easy-unlocker")
		go func() {
			for range mOpen.ClickedCh {
				a.showWindow()
			}
		}()
		go func() {
			for range mQuit.ClickedCh {
				a.quitting.Store(true)
				wailsRuntime.Quit(a.ctx)
			}
		}()
	}, func() {})
}

func (a *App) stopTray() { systray.Quit() }

func (a *App) hideWindow() {
	if a.ctx == nil {
		return
	}
	a.windowHidden.Store(true)
	wailsRuntime.WindowHide(a.ctx)
}

func (a *App) showWindow() {
	if a.ctx == nil {
		return
	}
	a.windowHidden.Store(false)
	wailsRuntime.WindowShow(a.ctx)
	// Windows 前台抢占规则：先 AlwaysOnTop 顶上去再撤，比裸 Show 可靠。
	// 但通知路径已把 autoPinned 置位要求持续置顶——撤之前看一眼，别抢跑。
	wailsRuntime.WindowSetAlwaysOnTop(a.ctx, true)
	time.AfterFunc(400*time.Millisecond, func() {
		if !a.autoPinned.Load() {
			wailsRuntime.WindowSetAlwaysOnTop(a.ctx, false)
		}
	})
}

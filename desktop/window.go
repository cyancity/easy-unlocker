package main

import (
	"context"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// wailsTopMost 置顶/取消置顶——pending 到达时顶到最前，批完归零时撤下。
func wailsTopMost(ctx context.Context, on bool) {
	if ctx == nil {
		return
	}
	wailsRuntime.WindowSetAlwaysOnTop(ctx, on)
}

// CloseWindow 给自绘标题栏的关闭按钮用：和系统关闭按钮一样只收进托盘，真退出走托盘「退出」。
func (a *App) CloseWindow() { a.hideWindow() }

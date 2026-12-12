package main

import (
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// watchPending 后端轮询 pending：窗口藏在托盘时也照样提醒。
// 只对「新出现」的请求提醒——seenReqs 按 request_id 去重，决定过/过期的清出集合。
// pending 归零时撤掉自动置顶；autoShown 收起来的窗口自动缩回托盘。
func (a *App) watchPending() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if a.ctx == nil {
			continue
		}
		a.mu.Lock()
		token, url := a.cfg.Token, a.cfg.BrokerURL
		a.mu.Unlock()
		if token == "" || url == "" {
			continue
		}
		client := newBrokerClient(url, token)
		list, err := client.pending()
		if err != nil {
			continue
		}
		a.processPutRequests(client, list)
		a.mu.Lock()
		if a.seenReqs == nil {
			a.seenReqs = map[string]struct{}{}
		}
		now := map[string]struct{}{}
		manualNow := map[string]struct{}{}
		var fresh []pendingView
		for _, p := range list {
			if p.State != "waiting" {
				continue
			}
			now[p.RequestID] = struct{}{}
			if !isPutPendingView(p) {
				manualNow[p.RequestID] = struct{}{}
			}
			if _, ok := a.seenReqs[p.RequestID]; !ok {
				fresh = append(fresh, p)
			}
		}
		a.seenReqs = now
		a.mu.Unlock()
		manualFresh := make([]pendingView, 0, len(fresh))
		for _, p := range fresh {
			if isPutPendingView(p) {
				continue
			}
			manualFresh = append(manualFresh, p)
			a.notifyNewRequest(classifyPending(p).summary(), p.Requester, p.Purpose)
		}
		// 前端跳到批准页并立即拉一次列表；窗口可能藏在托盘，事件照发不误。
		if len(manualFresh) > 0 {
			wailsRuntime.EventsEmit(a.ctx, "pending:new")
		}
		// settle is driven by manual approvals only: a lingering put (auto
		// processing or waiting for the phone) must not pin the window.
		if len(manualNow) == 0 {
			a.settleAfterDecide()
		}
	}
}

// settleAfterDecide pending 清空后收尾：撤置顶；通知自动弹出的窗口缩回托盘，
// 用户手动打开的窗口保持原位不动。
func (a *App) settleAfterDecide() {
	if a.autoPinned.CompareAndSwap(true, false) {
		wailsTopMost(a.ctx, false)
	}
	if a.autoShown.CompareAndSwap(true, false) {
		a.hideWindow()
	}
}

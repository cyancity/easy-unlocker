//go:build windows

package main

import "testing"

// 每个缩放比例下的小图标边长都能从内嵌 ICO 建出 HICON（真调 CreateIconFromResourceEx）。
func TestTrayIconBuildsAtEverySmallIconSize(t *testing.T) {
	for _, size := range []int{16, 20, 24, 32, 40, 48} {
		h := iconFromICO(trayICO, size)
		if h == 0 {
			t.Fatalf("%dpx 建不出图标", size)
		}
		procDestroyIcon.Call(h)
	}
	if n := traySmallIconSize(findWindow(0, "Shell_TrayWnd")); n < 16 {
		t.Fatalf("小图标边长 %d 不合理", n)
	}
}

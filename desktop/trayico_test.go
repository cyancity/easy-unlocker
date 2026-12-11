package main

import "testing"

func TestTrayICOHasEverySmallIconSize(t *testing.T) {
	// 100%、125%、150%、200%、250%、300% 缩放下托盘小图标的边长都要有原生的一张。
	for _, want := range []int{16, 20, 24, 32, 40, 48} {
		data, got, err := icoEntry(trayICO, want)
		if err != nil {
			t.Fatalf("%dpx: %v", want, err)
		}
		if got != want {
			t.Fatalf("%dpx 没有原生尺寸，挑到了 %dpx", want, got)
		}
		if len(data) < 40 {
			t.Fatalf("%dpx 图像数据太短：%d 字节", want, len(data))
		}
	}
}

func TestIcoEntryPicksNearestLarger(t *testing.T) {
	cases := map[int]int{18: 20, 28: 32, 64: 64, 100: 64, 8: 16}
	for want, exp := range cases {
		if _, got, err := icoEntry(trayICO, want); err != nil || got != exp {
			t.Fatalf("要 %dpx：挑到 %dpx（应为 %dpx），err=%v", want, got, exp, err)
		}
	}
	if _, _, err := icoEntry([]byte("not an icon"), 16); err == nil {
		t.Fatal("非 ICO 数据应当报错")
	}
}

func TestIcoEntryRejectsHugeOffsetAndLength(t *testing.T) {
	// 偏移和长度都是 0x7fffffff：32 位 int 相加会溢出成负数，不能因此通过越界检查。
	ico := make([]byte, 6+16+8)
	ico[2], ico[4] = 1, 1
	e := ico[6:]
	e[0], e[1] = 16, 16
	for _, at := range []int{8, 12} {
		e[at], e[at+1], e[at+2], e[at+3] = 0xff, 0xff, 0xff, 0x7f
	}
	if _, _, err := icoEntry(ico, 16); err == nil {
		t.Fatal("越界的偏移和长度应当报错")
	}
}

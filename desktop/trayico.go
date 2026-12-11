package main

import (
	_ "embed"
	"encoding/binary"
	"errors"
)

// 托盘图标：16/20/24/32/40/48/64 七个尺寸（对应 100%–400% 缩放的小图标），
// 每个尺寸单独排过像素，不靠系统缩放。
//
//go:embed resources/tray.ico
var trayICO []byte

// icoEntry 从 ICO 里挑一张给 want 像素用的图：有正好的用正好的，否则用比它大的里最小的，
// 都比它小就用最大的。返回这张图的原始数据（位图头+像素或 PNG）和它的边长。
func icoEntry(ico []byte, want int) ([]byte, int, error) {
	if len(ico) < 6 || binary.LittleEndian.Uint16(ico[2:]) != 1 {
		return nil, 0, errors.New("不是 ICO 文件")
	}
	n := int(binary.LittleEndian.Uint16(ico[4:]))
	if n == 0 || len(ico) < 6+16*n {
		return nil, 0, errors.New("ICO 目录不完整")
	}
	best, bestSize := -1, 0
	better := func(size int) bool {
		switch {
		case best < 0:
			return true
		case bestSize == want:
			return false
		case size == want:
			return true
		case size > want:
			return bestSize < want || size < bestSize
		default:
			return bestSize < want && size > bestSize
		}
	}
	for i := 0; i < n; i++ {
		size := int(ico[6+16*i])
		if size == 0 {
			size = 256
		}
		if better(size) {
			best, bestSize = i, size
		}
	}
	e := ico[6+16*best:]
	// 用 uint64 比较，32 位平台上 off+length 也不会溢出绕过检查。
	length := uint64(binary.LittleEndian.Uint32(e[8:]))
	off := uint64(binary.LittleEndian.Uint32(e[12:]))
	total := uint64(len(ico))
	if length == 0 || off > total || length > total-off {
		return nil, 0, errors.New("ICO 图像数据越界")
	}
	return ico[off : off+length], bestSize, nil
}

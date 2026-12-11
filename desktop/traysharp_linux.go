//go:build linux

package main

// Linux 托盘由桌面环境按图标原图缩放，不需要按 DPI 换尺寸。
func keepTrayIconSharp([]byte) {}

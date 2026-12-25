//go:build !windows

package main

// 非 Windows 平台的占位实现(便于交叉编译检查)。
// 程序主要面向 Windows,这里只需保证能编译。

import "os/exec"

func freeConsole() {}

func utf8Console() {}

func msgBox(text, caption string) {
	println(caption + ": " + text)
}

func killStaleBrowsers() {}

func hiddenWindow(cmd *exec.Cmd) {}

func hiddenCmd(name string, args ...string) *exec.Cmd { return exec.Command(name, args...) }

// 非 Windows 平台无需处理(Win32 DPI API 仅 Windows 有);
// mygo 各平台后端自己做 DPI/HiDPI 处理。
func enableHiDPI() {}

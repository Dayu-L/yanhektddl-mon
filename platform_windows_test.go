//go:build windows

package main

import "testing"

// 子进程命令必须同时带 HideWindow 与 CREATE_NO_WINDOW:
// 前者只隐藏窗口,后者才阻止控制台程序(powershell/schtasks)分配新控制台,
// 否则从桌面模式调用时会闪终端黑窗。
func TestHiddenCmdSetsNoWindow(t *testing.T) {
	cmd := hiddenCmd("schtasks", "/Query")
	if cmd.SysProcAttr == nil {
		t.Fatal("hiddenCmd 应设置 SysProcAttr")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("应设置 HideWindow")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("应带 CREATE_NO_WINDOW,实际 CreationFlags=0x%x", cmd.SysProcAttr.CreationFlags)
	}
}

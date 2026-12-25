//go:build windows

package main

// Windows 平台适配层:控制台、DPI、子进程窗口隐藏。
// 全部通过 syscall 直接调用 Win32 API,不依赖 CGO(gcc)。
//
// 迁移到 mygo 后,单实例、托盘图标、窗口查找/激活/关闭都不再需要
// 自绘 Win32 代码(见 shell.go / tray.go),这里只剩脱离控制台、
// 代码页、错误弹框和子进程隐藏。
// 非 Windows 的对应实现见 platform_other.go。

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	user32       = syscall.NewLazyDLL("user32.dll")
	procFreeCons = kernel32.NewProc("FreeConsole")
	procSetCP    = kernel32.NewProc("SetConsoleOutputCP")
	procMsgBox   = user32.NewProc("MessageBoxW")
)

// freeConsole 脱离控制台(由计划任务静默启动时避免黑窗常驻)
func freeConsole() {
	procFreeCons.Call()
}

// utf8Console 让中文输出不乱码(独立进程自己的控制台;无控制台时静默失败)
func utf8Console() {
	procSetCP.Call(uintptr(65001))
}

// msgBox 简易错误弹窗(无第三方依赖)
func msgBox(text, caption string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(caption)
	procMsgBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x30)
}

// createNoWindow 是 Win32 的 CREATE_NO_WINDOW(0x08000000):
// 从无控制台的父进程启动控制台程序(powershell/schtasks)时,只设 HideWindow
// 仍可能先分配控制台再隐藏,表现为终端黑窗闪一下;带上该标志才完全不创建控制台。
const createNoWindow = 0x08000000

// hiddenWindow 令子进程不弹控制台窗口(无论本进程是否已 FreeConsole)
func hiddenWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// hiddenCmd 创建隐藏控制台窗口的子进程命令。
// 所有会启动 powershell/schtasks 等控制台程序的路径都走这里,避免终端黑窗闪现。
func hiddenCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	hiddenWindow(cmd)
	return cmd
}

// killStaleBrowsers 清理上次异常退出后残留的抓取浏览器(占着 profile 锁会导致启动失败)。
// 只杀命令行里携带本程序 browser_profile 路径的进程,不影响用户日常使用的 Edge/Chrome。
//
// profile 路径通过环境变量传入,避免用户名含引号/方括号时 PowerShell
// 字符串拼接出错导致清理静默失效。
func killStaleBrowsers() {
	const ps = `Get-CimInstance Win32_Process -Filter "Name='msedge.exe' OR Name='chrome.exe'" |` +
		` Where-Object { $_.CommandLine -and $_.CommandLine.Contains($env:YANHEKT_PROFILE) } |` +
		` ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	cmd := hiddenCmd("powershell", "-NoProfile", "-Command", ps)
	cmd.Env = append(os.Environ(), "YANHEKT_PROFILE="+profileDir)
	_ = cmd.Run() // 查不到就是空操作;PowerShell 不可用也不阻塞抓取
}

var (
	shcore = syscall.NewLazyDLL("shcore.dll")

	procSetDpiCtx    = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetDpiAware  = user32.NewProc("SetProcessDPIAware")
	procSetDpiAware2 = shcore.NewProc("SetProcessDpiAwareness")
)

// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (DPI_AWARENESS_CONTEXT)-4
const dpiCtxPerMonitorV2 = ^uintptr(3)

// enableHiDPI 把进程声明为 Per-Monitor DPI 感知。
//
// 必须在创建任何窗口之前调用:否则 Windows 会把本进程当成 DPI 无关程序,
// 把窗口/菜单先按 96 DPI 渲染成位图再拉伸,在高分屏上就出现"字体发糊"。
// mygo 的 Windows 后端也会在 Init 时做同样的事;这里先声明一次,
// 让 CLI 路径的 msgBox 与 mygo 初始化之前的任何原生窗口都具备 DPI 感知。
//
// 按可用性依次回退到旧 API,保证 Win7 也能跑:
//
//	SetProcessDpiAwarenessContext(PER_MONITOR_AWARE_V2)  Win10 1703+
//	SetProcessDpiAwareness(PER_MONITOR_DPI_AWARE)        Win8.1+
//	SetProcessDPIAware()                                 Vista+
func enableHiDPI() {
	if err := procSetDpiCtx.Find(); err == nil {
		if r, _, _ := procSetDpiCtx.Call(dpiCtxPerMonitorV2); r != 0 {
			return
		}
	}
	if err := procSetDpiAware2.Find(); err == nil {
		// 0=unaware, 1=system aware, 2=per-monitor aware
		if r, _, _ := procSetDpiAware2.Call(2); r == 0 {
			return
		}
	}
	procSetDpiAware.Call()
}

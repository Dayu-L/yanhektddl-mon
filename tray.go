package main

import (
	_ "embed"

	"github.com/egoist/mygo"
)

// 托盘图标:嵌入一张 PNG,由 mygo 自己按 DPI 渲染。
//
// 迁移前这里有一套 Win32 补丁(assets/tray/ 里预渲染 16..128 八档 +
// CreateIconIndirect 自建 HICON + Shell_NotifyIcon(NIM_MODIFY) 替换
// energye/systray 加载的图标),原因是那个库固定按 SM_CXICON 取图再让
// Explorer 二次缩放,250% 缩放下发糊。mygo 直接用 PNG 建图标,尺寸选择
// 交给系统,所以只留一档。
//
// 选 64px:Windows 托盘槽位在 250% 缩放下是 40px,给足源像素让系统缩小,
// 比 32px 放大清楚。
//
//go:embed assets/tray/tray_64.png
var trayIconPNG []byte

// appTray 托盘句柄;退出时由 mygo 统一回收。
var appTray *mygo.Tray

// startTray 创建托盘(须在 App.WhenReady 之后调用,即窗口创建之前/同时)。
//
// 菜单与旧版一致:打开窗口 / 设置… / 退出。Windows 上左键单击图标打开
// 速查窗口,右键弹出菜单(mygo 的托盘在 Windows 上就是这么分派的)。
func startTray() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "status",
		Icon:    trayIconPNG,
		ToolTip: appTitle + " · 左键打开速查窗口",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: "打开窗口", Click: func(*mygo.MenuItem, *mygo.Window) {
				openWindow()
			}},
			{Label: "自定义待办…", Click: func(*mygo.MenuItem, *mygo.Window) {
				openCustomTodoWindow()
			}},
			{Label: "设置…", Click: func(*mygo.MenuItem, *mygo.Window) {
				openSettingsWindow()
			}},
			mygo.Separator(),
			{Label: "退出", Click: func(*mygo.MenuItem, *mygo.Window) {
				logger.Printf(">> 用户从托盘退出")
				quitApp()
			}},
		}),
	})
	if err != nil {
		// 托盘只是入口,但没它就没有任何 GUI 手段关掉服务:
		// 收紧为「关闭窗口即退出」(与旧版托盘超时兜底同一策略)。
		trayBroken.Store(true)
		logger.Printf(">> 托盘创建失败:%v,改为关闭窗口即退出", err)
		return
	}
	appTray = tray
	tray.OnClick(func() { openWindow() })
	logger.Printf(">> 托盘已就绪(左键打开窗口,右键菜单:打开窗口 / 自定义待办 / 设置 / 退出)")
}

package main

// 桌面外壳:用 mygo(纯 Go + 系统 WebView2)承载页面、托盘与生命周期。
//
// 迁移范围:
//   - 窗口:msedge --app 应用窗口        ->  mygo.NewWindow
//   - 页面:本地 HTTP 服务(127.0.0.1)   ->  mygo 自定义协议 mygo://(见 newMux)
//   - 托盘:energye/systray + HICON 补丁  ->  mygo.NewTray
//   - 单实例:CreateMutex + 端口探测唤醒  ->  mygo.App.RequestSingleInstanceLock
//   - 生命周期:SSE 长连接计数看门狗      ->  窗口 OnClose/OnClosed 回调
//
// 前端只改了“删掉 EventSource”一处:页面上的 fetch("/api/…") 全部原样保留,
// 因为自定义协议下页面与接口同源(mygo://localhost,Windows 上是
// http://mygo.localhost),路由仍是 server.go 的 newMux。

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
)

const (
	// shellAppName 是 mygo 侧的应用名(单实例锁的键、窗口状态目录都用它),
	// 保持 ASCII,避免路径里出现中文。
	shellAppName = "YanhektDDL"
	// shellBgColor 与 web/app.css 的 --ground 一致:窗口打开到页面首帧之间
	// 不闪白,WebView2 本身也要一点时间才画出第一帧。
	shellBgColor = "#f2f4f7"
	// 窗口标题;页面 <title> 会覆盖它(仅用于首帧/无页面时的占位)
	appTitle = "延河课堂 DDL"
)

const (
	winKindDashboard = "dashboard"
	winKindSettings  = "settings"
)

var (
	winMu        sync.Mutex
	dashboardWin *mygo.Window
	settingsWin  *mygo.Window

	// quitting 在 App.OnBeforeQuit 里置真:此后 OnClose 不再把关闭拦成「隐藏」,
	// 否则托盘退出会被“关闭到托盘”抵消,进程反而关不掉。
	quitting atomic.Bool
	// quitOnce 防重复触发退出(托盘点击 / --quit / 关闭窗口可能同时来)。
	quitOnce atomic.Bool
	// trayBroken 托盘创建失败时为真:此时没有托盘入口,窗口关掉必须退出,
	// 否则会留下一个用户无法控制的隐形后台进程(沿用旧版兜底语义)。
	trayBroken atomic.Bool
)

// desktopMode 双击 exe 的默认模式:mygo 窗口 + 系统托盘。
// openOnStart 决定先开哪个窗口:速查页(默认)或设置页(--settings)。
func desktopMode(openOnStart string) {
	if err := runShell(openOnStart); err != nil {
		logger.Printf(">> 桌面模式无法启动:%v", err)
		msgBox(err.Error(), appTitle)
	}
}

// runShell 启动桌面外壳并阻塞到退出。
func runShell(openOnStart string) error {
	// WebView2 是 Windows 上承载页面的运行时。缺了它 mygo 建窗口会失败,
	// 与其让用户看到崩溃,不如提前给一句能照做的提示。
	// 注意:CLI 路径(--fetch/--notify/…)根本不进这里,定时巡检不受影响。
	if !mygo.WebViewAvailable() {
		return fmt.Errorf("未检测到 Microsoft Edge WebView2 运行时,无法打开窗口。\n\n" +
			"Windows 11 已自带;Windows 10 请安装后重试:\n" +
			"https://developer.microsoft.com/microsoft-edge/webview2/")
	}

	mygo.App.SetName(shellAppName)

	// 单实例:第二个进程把命令行转交给第一个,然后自己退出(见 OnSecondInstance)
	if !mygo.App.RequestSingleInstanceLock() {
		logger.Printf(">> 已有实例在运行,已请求它打开窗口")
		return nil
	}
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if hasArg(args, "--quit") {
			logger.Printf(">> 收到外部退出请求(--quit)")
			quitApp()
			return
		}
		if hasArg(args, "--settings") {
			logger.Printf(">> 收到第二次启动(--settings),打开设置窗口")
			openSettingsWindow()
			return
		}
		logger.Printf(">> 收到第二次启动,打开速查窗口")
		openWindow()
	})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { quitting.Store(true) })

	mygo.App.WhenReady(func() {
		// 自定义协议要赶在建窗口之前注册:注册后即取代默认的 static frontend
		if err := mygo.Protocol.Handle("mygo", newMux()); err != nil {
			logger.Printf(">> 注册自定义协议失败:%v", err)
			msgBox("页面协议注册失败:"+err.Error(), appTitle)
			quitApp()
			return
		}
		// 按设置同步自动巡检计划任务(开启则补建,关闭则删除)
		syncAutoCheck()
		// 会话保温:常驻期间定期轻量 ping 一次 /api/todos,
		// 避免平台会话空闲过期后刷新/巡检弹登录窗
		startKeepAlive()
		startTray()
		// 首次运行还没有数据 -> 页面自动落到 /login 登录向导页,
		// 由用户点[开始登录]再进入可见浏览器流程(不自动弹窗,避免吓到新手)
		if openOnStart == winKindSettings {
			openSettingsWindow()
		} else {
			openWindow()
		}
		logger.Printf(">> 延河课堂 DDL 已启动(WebView2 外壳 + 系统托盘)")
	})

	if err := mygo.App.Run(); err != nil {
		logger.Printf(">> 事件循环异常退出:%v", err)
		return err
	}
	return nil
}

// openWindow 显示速查窗口:已打开则(从托盘恢复并)切到前台,没打开才新建。
func openWindow() {
	if w := existingWindow(winKindDashboard); w != nil {
		focusWindow(w)
		logger.Printf(">> 速查窗口已存在,已切换到前台")
		return
	}
	winMu.Lock()
	// 双击 / 托盘连点可能并发进来,再确认一次
	if dashboardWin != nil && !dashboardWin.IsDestroyed() {
		w := dashboardWin
		winMu.Unlock()
		focusWindow(w)
		return
	}
	width, height := defaultWindowSize(1180, 880) // 不小到挤,也不大到出屏
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           appTitle,
		URL:             "/",
		Width:           width,
		Height:          height,
		MinWidth:        760, // 速查页三栏布局的下限,再窄就挤了
		MinHeight:       560,
		StateKey:        winKindDashboard, // 记住用户调过的位置与大小
		BackgroundColor: shellBgColor,
	})
	dashboardWin = w
	winMu.Unlock()
	fitOnScreen(w)
	// 站内链接(设置/登录)留在窗口里,站外链接交给系统浏览器:
	// 否则点一条任务就再也回不到速查页(旧版靠 Edge --app 的标签页行为兜着)。
	keepAppNavigation(w)
	watchWindow(w, winKindDashboard, "速查")
	logger.Printf(">> 已打开速查窗口")
}

// openSettingsWindow 打开设置页(独立窗口);已打开则前置。
func openSettingsWindow() {
	if w := existingWindow(winKindSettings); w != nil {
		focusWindow(w)
		logger.Printf(">> 设置窗口已存在,已切换到前台")
		return
	}
	winMu.Lock()
	if settingsWin != nil && !settingsWin.IsDestroyed() {
		w := settingsWin
		winMu.Unlock()
		focusWindow(w)
		return
	}
	width, height := defaultWindowSize(760, 660)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "设置 · " + appTitle,
		URL:             "/settings",
		Width:           width,
		Height:          height,
		MinWidth:        640,
		MinHeight:       520,
		StateKey:        winKindSettings,
		BackgroundColor: shellBgColor,
	})
	settingsWin = w
	winMu.Unlock()
	fitOnScreen(w)
	keepAppNavigation(w)
	watchWindow(w, winKindSettings, "设置")
	logger.Printf(">> 已打开设置窗口")
}

// keepAppNavigation 让窗口只停在应用自己的页面上。
//
// target="_blank" / window.open(任务链接)默认就会交给系统浏览器;
// 这里额外拦住“当前窗口直接跳去外站”的情况(例如页面里有 <a href> 没写
// target),用系统浏览器打开,并把窗口留在原页面。
func keepAppNavigation(w *mygo.Window) {
	page := w.Page()
	if page == nil {
		return
	}
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if req.UserInitiated && isExternalURL(req.URL) {
			url := req.URL
			go func() { _ = mygo.Shell.OpenExternal(url) }()
		}
		return nil // 不开应用内新窗口
	})
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if isExternalURL(e.URL) {
			e.PreventDefault()
			url := e.URL
			go func() { _ = mygo.Shell.OpenExternal(url) }()
			logger.Printf(">> 外站链接已交给系统浏览器:%s", url)
		}
	})
}

// isExternalURL 判断是否是 http(s) 外部站点(应用自己的页面走 mygo 协议,
// Windows 上呈现为 http://mygo.localhost,这里一并排除)。
func isExternalURL(raw string) bool {
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "http://mygo.localhost"), strings.HasPrefix(lower, "mygo://"):
		return false
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return true
	}
	return false
}

// fitOnScreen 把恢复出来的窗口收进主屏工作区。
//
// mygo 会按 StateKey 记住上次的位置和大小;换过显示器、改过缩放的机器上,
// 恢复出来的窗口可能比屏幕还大,标题栏跑到屏幕外就再也拖不回来。
func fitOnScreen(w *mygo.Window) {
	work, ok := primaryWorkArea()
	if !ok {
		return
	}
	b := w.Bounds()
	if b.X >= work.X && b.Y >= work.Y &&
		b.X+b.Width <= work.X+work.Width &&
		b.Y+b.Height <= work.Y+work.Height && b.Width > 0 && b.Height > 0 {
		return
	}
	width, height := b.Width, b.Height
	if width > work.Width-60 {
		width = work.Width - 60
	}
	if height > work.Height-60 {
		height = work.Height - 60
	}
	w.SetSize(width, height)
	w.Center()
	logger.Printf(">> 上次的窗口位置超出屏幕,已收回到可见区域(%dx%d)", width, height)
}

// primaryWorkArea 返回主显示器的工作区(DIP,已排除任务栏)。
func primaryWorkArea() (mygo.Rectangle, bool) {
	displays := mygo.Screen.Displays()
	for _, d := range displays {
		if d.Primary {
			return d.WorkArea, true
		}
	}
	if len(displays) > 0 {
		return displays[0].WorkArea, true
	}
	return mygo.Rectangle{}, false
}

// defaultWindowSize 把小屏(或高缩放)上的默认尺寸收进可用工作区,
// 免得窗口一开就比屏幕高、标题栏跑到屏幕外(旧版 --window-size 就有这问题)。
func defaultWindowSize(width, height int) (int, int) {
	for _, d := range mygo.Screen.Displays() {
		if !d.Primary {
			continue
		}
		// 留一点边距:窗口贴边会让用户找不到拖拽手柄
		if maxWidth := d.WorkArea.Width - 60; maxWidth > 0 && width > maxWidth {
			width = maxWidth
		}
		if maxHeight := d.WorkArea.Height - 60; maxHeight > 0 && height > maxHeight {
			height = maxHeight
		}
		break
	}
	return width, height
}

// existingWindow 取某类窗口;已销毁的视为不存在。
func existingWindow(kind string) *mygo.Window {
	winMu.Lock()
	defer winMu.Unlock()
	w := dashboardWin
	if kind == winKindSettings {
		w = settingsWin
	}
	if w == nil || w.IsDestroyed() {
		return nil
	}
	return w
}

// focusWindow 把窗口从最小化/托盘恢复并切到前台。
func focusWindow(w *mygo.Window) {
	if w.IsMinimized() {
		w.Restore()
	}
	w.Show()
	w.Focus()
}

// watchWindow 给窗口接上「关闭行为」与「关闭后计数」。
//
// 关闭语义与设置页一致:
//   - 留在托盘:OnClose 里拦成 Hide,窗口不销毁,进程常驻托盘;
//   - 关闭即退出:放行关闭,最后一个窗口消失后退出(见 OnClosed)。
//
// 托盘创建失败(trayBroken)时一律按“关闭即退出”处理,避免留下隐形进程。
func watchWindow(w *mygo.Window, kind, label string) {
	w.OnClose(func(e *mygo.CloseEvent) {
		if quitting.Load() {
			return // 程序正在退出:放行
		}
		if currentSettings().CloseBehavior == closeBehaviorTray && !trayBroken.Load() {
			e.PreventDefault()
			w.Hide()
			logger.Printf(">> %s窗口已最小化到托盘", label)
		}
	})
	w.OnClosed(func() {
		winMu.Lock()
		if kind == winKindSettings {
			if settingsWin == w {
				settingsWin = nil
			}
		} else if dashboardWin == w {
			dashboardWin = nil
		}
		winMu.Unlock()
		logger.Printf(">> %s窗口已关闭", label)

		if quitting.Load() || hasLiveWindows() {
			return
		}
		if trayBroken.Load() || currentSettings().CloseBehavior == closeBehaviorExit {
			quitApp()
		}
	})
}

// hasLiveWindows 判断是否还有存活的应用窗口。
func hasLiveWindows() bool {
	winMu.Lock()
	defer winMu.Unlock()
	for _, w := range []*mygo.Window{dashboardWin, settingsWin} {
		if w != nil && !w.IsDestroyed() {
			return true
		}
	}
	return false
}

// quitApp 统一的退出入口(托盘退出 / --quit / 关闭窗口按设置退出)。
//
// mygo 的 App.Quit 会先跑 OnBeforeQuit(置 quitting),再关窗口,
// 所以“关闭到托盘”的窗口不会把退出取消掉。
func quitApp() {
	if !quitOnce.CompareAndSwap(false, true) {
		return
	}
	logger.Printf(">> 收到退出请求,正在退出")
	if !mygo.App.IsReady() {
		// 极端情况:服务还没跑起来就被要求退出(启动竞态)
		os.Exit(0)
		return
	}
	mygo.App.Quit()
}

// quitRunning 让正在运行的桌面实例退出(--quit 的实现)。
//
// 没有本地端口可依赖了,改走 mygo 的单实例通道:第二个进程把命令行交给
// 第一个实例,由它的 OnSecondInstance 看到 --quit 后退出。
// 返回 false 表示根本没找到运行中的实例。
func quitRunning() bool {
	mygo.App.SetName(shellAppName)
	return !mygo.App.RequestSingleInstanceLock()
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

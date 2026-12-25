package main

// 桌面外壳:用 mygo(纯 Go + 原生 UI)承载三个窗口、托盘与生命周期。
//
// 迁移历程(详见 docs/mygo-migration-plan.md、docs/native-ui-feasibility.md):
//   - 窗口:msedge --app 应用窗口        ->  mygo.NewWindow
//   - 页面:本地 HTTP 服务 + WebView     ->  mygo/ui 原生视图(速查/设置/登录三窗)
//   - 托盘:energye/systray + HICON 补丁  ->  mygo.NewTray
//   - 单实例:CreateMutex + 端口探测唤醒  ->  mygo.App.RequestSingleInstanceLock
//   - 生命周期:SSE 长连接计数看门狗      ->  窗口 OnClose/OnClosed 回调
//
// 三个窗口的角色(roleDashboard / roleSettings / roleLogin)各只能有一个窗口;
// 窗口不再有网页,也就不再有导航拦截、自定义协议与本地端口。

import (
	"os"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
)

const (
	// shellAppName 是 mygo 侧的应用名(单实例锁的键、窗口状态目录都用它),
	// 保持 ASCII,避免路径里出现中文。
	shellAppName = "YanhektDDL"
	// shellBgColor 是页面底色(原网页版 app.css 的 --ground #f2f4f7)
	shellBgColor = "#f2f4f7"
	// 窗口标题(任务栏/Alt-Tab 里显示的)
	appTitle = "延河课堂 DDL"
)

// 窗口角色:同类窗口只能有一个(按角色查,已存在则前置)。
type winRole int

const (
	roleNone       winRole = iota
	roleDashboard          // 速查窗口
	roleSettings           // 设置窗口
	roleLogin              // 登录向导窗口
	roleCustomTodo         // 自定义待办窗口
)

// allWinRoles 所有需要参与窗口去重/关闭计数的角色。
var allWinRoles = []winRole{roleDashboard, roleSettings, roleLogin, roleCustomTodo}

// String 用作日志里的窗口叫法与托盘文案。
func (r winRole) String() string {
	switch r {
	case roleDashboard:
		return "速查"
	case roleSettings:
		return "设置"
	case roleLogin:
		return "登录"
	case roleCustomTodo:
		return "自定义待办"
	}
	return "未知"
}

// stateKey 是窗口状态(位置/大小)的键,与角色一一对应。
func (r winRole) stateKey() string {
	switch r {
	case roleSettings:
		return "settings"
	case roleLogin:
		return "login"
	case roleCustomTodo:
		return "custom_todo"
	}
	return "dashboard"
}

var (
	winMu         sync.Mutex
	dashboardWin  *mygo.Window
	settingsWin   *mygo.Window
	loginWin      *mygo.Window
	customTodoWin *mygo.Window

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
func desktopMode(openOnStart winRole) {
	// 告诉浏览器层「这是长驻进程」:headless 实例可以在刷新之间留一会儿复用
	// (命令行是一次性进程,留下的 Edge 会变成占着 profile 锁的孤儿,所以不缓存)。
	desktopShell = true
	if err := runShell(openOnStart); err != nil {
		logger.Printf(">> 桌面模式无法启动:%v", err)
		msgBox(err.Error(), appTitle)
	}
}

// runShell 启动桌面外壳并阻塞到退出。
func runShell(openOnStart winRole) error {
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
		// 按设置同步自动巡检计划任务(开启则补建,关闭则删除)
		syncAutoCheck()
		// 会话保温:常驻期间定期轻量 ping 一次 /api/todos,
		// 避免平台会话空闲过期后刷新/巡检弹登录窗
		startKeepAlive()
		startTray()
		// 首次运行还没有数据 -> 直接开登录向导窗口,
		// 由用户点[开始登录]再进入可见浏览器流程(不自动弹窗,避免吓到新手)
		switch {
		case openOnStart == roleSettings:
			openSettingsWindow()
		case openOnStart == roleLogin:
			openLoginWindow(false)
		case !hasDashboardData():
			// 首次运行还没有数据:直接进登录向导(不再先开速查页再被重定向)
			openLoginWindow(false)
		default:
			openWindow()
		}
		logger.Printf(">> 延河课堂 DDL 已启动(原生 UI + 系统托盘)")
	})

	if err := mygo.App.Run(); err != nil {
		logger.Printf(">> 事件循环异常退出:%v", err)
		return err
	}
	return nil
}

// openWindow 显示速查窗口:已打开则(从托盘恢复并)切到前台,没打开才新建。
func openWindow() {
	if w := windowFor(roleDashboard); w != nil {
		focusWindow(w)
		logger.Printf(">> 速查窗口已存在,已切换到前台")
		return
	}
	// 首次运行还没有快照(也没有自定义待办):直接开登录向导
	// (托盘「打开窗口」/ 设置页「返回」都走这里)
	if !hasDashboardData() {
		openLoginWindow(false)
		return
	}
	openNativeDashboardWindow()
}

// openSettingsWindow 打开设置窗口(独立窗口);已打开则前置。
func openSettingsWindow() {
	if w := windowFor(roleSettings); w != nil {
		focusWindow(w)
		logger.Printf(">> 设置窗口已存在,已切换到前台")
		return
	}
	openNativeSettingsWindow()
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

// ---------------- 窗口角色表 ----------------

// windowFor 取某角色当前持有的窗口;已销毁的顺手清理。
func windowFor(role winRole) *mygo.Window {
	winMu.Lock()
	defer winMu.Unlock()
	return liveLocked(role)
}

// roleFieldLocked 返回该角色对应的窗口字段地址;调用方已持锁。
func roleFieldLocked(role winRole) **mygo.Window {
	switch role {
	case roleDashboard:
		return &dashboardWin
	case roleSettings:
		return &settingsWin
	case roleLogin:
		return &loginWin
	case roleCustomTodo:
		return &customTodoWin
	}
	return nil
}

// liveLocked 同 windowFor,但调用方已持锁。
func liveLocked(role winRole) *mygo.Window {
	p := roleFieldLocked(role)
	if p == nil {
		return nil
	}
	w := *p
	if w == nil {
		return nil
	}
	if w.IsDestroyed() {
		*p = nil
		return nil
	}
	return w
}

// setRoleLocked 给窗口登记角色;一个窗口只能占一个角色,换页时把旧角色摘掉。
func setRoleLocked(role winRole, w *mygo.Window) {
	for _, other := range allWinRoles {
		if p := roleFieldLocked(other); p != nil && *p == w {
			*p = nil
		}
	}
	if p := roleFieldLocked(role); p != nil {
		*p = w
	}
}

// clearWindow 窗口关闭时按对象清空角色。
func clearWindow(w *mygo.Window) {
	winMu.Lock()
	defer winMu.Unlock()
	for _, role := range allWinRoles {
		if p := roleFieldLocked(role); p != nil && *p == w {
			*p = nil
		}
	}
}

// adoptRole 给窗口登记角色;若同类窗口已存在(并发创建),保留新的、收掉旧的。
func adoptRole(w *mygo.Window, role winRole) {
	if role == roleNone {
		return
	}
	winMu.Lock()
	old := liveLocked(role)
	if old == w {
		old = nil
	}
	setRoleLocked(role, w) // 先占位:销毁 old 时不会误判成"最后一个窗口"
	winMu.Unlock()
	if old != nil {
		logger.Printf(">> 另一个窗口也在显示%s页,收掉旧的", role)
		dismissWindow(old)
		focusWindow(w)
	}
}

// dismissWindow 程序自己关掉一个窗口(角色切换/去重时用)。
//
// 用 Destroy 而不是 Close:Close 会走 OnClose,而"留在托盘"模式下 OnClose
// 会把关闭拦成 Hide,窗口关不掉、角色表也清不干净。
func dismissWindow(w *mygo.Window) {
	if w == nil || w.IsDestroyed() {
		return
	}
	w.Destroy()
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
func watchWindow(w *mygo.Window, role winRole) {
	w.OnClose(func(e *mygo.CloseEvent) {
		if quitting.Load() {
			return // 程序正在退出:放行
		}
		if currentSettings().CloseBehavior == closeBehaviorTray && !trayBroken.Load() {
			e.PreventDefault()
			w.Hide()
			logger.Printf(">> %s窗口已最小化到托盘", role)
		}
	})
	w.OnClosed(func() {
		clearWindow(w)
		logger.Printf(">> %s窗口已关闭", role)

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
	for _, role := range allWinRoles {
		if liveLocked(role) != nil {
			return true
		}
	}
	return false
}

// hasSnapshotData 是否已有抓取快照(没有就是首次运行,该进登录向导)。
func hasSnapshotData() bool {
	_, err := loadSnapshot()
	return err == nil
}

// hasDashboardData 是否已有可展示的数据(课程快照或自定义待办)。
func hasDashboardData() bool {
	return hasSnapshotData() || len(loadCustomTodos()) > 0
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
	// 空闲复用的浏览器要显式关掉:它是本进程的子进程,不关就会一直占着 profile 锁
	closeIdleBrowser()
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

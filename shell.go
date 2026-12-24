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
	"github.com/egoist/mygo/protocol"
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

// 窗口角色:由「窗口当前显示哪一页」决定,而不是由谁创建。
//
// 页面之间是窗口内普通导航(<a href>、location.href),窗口会换页;
// 如果按"创建意图"记账,换页后指针就会指向错误的页面(设置窗口换页成速查后,
// 点托盘「设置…」前置出来的还是速查页),而且没有任何机制阻止同类页面出现两个
// 窗口(托盘开设置窗口后点「← 返回」就会多一个速查窗口)。见 docs/window-dedupe-fix.md。
type winRole int

const (
	roleNone      winRole = iota
	roleDashboard         // 速查页 "/"
	roleSettings          // 设置页 "/settings"
	roleLogin             // 登录向导 "/login"
)

// String 用作日志里的窗口叫法与托盘文案。
func (r winRole) String() string {
	switch r {
	case roleDashboard:
		return "速查"
	case roleSettings:
		return "设置"
	case roleLogin:
		return "登录"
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
	}
	return "dashboard"
}

// 站内跳转的处理方式(见 navDecision)。
type navAction int

const (
	navAllow          navAction = iota // 放行,让本窗口换页
	navFocusOther                      // 拦下,前置另一个同类窗口
	navDismissCurrent                  // 拦下,关掉本窗口并前置另一个同类窗口
)

var (
	winMu        sync.Mutex
	dashboardWin *mygo.Window
	settingsWin  *mygo.Window
	loginWin     *mygo.Window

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
		if err := protocol.Handle("mygo", newMux()); err != nil {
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
		switch {
		case openOnStart == roleSettings:
			openSettingsWindow()
		case openOnStart == roleLogin:
			openLoginWindow(false)
		case !hasSnapshotData():
			// 首次运行还没有数据:直接进登录向导(不再先开速查页再被重定向)
			openLoginWindow(false)
		default:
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
	if w := windowFor(roleDashboard); w != nil {
		focusWindow(w)
		logger.Printf(">> 速查窗口已存在,已切换到前台")
		return
	}
	// 首次运行还没有快照:打开速查页只会被服务端重定向到 /login,
	// 不如直接把登录向导叫出来(托盘「打开窗口」/ 设置页「返回」都会走这里)
	if !hasSnapshotData() {
		openLoginWindow(false)
		return
	}
	if !dashboardBrowserEnabled() {
		openNativeDashboardWindow()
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
		StateKey:        roleDashboard.stateKey(), // 记住用户调过的位置与大小
		BackgroundColor: shellBgColor,
	})
	// 站内链接(设置/登录)留在窗口里,站外链接交给系统浏览器:
	// 否则点一条任务就再也回不到速查页(旧版靠 Edge --app 的标签页行为兜着)。
	keepAppNavigation(w)
	watchWindow(w, roleDashboard)
	adoptRole(w, roleDashboard) // 并发兜底:真撞上了就收掉多余的那个
	if w.IsDestroyed() {
		return
	}
	fitOnScreen(w)
	logger.Printf(">> 已打开速查窗口")
}

// openSettingsWindow 打开设置页(独立窗口);已打开则前置。
// 默认是原生 UI 版(settings_native.go);--web-settings / YANHEK_WEB_SETTINGS=1
// 退回原来的网页版窗口(试点期兜底)。
func openSettingsWindow() {
	if w := windowFor(roleSettings); w != nil {
		focusWindow(w)
		logger.Printf(">> 设置窗口已存在,已切换到前台")
		return
	}
	if !settingsBrowserEnabled() {
		openNativeSettingsWindow()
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
		StateKey:        roleSettings.stateKey(),
		BackgroundColor: shellBgColor,
	})
	keepAppNavigation(w)
	watchWindow(w, roleSettings)
	adoptRole(w, roleSettings)
	if w.IsDestroyed() {
		return
	}
	fitOnScreen(w)
	logger.Printf(">> 已打开设置窗口")
}

// keepAppNavigation 让窗口只停在应用自己的页面上,并保证同类页面只有一个窗口。
//
// 两条规则:
//   - 站外链接(任务页面)交给系统浏览器,窗口留在原页面;
//   - 站内跳转按 navDecision 处理:设置页点「返回」= 关掉本窗口回到已有速查窗口,
//     速查页点「设置」= 前置已有设置窗口;没有冲突时放行,窗口换页并换角色。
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
			return
		}
		cur := roleOfURL(page.URL())
		target := roleOfURL(e.URL)
		// 设置/登录永远是独立窗口:站内页上的「设置」「重新登录」链接 ->
		// 打开或前置对应窗口,不把当前窗口换页。对应窗口自己(网页版兜底时
		// 它在 /login 上点「设置」)放行。
		if target == roleSettings || target == roleLogin {
			role := target
			if cur2 := windowFor(role); cur2 == w {
				// 对应窗口自己 -> 放行
			} else {
				e.PreventDefault()
				url := e.URL
				go func() {
					if cur2 != nil {
						logger.Printf(">> 已打开%s窗口,改为前置它", role)
						focusWindow(cur2)
					} else if role == roleSettings {
						openSettingsWindow()
					} else {
						openLoginWindow(strings.Contains(url, "from=banner"))
					}
				}()
				return
			}
		}
		other := windowForOther(target, w)
		switch navDecision(cur, target, other != nil) {
		case navDismissCurrent:
			// 「← 返回」:关掉设置窗口,把已有速查窗口前置。
			// Destroy 不触发 OnClose(所以不会被"收进托盘"拦下),而此刻另一个
			// 窗口还在,OnClosed 不会把它当成"最后一个窗口关闭"而退出。
			e.PreventDefault()
			go func() {
				logger.Printf(">> 设置页返回:关闭设置窗口并前置速查窗口")
				dismissWindow(w)
				focusWindow(other)
			}()
		case navFocusOther:
			e.PreventDefault()
			go func() {
				logger.Printf(">> 另一个窗口已在显示%s页,改为前置它", target)
				focusWindow(other)
			}()
		}
	})
	// 导航完成后再按 URL 校正角色:覆盖"登录成功后页面自己跳回 /"这类
	// 没法提前拦截的换页,并把重复窗口收掉。
	page.OnDidNavigate(func(url string) {
		adoptRole(w, roleOfURL(url))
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

// ---------------- 窗口角色表 ----------------

// roleOfURL 判定 URL 属于哪一类页面:设置 /settings、速查 /、登录 /login。
func roleOfURL(raw string) winRole {
	path, ok := appPath(raw)
	if !ok {
		return roleNone
	}
	switch path {
	case "/settings":
		return roleSettings
	case "/login":
		return roleLogin
	case "/":
		return roleDashboard
	}
	return roleNone
}

// appPath 从应用自己的 URL 里取路径;非本站地址返回 ok=false。
//
// 兼容自定义协议原样(mygo://localhost/settings)与 Windows 上 WebView2
// 呈现的形式(http://mygo.localhost/settings)。
func appPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	lower := strings.ToLower(raw)
	var rest string
	switch {
	case strings.HasPrefix(lower, "mygo://"):
		rest = raw[len("mygo://"):]
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			rest = rest[i:]
		} else {
			return "/", true
		}
	case strings.HasPrefix(lower, "http://mygo.localhost"):
		rest = raw[len("http://mygo.localhost"):]
		if rest == "" {
			return "/", true
		}
		if rest[0] != '/' {
			return "", false // 例如 http://mygo.localhost.evil/
		}
	default:
		return "", false
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		rest = "/"
	}
	for len(rest) > 1 && strings.HasSuffix(rest, "/") {
		rest = rest[:len(rest)-1]
	}
	return rest, true
}

// navDecision 决定站内跳转怎么处理(纯函数,便于单测)。
//
//	cur    当前窗口显示的页面角色
//	target 目标页面角色
//	other  该类页面是否已经开在另一个窗口里
func navDecision(cur, target winRole, other bool) navAction {
	if target == roleNone || !other || cur == target {
		return navAllow
	}
	switch cur {
	case roleNone:
		// 当前是临时页(登录向导 /login、刚建好的 about:blank):放行,
		// 让这个窗口变成目标页,重复窗口由 adoptRole 收掉 —— 此时保留
		// "用户正在看的这个"比把他眼前的窗口关掉更好。
		return navAllow
	case roleSettings, roleLogin:
		// 设置页点「返回」/ 网页登录页登录成功后跳回 /:回到已有的速查窗口,本窗口关掉
		return navDismissCurrent
	default:
		// 速查页点「设置」:把已有的设置窗口前置,速查窗口不动
		return navFocusOther
	}
}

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

// windowForOther 取某角色的窗口,但排除 self(当前这个窗口)。
func windowForOther(role winRole, self *mygo.Window) *mygo.Window {
	if role == roleNone {
		return nil
	}
	if w := windowFor(role); w != nil && w != self {
		return w
	}
	return nil
}

// setRoleLocked 给窗口登记角色;一个窗口只能占一个角色,换页时把旧角色摘掉。
func setRoleLocked(role winRole, w *mygo.Window) {
	for _, other := range []winRole{roleDashboard, roleSettings, roleLogin} {
		if p := roleFieldLocked(other); p != nil && *p == w {
			*p = nil
		}
	}
	if p := roleFieldLocked(role); p != nil {
		*p = w
	}
}

// clearWindow 窗口关闭时按对象清空角色(窗口可能已经换过页,不能按创建类型清)。
func clearWindow(w *mygo.Window) {
	winMu.Lock()
	defer winMu.Unlock()
	for _, role := range []winRole{roleDashboard, roleSettings, roleLogin} {
		if p := roleFieldLocked(role); p != nil && *p == w {
			*p = nil
		}
	}
}

// adoptRole 让「角色 = 当前页面」这条不变量成立:导航完成后调用。
//
// 若另一个窗口已经占着同一角色(例如设置窗口里登录成功后页面自己跳回了 /),
// 保留刚导航完的这个窗口、收掉旧的:用户正在看的那个窗口继续活着,
// 比"保留先到的、把眼前的窗口关掉"更不容易吓到人。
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
	for _, role := range []winRole{roleDashboard, roleSettings, roleLogin} {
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

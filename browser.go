package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

var errNotLoggedIn = errors.New("未登录")

const (
	actionTO    = 60 * time.Second  // 单次导航/脚本执行上限
	bootTO      = 30 * time.Second  // 浏览器启动(管道模式之外的握手)上限
	pipeBootTO  = 12 * time.Second  // 管道模式首次尝试上限:旧版浏览器不认 Windows 管道参数,尽快回退
	todosWaitTO = 15 * time.Second  // eclass 待办轮询窗口:覆盖会话过期后的 CAS 静默续期重定向链
	zhsLoginTO  = 120 * time.Second // 登录向导中智慧树(可选数据源)的等待上限:微信扫码/手机号登录预留时间

	// navReadyTO 非阻塞导航后「新页面可以执行 JS」的上限。
	// 智慧树的页面全是 SPA,未登录时还会自己再跳一次登录页 —— chromedp.Navigate
	// 要等 load 事件,实测能被拖到 20 秒;而我们真正需要的只是新的执行上下文
	// 可用,实测 0.1-0.5 秒就绪。
	navReadyTO = 8 * time.Second
	// zhsPollGap 智慧树登录轮询间隔。一次探测就是一次 fetch(实测 120-180ms),
	// 1 秒以内既不给平台压力,也不会让用户扫完码还干等(原来固定 3 秒)。
	zhsPollGap = 800 * time.Millisecond
	// pollFailTO 登录轮询连续取不到页面上下文多久,才判定「窗口被关掉」并重开。
	// 登录成功后有一次整页跳转,期间 eval 必然连续失败;按时间而不是次数判,阈值
	// 才不随轮询间隔变化(原来是「连续 4 次」,间隔一改就变味)。
	pollFailTO = 10 * time.Second
	// zhsProbeEvalTO 登录轮询里单次页面探测的超时。页面弹出原生对话框时
	// Runtime.evaluate 会挂到对话框被关掉,不能用 60 秒的默认上限。
	zhsProbeEvalTO = 5 * time.Second
	// idleBrowserTTL 空闲浏览器保留时长:桌面模式下用户排查完登录状态接着点刷新、
	// 或连点两次刷新时,省掉一次 2 秒级的冷启动。命令行不复用(进程退出后残留的
	// Edge 会一直占着 profile 锁)。
	idleBrowserTTL = 120 * time.Second
)

// preferWebSocket 记录本次运行是否已回退到 WebSocket 传输。
//
// chromedp 0.24 在 Windows 默认用管道(--remote-debugging-io-pipes),这个
// 开关只有较新的 Chromium 才支持;旧版 Edge/Chrome、被组策略管控或
// 以管理员身份运行时,管道可能直接失败(“chrome failed to start”且
// stderr 为空)。一旦管道失败就改走 WebSocket(--remote-debugging-port=0),
// 这是 Chromium 十几年都稳定的方式,后续启动不再重试管道。
var preferWebSocket atomic.Bool

// 可见窗口登录完成后的统一错误(两条路径共用同一份文案)。
var (
	errLoginWaitTimeout = errors.New("等待统一身份认证超时,未获取到有效会话")
	errStillNotLoggedIn = errors.New("登录后仍未获取到有效会话,请检查账号")
)

// desktopShell 是否跑在长驻的桌面外壳里(由 desktopMode 置真)。
// 只影响「浏览器要不要在刷新之间留着复用」:命令行是一次性进程。
var desktopShell bool

// ---------------------------------------------------------------- 浏览器会话

// browserCandidates 按优先级列出系统里可能存在的 Edge / Chrome。
// 用环境变量拼路径,兼容装在非 C 盘、以及“仅当前用户”安装(Chrome 默认
// 就是装到 %LOCALAPPDATA%,不少同学的机器上 Program Files 里没有)。
func browserCandidates() []string {
	var out []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		root := os.Getenv(env)
		if root == "" {
			continue
		}
		out = append(out,
			filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"))
	}
	return append(out,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	)
}

func findBrowserBin() string {
	seen := map[string]bool{}
	for _, p := range browserCandidates() {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// ensureProfileDir 确保浏览器配置目录存在且可写。
// 便携版若被放进 Program Files 等只读位置,Edge 无法建 profile,
// 会以“chrome failed to start”退出;此时自动改用 %LOCALAPPDATA% 下的目录。
func ensureProfileDir() error {
	// Edge/Chrome 的 --user-data-dir 只认绝对路径(相对路径会被判成无法读写)
	if abs, err := filepath.Abs(profileDir); err == nil {
		profileDir = abs
	}
	if err := os.MkdirAll(profileDir, 0o755); err == nil {
		probe := filepath.Join(profileDir, ".write-test")
		if os.WriteFile(probe, []byte("ok"), 0o644) == nil {
			os.Remove(probe)
			return nil
		}
	}
	dir := localDataDir()
	if dir == "" {
		return fmt.Errorf("配置目录不可写:%s", profileDir)
	}
	alt := filepath.Join(dir, "browser_profile")
	if err := os.MkdirAll(alt, 0o755); err != nil {
		return fmt.Errorf("配置目录不可写:%s", profileDir)
	}
	logger.Printf("[浏览器] 配置目录 %s 不可写,改用 %s", profileDir, alt)
	profileDir = alt
	return nil
}

// browserSession 一个受控的 Edge/Chrome 实例(独立 profile,不影响日常浏览器)。
//
// 库选型说明:chromedp 纯 CDP 实现,浏览器直接作为本进程子进程启动,
// 不向 %TEMP% 或其他位置释放任何辅助可执行文件,避免杀软误报
// (前一代 rod 默认释放 leakless.exe,Windows Defender 屡次误判为木马)。
type browserSession struct {
	allocCtx    context.Context
	cancelAlloc context.CancelFunc
	tab         context.Context
	cancelTab   context.CancelFunc
	visible     bool // 可见窗口:不参与空闲复用,也不要自作主张再开标签页
}

// openBrowser 启动持久化浏览器;visible=true 时显示窗口(供人工登录)。
// 启动失败("chrome failed to start",典型原因是上次强杀宿主遗留的孤儿 Edge
// 占着 profile 锁,或刚关掉的 headless 实例还没释放锁)时自动清锁重试。
// 慢机器/杀软扫描 profile 目录时首次退出可能滞后数秒,故退避重试总计约 10 秒。
func openBrowser(visible bool) (*browserSession, error) {
	var s *browserSession
	var err error
	retryDelays := []time.Duration{2 * time.Second, 3 * time.Second, 5 * time.Second}
	for attempt := 1; ; attempt++ {
		killStaleBrowsers() // 清掉强杀宿主后遗留的孤儿 Edge(占着 profile 锁)
		// 第 1 次走管道(不占端口);失败后本次运行固定走 WebSocket。
		ws := preferWebSocket.Load() || attempt > 1
		timeout := bootTO
		if !ws {
			timeout = pipeBootTO
		}
		s, err = tryOpenBrowser(visible, ws, timeout)
		if err == nil {
			if ws && !preferWebSocket.Swap(true) {
				logger.Printf("[浏览器] 管道传输不可用,已切换到 WebSocket 传输")
			}
			return s, nil
		}
		if attempt > len(retryDelays) {
			return nil, err
		}
		delay := retryDelays[attempt-1]
		logger.Printf("[浏览器] 第 %d 次启动失败:%v;%.0f 秒后清理残留并重试",
			attempt, err, delay.Seconds())
		time.Sleep(delay)
	}
}

func tryOpenBrowser(visible, ws bool, timeout time.Duration) (*browserSession, error) {
	bin := findBrowserBin()
	if bin == "" {
		return nil, errors.New("未找到 Microsoft Edge / Chrome,无法启动抓取浏览器(请安装 Edge 后重试)")
	}
	if err := ensureProfileDir(); err != nil {
		return nil, err
	}
	transport := "管道"
	if ws {
		transport = "WebSocket"
	}
	logger.Printf("[浏览器] 启动 %s(可见=%v,%s,配置=%s)", bin, visible, transport, profileDir)
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(bin),
		chromedp.UserDataDir(profileDir),
		chromedp.Flag("no-first-run", true),
		chromedp.Flag("no-default-browser-check", true),
		// 注意:不要加 --disable-blink-features=AutomationControlled 之类的
		// “反检测”标志:Edge 会弹“不受支持的命令行标志”警告条,且该标志
		// 在杀软眼里是恶意软件常用特征。抓取走的是已登录会话内的普通
		// fetch,平台并不检查 navigator.webdriver,无需伪装。
	)
	if strings.EqualFold(filepath.Base(bin), "msedge.exe") {
		// Edge 133+ 已知 bug(EdgeWebDriver#189、playwright-dotnet#3155):
		// 新路径/新环境下首次启动会被 Windows 程序兼容性助手(PCA)盯上,
		// Edge 随即自我重启一次(给新进程追加 --edge-skip-compat-layer-relaunch
		// 防止循环),原进程立刻退出。chromedp 只看到子进程死掉且 stderr 为空,
		// 报 "chrome failed to start",重启出来的 Edge 则变成停在 about:blank
		// 的孤儿窗口,谁也控制不了。主动带上该标志即可跳过这次重启。
		// 仅对 msedge 加:Chrome 不认识这个标志,会弹警告条。
		opts = append(opts, chromedp.Flag("edge-skip-compat-layer-relaunch", true))
	}
	if ws {
		// WebSocket 传输:兼容老版 Chromium。端口固定随机并只绑本机。
		opts = append(opts,
			remote.WebSocket,
			chromedp.Flag("remote-debugging-port", "0"),
			chromedp.Flag("remote-debugging-address", "127.0.0.1"),
		)
	}
	if visible {
		// 移除 headless / enable-automation 等,窗口行为与手动打开一致
		opts = append(opts, chromedp.VisibleWindow)
	} else {
		opts = append(opts, chromedp.Flag("enable-automation", false))
	}

	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	tab, cancelTab := chromedp.NewContext(alloc)
	// 第一次 Run 才真正拉起浏览器。加超时:某些被管控的机器会“进程活着但
	// 不响应 CDP”,没有超时的话登录页会一直转圈。
	done := make(chan error, 1)
	go func() { done <- chromedp.Do(tab) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			cancelTab()
			cancelAlloc()
			return nil, fmt.Errorf("启动 %s 失败(%s,配置目录 %s):%w",
				filepath.Base(bin), transport, profileDir, err)
		}
	case <-timer.C:
		cancelTab()
		cancelAlloc()
		return nil, fmt.Errorf("启动 %s 超时(%s 内未响应,%s,配置目录 %s)",
			filepath.Base(bin), timeout, transport, profileDir)
	}
	return &browserSession{allocCtx: alloc, cancelAlloc: cancelAlloc,
		tab: tab, cancelTab: cancelTab, visible: visible}, nil
}

func (s *browserSession) close() {
	s.closeTab()
	if s.cancelAlloc != nil {
		s.cancelAlloc() // 浏览器随本会话退出而终止
	}
}

// closeTab 只关标签页(第二个标签页用,别把整个浏览器带走)。
func (s *browserSession) closeTab() {
	if s.cancelTab != nil {
		s.cancelTab()
		s.cancelTab = nil
	}
}

// navigate 跳转并等待页面稳定(对应旧版 goto + sleep)
func (s *browserSession) navigate(url string, settle time.Duration) error {
	nctx, cancel := context.WithTimeout(s.tab, actionTO)
	defer cancel()
	if err := chromedp.Do(nctx, chromedp.Navigate(url)); err != nil {
		return err
	}
	time.Sleep(settle)
	return nil
}

// navigateFast 只发 Page.navigate,不等 load 事件。
// chromedp.Navigate 内部是 waitLoad(Page.navigate + 等 loadEventFired),
// 对 SPA 来说既慢又不可靠(见 navReadyTO 的注释)。
func (s *browserSession) navigateFast(url string) error {
	nctx, cancel := context.WithTimeout(s.tab, actionTO)
	defer cancel()
	_, err := chromedp.Run(nctx, func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		_, perr := cdp.Call(ctx, t, page.Navigate, page.NavigateParams{URL: url})
		return chromedp.Void{}, perr
	})
	return err
}

// navigateReady 非阻塞导航,并等到「新页面能执行 JS」为止(最多 navReadyTO)。
//
// 就绪判据用导航前埋在旧文档里的标记:标记消失 = 换了文档;地址已等于目标 =
// 同文档内的 hash 跳转(预热作业考试页复用的就是同一个 document)。
// 不能只看 location.hostname:导航刚返回时 eval 还可能落在旧文档上,
// 同一域名下会提前返回。
func (s *browserSession) navigateReady(url string) error {
	marker := "nav-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	_, _ = s.eval("(window.__piNavToken = " + strconv.Quote(marker) + ", 'ok')")
	if err := s.navigateFast(url); err != nil {
		return err
	}
	deadline := time.Now().Add(navReadyTO)
	for time.Now().Before(deadline) {
		out, err := s.eval(`JSON.stringify({t: window.__piNavToken || '', h: location.href})`)
		if err == nil {
			var st struct{ T, H string }
			if json.Unmarshal([]byte(out), &st) == nil {
				if st.T != marker || st.H == url {
					return nil
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("打开 %s 超时(%s 内页面未就绪)", url, navReadyTO)
}

// atURL 当前页面地址是否以 prefix 开头(取不到页面时算否)。
func (s *browserSession) atURL(prefix string) bool {
	u, err := s.eval("location.href")
	return err == nil && strings.HasPrefix(u, prefix)
}

// onSite 当前页面是否落在某个域后缀下(智慧树的各级子域都算)。
func (s *browserSession) onSite(suffix string) bool {
	h, err := s.eval("location.hostname")
	return err == nil && (h == suffix || strings.HasSuffix(h, "."+suffix))
}

// siblingTab 在同一个浏览器里再开一个标签页(共享 Cookie 与缓存)。
// 用于「一个标签页预热作业考试页、另一个继续抓数据」。
//
// 父上下文必须是浏览器上下文(带 Target 的 s.tab),不能是 allocCtx ——
// 后者会让 chromedp 以为要新启一个浏览器进程(报 "chrome failed to start")。
func (s *browserSession) siblingTab() (*browserSession, error) {
	t, cancel := chromedp.NewContext(s.tab)
	if err := chromedp.Do(t); err != nil {
		cancel()
		return nil, err
	}
	return &browserSession{allocCtx: s.allocCtx, tab: t, cancelTab: cancel}, nil
}

// ---------------------------------------------------------------- 空闲复用
//
// 一次刷新里浏览器启动约 2 秒(清锁 + Edge 冷启)。桌面模式下用户常在速查页
// 连点两次刷新,或刚在设置页查完登录状态接着点刷新 —— 留一个空闲实例
// idleBrowserTTL 秒,第二次就不用再启动。
//
// 只缓 headless,且只在桌面模式生效:命令行是一次性进程,留着不关的 Edge 会变成
// 占着 profile 锁的孤儿(下次启动的首选尝试要白等到超时才清锁重试)。
// 所有取用方都在 profileMu 内,所以池子本身只是「先别关」,不承担并发调度。
var browserPool struct {
	mu    sync.Mutex
	idle  *browserSession
	timer *time.Timer
}

// openBrowserPooled 优先复用缓存期内的空闲浏览器,否则新启一个。
func openBrowserPooled(visible bool) (*browserSession, error) {
	if !visible && desktopShell {
		if s := takeIdleBrowser(); s != nil {
			logger.Printf("[浏览器] 复用空闲实例,省一次启动")
			return s, nil
		}
	}
	return openBrowser(visible)
}

func takeIdleBrowser() *browserSession {
	browserPool.mu.Lock()
	s := browserPool.idle
	browserPool.idle = nil
	if browserPool.timer != nil {
		browserPool.timer.Stop()
		browserPool.timer = nil
	}
	browserPool.mu.Unlock()
	if s == nil {
		return nil
	}
	// 空闲期间可能被别的流程(保温 ping / 巡检进程)的 killStaleBrowsers 清掉,
	// 探一下还活着;死了就当没缓存过,交给调用方重新启动。
	if _, err := s.eval("1"); err != nil {
		s.close()
		return nil
	}
	return s
}

// releaseBrowser 交回浏览器:能缓存就缓存,否则直接关掉。
func releaseBrowser(s *browserSession) {
	if s == nil {
		return
	}
	if s.visible || !desktopShell {
		s.close()
		return
	}
	browserPool.mu.Lock()
	old := browserPool.idle
	browserPool.idle = s
	if browserPool.timer != nil {
		browserPool.timer.Stop()
	}
	browserPool.timer = time.AfterFunc(idleBrowserTTL, closeIdleBrowser)
	browserPool.mu.Unlock()
	if old != nil {
		old.close()
	}
}

// closeIdleBrowser 缓存到期释放,退出程序时也要调一次。
func closeIdleBrowser() {
	browserPool.mu.Lock()
	s := browserPool.idle
	browserPool.idle = nil
	browserPool.timer = nil
	browserPool.mu.Unlock()
	if s != nil {
		s.close()
	}
}

// eval 在当前页面执行 JS 表达式,返回其结果字符串(配合 EvalAwaitPromise 支持异步)
func (s *browserSession) eval(jsExpr string) (string, error) {
	return s.evalWithin(jsExpr, actionTO)
}

// evalWithin 同上,但可指定超时。
// 用途:登录轮询这类「不能久等」的场景 —— 页面若弹出原生对话框(alert/confirm),
// Runtime.evaluate 会一直挂到对话框被关掉,用 60s 的默认上限会把轮询拖死。
func (s *browserSession) evalWithin(jsExpr string, timeout time.Duration) (string, error) {
	nctx, cancel := context.WithTimeout(s.tab, timeout)
	defer cancel()
	return chromedp.Run(nctx, chromedp.Evaluate[string](jsExpr, chromedp.EvalAwaitPromise))
}

// pageHost 当前页面主机名(取不到就返回空串,只用于日志)。
func (s *browserSession) pageHost() string {
	h, err := s.evalWithin("location.hostname", 3*time.Second)
	if err != nil {
		return "?"
	}
	return h
}

// bringToFront 激活标签页(登录时把窗口带前台)
func (s *browserSession) bringToFront() {
	_, _ = chromedp.Run(s.tab, func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		_, err := cdp.Call(ctx, t, page.BringToFront, cdp.Empty{})
		return chromedp.Void{}, err
	})
}

// resetTab 标签页被用户关掉后重建
func (s *browserSession) resetTab() error {
	s.cancelTab()
	s.tab, s.cancelTab = chromedp.NewContext(s.allocCtx)
	return chromedp.Do(s.tab)
}

// ---------------------------------------------------------------- 登录与抓取

// pollProbe 每 3 秒在当前页面执行一次探测 JS,直到 ok 或超时。
func pollProbe(s *browserSession, probeJS, reloadURL string, timeout time.Duration) bool {
	return pollProbeEvery(s, probeJS, reloadURL, timeout, 3*time.Second)
}

// tabRecovery 跟踪「当前标签页连续取不到执行上下文」的时间。
// 登录成功后有一次整页跳转,期间 eval 必然连续失败,阈值太短会白刷页面,
// 把用户刚输入的账号密码刷掉;所以按时间(pollFailTO)而不是次数判。
type tabRecovery struct {
	failingSince time.Time
}

// ok 一次探测成功:重置失败计时。
func (t *tabRecovery) ok() { t.failingSince = time.Time{} }

// fail 一次探测失败:连续失败超过 pollFailTO 才重建标签页并重新导航。
func (t *tabRecovery) fail(s *browserSession, reloadURL string) {
	if t.failingSince.IsZero() {
		t.failingSince = time.Now()
	}
	if time.Since(t.failingSince) < pollFailTO {
		return
	}
	if err := s.resetTab(); err == nil {
		_ = s.navigateFast(reloadURL)
		s.bringToFront()
	}
	t.ok()
}

// pollProbeEvery 按指定间隔轮询探测 JS。
func pollProbeEvery(s *browserSession, probeJS, reloadURL string, timeout, interval time.Duration) bool {
	deadline := time.Now().Add(timeout)
	var recovery tabRecovery
	for time.Now().Before(deadline) {
		out, err := s.eval("(" + probeJS + ")()")
		if err != nil {
			recovery.fail(s, reloadURL)
		} else {
			recovery.ok()
			var chk struct {
				Ok bool `json:"ok"`
			}
			if json.Unmarshal([]byte(out), &chk) == nil && chk.Ok {
				return true
			}
		}
		time.Sleep(interval)
	}
	return false
}

// waitLoginEclass 登录向导第 1 步(必须):弹统一身份认证页,等待乐学会话生效。
// 会话由乐学的持久 cookie(约 24 小时)与北理工 CAS 会话共同维持,
// 失效后经此页重新认证一次即可,支持 i北理 扫码 / 通行密钥 / 短信验证码。
//
// 若用户在设置页开了「自动登录」,先用保存的账号密码把表单填好;
// 成功就直接返回,需要验证码/认不出页面时才把窗口交给人工。
func waitLoginEclass(s *browserSession, timeout time.Duration) bool {
	_ = s.navigate(eclassHome, 0)
	if autoLoginEclass(s, false) == autoLoginOK {
		logger.Printf("[登录] 自动登录成功,无需人工登录")
		recordSource(sourceEclass, true, "")
		return true
	}
	s.bringToFront()
	fmt.Println()
	fmt.Println("============================================================")
	fmt.Println(">>> 需要登录乐学(zy-cdc):请在 Edge 窗口完成 <<<")
	fmt.Println("    北理工统一身份认证(支持 i北理 扫码 / 通行密钥 / 短信)")
	fmt.Printf("    (最长等待 %d 分钟,登录成功后会自动继续)\n", int(timeout.Minutes()))
	fmt.Println("============================================================")
	fmt.Println()
	if pollProbe(s, jsTodosReady, eclassHome, timeout) {
		// 人工登录成功说明凭据/账号本身没问题:清掉自动登录的失败退避
		noteAutoLoginSuccess()
		return true
	}
	return false
}

// waitLoginZhihuishu 登录向导第 2 步(可选):登录智慧树在线学堂。
// 该平台用微信扫码/手机号登录,登录态与乐学的 CAS 互不相干,
// 所以单独开一次窗口轮询;超时则跳过该可选数据源(智慧课程)。
// 轮询只认用户信息(jsZhsLoginReady):课程列表为空不等于没登录,
// 拿列表判会把「还没输完密码」的窗口提前关掉。
func waitLoginZhihuishu(s *browserSession, timeout time.Duration) bool {
	// 已经停在智慧树域(登录探测会把人甩到登录页 / 数据页)就别再整页导航:
	// 重复加载既慢,又可能把用户刚输了一半的账号刷掉。
	if !s.onSite("zhihuishu.com") {
		// 直开登录页,service 指回智慧课程域:登录完直接落在数据页,
		// 省掉「学生首页 → 再跳数据页」的一次整页加载(实测 2 秒以上)。
		if err := s.navigateReady(zhsLoginEntryURL); err != nil {
			logger.Printf("[智慧树] 打开登录页失败:%v", err)
		}
	}
	s.bringToFront()
	fmt.Println()
	fmt.Println("------------------------------------------------------------")
	fmt.Println(">>> 可选:登录智慧树在线学堂,抓取智慧课程 <<<")
	fmt.Println("    可扫微信 / 手机号登录;只读取本人的作业测试、考试、话题讨论。")
	fmt.Printf("    %d 秒后自动继续(不登录则跳过该数据源)\n", int(timeout.Seconds()))
	fmt.Println("------------------------------------------------------------")
	fmt.Println()
	ok := pollZhsLogin(s, timeout)
	if ok {
		// 登录成功:顺手把整罐 cookie(含 CAS 层)收进会话罐,
		// 之后的登录态探测与抓取就不用再开页面了。
		if cerr := captureCookiesFromBrowser(s); cerr != nil {
			logger.Printf("[智慧树] 保存浏览器会话失败:%v", cerr)
		}
		// 再带上明确过期时间写回浏览器:Chromium 对会话 cookie 是延迟落盘的,
		// 而这个浏览器马上会被下一次刷新 kill 掉 —— 不写回去,profile 里留下的
		// 就是上一份旧会话,下一个浏览器恢复出来反而把罐里的新会话盖掉
		// (线上症状:登录成功 5 秒后刷新就报未登录,之后再也恢复不了)。
		if serr := seedBrowserCookies(s, "zhihuishu.com"); serr != nil {
			logger.Printf("[智慧树] 回写浏览器会话失败:%v", serr)
		}
	}
	return ok
}

// ensureZhsLogin 给可选数据源「智慧树」一次登录机会:已登录则直接返回,
// 未登录才弹提示;探测异常(网络/接口改动)不打扰用户,静默返回 false,
// 后面阶段 4 会再记一次具体原因。
//
// 探测本身优先纯 HTTP(会话罐里有智慧树 cookie 时约 50ms),所以「已经登录」
// 这条最常见的情形不会为了看一眼而多开一次页面。
func ensureZhsLogin(s *browserSession) bool {
	ok, perr := zhsProbe(s)
	if ok {
		fmt.Println(">> 智慧树:已登录")
		return true
	}
	if perr != nil {
		logger.Printf("[智慧树] 登录探测异常:%v", perr)
		return false
	}
	return waitLoginZhihuishu(s, zhsLoginTO)
}

type collectResult struct {
	Courses    []Course
	Items      []Item
	Submitted  map[string][]interface{}
	ZhsSkipped bool   // 可选数据源「智慧树」本次被跳过(未登录/接口异常)
	ZhsWhy     string // 跳过的原因,给设置页的登录状态用
}

// tryCollect 两阶段(只有一种扫描模式:全量):
//
//	阶段 1  乐学:逐门课扫作业/考试/问卷 + 提交状态 —— 核心数据,必须成功
//	阶段 2  智慧树(共享课 + 智慧课程)的作业/考试/话题讨论 —— 增量数据源,失败只记日志
//
// 课程表也来自乐学的 /api/my-courses(标题、教师、开课学院),不再依赖延河课堂。
// 未登录 -> errNotLoggedIn;成功 -> 结构化结果。
func tryCollect(s *browserSession) (*collectResult, error) {
	// ---- 阶段 1:乐学(全量)----
	// 有会话 cookie 时完全不起浏览器(纯 HTTP 并发抓,约 1-2 秒);
	// 没有或已失效才回落到浏览器会话,成功后把 cookie 存下来。
	ec, err := collectEclass(s)
	if err != nil {
		if errors.Is(err, errNotLoggedIn) {
			return nil, errNotLoggedIn
		}
		return nil, err
	}
	courses := ec.Courses
	items := ec.Items
	submitted := ec.Submitted

	// ---- 阶段 2:智慧树(在线学堂)共享课 + 智慧课程 ----
	// 放在最后:它会把浏览器导航到智慧树域,不能影响上面的乐学抓取。
	// 该平台未登录/接口异常都只跳过,不阻死主流程。
	zhsSkipped := false
	zhsWhy := ""
	if ais, aiItems, zhsErr := collectZhihuishu(s); zhsErr != nil {
		logZhsSkip(zhsErr)
		zhsSkipped = true
		zhsWhy = zhsErr.Error()
	} else if len(ais) > 0 {
		courses = append(courses, ais...)
		items = append(items, aiItems...)
		fmt.Printf(">> 智慧树:%d 门课,任务 %d 条\n", len(ais), len(aiItems))
	}
	return &collectResult{Courses: courses, Items: items,
		Submitted:  submitted,
		ZhsSkipped: zhsSkipped, ZhsWhy: zhsWhy}, nil
}

// ---------------------------------------------------------------- 主流程

// collectSnapshot 完整抓取一次并保存 ddl_data.json。
// autoLogin=false 用在无人值守的场景(计划任务 --notify):会话失效时只返回错误,
// 不弹登录窗——否则早上 9:00 会自己蹦出一个 Edge 窗口跳到统一身份认证页。
// loginPolicy 会话失效时的处理策略。拆成两个开关是因为「无人值守也要能自愈」
// 和「失败后能不能弹窗等人」是两件事:
//   - tryAuto   先在同一 headless 会话里用保存的账号密码试一次(不弹窗);
//   - allowPrompt 自动登录不成时,是否关掉 headless 换可见窗口等人补验证码。
//
// 定时巡检/后台刷新只有 tryAuto(不能弹窗,见 AGENTS.md);用户主动跑的命令行两者都开。
type loginPolicy struct {
	tryAuto     bool
	allowPrompt bool
}

// policyForeground 用户主动触发的抓取(--fetch):可以自动登录,失败了也能弹窗。
var policyForeground = loginPolicy{tryAuto: true, allowPrompt: true}

// policyBackground 定时巡检:只自动登录,失败就如实记「需要登录」,绝不弹窗。
var policyBackground = loginPolicy{tryAuto: true, allowPrompt: false}

func collectSnapshot(days int, visible bool, policy loginPolicy) (*Snapshot, error) {
	return collectSnapshotMode(visible, false, policy)
}

// collectSnapshotBackground 后台刷新专用:会话失效时只返回 errNotLoggedIn,
// 不换成可见窗口等登录 —— 该不该登录交给设置页的单源登录决定,
// 否则用户点一下刷新就会有个 Edge 窗口自己跳到统一身份认证页。
func collectSnapshotBackground(days int) (*Snapshot, error) {
	return collectSnapshotMode(false, false, policyBackground)
}

// collectSnapshotForLogin 登录向导专用:直接以可见窗口进入“等用户登录”流程。
//
// 不再先起 headless 探测登录态再关掉重开:Edge 退出是异步的,重开的可见
// 实例会撞上尚未释放的 profile 锁,浏览器静默移交后立刻退出,最终报
// "chrome failed to start"(stderr 为空)。慢机器/杀软实时扫描时这个
// 竞态窗口会放大,于是“开发机正常、别人电脑秒失败”。
func collectSnapshotForLogin() (*Snapshot, error) {
	return collectSnapshotMode(true, true, policyForeground)
}

func collectSnapshotMode(visible, forceLogin bool, policy loginPolicy) (*Snapshot, error) {
	s, err := openBrowserPooled(visible)
	if err != nil {
		return nil, err
	}
	// 用闭包读取最终的 s:中途换窗口后只关掉最后那个会话。
	// 交回池子而不是直接关:桌面模式下紧接着的再一次刷新可以省掉启动。
	defer func() {
		if s != nil {
			releaseBrowser(s)
		}
	}()

	if forceLogin {
		res, err := collectAfterVisibleLogin(s)
		if err != nil {
			return nil, err
		}
		return saveCollected(res)
	}

	res, err := tryCollect(s)
	if errors.Is(err, errNotLoggedIn) { // 需要人工登录:后台刷新不弹窗,只上报
		if !policy.tryAuto {
			return nil, errNotLoggedIn
		}
		// 先用保存的账号在同一 headless 会话里试一次自动登录;
		// 成功就不用换可见窗口,后台刷新/巡检也能自愈。
		if autoLoginEclass(s, false) == autoLoginOK {
			logger.Printf("[登录] 自动登录成功,继续抓取")
			recordSource(sourceEclass, true, "")
			res, err = tryCollect(s)
		}
		if errors.Is(err, errNotLoggedIn) {
			// 自动登录没成(或根本没有凭据):只有用户主动跑的命令行才升级为可见窗口,
			// 定时巡检/后台刷新到这里就如实上报,绝不自己弹窗。
			if !visible && !policy.allowPrompt {
				return nil, errNotLoggedIn
			}
			if !visible {
				s.close()
				s = nil
				// 留足时间让 Edge 释放 profile 锁;再加上 openBrowser 内部约 10 秒
				// 退避重试,慢机器也能自愈。
				time.Sleep(2 * time.Second)
				s, err = openBrowser(true)
				if err != nil {
					return nil, err
				}
			}
			res, err = collectAfterVisibleLogin(s)
		}
	}
	if err != nil {
		return nil, err
	}

	// 可选数据源「智慧树」的登录时机:
	//   · 无可见窗口(定时巡检/计划任务)没人能登录 —— 只在智慧树被跳过时提示一句;
	//   · 有可见窗口(--fetch --visible / 登录向导)且阶段 2 确实跳过了 —— 先探登录态,
	//     没登录才弹提示,登录成功后补抓这一路。
	// 探测优先纯 HTTP(会话罐里有智慧树 cookie 时约 50ms),不登录时直接开登录页;
	// 只有罐里还没凭据(首次运行)才会先去数据页探一次。
	if visible && res.ZhsSkipped {
		if ensureZhsLogin(s) {
			fmt.Println(">> 智慧树:登录成功,补抓共享课与智慧课程")
			cs, its, zerr := collectZhihuishu(s)
			if zerr != nil {
				logZhsSkip(zerr)
				res.ZhsWhy = zerr.Error()
			} else {
				res.Courses = append(res.Courses, cs...)
				res.Items = append(res.Items, its...)
				res.ZhsSkipped = false // 已补抓成功,登录态按已登录记
				res.ZhsWhy = ""
				fmt.Printf(">> 智慧树:%d 门课,任务 %d 条\n", len(cs), len(its))
			}
		} else {
			fmt.Println(">> 已跳过智慧树:本次不抓取智慧课程")
		}
	} else if !visible && res.ZhsSkipped {
		fmt.Println(">> 提示:运行 --fetch --visible 可登录智慧树,补上智慧课程数据")
	}
	return saveCollected(res)
}

// collectAfterVisibleLogin 可见窗口登录完成后的统一流程:
// 等乐学登录 -> 可选智慧树登录 -> 抓取一轮。forceLogin 与自动登录失败后
// 升级可见窗口两条路径共用,避免两份几乎一样的登录后处理各自漂移。
func collectAfterVisibleLogin(s *browserSession) (*collectResult, error) {
	if !waitLoginEclass(s, loginWait) {
		return nil, errLoginWaitTimeout
	}
	if !ensureZhsLogin(s) {
		fmt.Println(">> 已跳过智慧树:本次不抓取智慧课程")
	}
	res, err := tryCollect(s)
	if errors.Is(err, errNotLoggedIn) {
		return nil, errStillNotLoggedIn
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

// saveCollected 把抓取结果落盘成快照,供报告与速查页共用。
// 只有一种扫描模式(全量),所以每一轮都整体覆盖:不存在「本轮没返回就沿用上一轮」
// 的情况 —— 数据源本次没取到就是没取到,由 recordSource 在设置页如实显示。
func saveCollected(res *collectResult) (*Snapshot, error) {
	// 出口归一:快照文件本身只保留一种格式(时间北京时间、id 字符串、
	// kind 规范值、status 显式),这样 --from-json 与外部脚本都不用再兼容。
	items := make([]Item, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, normalizeItem(it, res.Submitted))
	}
	courses := make([]Course, len(res.Courses))
	for i, c := range res.Courses {
		courses[i] = normalizeCourse(c)
	}
	snap := &Snapshot{
		FetchedAt:      time.Now().In(TZ).Format(time.RFC3339),
		Courses:        courses,
		Items:          items,
		SubmittedExams: res.Submitted,
	}
	if err := saveSnapshot(snap); err != nil {
		return nil, err
	}
	// 顺带记下两路会话的最近结论:设置页显示登录状态时不必再跑一遍浏览器。
	// 走到这里乐学必然通了(全量扫描成功),可选数据源按本次是否取到记。
	recordSource(sourceEclass, true, "")
	if res.ZhsSkipped {
		recordSource(sourceZhs, false, res.ZhsWhy)
	} else {
		recordSource(sourceZhs, true, "")
	}
	// 单源登录会先写一条「…正在刷新数据…」的占位消息;这里把它换成真实结果,
	// 否则设置页会一直挂着「正在刷新数据」,还和单源状态(未登录)自相矛盾打架。
	finishLoginMessage(snap, res)
	// 新快照与登录状态都落盘后再通知已打开的速查窗口刷新一次待办事项表,
	// 让数据列与登录失效通知栏同时更新(登录成功、手动刷新、定时巡检都会走到这里)。
	reloadDashboard()
	return snap, nil
}

// ---------------------------------------------------------------- 快照读写

func saveSnapshot(snap *Snapshot) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(snap); err != nil {
		return err
	}
	return writeFileAtomic(dataJSON, buf.Bytes())
}

func loadSnapshot() (*Snapshot, error) {
	return loadSnapshotFrom(dataJSON)
}

func loadSnapshotFrom(path string) (*Snapshot, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

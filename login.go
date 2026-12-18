package main

import (
	_ "embed"
	"sync"
)

// login.html 打入 exe:登录指引页(首次运行 / 登录失效时展示)
//
//go:embed web/login.html
var loginHTML string

// ---------------------------------------------------------------- 登录流程

type loginStatusT struct {
	mu      sync.Mutex
	running bool
	done    bool
	errMsg  string
	courses int
	items   int
}

var loginSt loginStatusT

func loginSnapshot() map[string]interface{} {
	loginSt.mu.Lock()
	defer loginSt.mu.Unlock()
	return map[string]interface{}{
		"running": loginSt.running,
		"done":    loginSt.done,
		"error":   loginSt.errMsg,
		"courses": loginSt.courses,
		"items":   loginSt.items,
	}
}

func loginBusy() bool {
	loginSt.mu.Lock()
	defer loginSt.mu.Unlock()
	return loginSt.running
}

// runLogin 弹出可见浏览器等待用户登录(含验证码),成功后抓取并保存快照。
// 走 collectSnapshotForLogin:直接开可见窗口,不做 headless 探测,
// 从根上避开“关掉 headless 再开可见窗口”的 profile 锁竞态。
// startLogin 标记开始并异步跑登录流程:返回时 loginSnapshot 已经是
// running=true,轮询方不会把"还没开始"误判成"没在跑"。
func startLogin() {
	loginSt.mu.Lock()
	if loginSt.running {
		loginSt.mu.Unlock()
		return
	}
	loginSt.running = true
	loginSt.done = false
	loginSt.errMsg = ""
	loginSt.mu.Unlock()
	go runLoginBody()
}

func runLogin() {
	loginSt.mu.Lock()
	if loginSt.running {
		loginSt.mu.Unlock()
		return
	}
	loginSt.running = true
	loginSt.done = false
	loginSt.errMsg = ""
	loginSt.mu.Unlock()
	runLoginBody()
}

func runLoginBody() {
	logger.Printf("[登录] 开始登录流程…")

	// 与刷新/保温 ping 互斥:同一 profile 同时只能有一个浏览器
	profileMu.Lock()
	snap, err := collectSnapshotForLogin()
	profileMu.Unlock()

	loginSt.mu.Lock()
	loginSt.running = false
	if err != nil {
		loginSt.errMsg = err.Error()
		loginSt.mu.Unlock()
		logger.Printf("[登录] 失败:%v", err)
		return
	}
	loginSt.done = true
	loginSt.courses = len(snap.Courses)
	loginSt.items = len(snap.Items)
	loginSt.mu.Unlock()
	logger.Printf("[登录] 成功:%d 门课 %d 条任务", len(snap.Courses), len(snap.Items))
	setLoginRequired(false) // 会话已换新,清掉速查页的失效横幅

	// 首次登录成功后按设置同步每日巡检任务(已存在则跳过)
	syncAutoCheck()
}

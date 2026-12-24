package main

// 全量刷新的状态机与入口(原 server.go 里与 HTTP 无关的部分)。
// 速查页的「刷新数据」、登录后的补抓、定时巡检都走 startRefresh。

import (
	"errors"
	"strings"
	"sync"
)

var refreshState struct {
	mu            sync.Mutex
	running       bool
	loginRequired bool
}

// startRefresh 抢占刷新位并异步跑一次抓取。
// 已有刷新/登录在跑时返回 false(不排队:同一 profile 同时只能有一个浏览器)。
func startRefresh(days int) bool {
	refreshState.mu.Lock()
	if refreshState.running {
		refreshState.mu.Unlock()
		return false
	}
	// 登录向导占着浏览器(可见窗口等用户输入,可能长达 10 分钟):
	// 直接拒绝,避免刷新排在 profile 锁后面白等
	if loginBusy() || loginSourceRunning() {
		refreshState.mu.Unlock()
		logger.Printf("[刷新] 登录流程进行中,请等登录完成后再刷新")
		return false
	}
	refreshState.running = true
	refreshState.mu.Unlock()
	go runRefresh(days)
	return true
}

// runRefresh 执行一次抓取(调用方必须已置 refreshState.running)。
func runRefresh(days int) {
	defer func() {
		refreshState.mu.Lock()
		refreshState.running = false
		refreshState.mu.Unlock()
	}()

	// 与登录向导/保温 ping 互斥:同一 profile 同时只能有一个浏览器
	// (openBrowser 的清锁逻辑会杀掉并发的同 profile Edge)
	profileMu.Lock()
	defer profileMu.Unlock()

	logger.Printf("[刷新] 开始抓取(逐门课,含已完成/已过期/问卷)…")
	// 后台刷新（含开机首轮与定时巡检）不弹登录窗:会话失效就只标记状态，
	// 由设置页的单源登录按钮决定要不要登录，避免窗口自己跳出来。
	snap, err := collectSnapshotBackground(days)
	if err != nil {
		logger.Printf("[刷新] 抓取失败:%v", err)
		needLogin := errors.Is(err, errNotLoggedIn) || strings.Contains(err.Error(), "登录")
		setLoginRequired(needLogin)
		if needLogin {
			recordSource(sourceEclass, false, "会话已失效,需要重新登录")
		}
		return
	}
	setLoginRequired(false)
	writeReportsFromSnapshot(snap, days)
	logger.Printf("[刷新] 完成:%d 门课 %d 条任务", len(snap.Courses), len(snap.Items))
}

// refreshDays 速查页/登录后的报告口径
const refreshDays = 3

// writeReportsFromSnapshot 把一次抓取结果写成 Markdown/CSV 报告。
// 后台刷新与「登录后立刻抓一次」共用。
func writeReportsFromSnapshot(snap *Snapshot, days int) {
	submitted := snap.SubmittedExams
	if submitted == nil {
		submitted = map[string][]interface{}{}
	}
	rep := buildReport(snap.Courses, snap.Items, submitted, days, loadIgnored())
	writeReports(rep, days)
}

func refreshRunning() bool {
	refreshState.mu.Lock()
	defer refreshState.mu.Unlock()
	return refreshState.running
}

func setLoginRequired(v bool) {
	refreshState.mu.Lock()
	refreshState.loginRequired = v
	refreshState.mu.Unlock()
}

func loginRequired() bool {
	refreshState.mu.Lock()
	defer refreshState.mu.Unlock()
	return refreshState.loginRequired
}

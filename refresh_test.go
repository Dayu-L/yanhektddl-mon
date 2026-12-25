package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 忽略标记往返:标记 -> 落盘可见 -> 取消 -> 消失;空 key 拒绝。
// 测试隔离:先备份仓库目录可能存在的 ignored.json,结束恢复。
func TestIgnoreRoundTrip(t *testing.T) {
	path := filepath.Join(base, "ignored.json")
	backup, err := os.ReadFile(path)
	had := err == nil
	os.Remove(path)
	t.Cleanup(func() {
		os.Remove(path)
		if had {
			os.WriteFile(path, backup, 0o644)
		}
	})

	if err := setIgnored("zy9#555", true); err != nil {
		t.Fatalf("标记忽略失败:%v", err)
	}
	if !loadIgnored()["zy9#555"] {
		t.Fatalf("标记后 loadIgnored 应包含该 key")
	}
	if err := setIgnored("zy9#555", false); err != nil {
		t.Fatalf("取消忽略失败:%v", err)
	}
	if loadIgnored()["zy9#555"] {
		t.Fatalf("取消后 loadIgnored 不应再包含该 key")
	}
	if err := setIgnored("", true); err == nil {
		t.Fatalf("空 key 应被拒绝")
	}
}

// 速查页数据契约(原 /api/data 的直连版):分组齐、行带忽略 key、
// 过期超 48 小时的行带 auto 标记、不再有 closes。
func TestLoadDashVMContract(t *testing.T) {
	// 快照文件与真实数据隔离:先备份,结束后恢复(不能直接删,否则会
	// 破坏用户目录里真实的抓取结果)
	dataPath := filepath.Join(base, "ddl_data.json")
	oldData, err := os.ReadFile(dataPath)
	hadData := err == nil
	f, err := os.Create(dataPath)
	if err != nil {
		t.Skipf("无法写快照文件,跳过:%v", err)
	}
	t.Cleanup(func() {
		if hadData {
			os.WriteFile(dataPath, oldData, 0o644)
		} else {
			os.Remove(dataPath)
		}
	})
	f.WriteString(`{"fetched_at":"2026-11-22T20:00:00+08:00","courses":[` +
		`{"zyId":"zy1","title":"数据结构","endAt":0}],` +
		`"items":[{"zy":"zy1","kind":"homework","id":7,"title":"作业一",` +
		`"end":"2026-11-23T23:59:00+08:00","sc":0,"desc":"<p>要求</p>"},` +
		`{"zy":"zy1","kind":"homework","id":8,"title":"旧作业",` +
		`"end":"2026-11-18T23:59:00+08:00","sc":0,"desc":""}]}`)
	f.Close()

	vm := loadDashVM()
	if !vm.OK {
		t.Fatal("有快照时 OK 应为 true")
	}
	if vm.ItemCnt != 2 || vm.CourseCnt != 1 {
		t.Fatalf("计数不对:items=%d courses=%d", vm.ItemCnt, vm.CourseCnt)
	}
	if vm.FetchedAt == "" {
		t.Fatal("应带 fetched_at")
	}
	if vm.Ignored == nil {
		t.Fatal("ignored 分组应为空切片而不是 nil")
	}
	var found, auto bool
	for _, r := range dashAllRows(vm) {
		if r.Key == "zy1#7" {
			found = true
			if r.DescMD != "要求" {
				t.Errorf("作业要求应转成 markdown,得到 %q", r.DescMD)
			}
		}
		if r.Title == "旧作业" {
			auto = r.Auto
		}
	}
	if !found {
		t.Fatalf("行数据应包含忽略 key zy1#7;all=%v", dashAllRows(vm))
	}
	if !auto {
		t.Errorf("过期超 48 小时的行应带 auto 标记")
	}
}

// 速查页通知栏的数据源判定:只有「未登录/会话失效」才提示,已登录与纯网络错误不提示。
func TestZhsLoginIssueFilter(t *testing.T) {
	oldBase := base
	base = t.TempDir()
	loginStatusMu.Lock()
	loginStatusData = nil
	loginStatusMu.Unlock()
	t.Cleanup(func() {
		base = oldBase
		loginStatusMu.Lock()
		loginStatusData = nil
		loginStatusMu.Unlock()
	})

	if got := zhsLoginIssue(); got != "" {
		t.Fatalf("没有记录时不应提示,实际 %q", got)
	}
	recordSource(sourceZhs, true, "")
	if got := zhsLoginIssue(); got != "" {
		t.Fatalf("已登录时不应提示,实际 %q", got)
	}
	recordSource(sourceZhs, false, "浏览器启动失败")
	if got := zhsLoginIssue(); got != "" {
		t.Fatalf("非登录类异常不应显示重新登录通知,实际 %q", got)
	}
	recordSource(sourceZhs, false, "智慧树未登录(HTTP 401)")
	if got := zhsLoginIssue(); !strings.Contains(got, "未登录") {
		t.Fatalf("登录失效时应返回原因,实际 %q", got)
	}
}

// 登录状态快照:没有任何记录时也要给出合法结构(设置页直接渲染它),
// 未知数据源被拒绝。
func TestLoginStateSnapshotDirect(t *testing.T) {
	oldBase := base
	base = t.TempDir()
	loginStatusMu.Lock()
	loginStatusData = nil
	loginStatusMu.Unlock()
	t.Cleanup(func() {
		base = oldBase
		loginStatusMu.Lock()
		loginStatusData = nil
		loginStatusMu.Unlock()
	})

	snap := loginStatusSnapshot()
	if _, ok := snap["sources"]; !ok {
		t.Fatalf("快照应包含 sources")
	}
	if checking, ok := snap["checking"].(bool); !ok || checking {
		t.Fatalf("初始 checking 应为 false,实际 %v", snap["checking"])
	}
	if ok, why := startSourceLogin("bogus"); ok || why == "" {
		t.Fatalf("未知数据源应被拒绝并给原因,得到 ok=%v why=%q", ok, why)
	}
}

// 刷新位互斥:已有刷新在跑时 startRefresh 不能再排队(同一 profile 只能一个浏览器);
// loginRequired 标记读写一致。
func TestRefreshBusyGuardDirect(t *testing.T) {
	refreshState.mu.Lock()
	refreshState.running = true
	refreshState.mu.Unlock()
	t.Cleanup(func() {
		refreshState.mu.Lock()
		refreshState.running = false
		refreshState.mu.Unlock()
	})

	if startRefresh(refreshDays) {
		t.Fatal("已有刷新在跑时 startRefresh 应返回 false")
	}
	if !refreshRunning() {
		t.Fatal("refreshRunning 应报告 true")
	}
	setLoginRequired(true)
	if !loginRequired() {
		t.Fatal("setLoginRequired(true) 后 loginRequired 应为 true")
	}
	setLoginRequired(false)
	if loginRequired() {
		t.Fatal("setLoginRequired(false) 后应为 false")
	}
}

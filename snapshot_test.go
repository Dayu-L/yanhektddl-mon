package main

import (
	"path/filepath"
	"testing"
	"time"
)

// 抓取结果落盘:每轮整体覆盖(只有一种扫描模式),出口统一做归一,
// 并如实记录三路数据源的最近结论。
func TestSaveCollectedOverwritesSnapshot(t *testing.T) {
	oldBase, oldData, oldProfile := base, dataJSON, profileDir
	dir := t.TempDir()
	base = dir
	dataJSON = filepath.Join(dir, "ddl_data.json")
	profileDir = filepath.Join(dir, "browser_profile")
	loginStatusMu.Lock()
	loginStatusData = nil
	loginStatusMu.Unlock()
	t.Cleanup(func() {
		base, dataJSON, profileDir = oldBase, oldData, oldProfile
		loginStatusMu.Lock()
		loginStatusData = nil
		loginStatusMu.Unlock()
	})

	now := time.Now().In(TZ)
	past := now.Add(-72 * time.Hour).Format(endLayout)
	future := now.Add(72 * time.Hour).Format(endLayout)

	// 上一轮快照:本轮没再出现的项不该被"沿用",全量覆盖就是全量覆盖
	prev := &Snapshot{
		FetchedAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
		Items: []Item{
			{Zy: "zy1", Kind: kindHomework, ID: "1", Title: "上一轮的作业", End: past, Status: statusDone},
		},
	}
	if err := saveSnapshot(prev); err != nil {
		t.Fatalf("写上一轮快照失败:%v", err)
	}

	res := &collectResult{
		Courses: []Course{{ID: 1, Title: "课", ZyID: "zy1"}},
		Items: []Item{
			{Zy: "zy1", Kind: kindHomework, ID: "2", Title: "本轮作业", End: future, SC: 0},
			{Zy: "zy1", Kind: kindExam, ID: "3", Title: "本轮考试", End: future},
		},
		Submitted: map[string][]interface{}{"zy1": []interface{}{"3"}},
	}
	snap, err := saveCollected(res)
	if err != nil {
		t.Fatalf("saveCollected 失败:%v", err)
	}
	if len(snap.Items) != 2 {
		t.Fatalf("应整体覆盖为 2 条,实际 %+v", snap.Items)
	}
	for _, it := range snap.Items {
		if it.Title == "上一轮的作业" {
			t.Fatal("上一轮没再出现的项不该被沿用")
		}
		if it.Status == "" {
			t.Fatalf("出口应显式填 status:%+v", it)
		}
		if it.End == "" || it.End[4] != '-' {
			t.Fatalf("出口应把时间归一成北京时间格式:%+v", it)
		}
	}
	if snap.Items[0].Kind != kindHomework || snap.Items[1].Kind != kindExam {
		t.Fatalf("kind 应保持规范值:%+v", snap.Items)
	}
	if len(snap.SubmittedExams) != 1 {
		t.Fatalf("已提交考试应随快照保存,实际 %+v", snap.SubmittedExams)
	}
}

// 新快照落盘后应通知速查窗口重读一次(登录成功/刷新共用这条出口),
// 这样已打开的待办事项表会自动刷新,不必手动再点按钮。
func TestSaveCollectedReloadsDashboardOnce(t *testing.T) {
	oldBase, oldData, oldProfile := base, dataJSON, profileDir
	dir := t.TempDir()
	base = dir
	dataJSON = filepath.Join(dir, "ddl_data.json")
	profileDir = filepath.Join(dir, "browser_profile")
	loginStatusMu.Lock()
	loginStatusData = nil
	loginStatusMu.Unlock()
	t.Cleanup(func() {
		base, dataJSON, profileDir = oldBase, oldData, oldProfile
		loginStatusMu.Lock()
		loginStatusData = nil
		loginStatusMu.Unlock()
	})

	reloads := 0
	setNativeDashReload(func() { reloads++ })
	t.Cleanup(func() { setNativeDashReload(nil) })

	if _, err := saveCollected(&collectResult{}); err != nil {
		t.Fatalf("saveCollected 失败:%v", err)
	}
	if reloads != 1 {
		t.Fatalf("落盘新快照后应通知速查窗口刷新一次,实际 %d 次", reloads)
	}

	// 没有速查窗口时通知应为空操作,不 panic
	setNativeDashReload(nil)
	reloadDashboard()
}

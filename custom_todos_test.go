package main

import (
	"strings"
	"testing"
	"time"
)

func TestCustomTodoCRUDAndPersistence(t *testing.T) {
	isolateFreshRuntime(t)

	t1, err := addCustomTodo(CustomTodo{
		Title: "  交实验报告  ",
		End:   "2026-12-20 10:00:00",
		Desc:  "  先写结论  ",
	})
	if err != nil {
		t.Fatalf("addCustomTodo: %v", err)
	}
	if !strings.HasPrefix(t1.ID, "ct_") || t1.Done || t1.Title != "交实验报告" || t1.Desc != "先写结论" {
		t.Fatalf("新建结果不符合预期: %+v", t1)
	}
	if t1.CreatedAt == "" || t1.UpdatedAt == "" {
		t.Fatalf("应写入创建/更新时间: %+v", t1)
	}

	list := loadCustomTodos()
	if len(list) != 1 || list[0].ID != t1.ID {
		t.Fatalf("落盘后应能读回,得到 %+v", list)
	}

	up, err := updateCustomTodo(CustomTodo{
		ID:    t1.ID,
		Title: "交实验报告(终版)",
		End:   "2026-12-21 09:30:00",
		Desc:  "带附件",
		URL:   "https://example.com/report",
	})
	if err != nil {
		t.Fatalf("updateCustomTodo: %v", err)
	}
	if up.Title != "交实验报告(终版)" || up.End != "2026-12-21 09:30:00" ||
		up.CreatedAt != t1.CreatedAt || up.Done {
		t.Fatalf("更新应保留创建时间/完成状态并改写字段: %+v", up)
	}

	done, err := setCustomTodoDone(t1.ID, true)
	if err != nil || !done.Done {
		t.Fatalf("setCustomTodoDone: %+v %v", done, err)
	}
	if !loadCustomTodos()[0].Done {
		t.Fatal("完成状态应落盘")
	}

	if err := deleteCustomTodo(t1.ID); err != nil {
		t.Fatalf("deleteCustomTodo: %v", err)
	}
	if got := loadCustomTodos(); len(got) != 0 {
		t.Fatalf("删除后应为空,得到 %+v", got)
	}
}

func TestCustomTodoValidation(t *testing.T) {
	isolateFreshRuntime(t)

	if _, err := addCustomTodo(CustomTodo{Title: "  ", End: "2026-12-20 10:00:00"}); err == nil {
		t.Fatal("空标题应报错")
	}
	if _, err := addCustomTodo(CustomTodo{Title: "x", End: "不是时间"}); err == nil {
		t.Fatal("无效截止时间应报错")
	}
	if _, err := addCustomTodo(CustomTodo{Title: "x", End: "2026-12-20 10:00:00", URL: "ftp://x"}); err == nil {
		t.Fatal("非 http(s) 链接应报错")
	}
	if _, err := updateCustomTodo(CustomTodo{ID: "missing", Title: "x", End: "2026-12-20 10:00:00"}); err == nil {
		t.Fatal("更新不存在的待办应报错")
	}
	if _, err := setCustomTodoDone("missing", true); err == nil {
		t.Fatal("完成不存在的待办应报错")
	}
	if err := deleteCustomTodo("missing"); err == nil {
		t.Fatal("删除不存在的待办应报错")
	}
}

func TestCustomTodoReportIntegration(t *testing.T) {
	isolateFreshRuntime(t)
	now := time.Now().In(TZ)

	expired, err := addCustomTodo(CustomTodo{
		Title: "过期自定义待办",
		End:   now.Add(-72 * time.Hour).Format(endLayout), // 超过 48h:课程任务会被自动忽略,自定义不应自动忽略
	})
	if err != nil {
		t.Fatal(err)
	}
	soon, err := addCustomTodo(CustomTodo{
		Title: "临期自定义待办",
		End:   now.Add(2 * time.Hour).Format(endLayout),
		URL:   "https://example.com/todo",
	})
	if err != nil {
		t.Fatal(err)
	}
	doneTodo, err := addCustomTodo(CustomTodo{
		Title: "已完成自定义待办",
		End:   now.Add(24 * time.Hour).Format(endLayout),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setCustomTodoDone(doneTodo.ID, true); err != nil {
		t.Fatal(err)
	}

	ignoredKey := customTodoKey(doneTodo.ID)
	rep := buildSnapshotReportWith(&Snapshot{}, loadCustomTodos(), 3, map[string]bool{ignoredKey: true})

	find := func(rows []*Row, id string) *Row {
		for _, r := range rows {
			if r.ID == id {
				return r
			}
		}
		return nil
	}

	if r := find(rep.Bucket.Missed, expired.ID); r == nil {
		t.Fatalf("自定义过期待办应留在已过期未提交(不自动忽略);missed=%d ignored=%d", len(rep.Bucket.Missed), len(rep.Bucket.Ignored))
	} else {
		if r.AutoIgnored {
			t.Fatal("自定义待办不应被标记为自动忽略")
		}
		if !r.Custom || r.Platform != platformCustom || r.Kind != "待办" || r.Course != "自定义" {
			t.Fatalf("来源/类型字段不符: %+v", r)
		}
	}
	if r := find(rep.Bucket.Urgent, soon.ID); r == nil || r.URL != "https://example.com/todo" {
		t.Fatalf("自定义临期待办应进入 3 天内截止: %+v", r)
	}
	if r := find(rep.Bucket.Done, doneTodo.ID); r == nil || !r.Done {
		t.Fatalf("自定义已完成待办应进入已完成组: %+v", r)
	}

	// 只有自定义待办、没有课程快照时,速查页也要能展示
	vm := loadDashVM()
	if !vm.OK || vm.ItemCnt != 3 {
		t.Fatalf("无快照但有自定义待办时 loadDashVM 应可用: ok=%v items=%d", vm.OK, vm.ItemCnt)
	}
	foundCustom := false
	for _, r := range dashAllRows(vm) {
		if r.ID == soon.ID {
			foundCustom = true
			if r.Platform != platformCustom || r.Kind != "待办" || !r.Custom {
				t.Errorf("速查行字段不符: %+v", r)
			}
		}
	}
	if !foundCustom {
		t.Fatal("速查页应包含自定义待办行")
	}
}

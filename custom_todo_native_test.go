package main

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
)

type fakeCustomTodo struct {
	mu sync.Mutex

	todos       []CustomTodo
	addCalls    []CustomTodo
	updateCalls []CustomTodo
	doneCalls   []struct {
		ID   string
		Done bool
	}
	deleteCalls []string
	nextID      int
	focusNew    bool
	editID      string
}

func (f *fakeCustomTodo) backend() *customTodoBackend {
	return &customTodoBackend{
		List: func() []CustomTodo {
			f.mu.Lock()
			defer f.mu.Unlock()
			out := make([]CustomTodo, len(f.todos))
			copy(out, f.todos)
			return out
		},
		Add: func(t CustomTodo) (CustomTodo, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			t, err := normalizeCustomTodo(t)
			if err != nil {
				return t, err
			}
			f.addCalls = append(f.addCalls, t)
			f.nextID++
			t.ID = fmt.Sprintf("ct_%d", f.nextID)
			f.todos = append(f.todos, t)
			return t, nil
		},
		Update: func(t CustomTodo) (CustomTodo, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			t, err := normalizeCustomTodo(t)
			if err != nil {
				return t, err
			}
			f.updateCalls = append(f.updateCalls, t)
			for i := range f.todos {
				if f.todos[i].ID == t.ID {
					f.todos[i].Title, f.todos[i].End = t.Title, t.End
					f.todos[i].Desc, f.todos[i].URL = t.Desc, t.URL
					return f.todos[i], nil
				}
			}
			return t, errors.New("待办不存在(可能已被删除)")
		},
		Delete: func(id string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.deleteCalls = append(f.deleteCalls, id)
			for i := range f.todos {
				if f.todos[i].ID == id {
					f.todos = append(f.todos[:i], f.todos[i+1:]...)
					return nil
				}
			}
			return errors.New("待办不存在(可能已被删除)")
		},
		SetDone: func(id string, done bool) (CustomTodo, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.doneCalls = append(f.doneCalls, struct {
				ID   string
				Done bool
			}{id, done})
			for i := range f.todos {
				if f.todos[i].ID == id {
					f.todos[i].Done = done
					return f.todos[i], nil
				}
			}
			return CustomTodo{}, errors.New("待办不存在(可能已被删除)")
		},
		FocusNew: f.focusNew,
		EditID:   f.editID,
	}
}

func newCustomTodoTester(t *testing.T, f *fakeCustomTodo) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() { customTodoNativeView(f.backend()) }, 760, 1800)
	t.Cleanup(tt.Close)
	return tt
}

func seedCustomTodoFake() *fakeCustomTodo {
	return &fakeCustomTodo{
		todos: []CustomTodo{
			{ID: "ct_1", Title: "未完成待办", End: "2026-12-20 10:00:00", Desc: "备注内容"},
			{ID: "ct_2", Title: "已完成待办", End: "2026-12-19 09:00:00", Done: true},
		},
	}
}

func TestCustomTodoNativeRenders(t *testing.T) {
	f := seedCustomTodoFake()
	tt := newCustomTodoTester(t, f)

	for _, want := range []string{
		"自定义待办", "新建待办", "标题", "截止日期", "时间", "备注", "链接",
		"添加待办", "未完成 1 项", "已完成 1 项",
		"未完成待办", "已完成待办", "完成", "编辑", "删除", "恢复未完成",
	} {
		if !tt.HasText(want) {
			t.Errorf("缺少文本 %q;texts=%v", want, tt.Texts())
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("存在未跟踪的响应式读取:%v", u)
	}
}

func TestCustomTodoNativeAddAndValidate(t *testing.T) {
	f := &fakeCustomTodo{focusNew: true}
	tt := newCustomTodoTester(t, f)

	fillField(t, tt, "标题", "交实验报告")
	fillField(t, tt, "备注", "先写结论")
	if err := tt.Click("添加待办"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f.mu.Lock()
	if len(f.addCalls) != 1 {
		f.mu.Unlock()
		t.Fatalf("应调用一次 Add,实际 %d", len(f.addCalls))
	}
	got := f.addCalls[0]
	f.mu.Unlock()
	if got.Title != "交实验报告" || got.Desc != "先写结论" || parseEnd(got.End).IsZero() {
		t.Fatalf("提交内容不符: %+v", got)
	}
	if !tt.HasText("✓ 已保存") || !tt.HasText("未完成 1 项") || !tt.HasText("交实验报告") {
		t.Errorf("保存后应刷新列表并提示;texts=%v", tt.Texts())
	}

	// 空标题:后端校验失败,错误显示在表单里且不新增
	if err := tt.Click("添加待办"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("✗ 标题不能为空") {
		t.Errorf("应显示校验错误;texts=%v", tt.Texts())
	}
	f.mu.Lock()
	n := len(f.addCalls)
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("校验失败不应提交,Add 次数=%d", n)
	}
}

func TestCustomTodoNativeEditDoneDelete(t *testing.T) {
	f := &fakeCustomTodo{todos: []CustomTodo{
		{ID: "ct_1", Title: "未完成待办", End: "2026-12-20 10:00:00", Desc: "备注内容"},
	}}
	tt := newCustomTodoTester(t, f)

	// 点击编辑 -> 表单切到修改态并载入原值
	mustClick(t, tt, "编辑")
	if !tt.HasText("修改待办") || !tt.HasText("保存修改") || !tt.HasText("取消编辑") {
		t.Fatalf("应进入编辑态;texts=%v", tt.Texts())
	}
	if err := tt.Click("保存修改"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f.mu.Lock()
	if len(f.updateCalls) != 1 || f.updateCalls[0].ID != "ct_1" || f.updateCalls[0].Title != "未完成待办" {
		f.mu.Unlock()
		t.Fatalf("Update 调用不符: %+v", f.updateCalls)
	}
	f.mu.Unlock()

	// 完成 -> 进入已完成分组;恢复 -> 回到未完成
	mustClick(t, tt, "完成")
	if !tt.HasText("未完成 0 项") || !tt.HasText("已完成 1 项") || !tt.HasText("恢复未完成") {
		t.Errorf("完成后分组应更新;texts=%v", tt.Texts())
	}
	f.mu.Lock()
	if len(f.doneCalls) != 1 || f.doneCalls[0].ID != "ct_1" || !f.doneCalls[0].Done {
		f.mu.Unlock()
		t.Fatalf("SetDone 调用不符: %+v", f.doneCalls)
	}
	f.mu.Unlock()
	mustClick(t, tt, "恢复未完成")
	if !tt.HasText("未完成 1 项") {
		t.Errorf("恢复后应回到未完成;texts=%v", tt.Texts())
	}

	// 删除需要二次确认
	mustClick(t, tt, "删除")
	if !tt.HasText("确认删除?") {
		t.Errorf("删除应先显示确认;texts=%v", tt.Texts())
	}
	mustClick(t, tt, "确认删除")
	if !tt.HasText("未完成 0 项") || !tt.HasText("还没有待办,在上方添加一条即可。") || !tt.HasText("✓ 已删除") {
		t.Errorf("删除后应刷新列表;texts=%v", tt.Texts())
	}
	f.mu.Lock()
	deleted := append([]string(nil), f.deleteCalls...)
	f.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "ct_1" {
		t.Fatalf("Delete 调用不符: %v", deleted)
	}
}

func TestCustomTodoNativeInitialEdit(t *testing.T) {
	f := seedCustomTodoFake()
	f.editID = "ct_2"
	tt := newCustomTodoTester(t, f)

	if !tt.HasText("修改待办") || !tt.HasText("保存修改") {
		t.Fatalf("从编辑入口打开应直接处于修改态;texts=%v", tt.Texts())
	}
	if !tt.HasText("已完成待办") {
		t.Fatalf("应载入待编辑项内容;texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("存在未跟踪的响应式读取:%v", u)
	}
}

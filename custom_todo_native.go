package main

// 自定义待办窗口(第一版):列表 + 新建/编辑表单 + 完成/删除。
//
// 入口:
//   - 速查页顶栏「新建待办」-> 打开窗口并聚焦标题
//   - 托盘菜单「自定义待办…」-> 打开管理窗口
//   - 速查页自定义待办行的编辑按钮 / hero 按钮 -> 打开并预先载入该条
//
// 角色是 roleCustomTodo,和速查/设置/登录一样同角色唯一、关闭行为一致。
// 数据落在 custom_todos.json(见 custom_todos.go),每次增删改后通知速查页重载。

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// customTodoBackend 把窗口要访问的世界收成函数(生产绑定真实存储,测试用 fake)。
type customTodoBackend struct {
	List     func() []CustomTodo
	Add      func(CustomTodo) (CustomTodo, error)
	Update   func(CustomTodo) (CustomTodo, error)
	Delete   func(id string) error
	SetDone  func(id string, done bool) (CustomTodo, error)
	FocusNew bool   // 初次打开聚焦新建表单
	EditID   string // 初次打开直接编辑该条
}

func realCustomTodoBackend(focusNew bool, editID string) *customTodoBackend {
	return &customTodoBackend{
		List:     loadCustomTodos,
		Add:      addCustomTodo,
		Update:   updateCustomTodo,
		Delete:   deleteCustomTodo,
		SetDone:  setCustomTodoDone,
		FocusNew: focusNew,
		EditID:   editID,
	}
}

// ---------------- 窗口打开与跨窗口命令 ----------------

var (
	customTodoHookMu   sync.RWMutex
	customTodoNewHook  func()
	customTodoEditHook func(id string)
)

func setCustomTodoHooks(newFn func(), editFn func(id string)) {
	customTodoHookMu.Lock()
	customTodoNewHook, customTodoEditHook = newFn, editFn
	customTodoHookMu.Unlock()
}

// openCustomTodoWindow 打开/前置自定义待办管理窗口(托盘入口)。
func openCustomTodoWindow() {
	if w := windowFor(roleCustomTodo); w != nil {
		focusWindow(w)
		logger.Printf(">> 自定义待办窗口已存在,已切换到前台")
		return
	}
	openNativeCustomTodoWindow(false, "")
}

// openCustomTodoWindowNew 打开窗口并聚焦新建表单(速查页「新建待办」)。
func openCustomTodoWindowNew() {
	if w := windowFor(roleCustomTodo); w != nil {
		focusWindow(w)
		customTodoHookMu.RLock()
		fn := customTodoNewHook
		customTodoHookMu.RUnlock()
		if fn != nil {
			fn()
		}
		return
	}
	openNativeCustomTodoWindow(true, "")
}

// openCustomTodoWindowEdit 打开窗口并载入指定待办进行编辑。
func openCustomTodoWindowEdit(id string) {
	if strings.TrimSpace(id) == "" {
		openCustomTodoWindowNew()
		return
	}
	if w := windowFor(roleCustomTodo); w != nil {
		focusWindow(w)
		customTodoHookMu.RLock()
		fn := customTodoEditHook
		customTodoHookMu.RUnlock()
		if fn != nil {
			fn(id)
		}
		return
	}
	openNativeCustomTodoWindow(false, id)
}

// ---------------- 视图 ----------------

// customTodoList 过滤并排序:未完成按截止时间升序,已完成按截止时间降序。
func customTodoList(items []CustomTodo, done bool) []CustomTodo {
	out := make([]CustomTodo, 0, len(items))
	for _, t := range items {
		if t.Done == done {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ei, ej := parseEnd(out[i].End), parseEnd(out[j].End)
		if done {
			return ei.After(ej)
		}
		return ei.Before(ej)
	})
	return out
}

func customTodoNativeView(be *customTodoBackend) {
	ctx := ui.Current()

	list0 := be.List()
	items := ui.NewSignalFunc(list0, nil)
	editing := ui.NewSignalFunc(be.EditID, nil)
	title := ui.NewSignal("")
	due := ui.NewSignal(defaultCustomTodoDue(ctx.Now()))
	desc := ui.NewSignal("")
	link := ui.NewSignal("")
	msg := ui.NewSignal("")
	pendingDelete := ui.NewSignal("")

	var titleInput *ui.TextInputElement

	resetNew := func() {
		editing.Set("")
		title.Set("")
		due.Set(defaultCustomTodoDue(ctx.Now()))
		desc.Set("")
		link.Set("")
		pendingDelete.Set("")
		msg.Set("")
	}
	editTodo := func(t CustomTodo) {
		editing.Set(t.ID)
		title.Set(t.Title)
		if end := parseEnd(t.End); !end.IsZero() {
			due.Set(end.In(TZ))
		} else {
			due.Set(defaultCustomTodoDue(ctx.Now()))
		}
		desc.Set(t.Desc)
		link.Set(t.URL)
		pendingDelete.Set("")
		msg.Set("")
	}
	focusTitle := func() {
		if titleInput != nil {
			titleInput.Focus()
		}
	}

	// 初次打开:预载编辑项 / 新建默认值
	if be.EditID != "" {
		found := false
		for _, t := range list0 {
			if t.ID == be.EditID {
				editTodo(t)
				found = true
				break
			}
		}
		if !found {
			editing.Set("")
			msg.Set("待办不存在(可能已被删除)")
		}
	}

	setCustomTodoHooks(
		func() {
			ctx.Post(func() {
				resetNew()
				focusTitle()
			})
		},
		func(id string) {
			ctx.Post(func() {
				for _, t := range items.Get() {
					if t.ID == id {
						editTodo(t)
						focusTitle()
						return
					}
				}
				items.Set(be.List())
				msg.Set("待办不存在(可能已被删除)")
			})
		},
	)
	ui.OnCleanup(func() { setCustomTodoHooks(nil, nil) })

	doSave := func() {
		t := CustomTodo{
			ID:    editing.Get(),
			Title: title.Get(),
			End:   due.Get().In(TZ).Format(endLayout),
			Desc:  desc.Get(),
			URL:   link.Get(),
		}
		var err error
		if t.ID == "" {
			_, err = be.Add(t)
		} else {
			_, err = be.Update(t)
		}
		if err != nil {
			msg.Set("✗ " + err.Error())
			return
		}
		resetNew()
		items.Set(be.List())
		msg.Set("✓ 已保存")
		reloadDashboard()
	}

	toggleDone := func(t CustomTodo) {
		if _, err := be.SetDone(t.ID, !t.Done); err != nil {
			msg.Set("✗ " + err.Error())
			return
		}
		items.Set(be.List())
		msg.Set("✓ 已更新")
		reloadDashboard()
	}

	doDelete := func(id string) {
		if err := be.Delete(id); err != nil {
			msg.Set("✗ " + err.Error())
			return
		}
		if editing.Get() == id {
			resetNew()
		}
		pendingDelete.Set("")
		items.Set(be.List())
		msg.Set("✓ 已删除")
		reloadDashboard()
	}

	todoRow := func(t CustomTodo, doneMode bool) {
		end := parseEnd(t.End)
		titleStyle := s.Of(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true),
			s.TextColor(s.Palette.Text))
		if doneMode {
			titleStyle = s.Of(s.FontSize(14), s.FontWeight(s.Regular), s.SingleLine(true),
				s.TextColor(s.Palette.TextMuted))
		}
		ui.Column().Style(s.Of(s.Gap(4), s.Padding(10, 2),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Hex("#f0f0f0")))).Children(func() {
			ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
				ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
					ui.Text(t.Title).Key("todo-title-" + t.ID).Style(titleStyle)
					meta := "截止 " + end.Format("01-02 15:04")
					if t.Desc != "" {
						meta += " · " + truncate(strings.Join(strings.Fields(t.Desc), " "), 30)
					}
					if t.URL != "" {
						meta += " · 有链接"
					}
					ui.Text(meta).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted),
						s.SingleLine(true), s.Grow(1), s.MinWidth(0)))
				})
				ui.Show(func() bool { return pendingDelete.Get() == t.ID }, func() {
					ui.Text("确认删除?").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger)))
					ui.Button("确认删除").Key("todo-confirm-del-" + t.ID).OnClick(func() { doDelete(t.ID) })
					ui.Button("取消").Key("todo-cancel-del-" + t.ID).OnClick(func() { pendingDelete.Set("") })
				}, func() {
					if doneMode {
						ui.Button("恢复未完成").Key("todo-undone-" + t.ID).OnClick(func() { toggleDone(t) })
					} else {
						ui.Button("完成").Key("todo-done-" + t.ID).OnClick(func() { toggleDone(t) })
					}
					ui.Button("编辑").Key("todo-edit-" + t.ID).OnClick(func() {
						editTodo(t)
						focusTitle()
					})
					ui.Button("删除").Key("todo-del-" + t.ID).OnClick(func() { pendingDelete.Set(t.ID) })
				})
			})
		})
	}

	formTitle := func() string {
		if editing.Get() == "" {
			return "新建待办"
		}
		return "修改待办"
	}
	saveLabel := func() string {
		if editing.Get() == "" {
			return "添加待办"
		}
		return "保存修改"
	}

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
		s.Padding(20), s.Gap(12))).Children(func() {
		// 顶栏
		ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
				ui.Text(func() string {
					if editing.Get() == "" {
						return "自定义待办"
					}
					return "编辑待办"
				}).Style(s.Of(s.FontSize(24), s.FontWeight(s.Bold)))
			})
			ui.Show(func() bool { return editing.Get() != "" }, func() {
				ui.Button("新建待办").Key("todo-new-form").OnClick(func() {
					resetNew()
					focusTitle()
				})
			})
		})

		ui.ScrollView().Style(s.Of(s.Grow(1))).Children(func() {
			ui.Column().Style(s.Of(s.Gap(12), s.Padding(0, 2, 12, 2))).Children(func() {
				// 表单
				ui.Column().Style(stNativeCard).Children(func() {
					ui.Text(func() string { return formTitle() }).Style(stNativeLabel)
					ui.Field("标题", func() {
						titleInput = ui.TextInput(title)
						if be.FocusNew {
							titleInput.AutoFocus()
						}
						titleInput.Placeholder("例如:提交实验报告").
							OnSubmit(doSave).Key("todo-title").Style(s.Of(s.Width(s.Fill)))
					})
					ui.Row().Style(s.Of(s.Align(s.Start), s.Gap(10))).Children(func() {
						ui.Field("截止日期", func() {
							ui.DateInput(due).Key("todo-date")
						})
						ui.Field("时间", func() {
							ui.TimeInput(due).Key("todo-time").Style(s.Of(s.Width(120)))
						})
					})
					ui.Field("备注", func() {
						ui.TextArea(desc).Placeholder("备注(可选)").Lines(3, 6).
							Key("todo-desc").Style(s.Of(s.Width(s.Fill)))
					})
					ui.Field("链接", func() {
						ui.TextInput(link).Placeholder("https://…(可选)").
							OnSubmit(doSave).Key("todo-link").Style(s.Of(s.Width(s.Fill)))
					})
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
						ui.PrimaryButton(saveLabel).Key("todo-save").OnClick(doSave)
						ui.Show(func() bool { return editing.Get() != "" }, func() {
							ui.Button("取消编辑").Key("todo-cancel").OnClick(func() {
								resetNew()
								focusTitle()
							})
						})
						ui.Text(func() string { return msg.Get() }).Style(stNativeHint)
					})
				})

				// 未完成列表
				ui.Text(func() string {
					return fmt.Sprintf("未完成 %d 项", len(customTodoList(items.Get(), false)))
				}).Style(stNativeLabel)
				ui.Show(func() bool { return len(customTodoList(items.Get(), false)) == 0 }, func() {
					ui.Column().Style(stNativeCard).Children(func() {
						ui.Text("还没有待办,在上方添加一条即可。").Style(stNativeMuted)
					})
				})
				ui.Show(func() bool { return len(customTodoList(items.Get(), false)) > 0 }, func() {
					ui.Column().Style(s.Of(s.Background(s.Palette.Surface), s.Radius(12), s.Padding(8, 14),
						s.Gap(4), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
						ui.For(func() []CustomTodo { return customTodoList(items.Get(), false) },
							func(t CustomTodo) string { return t.ID },
							func(t CustomTodo) { todoRow(t, false) })
					})
				})

				// 已完成列表(有才显示)
				ui.Show(func() bool { return len(customTodoList(items.Get(), true)) > 0 }, func() {
					ui.Text(func() string {
						return fmt.Sprintf("已完成 %d 项", len(customTodoList(items.Get(), true)))
					}).Style(stNativeLabel)
					ui.Column().Style(s.Of(s.Background(s.Palette.Surface), s.Radius(12), s.Padding(8, 14),
						s.Gap(4), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
						ui.For(func() []CustomTodo { return customTodoList(items.Get(), true) },
							func(t CustomTodo) string { return "done:" + t.ID },
							func(t CustomTodo) { todoRow(t, true) })
					})
				})
			})
		})
	})
}

// openNativeCustomTodoWindow 打开原生 UI 的自定义待办窗口(角色 roleCustomTodo)。
func openNativeCustomTodoWindow(focusNew bool, editID string) {
	if w := windowFor(roleCustomTodo); w != nil {
		focusWindow(w)
		return
	}
	be := realCustomTodoBackend(focusNew, editID)
	width, height := defaultWindowSize(760, 820)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "自定义待办 · " + appTitle,
		Width:           width,
		Height:          height,
		MinWidth:        600,
		MinHeight:       520,
		StateKey:        roleCustomTodo.stateKey(),
		BackgroundColor: shellBgColor,
		Content:         ui.View(func() { customTodoNativeView(be) }),
	})
	watchWindow(w, roleCustomTodo)
	adoptRole(w, roleCustomTodo)
	if w.IsDestroyed() {
		return
	}
	fitOnScreen(w)
	logger.Printf(">> 已打开自定义待办窗口(原生 UI)")
}

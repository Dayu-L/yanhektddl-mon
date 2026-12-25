package main

// 用户自定义待办:独立于课程抓取快照的本地 CRUD 数据,保存在
// custom_todos.json(复用 storage.go 的原子写与路径回退)。
//
// 约定:
//   - 不与 settings.json 混存:设置是「程序行为 + 凭据密文」,待办是个人数据,
//     两者的写入频率、缓存方式与故障影响范围都不同;
//   - 不写进 ddl_data.json:快照每轮全量覆盖,自定义待办必须跨刷新保留;
//   - 进入统一 Row 时 Platform=自定义、Custom=true、Key 用 custom#<id>,
//     其余分组/通知/报告复用同一套下游逻辑。

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	platformCustom    = "自定义"
	kindCustom        = "custom"
	zyCustom          = "custom"
	customTodoVersion = 1
)

type CustomTodo struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	End       string `json:"end"` // 北京时间,endLayout
	Desc      string `json:"desc,omitempty"`
	URL       string `json:"url,omitempty"`
	Done      bool   `json:"done"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type customTodoFile struct {
	Version int          `json:"version"`
	Todos   []CustomTodo `json:"todos"`
}

var customTodoMu sync.Mutex

func customTodoPaths() []string { return dataPaths("custom_todos.json") }

// customTodoKey 是忽略清单里的键(与课程的 zy#id 命名空间隔开)。
func customTodoKey(id string) string { return ignoreKey(zyCustom, id) }

func normalizeCustomTodo(t CustomTodo) (CustomTodo, error) {
	t.ID = strings.TrimSpace(t.ID)
	t.Title = normalizeTitle(t.Title)
	if t.Title == "" {
		return t, errors.New("标题不能为空")
	}
	end := parseEnd(strings.TrimSpace(t.End))
	if end.IsZero() {
		return t, errors.New("截止时间格式无效")
	}
	t.End = end.Format(endLayout)
	t.Desc = strings.TrimSpace(t.Desc)
	t.URL = strings.TrimSpace(t.URL)
	if t.URL != "" {
		u := strings.ToLower(t.URL)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return t, errors.New("链接需以 http:// 或 https:// 开头")
		}
	}
	return t, nil
}

// loadCustomTodosLocked 调用方持锁。
func loadCustomTodosLocked() []CustomTodo {
	var f customTodoFile
	if !loadJSON(customTodoPaths(), &f) {
		return nil
	}
	out := make([]CustomTodo, 0, len(f.Todos))
	for _, t := range f.Todos {
		nt, err := normalizeCustomTodo(t)
		if err != nil {
			continue // 单条损坏不影响其它待办
		}
		out = append(out, nt)
	}
	return out
}

func saveCustomTodosLocked(todos []CustomTodo) error {
	if todos == nil {
		todos = []CustomTodo{}
	}
	return saveJSON(customTodoPaths(), customTodoFile{
		Version: customTodoVersion,
		Todos:   todos,
	})
}

// loadCustomTodos 读取全部自定义待办(文件缺失/损坏按空清单处理)。
func loadCustomTodos() []CustomTodo {
	customTodoMu.Lock()
	defer customTodoMu.Unlock()
	return loadCustomTodosLocked()
}

// mutateCustomTodos 在一把锁内做 read-modify-write,避免并发增删改互相覆盖。
func mutateCustomTodos(fn func([]CustomTodo) ([]CustomTodo, error)) error {
	customTodoMu.Lock()
	defer customTodoMu.Unlock()
	next, err := fn(loadCustomTodosLocked())
	if err != nil {
		return err
	}
	return saveCustomTodosLocked(next)
}

func newCustomTodoID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "ct_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("ct_%d", time.Now().UnixNano())
}

func nowTodoStamp() string { return time.Now().In(TZ).Format(time.RFC3339) }

// addCustomTodo 新建一条自定义待办。
func addCustomTodo(in CustomTodo) (CustomTodo, error) {
	t, err := normalizeCustomTodo(in)
	if err != nil {
		return t, err
	}
	now := nowTodoStamp()
	t.ID = newCustomTodoID()
	t.Done = false
	t.CreatedAt, t.UpdatedAt = now, now
	err = mutateCustomTodos(func(todos []CustomTodo) ([]CustomTodo, error) {
		return append(todos, t), nil
	})
	if err != nil {
		return CustomTodo{}, err
	}
	return t, nil
}

// updateCustomTodo 按 ID 更新标题/截止时间/备注/链接,保留完成状态与创建时间。
func updateCustomTodo(in CustomTodo) (CustomTodo, error) {
	t, err := normalizeCustomTodo(in)
	if err != nil {
		return t, err
	}
	if t.ID == "" {
		return t, errors.New("待办 ID 为空")
	}
	var saved CustomTodo
	err = mutateCustomTodos(func(todos []CustomTodo) ([]CustomTodo, error) {
		for i := range todos {
			if todos[i].ID != t.ID {
				continue
			}
			next := todos[i]
			next.Title, next.End, next.Desc, next.URL = t.Title, t.End, t.Desc, t.URL
			next.UpdatedAt = nowTodoStamp()
			todos[i] = next
			saved = next
			return todos, nil
		}
		return todos, errors.New("待办不存在(可能已被删除)")
	})
	if err != nil {
		return CustomTodo{}, err
	}
	return saved, nil
}

// setCustomTodoDone 标记完成/恢复未完成。
func setCustomTodoDone(id string, done bool) (CustomTodo, error) {
	var saved CustomTodo
	err := mutateCustomTodos(func(todos []CustomTodo) ([]CustomTodo, error) {
		for i := range todos {
			if todos[i].ID != id {
				continue
			}
			todos[i].Done = done
			todos[i].UpdatedAt = nowTodoStamp()
			saved = todos[i]
			return todos, nil
		}
		return todos, errors.New("待办不存在(可能已被删除)")
	})
	if err != nil {
		return CustomTodo{}, err
	}
	return saved, nil
}

// deleteCustomTodo 删除一条自定义待办。
func deleteCustomTodo(id string) error {
	return mutateCustomTodos(func(todos []CustomTodo) ([]CustomTodo, error) {
		out := make([]CustomTodo, 0, len(todos))
		found := false
		for _, t := range todos {
			if t.ID == id {
				found = true
				continue
			}
			out = append(out, t)
		}
		if !found {
			return todos, errors.New("待办不存在(可能已被删除)")
		}
		return out, nil
	})
}

// defaultCustomTodoDue 新建待办的默认截止时间:次日 20:00(北京时间)。
func defaultCustomTodoDue(now time.Time) time.Time {
	d := now.In(TZ).AddDate(0, 0, 1)
	return time.Date(d.Year(), d.Month(), d.Day(), 20, 0, 0, 0, TZ)
}

package main

// 自动登录失败退避:落盘、指数增长、成功清零。
// 这组用例守的是「密码改过忘了更新」时的账号安全 —— 保温每 10 分钟一次,
// 没有退避的话就是每小时 6 次错误密码,一天上百次足够把账号刷锁。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// withTempState 把状态文件指到临时目录。
func withTempState(t *testing.T) string {
	t.Helper()
	oldBase := base
	dir := t.TempDir()
	base = dir
	// 设置也指到临时目录:这些用例不该读到真实凭据(否则 force 分支会去动浏览器)
	oldSettings := settingsJSON
	settingsJSON = filepath.Join(dir, "settings.json")
	settingsOnce = sync.Once{}
	t.Cleanup(func() {
		base = oldBase
		settingsJSON = oldSettings
		settingsOnce = sync.Once{}
	})
	return filepath.Join(dir, "autologin_state.json")
}

func TestAutoLoginBackoffGrowsAndPersists(t *testing.T) {
	path := withTempState(t)
	if d := autoLoginBackoff(); d != 0 {
		t.Fatalf("没有失败记录时不该退避,实际 %v", d)
	}

	// 第 1 次失败:30 分钟
	if d := noteAutoLoginFailure(); d != 30*time.Minute {
		t.Fatalf("首次失败应退避 30 分钟,实际 %v", d)
	}
	if left := autoLoginBackoff(); left <= 29*time.Minute || left > 30*time.Minute {
		t.Fatalf("落盘的退避应立刻生效(约 30 分钟),实际 %v", left)
	}
	// 状态真的写盘了(重启不清零)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("状态文件应已写入:%v", err)
	}
	var st autoLoginStateFile
	if err := json.Unmarshal(b, &st); err != nil || st.Fails != 1 || st.LastFailAt == "" {
		t.Fatalf("落盘内容不对:%s", string(b))
	}

	// 连续失败:2 小时 -> 6 小时 -> 封顶 24 小时
	for _, want := range []time.Duration{2 * time.Hour, 6 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		if d := noteAutoLoginFailure(); d != want {
			t.Fatalf("继续失败应退避 %v,实际 %v", want, d)
		}
	}
	if got := loadAutoLoginState().Fails; got != 5 {
		t.Fatalf("失败次数应累计到 5,实际 %d", got)
	}

	// 成功一次就清零,并且写回空状态
	noteAutoLoginSuccess()
	if d := autoLoginBackoff(); d != 0 {
		t.Fatalf("成功后不该再退避,实际 %v", d)
	}
	if got := loadAutoLoginState().Fails; got != 0 {
		t.Fatalf("成功后计数应清零,实际 %d", got)
	}
}

// 退避时间到了就该放行(不能永久锁死)。
func TestAutoLoginBackoffExpires(t *testing.T) {
	withTempState(t)
	noteAutoLoginFailure()
	// 把上次失败时间推到 31 分钟前
	writeAutoLoginState(t, autoLoginStateFile{
		Fails:      1,
		LastFailAt: time.Now().In(TZ).Add(-31 * time.Minute).Format(time.RFC3339),
	})
	if d := autoLoginBackoff(); d != 0 {
		t.Fatalf("30 分钟窗口过去后应放行,实际还剩 %v", d)
	}
}

// 状态文件损坏:不能因此永久拒绝自动登录。
func TestAutoLoginBackoffCorruptFile(t *testing.T) {
	path := withTempState(t)
	if err := os.WriteFile(path, []byte("{ 坏掉的 json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := autoLoginBackoff(); d != 0 {
		t.Fatalf("损坏文件应按没有失败过处理,实际 %v", d)
	}
	// 坏文件之后还能正常记录
	if d := noteAutoLoginFailure(); d != 30*time.Minute {
		t.Fatalf("损坏文件之后的失败应按首次算,实际 %v", d)
	}
}

// 时间戳格式不对时,按最后一档退避处理(保守但不会永久锁死)。
func TestAutoLoginBackoffBadTimestamp(t *testing.T) {
	withTempState(t)
	writeAutoLoginState(t, autoLoginStateFile{Fails: 2, LastFailAt: "昨天"})
	if d := autoLoginBackoff(); d != 24*time.Hour {
		t.Fatalf("时间戳无效时应取最后一档,实际 %v", d)
	}
}

func writeAutoLoginState(t *testing.T, st autoLoginStateFile) {
	t.Helper()
	autoLoginStateMu.Lock()
	saveAutoLoginStateLocked(st)
	autoLoginStateMu.Unlock()
}

// 退避期内连浏览器都不该碰:s 传 nil 也能安全返回(撞到 autoLoginRun 就会 panic)。
func TestAutoLoginEclassSkipsWhenBackedOff(t *testing.T) {
	withTempState(t)
	noteAutoLoginFailure()
	if st := autoLoginEclass(nil, false); st != autoLoginOff {
		t.Fatalf("退避期内应直接返回未启用,实际 %v", st)
	}
	noteAutoLoginSuccess()
	// force=true 是用户显式点「立即测试」,不受退避限制(它会真的去动浏览器,
	// 所以这里只验证关闭状态下的分支:没有可用凭据时不会 panic)
	if st := autoLoginEclass(nil, true); st != autoLoginOff {
		t.Fatalf("没有凭据时应返回未启用,实际 %v", st)
	}
}

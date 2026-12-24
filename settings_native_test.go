package main

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// fakeSettingsBackend 记录调用、返回预设状态,不碰磁盘也不起浏览器。
type fakeSettingsBackend struct {
	mu sync.Mutex

	view         SettingsView
	login        loginVM
	saveErr      error
	testMsg      string
	saved        []settingsForm
	saveViews    []SettingsView
	testForms    []settingsForm
	checkCalls   int
	sourceCalls  []string
	backCalls    int
	reloginCalls int
}

func (f *fakeSettingsBackend) backend() *settingsBackend {
	be := &settingsBackend{
		Load: func() SettingsView {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.view
		},
		Save: func(form settingsForm) (SettingsView, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.saved = append(f.saved, form)
			if f.saveErr != nil {
				return f.view, f.saveErr
			}
			f.view.AutoCheck = form.AutoCheck
			f.view.CheckTime = form.CheckTime
			f.view.CloseBehavior = form.CloseBehavior
			f.view.AutoLogin = form.AutoLogin
			f.view.SchoolSid = form.SchoolSid
			if form.Password != "" {
				f.view.HasPassword = true
			}
			f.saveViews = append(f.saveViews, f.view)
			return f.view, nil
		},
		TestAutoLogin: func(form settingsForm) (string, bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.testForms = append(f.testForms, form)
			return f.testMsg, true
		},
		LoginState: func() loginVM {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.login
		},
		StartCheck: func() (loginVM, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.checkCalls++
			return f.login, nil
		},
		StartSourceLogin: func(key string) (loginVM, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.sourceCalls = append(f.sourceCalls, key)
			return f.login, nil
		},
		OnBack: func() {
			f.mu.Lock()
			f.backCalls++
			f.mu.Unlock()
		},
		OnRelogin: func() {
			f.mu.Lock()
			f.reloginCalls++
			f.mu.Unlock()
		},
	}
	return be
}

// waitFor 轮询:让后台 goroutine 完成并经 ctx.Post 回到视图。
func waitFor(t *testing.T, tt *ui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

func newSettingsTester(t *testing.T, f *fakeSettingsBackend) *ui.Tester {
	t.Helper()
	// 用一张够高的画布:点击断言不依赖"滚动到哪个位置",滚动物理另在真机回归
	tt := ui.NewTester(func() { settingsNativeView(f.backend()) }, 780, 1100)
	t.Cleanup(tt.Close)
	return tt
}

func sampleFake() *fakeSettingsBackend {
	return &fakeSettingsBackend{
		view: SettingsView{
			AutoCheck:     true,
			CheckTime:     "09:00",
			CloseBehavior: closeBehaviorTray,
			AutoLogin:     true,
			SchoolSid:     "1120231337",
			HasPassword:   true,
		},
		login: loginVM{
			Sources: []loginSourceVM{
				{Key: sourceEclass, Rated: true, OK: true, RelTime: "3 分钟前"},
				{Key: sourceZhs, Rated: true, OK: false, Why: "会话已失效", RelTime: "3 分钟前"},
			},
			Message: "上次检查完成",
		},
		testMsg: "✓ 自动登录成功,乐学会话已恢复",
	}
}

func TestSettingsNativeViewRenders(t *testing.T) {
	f := sampleFake()
	tt := newSettingsTester(t, f)

	for _, want := range []string{
		"设置", "登录状态", "检查登录状态",
		"乐学", "必需", "已登录",
		"智慧树", "可选", "未登录", "会话已失效",
		"上次检查完成",
		"自动检测", "检测时间",
		"自动登录(推荐)", "学号", "统一身份认证密码", "立即测试",
		"已保存密码(留空则沿用);要换密码直接填写。",
		"关闭窗口时", "最小化到托盘", "退出程序",
		"保存设置", "延河课堂 DDL v" + version,
		// beta.15 起 tt.Texts() 也列出输入框内容:学号应预填
		"1120231337",
	} {
		if !tt.HasText(want) {
			t.Errorf("缺少文本 %q;页面上的文本:%v", want, tt.Texts())
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("存在未跟踪的响应式读取:%v", u)
	}
}

func TestSettingsNativeViewSave(t *testing.T) {
	f := sampleFake()
	tt := newSettingsTester(t, f)

	// 关掉自动检测、把关闭行为改成退出程序、填一个密码,再保存
	if err := tt.Click("自动检测开关"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("退出程序"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("统一身份认证密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("s3cret")
	tt.Frame()
	joined := strings.Join(tt.Texts(), " ")
	if strings.Contains(joined, "s3cret") {
		t.Error("密码不应以明文出现在界面文本里")
	}
	if !tt.HasText("••••••") {
		t.Errorf("密码框应显示掩码;texts=%s", joined)
	}
	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.saved) == 1
	})
	f.mu.Lock()
	got := f.saved[0]
	f.mu.Unlock()
	if got.AutoCheck {
		t.Errorf("自动检测应为 false")
	}
	if got.CloseBehavior != closeBehaviorExit {
		t.Errorf("关闭行为应为 exit,得到 %q", got.CloseBehavior)
	}
	if got.CheckTime != "09:00" {
		t.Errorf("检测时间应为 09:00,得到 %q", got.CheckTime)
	}
	if got.SchoolSid != "1120231337" {
		t.Errorf("学号应原样带上,得到 %q", got.SchoolSid)
	}
	if got.Password != "s3cret" {
		t.Errorf("密码应随表单提交,得到 %q", got.Password)
	}
	if !tt.HasText("✓ 设置已保存,自动检测已关闭,自动登录已开启") {
		t.Errorf("保存提示不对:%v", tt.Texts())
	}
	// 保存成功后密码框应被清空(beta.15 的 Texts 能看出掩码消失)
	waitFor(t, tt, func() bool { return !tt.HasText("••••••") })
	if strings.Contains(strings.Join(tt.Texts(), " "), "s3cret") {
		t.Error("密码不应以明文出现在界面文本里")
	}
}

func TestSettingsNativeViewSaveError(t *testing.T) {
	f := sampleFake()
	f.saveErr = errTestSettings("检测时间格式无效,应为 HH:MM")
	tt := newSettingsTester(t, f)

	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return tt.HasText("✗ 检测时间格式无效") })
}

type errTestSettings string

func (e errTestSettings) Error() string { return string(e) }

// 「立即测试」:开关没开也顺手打开(与网页版一致),并带上刚填的表单。
func TestSettingsNativeViewTestAutoLogin(t *testing.T) {
	f := sampleFake()
	f.view.AutoLogin = false
	tt := newSettingsTester(t, f)

	if err := tt.Click("自动登录开关"); err != nil { // 先开再关,确认开关可点
		t.Fatal(err)
	}
	if err := tt.Click("自动登录开关"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("立即测试"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.testForms) == 1
	})
	f.mu.Lock()
	got := f.testForms[0]
	f.mu.Unlock()
	if !got.AutoLogin {
		t.Error("点「立即测试」应顺手把自动登录开关带上")
	}
	waitFor(t, tt, func() bool { return tt.HasText("✓ 自动登录成功") })
}

// 检查登录状态:点下去后进入「检查中」,轮询到后端空闲后显示结论。
func TestSettingsNativeViewCheckLoginPolls(t *testing.T) {
	f := sampleFake()
	f.login = loginVM{
		Sources: []loginSourceVM{
			{Key: sourceEclass},
			{Key: sourceZhs},
		},
	}
	tt := newSettingsTester(t, f)
	if !tt.HasText("未检查过") {
		t.Fatalf("初始应显示未检查过:%v", tt.Texts())
	}

	// 开始检查:后端立刻变忙
	f.mu.Lock()
	f.login.Checking = true
	f.mu.Unlock()
	if err := tt.Click("检查登录状态"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	calls := f.checkCalls
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("应调用一次 StartCheck,得到 %d", calls)
	}
	tt.Frame()
	if !tt.HasText("检查中…") {
		t.Errorf("应显示检查中:%v", tt.Texts())
	}

	// 后端完成:下一次轮询(1.2s)后显示结论
	f.mu.Lock()
	f.login = loginVM{
		Sources: []loginSourceVM{
			{Key: sourceEclass, Rated: true, OK: true, RelTime: "刚刚"},
			{Key: sourceZhs, Rated: true, OK: false, Why: "会话已失效", RelTime: "刚刚"},
		},
	}
	f.mu.Unlock()
	tt.Advance(1300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("已登录") || !tt.HasText("未登录") {
		t.Errorf("轮询后应显示结论:%v", tt.Texts())
	}
	if tt.HasText("检查中…") {
		t.Errorf("检查结束后不该还显示检查中")
	}
}

// 未登录的数据源就地给「登录」按钮,点了只开这一路。
func TestSettingsNativeViewSourceLogin(t *testing.T) {
	f := sampleFake()
	tt := newSettingsTester(t, f)

	// 页面里只有一个「登录」按钮(乐学已登录、智慧树未登录)
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.sourceCalls) == 1
	})
	f.mu.Lock()
	got := f.sourceCalls[0]
	f.mu.Unlock()
	if got != sourceZhs {
		t.Errorf("应只给未登录的智慧树开登录,得到 %q", got)
	}
}

func TestSettingsNativeViewBack(t *testing.T) {
	f := sampleFake()
	tt := newSettingsTester(t, f)
	if err := tt.Click("← 返回速查窗口"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.backCalls == 1
	})
}

// 登录状态卡里的「重新登录…」:打开登录向导窗口(由调用方编排)。
func TestSettingsNativeViewRelogin(t *testing.T) {
	f := sampleFake()
	tt := newSettingsTester(t, f)
	if err := tt.Click("重新登录…"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.reloginCalls == 1
	})
}

package main

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// fakeLoginBackend 记录调用、按测试设定返回状态;不碰磁盘、不起浏览器。
type fakeLoginBackend struct {
	mu sync.Mutex

	fromBanner bool
	sid        string
	hasCred    bool

	// saveCreds 的预设返回
	saveEnabled bool
	savePartial bool
	saveErr     error
	saveCalls   []string // "sid|pwd"

	startCalls int
	status     loginRunVM

	settingsCalls  int
	dashboardCalls int
}

func (f *fakeLoginBackend) backend() *loginBackend {
	return &loginBackend{
		FromBanner: f.fromBanner,
		SchoolSid:  f.sid,
		HasCred:    f.hasCred,
		SaveCreds: func(sid, pwd string) (bool, bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.saveCalls = append(f.saveCalls, sid+"|"+pwd)
			return f.saveEnabled, f.savePartial, f.saveErr
		},
		Start: func() error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.startCalls++
			return nil
		},
		Status: func() loginRunVM {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.status
		},
		OpenSettings: func() {
			f.mu.Lock()
			f.settingsCalls++
			f.mu.Unlock()
		},
		OpenDashboard: func() {
			f.mu.Lock()
			f.dashboardCalls++
			f.mu.Unlock()
		},
	}
}

func (f *fakeLoginBackend) setStatus(vm loginRunVM) {
	f.mu.Lock()
	f.status = vm
	f.mu.Unlock()
}

func (f *fakeLoginBackend) counts() (saves, starts int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.saveCalls), f.startCalls
}

// fillField 点中输入框(Click 会在标签文字与输入框里挑"能接收点击的"那个)
// 再键入文本。
func fillField(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("Click(%q): %v", label, err)
	}
	tt.Type(text)
	tt.Frame()
}

func newLoginTester(t *testing.T, f *fakeLoginBackend) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() { loginNativeView(f.backend()) }, 640, 1100)
	t.Cleanup(tt.Close)
	return tt
}

func TestLoginNativeViewRenders(t *testing.T) {
	f := &fakeLoginBackend{}
	tt := newLoginTester(t, f)

	for _, want := range []string{
		"延河课堂", "DDL", "设置",
		"登录乐学账号", "首次使用需要准备一次登录凭据。所有信息只保存在本机,不会上传。",
		"推荐:用学号密码自动登录", "以后全自动",
		"学号", "统一身份认证密码",
		"点击下方「开始登录」", "填了上面两项时先自动登录;需要验证码才弹窗口",
		"在窗口里完成北理工统一身份认证", "支持 i北理 APP 扫码 / 通行密钥 / 短信验证码",
		"可选:登录智慧树在线学堂(微信扫码 / 手机号)", "只为抓取智慧课程的作业测试 / 考试 / 话题讨论,跳过也不影响乐学",
		"不用做别的,等它自动完成", "登录成功后自动抓取课程与作业,通常不到一分钟",
		"开始登录",
		"会话与(可选的)登录凭据都只保存在本机;不填凭据时程序不接触你的密码。",
	} {
		if !tt.HasText(want) {
			t.Errorf("缺少文本 %q;屏幕上的文本:%v", want, tt.Texts())
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("存在未跟踪的响应式读取:%v", u)
	}
}

func TestLoginNativeViewBannerSubtitle(t *testing.T) {
	f := &fakeLoginBackend{fromBanner: true}
	tt := newLoginTester(t, f)
	if !tt.HasText("登录状态已失效,请重新登录一次。数据仍然都保存在本机,不会上传。") {
		t.Errorf("从横幅进来应显示失效副标题:%v", tt.Texts())
	}
}

func TestLoginNativeViewHasCredHint(t *testing.T) {
	f := &fakeLoginBackend{hasCred: true, sid: "1120231337"}
	tt := newLoginTester(t, f)
	if !tt.HasText("已保存学号和密码:直接点「开始登录」即可,会话过期时也会自动登录。要换密码就改上面的密码框。") {
		t.Errorf("已保存凭据时应换提示语:%v", tt.Texts())
	}
	// beta.15 起 tt.Texts() 也列出输入框内容:学号应预填
	if !tt.HasText("1120231337") {
		t.Errorf("已保存凭据时应预填学号:%v", tt.Texts())
	}
}

// 完整流程:不填凭据 -> 开始登录 -> 等待 -> 成功 -> 打开速查窗口。
func TestLoginNativeViewSuccessFlow(t *testing.T) {
	f := &fakeLoginBackend{}
	tt := newLoginTester(t, f)

	// 后端在开始后进入 running
	f.setStatus(loginRunVM{Running: true})
	if err := tt.Click("开始登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		saves, starts := f.counts()
		return saves == 1 && starts == 1
	})
	tt.Frame()
	if !tt.HasText("正在等待登录 —— 请在弹出的 Edge 窗口里完成统一身份认证(扫码或短信均可)。") {
		t.Errorf("应显示等待登录提示:%v", tt.Texts())
	}
	if !tt.HasText("等待登录完成…") {
		t.Errorf("按钮应变成「等待登录完成…」:%v", tt.Texts())
	}

	// 1.5s 后轮询到成功
	f.setStatus(loginRunVM{Done: true, Courses: 16, Items: 59})
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("✓ 登录成功!已抓取到 16 门课程、59 项任务。") {
		t.Errorf("应显示登录成功:%v", tt.Texts())
	}
	if !tt.HasText("打开速查窗口 →") {
		t.Errorf("按钮应变成「打开速查窗口 →」:%v", tt.Texts())
	}

	// 点「打开速查窗口 →」:回调 OpenDashboard
	if err := tt.Click("打开速查窗口 →"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.dashboardCalls == 1
	})
}

// 填了学号密码 -> SaveCreds 收到它们,并在等待期显示"自动登录"文案。
func TestLoginNativeViewCredsFlow(t *testing.T) {
	f := &fakeLoginBackend{saveEnabled: true}
	tt := newLoginTester(t, f)

	fillField(t, tt, "学号", "1120231337")
	fillField(t, tt, "统一身份认证密码", "s3cret")
	if strings.Contains(strings.Join(tt.Texts(), " "), "s3cret") {
		t.Error("密码不应以明文出现在界面文本里")
	}
	if !tt.HasText("••••••") {
		t.Errorf("密码框应显示掩码;texts=%v", tt.Texts())
	}
	f.setStatus(loginRunVM{Running: true})
	if err := tt.Click("开始登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { _, starts := f.counts(); return starts == 1 })
	tt.Frame()
	// 凭据保存成功后密码框清空(掩码消失)
	waitFor(t, tt, func() bool { return !tt.HasText("••••••") })

	f.mu.Lock()
	got := f.saveCalls[0]
	f.mu.Unlock()
	if got != "1120231337|s3cret" {
		t.Errorf("SaveCreds 应收到学号与密码,得到 %q", got)
	}
	if !tt.HasText("正在用保存的账号自动登录 —— 需要验证码时会弹窗口叫你。") {
		t.Errorf("应显示自动登录文案:%v", tt.Texts())
	}
}

// 只填一项:保存成功但没启用自动登录 -> 提示 + 等待期按"网页登录"文案走。
func TestLoginNativeViewPartialCreds(t *testing.T) {
	f := &fakeLoginBackend{saveEnabled: false, savePartial: true}
	tt := newLoginTester(t, f)

	fillField(t, tt, "学号", "1120231337")
	f.setStatus(loginRunVM{Running: true})
	if err := tt.Click("开始登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { _, starts := f.counts(); return starts == 1 })
	tt.Frame()
	if !tt.HasText("只填了一项,这次按网页登录走;两项都填才会启用自动登录。") {
		t.Errorf("应提示只填了一项:%v", tt.Texts())
	}
	if !tt.HasText("正在等待登录 —— 请在弹出的 Edge 窗口里完成统一身份认证(扫码或短信均可)。") {
		t.Errorf("未启用自动登录时应按网页登录文案:%v", tt.Texts())
	}
}

// 保存凭据失败:显示错误、按钮变「重试」、不启动登录。
func TestLoginNativeViewSaveCredsError(t *testing.T) {
	f := &fakeLoginBackend{saveErr: errTestSettings("磁盘只读")}
	tt := newLoginTester(t, f)

	if err := tt.Click("开始登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return tt.HasText("✗ 保存登录凭据失败:磁盘只读") })
	if !tt.HasText("可以先不填凭据,直接点「开始登录」用网页登录。") {
		t.Errorf("应给回退提示:%v", tt.Texts())
	}
	if _, starts := f.counts(); starts != 0 {
		t.Errorf("保存失败不应启动登录,得到 %d 次", starts)
	}
	if !tt.HasText("重试") {
		t.Errorf("按钮应变成「重试」:%v", tt.Texts())
	}
}

// 登录失败:给出原因与常见排查提示,按钮变「重试」,再点能重来。
func TestLoginNativeViewLoginFailure(t *testing.T) {
	f := &fakeLoginBackend{}
	tt := newLoginTester(t, f)

	f.setStatus(loginRunVM{Running: true})
	if err := tt.Click("开始登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { _, starts := f.counts(); return starts == 1 })
	tt.Frame()

	f.setStatus(loginRunVM{Running: false, Done: false, Error: "验证码错误"})
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("✗ 没有完成登录:验证码错误") {
		t.Errorf("应显示失败原因:%v", tt.Texts())
	}
	if !tt.HasText("常见原因:验证码输错、网络中断、浏览器窗口被关闭。") {
		t.Errorf("应给常见原因提示:%v", tt.Texts())
	}
	if !tt.HasText("重试") {
		t.Errorf("按钮应变成「重试」:%v", tt.Texts())
	}

	// 再点重试:再次调用 Start
	f.setStatus(loginRunVM{Running: true})
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { _, starts := f.counts(); return starts == 2 })
}

func TestLoginNativeViewSettingsEntry(t *testing.T) {
	f := &fakeLoginBackend{}
	tt := newLoginTester(t, f)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.settingsCalls == 1
	})
}

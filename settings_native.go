package main

// 设置窗口的原生 UI 版(mygo/ui)。P1 试点:先让设置窗口脱离网页,
// 速查页与登录向导仍是 WebView 页面。
//
// 为什么先拿设置窗口开刀:它全是标准控件(开关/单选/时间/输入框/按钮/状态列表),
// 且逻辑都在 Go 里(settings.go / loginstate.go / autologin.go),换成原生视图
// 只需要把 HTTP handler 里的那点编排搬到这里,不碰抓取与数据。
//
// 兜底:`--web-settings` 或环境变量 YANHEK_WEB_SETTINGS=1 退回原来的网页版
// 设置窗口(见 shell.go 的 openSettingsWindow),试点期保留。

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// settingsForm 是设置窗口提交的表单(明文密码只活在这一次调用里)。
type settingsForm struct {
	AutoCheck     bool
	CheckTime     string // HH:MM
	CloseBehavior string
	AutoLogin     bool
	SchoolSid     string
	Password      string
}

// settingsSourceMeta 登录状态列表的静态说明(与网页版 SOURCES 一致)。
type settingsSourceMeta struct {
	Key  string
	Name string
	Tag  string
	Desc string
}

var settingsSources = []settingsSourceMeta{
	{sourceEclass, "乐学", "必需", "作业 · 测验 · 考试 · 课程表"},
	{sourceZhs, "智慧树", "可选", "共享课 · 智慧课程"},
}

// loginSourceVM 一路数据源在设置页上的展示态。
type loginSourceVM struct {
	Key     string
	Rated   bool   // 有最近一次结论
	OK      bool   // 已登录
	Why     string // 未登录/异常说明
	RelTime string // 「3 分钟前」这种相对时间
}

// loginVM 登录状态区块的完整视图(整体替换,局部读信号)。
type loginVM struct {
	Sources     []loginSourceVM
	Checking    bool
	SourceLogin bool
	SourceKey   string
	Message     string
}

// settingsBackend 把"设置窗口要读写的世界"收成一组函数:生产实现绑定到
// currentSettings / saveSettings / runAutoLoginTest / loginstate,
// 测试实现不碰磁盘、不起浏览器,这样视图能在 ui.NewTester 里无窗口验证。
type settingsBackend struct {
	Load             func() SettingsView
	Save             func(form settingsForm) (SettingsView, error)
	TestAutoLogin    func(form settingsForm) (msg string, saved bool)
	LoginState       func() loginVM
	StartCheck       func() (loginVM, error)
	StartSourceLogin func(key string) (loginVM, error)
	OnBack           func()
	OnRelogin        func() // 「重新登录…」:打开登录向导窗口
}

// settingsBrowserEnabled 设置窗口是否还是网页版(试点期兜底)。
func settingsBrowserEnabled() bool {
	if webSettingsFlag {
		return true
	}
	v := os.Getenv("YANHEK_WEB_SETTINGS")
	return v == "1" || strings.EqualFold(v, "true")
}

// ---------------- 生产实现 ----------------

func realSaveSettingsForm(form settingsForm) (SettingsView, error) {
	old := currentSettings()
	in := Settings{
		AutoCheck:     form.AutoCheck,
		CheckTime:     form.CheckTime,
		CloseBehavior: form.CloseBehavior,
		AutoLogin:     form.AutoLogin,
		SchoolSid:     form.SchoolSid,
	}
	next, err := applyCredentials(old, in, form.Password, false)
	if err != nil {
		return old.view(), err
	}
	// 重填了密码/学号:清掉自动登录的失败退避,让新凭据立刻有一次机会
	if strings.TrimSpace(form.Password) != "" || strings.TrimSpace(next.SchoolSid) != strings.TrimSpace(old.SchoolSid) {
		noteAutoLoginSuccess()
	}
	if err := saveSettings(next); err != nil {
		return old.view(), err
	}
	logger.Printf("[设置] 已更新:自动检测=%v 时间=%s 关闭行为=%s 自动登录=%v",
		next.AutoCheck, next.CheckTime, next.CloseBehavior, next.AutoLogin)
	return next.view(), nil
}

func realTestAutoLogin(form settingsForm) (string, bool) {
	// 「立即测试」读的是已保存的设置:先把表单存一遍;开关没开时顺手打开(点它的
	// 意图就是"测一下能不能自动登录",不让按钮变成哑的)
	form.AutoLogin = true
	if _, err := realSaveSettingsForm(form); err != nil {
		return "✗ " + err.Error() + "(测试用的是已保存的设置,请先解决上面的问题)", false
	}
	st, err := runAutoLoginTest()
	if err != nil {
		msg := st.message()
		if msg == "" || st == autoLoginOff {
			msg = err.Error()
		}
		return "✗ " + msg, true
	}
	if st == autoLoginOK {
		return "✓ " + st.message(), true
	}
	extra := ""
	if d := autoLoginErrorText(); d != "" {
		extra = "(学校返回:" + d + ")"
	}
	return "✗ " + st.message() + extra, true
}

// freshLoginMessage 提示只活 3 分钟(进行中除外):隔天打开不该还挂着旧话。
func freshLoginMessage(msg, msgAt string, checking, sourceLogin bool) string {
	if msg == "" {
		return ""
	}
	if checking || sourceLogin {
		return msg
	}
	t, err := time.Parse(time.RFC3339, msgAt)
	if err != nil {
		return ""
	}
	if time.Since(t) < 3*time.Minute {
		return msg
	}
	return ""
}

// loginVMFromSnapshot 把 loginStatusSnapshot() 的 map 转成强类型视图。
func loginVMFromSnapshot() loginVM {
	raw := loginStatusSnapshot()
	vm := loginVM{}
	if v, ok := raw["checking"].(bool); ok {
		vm.Checking = v
	}
	if v, ok := raw["source_login"].(bool); ok {
		vm.SourceLogin = v
	}
	if v, ok := raw["source_login_key"].(string); ok {
		vm.SourceKey = v
	}
	msg, _ := raw["message"].(string)
	msgAt, _ := raw["message_at"].(string)
	vm.Message = freshLoginMessage(msg, msgAt, vm.Checking, vm.SourceLogin)
	var recorded map[string]sourceState
	if m, ok := raw["sources"].(map[string]sourceState); ok {
		recorded = m
	}
	for _, meta := range settingsSources {
		st := loginSourceVM{Key: meta.Key}
		if s, ok := recorded[meta.Key]; ok {
			st.Rated = true
			st.OK = s.OK
			st.Why = s.Why
			st.RelTime = relTimeText(s.CheckedAt, time.Now())
		}
		vm.Sources = append(vm.Sources, st)
	}
	return vm
}

// relTimeText 与网页版 relTime 同口径:刚刚 / N 分钟前 / N 小时前 / N 天前。
func relTimeText(rfc string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return ""
	}
	mins := int(now.Sub(t).Minutes() + 0.5)
	if mins < 1 {
		return "刚刚"
	}
	if mins < 60 {
		return fmt.Sprintf("%d 分钟前", mins)
	}
	hours := (mins + 30) / 60
	if hours < 24 {
		return fmt.Sprintf("%d 小时前", hours)
	}
	return fmt.Sprintf("%d 天前", (hours+12)/24)
}

func realSettingsBackend() *settingsBackend {
	return &settingsBackend{
		Load:          func() SettingsView { return currentSettings().view() },
		Save:          realSaveSettingsForm,
		TestAutoLogin: realTestAutoLogin,
		LoginState:    loginVMFromSnapshot,
		StartCheck: func() (loginVM, error) {
			ok := startLoginCheck()
			vm := loginVMFromSnapshot()
			if !ok {
				msg := vm.Message
				if msg == "" {
					msg = "正在检查,请稍候"
				}
				return vm, errors.New(msg)
			}
			return vm, nil
		},
		StartSourceLogin: func(key string) (loginVM, error) {
			started, why := startSourceLogin(key)
			vm := loginVMFromSnapshot()
			if !started {
				if why == "" {
					why = "登录启动失败,请稍后重试"
				}
				return vm, errors.New(why)
			}
			return vm, nil
		},
		OnRelogin: func() { openLoginWindow(false) },
	}
}

// ---------------- 视图 ----------------

func parseCheckTime(v string) time.Time {
	// 用 2000-01-01 作占位日期:TimeInput 只看时分,保存时也只取时分
	if t, err := time.Parse("15:04", v); err == nil {
		return time.Date(2000, 1, 1, t.Hour(), t.Minute(), 0, 0, time.Local)
	}
	t, _ := time.Parse("15:04", defaultCheckTime)
	return time.Date(2000, 1, 1, t.Hour(), t.Minute(), 0, 0, time.Local)
}

func checkTimeString(t time.Time) string { return t.Format("15:04") }

func normalizeCloseBehavior(v string) string {
	if v == closeBehaviorExit {
		return closeBehaviorExit
	}
	return closeBehaviorTray
}

var (
	stNativeLabel = s.Of(s.FontSize(15), s.FontWeight(s.Semibold))
	stNativeHint  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.5))
	stNativeMuted = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	stNativeCard  = s.Of(s.Background(s.Palette.Surface), s.Radius(12), s.Padding(14), s.Gap(8),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border))
)

func savedMessage(v SettingsView) string {
	msg := "✓ 设置已保存"
	if v.AutoCheck {
		msg += ",每天 " + v.CheckTime + " 自动检测"
	} else {
		msg += ",自动检测已关闭"
	}
	if v.AutoLogin {
		msg += ",自动登录已开启"
	}
	return msg
}

// settingsNativeView 是设置窗口的内容:运行一次建元素,之后只按信号更新。
func settingsNativeView(be *settingsBackend) {
	ctx := ui.Current()
	sv := be.Load()

	autoCheck := ui.NewSignal(sv.AutoCheck)
	checkTime := ui.NewSignal(parseCheckTime(sv.CheckTime))
	closeBehavior := ui.NewSignal(normalizeCloseBehavior(sv.CloseBehavior))
	autoLogin := ui.NewSignal(sv.AutoLogin)
	sid := ui.NewSignal(sv.SchoolSid)
	pwd := ui.NewSignal("")
	hasPwd := ui.NewSignal(sv.HasPassword)
	saveMsg := ui.NewSignal("")
	saveBusy := ui.NewSignal(false)
	testMsg := ui.NewSignal("")
	testBusy := ui.NewSignal(false)
	// loginVM 含切片,不能直接当 comparable signal;用 NewSignalFunc + nil equal
	// 每次 Set 都通知。
	login := ui.NewSignalFunc(be.LoginState(), nil)

	form := func() settingsForm {
		return settingsForm{
			AutoCheck:     autoCheck.Get(),
			CheckTime:     checkTimeString(checkTime.Get()),
			CloseBehavior: closeBehavior.Get(),
			AutoLogin:     autoLogin.Get(),
			SchoolSid:     strings.TrimSpace(sid.Get()),
			Password:      pwd.Get(),
		}
	}

	// 轮询登录状态:检查(约 20 秒)与单源登录(可见窗口最长 10 分钟)共用,
	// 直到后端不再 busy 或超过 12 分钟。
	pollGen := 0
	pollDeadline := time.Time{}
	var poll func(gen int)
	poll = func(gen int) {
		if gen != pollGen {
			return
		}
		vm := be.LoginState()
		login.Set(vm)
		if !vm.Checking && !vm.SourceLogin {
			return
		}
		if ctx.Now().After(pollDeadline) {
			vm.Message = "等待超时:可以关掉弹出的 Edge 窗口后重试"
			login.Set(vm)
			return
		}
		ctx.After(1200*time.Millisecond, func() { poll(gen) })
	}
	startPoll := func() {
		pollGen++
		pollDeadline = ctx.Now().Add(12 * time.Minute)
		poll(pollGen)
	}

	// 后端返回了错误时把错误写进提示位(下一次轮询会刷新成后端状态)。
	withMessage := func(vm loginVM, msg string) loginVM {
		vm.Message = msg
		return vm
	}

	doCheckLogin := func() {
		vm, err := be.StartCheck()
		if err != nil {
			login.Set(withMessage(vm, err.Error()))
			return
		}
		login.Set(vm)
		startPoll()
	}

	doSourceLogin := func(key string) {
		vm, err := be.StartSourceLogin(key)
		if err != nil {
			login.Set(withMessage(vm, err.Error()))
			return
		}
		login.Set(vm)
		startPoll()
	}

	doSave := func() {
		if saveBusy.Get() {
			return
		}
		saveBusy.Set(true)
		saveMsg.Set("正在保存…")
		f := form()
		go func() {
			view, err := be.Save(f)
			ctx.Post(func() {
				saveBusy.Set(false)
				if err != nil {
					saveMsg.Set("✗ " + err.Error())
					return
				}
				pwd.Set("")
				hasPwd.Set(view.HasPassword)
				saveMsg.Set(savedMessage(view))
			})
		}()
	}

	doTestAutoLogin := func() {
		if testBusy.Get() {
			return
		}
		autoLogin.Set(true) // 点「立即测试」的意图就是测一下:开关没开就顺手打开
		testBusy.Set(true)
		testMsg.Set("正在保存设置并试登一次,最长约 30 秒…")
		f := form()
		go func() {
			msg, saved := be.TestAutoLogin(f)
			ctx.Post(func() {
				testBusy.Set(false)
				testMsg.Set(msg)
				if saved {
					pwd.Set("")
					hasPwd.Set(be.Load().HasPassword)
				}
			})
		}()
	}

	lookupSource := func(key string) loginSourceVM {
		vm := login.Get()
		for _, s := range vm.Sources {
			if s.Key == key {
				return s
			}
		}
		return loginSourceVM{Key: key}
	}

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
		s.Padding(20), s.Gap(12))).Children(func() {
		// 顶栏(固定)
		ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
			ui.Text("设置").Style(s.Of(s.FontSize(24), s.FontWeight(s.Bold), s.Grow(1)))
			ui.Button("← 返回速查窗口").Key("back").OnClick(func() {
				if be.OnBack != nil {
					go be.OnBack()
				}
			})
		})
		// 中段可滚动:窗口矮的时候卡片可以滚
		ui.ScrollView().Style(s.Of(s.Grow(1), s.Gap(12))).Children(func() {
			// ---- 登录状态 ----
			ui.Column().Style(stNativeCard).Children(func() {
				ui.Row().Style(s.Of(s.Align(s.Start), s.Gap(10))).Children(func() {
					ui.Column().Style(s.Of(s.Grow(1), s.Gap(4))).Children(func() {
						ui.Text("登录状态").Style(stNativeLabel)
						ui.Text("指程序自己保存的会话,与日常 Edge 无关;查出未登录时该行会给出「登录」按钮。").Style(stNativeHint)
					})
					ui.Show(func() bool { return login.Get().Checking }, func() {
						ui.Spinner().Style(s.Of(s.Width(18), s.Height(18)))
					})
					ui.Show(func() bool { return be.OnRelogin != nil }, func() {
						ui.Button("重新登录…").Key("relogin").OnClick(func() {
							if be.OnRelogin != nil {
								go be.OnRelogin()
							}
						})
					})
					ui.Button(func() string {
						if login.Get().Checking {
							return "检查中…"
						}
						return "检查登录状态"
					}).Disabled(func() bool {
						vm := login.Get()
						return vm.Checking || vm.SourceLogin
					}).Key("check-login").OnClick(doCheckLogin)
				})

				for _, meta := range settingsSources {
					m := meta
					busyMe := func() bool {
						vm := login.Get()
						return vm.SourceLogin && vm.SourceKey == m.Key
					}
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10), s.Padding(10, 12),
						s.Background(s.Palette.Background), s.Radius(8))).Children(func() {
						ui.Column().Style(s.Of(s.Grow(1), s.Gap(4))).Children(func() {
							ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
								ui.Text(m.Name).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
								ui.Text(m.Tag).Style(s.Of(s.FontSize(11), s.Padding(1, 6), s.Radius(5),
									s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted)))
							})
							ui.Text(func() string {
								v := lookupSource(m.Key)
								if !v.Rated {
									return "未检查过 · 点「检查登录状态」获取最新结论"
								}
								why := v.Why
								if why == "" {
									why = m.Desc
								}
								if v.RelTime != "" {
									why += " · " + v.RelTime + "检查"
								}
								return why
							}).Style(stNativeHint)
						})
						ui.Text(func() string {
							if busyMe() {
								return "等待登录…"
							}
							v := lookupSource(m.Key)
							if !v.Rated {
								return "未检查过"
							}
							if v.OK {
								return "已登录"
							}
							return "未登录"
						}).Style(s.Of(s.FontSize(13), s.TextColor(func() s.Color {
							if busyMe() {
								return s.Palette.Accent
							}
							v := lookupSource(m.Key)
							if !v.Rated {
								return s.Palette.TextMuted
							}
							if v.OK {
								return s.Palette.Success
							}
							return s.Palette.Danger
						})))
						ui.Show(func() bool {
							v := lookupSource(m.Key)
							return busyMe() || (v.Rated && !v.OK)
						}, func() {
							ui.Button(func() string {
								if busyMe() {
									return "登录中…"
								}
								return "登录"
							}).Disabled(func() bool {
								vm := login.Get()
								return vm.Checking || (vm.SourceLogin && !busyMe())
							}).Key("source-login-" + m.Key).OnClick(func() { doSourceLogin(m.Key) })
						})
					})
				}

				ui.Show(func() bool { return login.Get().Message != "" }, func() {
					ui.Text(func() string { return login.Get().Message }).Style(stNativeMuted)
				})
			})

			// ---- 自动检测 ----
			ui.Column().Style(stNativeCard).Children(func() {
				ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(12))).Children(func() {
					ui.Column().Style(s.Of(s.Grow(1), s.Gap(4))).Children(func() {
						ui.Text("自动检测").Style(stNativeLabel)
						ui.Text("每天自动抓取一次;发现临期或漏交任务时弹出 Windows 通知。").Style(stNativeHint)
					})
					ui.Switch(autoCheck, "").Label("自动检测开关").Key("switch-autocheck")
				})
				ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10), s.Opacity(func() float32 {
					if autoCheck.Get() {
						return 1
					}
					return 0.45
				}))).Children(func() {
					ui.Text("检测时间").Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium)))
					ui.TimeInput(checkTime).Label("检测时间").Key("time-check").Style(s.Of(s.Width(110))).
						Disabled(func() bool { return !autoCheck.Get() })
					ui.Text("由 Windows 计划任务执行,程序没打开也会按时检测。").Style(stNativeMuted)
				})
			})

			// ---- 自动登录 ----
			ui.Column().Style(stNativeCard).Children(func() {
				ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(12))).Children(func() {
					ui.Column().Style(s.Of(s.Grow(1), s.Gap(4))).Children(func() {
						ui.Text("自动登录(推荐)").Style(stNativeLabel)
						ui.Text("会话失效时用保存的学号密码自动完成统一身份认证,不用再弹窗等你点。" +
							"填了学号密码才生效;遇到图形验证码或二次验证会停下,把窗口交给你。").Style(stNativeHint)
					})
					ui.Switch(autoLogin, "").Label("自动登录开关").Key("switch-autologin")
				})

				ui.Column().Style(s.Of(s.Gap(8), s.Padding(12), s.Background(s.Palette.Background), s.Radius(8),
					s.Opacity(func() float32 {
						if autoLogin.Get() {
							return 1
						}
						return 0.55
					}))).Children(func() {
					ui.Column().Style(s.Of(s.Gap(4))).Children(func() {
						ui.Text("学号").Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
						ui.TextInput(sid).Keyboard(ui.KeyboardNumber).Autofill(ui.AutofillNone).
							Placeholder("例如 1120231337").Key("sid").
							Disabled(func() bool { return !autoLogin.Get() }).
							Label("学号").
							Style(s.Of(s.Width(s.Fill)))
					})
					ui.Column().Style(s.Of(s.Gap(4))).Children(func() {
						ui.Text("统一身份认证密码").Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
						ui.TextInput(pwd).Autofill(ui.AutofillNewPassword).Password(true).
							Placeholder("留空则沿用已保存的密码").
							Disabled(func() bool { return !autoLogin.Get() }).
							Label("统一身份认证密码").Key("pwd").
							Style(s.Of(s.Width(s.Fill)))
						ui.Text(func() string {
							if hasPwd.Get() {
								return "已保存密码(留空则沿用);要换密码直接填写。"
							}
							return "密码用 Windows DPAPI 加密后保存在本机 settings.json,不上传;换机器需要重填。"
						}).Style(stNativeHint)
					})
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
						ui.Button(func() string {
							if testBusy.Get() {
								return "测试中…"
							}
							return "立即测试"
						}).Disabled(testBusy).Key("test-autologin").OnClick(doTestAutoLogin)
						ui.Show(testBusy, func() { ui.Spinner() })
						ui.Text(func() string { return testMsg.Get() }).Style(stNativeHint).Style(s.Grow(1))
					})
				})
			})

			// ---- 关闭窗口时 ----
			ui.Column().Style(stNativeCard).Children(func() {
				ui.Text("关闭窗口时").Style(stNativeLabel)
				ui.RadioGroup(func() {
					ui.Radio(closeBehavior, closeBehaviorTray, "最小化到托盘").Key("radio-tray")
					ui.Radio(closeBehavior, closeBehaviorExit, "退出程序").Key("radio-exit")
				}).Style(s.Of(s.Direction(s.Horizontal), s.Gap(20))).Label("关闭窗口行为")
			})

			ui.Text("延河课堂 DDL v" + version).Style(stNativeMuted)
		})
		// 底栏(固定):保存按钮永远可见,不用滚到底
		ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(12))).Children(func() {
			ui.PrimaryButton(func() string {
				if saveBusy.Get() {
					return "正在保存…"
				}
				return "保存设置"
			}).Disabled(saveBusy).Key("save").OnClick(doSave)
			ui.Show(saveBusy, func() { ui.Spinner() })
			ui.Text(func() string { return saveMsg.Get() }).Style(stNativeHint).Style(s.Grow(1))
		})
	})
}

// openNativeSettingsWindow 打开原生 UI 的设置窗口(与网页版共用窗口状态键,
// 位置大小通用)。角色仍是 roleSettings:关窗口/去重/托盘行为都走既有路径。
func openNativeSettingsWindow() {
	be := realSettingsBackend()
	var win *mygo.Window
	be.OnBack = func() {
		openWindow()
		if win != nil {
			dismissWindow(win)
		}
	}
	width, height := defaultWindowSize(780, 780)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "设置 · " + appTitle,
		Width:           width,
		Height:          height,
		MinWidth:        640,
		MinHeight:       520,
		StateKey:        roleSettings.stateKey(),
		BackgroundColor: shellBgColor,
		Content:         ui.View(func() { settingsNativeView(be) }),
	})
	win = w
	watchWindow(w, roleSettings)
	adoptRole(w, roleSettings)
	if w.IsDestroyed() {
		return
	}
	fitOnScreen(w)
	logger.Printf(">> 已打开设置窗口(原生 UI)")
}

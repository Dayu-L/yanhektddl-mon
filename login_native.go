package main

// 登录向导的原生 UI 版(P2)。网页版 web/login.html 留作兜底
// (`--web-login` 或 YANHEK_WEB_LOGIN=1)。
//
// 流程与网页版一致:
//  1. 点「开始登录」:先存学号密码(两项都填才启用自动登录,存不下就退回网页登录);
//  2. 启动登录流程(startLogin,立即 running=true),轮询 loginSnapshot();
//  3. 成功后显示「✓ 登录成功!已抓取到 N 门课程、M 项任务」并把按钮换成「打开速查窗口 →」;
//     失败给出原因与常见排查提示,按钮变「重试」。

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// loginRunVM 是登录流程的一帧状态(loginSnapshot 的强类型版)。
type loginRunVM struct {
	Running bool
	Done    bool
	Error   string
	Courses int
	Items   int
}

// loginBackend 把登录向导要访问的世界收成函数(同 settingsBackend 的思路):
// 生产绑定到真实登录流程,测试用 fake,不碰磁盘、不开浏览器。
type loginBackend struct {
	FromBanner    bool   // 从速查页"登录失效"横幅进来:副标题换一句
	SchoolSid     string // 已保存的学号(预填)
	HasCred       bool   // 已保存学号+密码(提示语不同;空两项=沿用)
	SaveCreds     func(sid, pwd string) (enabled, partial bool, err error)
	Start         func() error
	Status        func() loginRunVM
	OpenSettings  func()
	OpenDashboard func()
}

// loginBrowserEnabled 登录向导是否用网页版(试点期兜底)。
func loginBrowserEnabled() bool {
	if webLoginFlag {
		return true
	}
	v := os.Getenv("YANHEK_WEB_LOGIN")
	return v == "1" || strings.EqualFold(v, "true")
}

// ---------------- 生产实现 ----------------

// realSaveLoginCreds 对应网页版 saveCreds + 登录后处理的一半:先存凭据再启动。
// CSV 规则:
//   - 两项都填:存学号+密码并启用自动登录(enabled=true);
//   - 两项都空:沿用已保存的凭据(有就 enabled=true,没有就按网页登录走);
//   - 只填一项:已保存过且填的学号没变(例如预填学号、密码留空)→ 沿用;
//     只填密码且有已保存学号 → 用已保存学号补全;其余算"只填一项",不启用自动登录。
func realSaveLoginCreds(sid, pwd string) (enabled, partial bool, err error) {
	sid = strings.TrimSpace(sid)
	cur := currentSettings()
	hasExisting := cur.AutoLogin && cur.PasswordEnc != "" && strings.TrimSpace(cur.SchoolSid) != ""
	if pwd != "" && sid == "" && hasExisting {
		sid = strings.TrimSpace(cur.SchoolSid)
	}
	if sid == "" && pwd == "" {
		return hasExisting, false, nil
	}
	if sid != "" && pwd == "" && hasExisting && sid == strings.TrimSpace(cur.SchoolSid) {
		return true, false, nil
	}
	if sid == "" || pwd == "" {
		return false, true, nil
	}
	in := Settings{
		AutoCheck:     cur.AutoCheck,
		CheckTime:     cur.CheckTime,
		CloseBehavior: cur.CloseBehavior,
		AutoLogin:     true,
		SchoolSid:     sid,
	}
	next, err := applyCredentials(cur, in, pwd, false)
	if err != nil {
		return false, false, err
	}
	noteAutoLoginSuccess() // 新凭据:清掉自动登录的失败退避
	if err := saveSettings(next); err != nil {
		return false, false, err
	}
	logger.Printf("[登录] 已保存学号与密码,自动登录已启用")
	return true, false, nil
}

func loginRunVMFromSnapshot() loginRunVM {
	raw := loginSnapshot()
	vm := loginRunVM{}
	if v, ok := raw["running"].(bool); ok {
		vm.Running = v
	}
	if v, ok := raw["done"].(bool); ok {
		vm.Done = v
	}
	if v, ok := raw["error"].(string); ok {
		vm.Error = v
	}
	if v, ok := raw["courses"].(int); ok {
		vm.Courses = v
	}
	if v, ok := raw["items"].(int); ok {
		vm.Items = v
	}
	return vm
}

func realLoginBackend(fromBanner bool) *loginBackend {
	cur := currentSettings()
	sid := strings.TrimSpace(cur.SchoolSid)
	hasCred := cur.AutoLogin && cur.PasswordEnc != "" && sid != ""
	return &loginBackend{
		FromBanner: fromBanner,
		SchoolSid:  sid,
		HasCred:    hasCred,
		SaveCreds:  realSaveLoginCreds,
		Start: func() error {
			if loginBusy() {
				return nil
			}
			startLogin()
			return nil
		},
		Status:       loginRunVMFromSnapshot,
		OpenSettings: openSettingsWindow,
		OpenDashboard: func() {
			openWindow()
			// 速查窗口若已开着:重新加载一次,让新抓到的数据立刻出现
			// (网页版走 Page().Reload(),原生版走 nativeDashReload)
			if w := windowFor(roleDashboard); w != nil {
				if p := w.Page(); p != nil {
					p.Reload()
				} else if nativeDashReload != nil {
					nativeDashReload()
				}
			}
		},
	}
}

// ---------------- 视图 ----------------

const (
	loginSubDefault = "首次使用需要准备一次登录凭据。所有信息只保存在本机,不会上传。"
	loginSubBanner  = "登录状态已失效,请重新登录一次。数据仍然都保存在本机,不会上传。"
	credsHintNew    = "填了这两项,以后会话过期时程序会自己登录,不用再扫码。密码用 Windows DPAPI 加密后保存在本机,不上传。不填也行 —— 下面按网页登录/扫码走,同样能用。"
	credsHintSaved  = "已保存学号和密码:直接点「开始登录」即可,会话过期时也会自动登录。要换密码就改上面的密码框。"
)

func orDefault(v, d string) string {
	if strings.TrimSpace(v) == "" {
		return d
	}
	return v
}

// loginField 一个带标题的输入框(学号/密码并排各占一半)。
func loginField(label string, build func()) {
	ui.Column().Style(s.Of(s.Gap(4), s.Grow(1))).Children(func() {
		ui.Text(label).Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
		build()
	})
}

func stepLine(no, title, desc string) {
	ui.Row().Style(s.Of(s.Align(s.Start), s.Gap(12))).Children(func() {
		ui.Column().Style(s.Of(s.Width(26), s.Height(26), s.Radius(999), s.Align(s.Center),
			s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
			ui.Text(no).Style(s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
		})
		ui.Column().Style(s.Of(s.Grow(1), s.Gap(2))).Children(func() {
			ui.Text(title).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
			ui.Text(desc).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.5)))
		})
	})
}

// loginNativeView 是登录向导窗口的内容。
func loginNativeView(be *loginBackend) {
	ctx := ui.Current()

	sid := ui.NewSignal(be.SchoolSid)
	pwd := ui.NewSignal("")
	hint0 := credsHintNew
	if be.HasCred {
		hint0 = credsHintSaved
	}
	credHint := ui.NewSignal(hint0)
	autoOn := ui.NewSignal(be.HasCred)
	busy := ui.NewSignal(false) // 按钮禁用 + 转圈
	btnText := ui.NewSignal("开始登录")
	statusMain := ui.NewSignal("")
	statusSub := ui.NewSignal("")
	statusKind := ui.NewSignal("info") // info / ok / err
	done := ui.NewSignal(false)        // 登录成功:按钮换成「打开速查窗口 →」

	setStatus := func(kind, main, sub string) {
		statusKind.Set(kind)
		statusMain.Set(main)
		statusSub.Set(sub)
	}

	pollGen := 0
	pollStarted := map[int]bool{} // 每个轮询代号是否已见过一帧"还没开始"
	var poll func(gen int)
	poll = func(gen int) {
		if gen != pollGen {
			return
		}
		st := be.Status()
		if st.Running {
			if autoOn.Get() {
				setStatus("info", "正在用保存的账号自动登录 —— 需要验证码时会弹窗口叫你。", "")
			} else {
				setStatus("info", "正在等待登录 —— 请在弹出的 Edge 窗口里完成统一身份认证(扫码或短信均可)。", "")
			}
			btnText.Set("等待登录完成…")
			ctx.After(1500*time.Millisecond, func() { poll(gen) })
			return
		}
		if st.Done {
			busy.Set(false)
			done.Set(true)
			setStatus("ok", fmt.Sprintf("✓ 登录成功!已抓取到 %d 门课程、%d 项任务。", st.Courses, st.Items),
				"点「打开速查窗口 →」查看;数据已保存在本机。")
			btnText.Set("打开速查窗口 →")
			return
		}
		// 既没在跑也没成功:登录失败(或启动瞬间还没真正开始——给 400ms 再判)
		if st.Error == "" && !pollStarted[gen] {
			pollStarted[gen] = true
			ctx.After(400*time.Millisecond, func() { poll(gen) })
			return
		}
		busy.Set(false)
		setStatus("err", "✗ 没有完成登录:"+orDefault(st.Error, "未知原因"),
			"常见原因:验证码输错、网络中断、浏览器窗口被关闭。可以再试一次;若多次失败,请右键托盘「退出」后重开程序,仍不行把 server.log 发给开发者。")
		btnText.Set("重试")
	}

	start := func() {
		if busy.Get() {
			return
		}
		busy.Set(true)
		done.Set(false)
		btnText.Set("正在打开浏览器…")
		setStatus("info", "正在启动登录窗口,请稍候…", "")
		sidV, pwdV := strings.TrimSpace(sid.Get()), pwd.Get()
		go func() {
			enabled, partial, err := be.SaveCreds(sidV, pwdV)
			ctx.Post(func() {
				if err != nil {
					busy.Set(false)
					btnText.Set("重试")
					setStatus("err", "✗ 保存登录凭据失败:"+err.Error(),
						"可以先不填凭据,直接点「开始登录」用网页登录。")
					return
				}
				autoOn.Set(enabled)
				if enabled {
					credHint.Set(credsHintSaved)
				} else if partial {
					credHint.Set("只填了一项,这次按网页登录走;两项都填才会启用自动登录。")
				}
				pwd.Set("")
				if err := be.Start(); err != nil {
					busy.Set(false)
					btnText.Set("重试")
					setStatus("err", "✗ 无法启动登录流程:"+err.Error(), "请重试;仍失败请查看 server.log。")
					return
				}
				pollGen++
				poll(pollGen)
			})
		}()
	}

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
		s.Padding(24))).Children(func() {
		ui.ScrollView().Style(s.Of(s.Grow(1))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.Align(s.Center))).Children(func() {
				ui.Column().Style(s.Of(s.Width(s.Fill), s.MaxWidth(580), s.Background(s.Palette.Surface),
					s.Radius(12), s.Padding(28), s.Gap(14), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
					// 品牌行 + 设置
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
						ui.Text("延河课堂 ").Style(s.Of(s.FontSize(17), s.FontWeight(s.Bold)))
						ui.Text("DDL").Style(s.Of(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent)))
						ui.Row().Style(s.Of(s.Grow(1)))
						ui.Button("").Label("设置").Key("settings").Children(func() {
							ui.Icon(iconGear).Style(s.Of(s.Width(14), s.Height(14)))
							ui.Text("设置").Style(s.NoWrap(true))
						}).OnClick(func() {
							if be.OpenSettings != nil {
								go be.OpenSettings()
							}
						})
					})

					ui.Text("登录乐学账号").Style(s.Of(s.FontSize(24), s.FontWeight(s.Bold)))
					ui.Text(func() string {
						if be.FromBanner {
							return loginSubBanner
						}
						return loginSubDefault
					}).Style(s.Of(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.6)))

					// 学号密码(推荐)
					ui.Column().Style(s.Of(s.Gap(10), s.Padding(14, 16), s.Background(s.Palette.Background),
						s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
						ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(8))).Children(func() {
							ui.Text("推荐:用学号密码自动登录").Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
							ui.Text("以后全自动").Style(s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.Padding(1, 7),
								s.Radius(999), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText)))
						})
						ui.Row().Style(s.Of(s.Align(s.Start), s.Gap(10))).Children(func() {
							loginField("学号", func() {
								ui.TextInput(sid).Keyboard(ui.KeyboardNumber).Autofill(ui.AutofillNone).
									Placeholder("例如 1120231337").Label("学号").Key("sid").Style(s.Of(s.Width(s.Fill)))
							})
							loginField("统一身份认证密码", func() {
								ui.TextInput(pwd).Autofill(ui.AutofillNewPassword).Password(true).
									Placeholder("统一身份认证密码").Label("统一身份认证密码").Key("pwd").Style(s.Of(s.Width(s.Fill)))
							})
						})
						ui.Text(func() string { return credHint.Get() }).Style(s.Of(s.FontSize(12),
							s.TextColor(s.Palette.TextMuted), s.LineHeight(1.6)))
					})

					// 步骤
					ui.Column().Style(s.Of(s.Gap(10))).Children(func() {
						stepLine("1", "点击下方「开始登录」", "填了上面两项时先自动登录;需要验证码才弹窗口")
						stepLine("2", "在窗口里完成北理工统一身份认证", "支持 i北理 APP 扫码 / 通行密钥 / 短信验证码")
						stepLine("3", "可选:登录智慧树在线学堂(微信扫码 / 手机号)", "只为抓取智慧课程的作业测试 / 考试 / 话题讨论,跳过也不影响乐学")
						stepLine("4", "不用做别的,等它自动完成", "登录成功后自动抓取课程与作业,通常不到一分钟")
					})

					// 主按钮
					ui.PrimaryButton(func() string { return btnText.Get() }).Key("start").
						Disabled(busy).OnClick(func() {
						if done.Get() {
							if be.OpenDashboard != nil {
								go be.OpenDashboard()
							}
							return
						}
						start()
					}).Style(s.Of(s.Width(s.Fill), s.Height(44)))

					// 状态区
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(10))).Children(func() {
						ui.Show(busy, func() { ui.Spinner() })
						ui.Column().Style(s.Of(s.Grow(1), s.Gap(3))).Children(func() {
							ui.Text(func() string { return statusMain.Get() }).Style(s.Of(s.FontSize(14),
								s.LineHeight(1.5), s.TextColor(func() s.Color {
									switch statusKind.Get() {
									case "ok":
										return s.Palette.Success
									case "err":
										return s.Palette.Danger
									}
									return s.Palette.Text
								})))
							ui.Show(func() bool { return statusSub.Get() != "" }, func() {
								ui.Text(func() string { return statusSub.Get() }).Style(s.Of(s.FontSize(12),
									s.TextColor(s.Palette.TextMuted), s.LineHeight(1.5)))
							})
						})
					})

					ui.Text("会话与(可选的)登录凭据都只保存在本机;不填凭据时程序不接触你的密码。").
						Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				})
			})
		})
	})
}

// ---------------- 窗口 ----------------

// openLoginWindow 打开登录向导窗口(fromBanner=从速查页的登录失效横幅进来)。
// 角色是 roleLogin:同角色窗口唯一、关闭行为与托盘一致。
func openLoginWindow(fromBanner bool) {
	if w := windowFor(roleLogin); w != nil {
		focusWindow(w)
		logger.Printf(">> 登录窗口已存在,已切换到前台")
		return
	}
	if loginBrowserEnabled() {
		url := "/login"
		if fromBanner {
			url = "/login?from=banner"
		}
		width, height := defaultWindowSize(640, 720)
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:           "登录 · " + appTitle,
			URL:             url,
			Width:           width,
			Height:          height,
			MinWidth:        520,
			MinHeight:       480,
			StateKey:        roleLogin.stateKey(),
			BackgroundColor: shellBgColor,
		})
		keepAppNavigation(w)
		watchWindow(w, roleLogin)
		adoptRole(w, roleLogin)
		if w.IsDestroyed() {
			return
		}
		fitOnScreen(w)
		logger.Printf(">> 已打开登录窗口(网页版)")
		return
	}
	be := realLoginBackend(fromBanner)
	width, height := defaultWindowSize(640, 780)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "登录 · " + appTitle,
		Width:           width,
		Height:          height,
		MinWidth:        520,
		MinHeight:       480,
		StateKey:        roleLogin.stateKey(),
		BackgroundColor: shellBgColor,
		Content:         ui.View(func() { loginNativeView(be) }),
	})
	watchWindow(w, roleLogin)
	adoptRole(w, roleLogin)
	if w.IsDestroyed() {
		return
	}
	fitOnScreen(w)
	logger.Printf(">> 已打开登录窗口(原生 UI)")
}

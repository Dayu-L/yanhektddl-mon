# 弃用 WebView 前端、改用 mygo 原生 UI 的可行性评估

> 结论先行:**可行,而且比预期划算**。已用真数据做了一版速查页 spike 实测:
> 版面观感接近、启动快一倍、内存降到零头、UI 可以无窗口跑测试(0.02s);
> 代价是 exe 约 +1.7 MiB、迭代从"改 HTML 刷新"变成"改 Go 重编译"、
> 以及一个真实缺口——作业要求原文是 HTML 片段。
> 建议按 **设置窗口 → 登录向导 → 速查页** 三步走,先做设置窗口试点(1.5~2 人日)。

## 1. 验证方式("边做边看")

在 `build/spike-native/`(独立 `go.mod`,未入库、不进主模块依赖)写了一个 spike:

- 用 `github.com/egoist/mygo/ui` + `style` 复刻速查页核心版面:顶栏 + 筛选 chip +
  大号倒计时主卡片 + 虚拟化任务列表 + 行内展开详情 + 行尾按钮,直接读真实的
  `ddl_data.json`(102 条任务);
- `go run . ../../../ddl_data.json` 看真窗口;`go test .` 用 `ui.NewTester`
  不开窗口跑视图断言;
- 代码规模:约 380 行 Go(含数据加载、筛选、倒计时、虚拟化列表、详情展开),
  这就是速查页大部分版面的真实成本。

## 2. 实测数据(同一台机:Win11 4K@250%)

| 指标 | 现役(WebView2 壳) | 原生 UI spike | 说明 |
|---|---|---|---|
| exe 体积(`-s -w -trimpath`) | 11.11 MiB | 12.85 MiB | spike 还带着 chromedp 空引用;净增量 ≈ **+1.7 MiB**,主要是字体排版数据表(`go-text/typesetting`) |
| 窗口出现耗时 | 637 ms | 286 ms | 轮询 `MainWindowTitle` 非空;原生内容首帧即完整,网页还要等页面/字体/首个 `fetch` |
| 空载内存 | 605 MiB 工作集 / 442 MiB 私有 | 77 MiB 工作集 / 102 MiB 私有 | WebView2 侧是主进程(38 MiB)+ 6 个自有的 `msedgewebview2` 子进程;工作集含共享 GPU 页,即便打折也是数量级差异 |
| UI 自动化测试 | 断言 HTML 字符串 / 人工点 | `ui.NewTester`:筛选→计数 4→3→展开→折叠,4 步断言 **0.02 s** | 断言的是"用户看到什么"(文本/点击/条件),不是字符串 |
| 运行时依赖 | WebView2 Runtime(Win10 可能缺) | **无** | 原生 UI 走 Direct3D 11,Win10/11 自带 |
| 中文/粗体/高分屏 | Chromium 渲染 | 系统字体回退 + GPU 渲染,截图里微软雅黑式粗体、250% 缩放清晰 | 无需自带字体或字形表 |
| 窗口函数 | `WindowOptions{Content: ui.View(view)}` | 混合窗口官方支持:同一程序可各有网页窗口与原生窗口 | 迁移可渐进 |

## 3. 能力映射:要做的每一块都有现成组件

| 现在的页面元素 | mygo 原生 UI 对应 |
|---|---|
| 卡片 / 布局 / 间距 / 圆角 / 描边 / 背景 | `ui.Row` / `ui.Column` + `s.Background/BorderWidth/BorderColor/Radius/Padding/Gap/Width/Height/Grow/Fill` |
| 来源单选、类型多选 chip | `ui.Toggle`(或 `ui.Button` + 选中态样式);多选 = `Signal[[]string]` |
| 按秒跳的倒计时 | `Signal[time.Time]` + `Context.After(1s)` 自递归;`ui.Text(func() string)` 绑定 |
| 大号数字/标题字重色阶 | `s.FontSize(46)` `s.FontWeight(s.Bold)` `s.TextColor(s.Palette.Accent)` |
| 100+ 行任务列表 | `ui.List`(虚拟化,只渲染可见行;`RowHeight()`/`EstimatedRowHeight()`) |
| 行内展开详情 | `ui.Show(cond, …)`(spike 已跑通;真机滚动几何待回归) |
| 打开外站 / 忽略 / 刷新 / 重试 | `Context.OpenURL` / 直接改 Go 状态 / `ui.Button` + `Context.AddToast` |
| 设置页表单 | `ui.Switch` `ui.Radio` `ui.Checkbox` `ui.TimeInput`(中文「下午3:04」)`ui.TextInput`(含密码模式、输入法)`ui.Button` `ui.Toast` |
| 登录状态列表 + 单源登录 | `ui.Column` + `ui.For` + `ui.Button` + `ui.Spinner` |
| 确认对话框 | `ui.Dialog` / `ui.AlertDialog` |
| 主题/深色 | `style.Palette` 跟随桌面自动深浅;可锁定品牌浅色(`Context.SetTheme`) |
| 无障碍 / 键盘 / 右键菜单 / 复制 | 内建(AccessKit 树、Edit 菜单、`Selectable()`、`ui.Shortcut`) |
| Markdown 渲染 | `ui/markdown`(CommonMark + GFM) |
| 需要保真渲染 HTML 时 | `ui.WebView`:原生窗口里嵌一块网页区域(官方支持的混合形态) |

## 4. 真实缺口与对策

1. **作业要求原文是 HTML(最大缺口)**
   实测 `ddl_data.json` 的 `desc` 是带内联样式/图片的 HTML 片段(页面原本用
   `innerHTML` 渲染)。三条路:
   - ① 去标签转纯文本(spike 已做):最简单,丢格式和图片;
   - ② HTML → Markdown,用 `ui/markdown` 渲染:保留段落/列表/加粗/链接,
     图片需定本地/网络加载策略。**推荐先走这条**;
   - ③ 详情区嵌 `ui.WebView` 只渲染这一块:保真,但仍要 WebView2 运行时,
     与"去掉 WebView2"的目标冲突;若接受混合形态可选。
2. **多选筛选**:spike 只做了单选;多选是 `Signal[[]string]` + `ui.Toggle`,成本低。
3. **可变行高列表**(展开详情)在真实滚动容器里要回归一轮;`ui.NewTester`
   不测滚动几何,需真机确认。
4. **观感对齐**:间距/灰阶/字重对照 `web/app.css` 的令牌调一遍,改动集中在一处
   `style` 常量;mygo 有 Inspector 可以看元素与样式。
5. **测试迁移**:`server_test.go` 里断言 HTML 字符串的几条换成 `ui.Tester`
   视图断言;HTTP 接口层的测试大部分随页面路由一起删掉(原生 UI 不需要
   `fetch`/协议/`renderPage` 注入,状态直接在 Go 里)。

## 5. 工作量估算

| 阶段 | 范围 | 估时 |
|---|---|---|
| P1 设置窗口试点 | settings 原生视图 + 表单/状态/按钮 + 直接调设置/登录逻辑 + Tester 测试;网页版保留可切换 | 1.5–2 人日 |
| P2 登录向导 | login 原生视图 + 等待/进度/错误态 | 1 人日 |
| P3 速查页 | dashboard 全功能(多选筛选、分组、倒计时、虚拟化列表、详情、忽略、未登录/空态)+ 去掉 `server.go` 的页面与协议层 | 3–4 人日 |
| P4 收尾 | 删 `web/`、`renderPage`、页面路由、`mygo` 协议注册;文档/CI/发布回归 | 1–2 人日 |

合计 **6.5–9 人日**;只做 P1 是 **2 人日**,不满意随时停或回退。

## 6. 风险

| 风险 | 缓解 |
|---|---|
| mygo `ui` 仍是 beta(与外壳同版本),API 可能破坏性变更 | 锁版本;升级单独提交;窗口层已有 `shell.go` 适配层先例 |
| 迭代节奏:改 Go 重编译(~2 s)vs 改 HTML 刷新 | 换来 Go 类型检查 + `ui.NewTester` 0.02 s 的可断言 UI 测试 |
| 详情 HTML 保真 | 见 §4.1:先 Markdown,必要时局部嵌 `ui.WebView` |
| 观感调整成本 | 令牌集中;Inspector 可看元素;spike 观感已经接近 |
| exe/安装包变大 | +1.7 MiB / 安装包约 +0.6 MiB,可接受 |
| 失去 CSS 的灵活性(响应式/动画) | 本项目是固定桌面布局,影响小 |

## 7. 建议路线("边做边看")

1. **现在就做 P1**:把设置窗口换成原生视图,发布时先与原网页版并存(可切换),
   收集观感与手感;
2. 观感 OK 再推 P2(登录向导)→ P3(速查页);
3. 混合窗口被官方支持,每个阶段都能独立发布,**不需要大爆炸重写**;
4. 目标形态:整程序不再依赖 WebView2 运行时(Win10 用户不再被卡),且 UI 有
   无窗口自动化测试;若详情保真必须,则只在详情那一块保留 `ui.WebView`。

## 8. P1 实施记录:设置窗口已换成原生 UI(0.10.x)

已落地(mygo v1.0.0-beta.14),速查页与登录向导仍是 WebView 页面。

**代码**
- `settings_native.go`:视图 `settingsNativeView` + 后端适配 `settingsBackend` +
  `openNativeSettingsWindow` + `--web-settings`/`YANHEK_WEB_SETTINGS=1` 兜底开关;
- `settings_native_test.go`:7 条 `ui.Tester` 无窗口测试(渲染 / 保存 / 保存失败 /
  立即测试 / 检查登录轮询 / 单源登录 / 返回);
- `automation_e2e.go`:只在 `-tags e2e` 构建时链接 `plugins/automation` 插件。

**结构**
- `settingsBackend` 把"要读写的世界"收成函数(`Load/Save/TestAutoLogin/LoginState/
  StartCheck/StartSourceLogin/OnBack`):生产绑定 `currentSettings/saveSettings/
  runAutoLoginTest/loginstate`,测试用 fake,不碰磁盘、不起浏览器;
- 布局:顶栏固定 + 中部 `ScrollView` + **底栏保存条固定**(窗口矮也不用滚到底找保存);
- 长任务(保存、立即测试)在 goroutine 里跑,`ctx.Post` 回主线程;登录检查/单源登录
  用 `ctx.After(1.2s)` 自递归轮询,12 分钟超时;
- 窗口角色仍是 `roleSettings`(`watchWindow` / `adoptRole` / 去重 / 托盘行为不变),
  与网页版共用 `StateKey("settings")` 的位置大小记忆;
- 导航:速查/登录页上的「设置」链接现一律 `openSettingsWindow()` 开独立设置窗口,
  不再把当前窗口换成设置页;网页版设置窗口自己在 `/login` 时点「设置」仍放行;
- 所有交互元素带稳定 `Key`(`save` / `back` / `switch-autocheck` / `radio-exit` …),
  给无障碍树、`mygo-automation` 与 e2e 用。

**实测**
- `go test -short -run TestSettingsNative`:7 条 0.25 s;`mygo vet .` 通过;
- 真窗口 e2e(`-tags e2e` + `mygo-automation`):`snapshot -i` 列出全部 `key=`；
  `press key=switch-autocheck` 开关并解锁时间输入;选「退出程序」→ 保存 →
  `settings.json` 落盘(`auto_check=true`、`close_behavior=exit`);`press key=back`
  打开速查窗口并关闭设置窗口;速查页点「设置」链接打开原生设置窗口且速查页不被换页;
- 网页兜底 `--web-settings` 仍能打开原来的设置页窗口;
- exe:`11.1 MiB → 16.5 MiB`(`-s -w -trimpath`,整包 ui 控件库进来了;spike 只用到
  少量控件时是 12.85 MiB,说明按用到的控件增量)。

**待办**
- 矮窗口下"关闭窗口时"卡片需滚动才能看到,滚动手感待真人确认;
- P2 登录向导、P3 速查页未做;`web/settings.html` 先保留(--web-settings 兜底)。

**给 P3(速查页)的坑:状态样式是按属性合并的**

`ui.Button` 自带 `s.Hover(s.Background(s.Palette.SurfaceHover))`,它**只覆盖背景**,
不会替你重选文字颜色。所以凡是自己改了底色的按钮(例如选中的筛选 chip:深底浅字),
必须把 hover/pressed 的背景与文字**成对**声明,否则悬停时变成"浅灰底 + 浅色字":

```go
selected := s.Of(
    s.Background(s.Palette.Text), s.TextColor(s.Palette.Background),
    s.Hover(s.Background(s.Palette.Text), s.TextColor(s.Palette.Background)),
    s.Pressed(s.Background(s.Palette.Text), s.TextColor(s.Palette.Background)),
)
ui.Button(label).Style(base, s.When(active, selected))
```

回归姿势:`mygo-automation pointer move "key=source-全部"` + `screenshot`,
或 `ui.Tester.Hover("全部")`。设置窗口里的按钮全是默认 `Button` / `PrimaryButton`
(它们的 hover 配色自带成对,不会出这个问题);spike 的筛选 chip 已按上面改好并截图确认
(选中 chip 悬停仍为深底浅字,未选中悬停为浅灰底黑字)。

## 9. P2 实施记录:登录向导已换成原生 UI

在 P1 之上把登录向导(原 web/login.html)也换成了原生视图;速查页仍是网页。

**代码**
- `login_native.go`:`loginBackend` + `loginNativeView` + `openLoginWindow(fromBanner)`;
  兜底 `--web-login` / `YANHEK_WEB_LOGIN=1` 退回网页版登录页;
- `login.go`:拆出 `startLogin()`(同步标记 running 后异步跑 `runLoginBody()`),
  轮询方不会把"启动瞬间"误判成失败;
- `login_native_test.go`:9 条 `ui.Tester` 测试(渲染 / 横幅副标题 / 已保存凭据提示 /
  成功流程 / 带凭据流程 / 只填一项 / 保存失败 / 登录失败重试 / 设置入口)。

**结构**
- 学号密码保存规则(`realSaveLoginCreds`):两项都填 = 存并启用自动登录;两项都空 =
  沿用已保存凭据;只填密码且有已保存学号 = 用已保存学号补全;预填学号+密码留空 =
  沿用;其余只填一项 = 提示后按网页登录走;
- 轮询 `loginSnapshot()`(1.5 s):running -> "正在等待登录…"/"正在用保存的账号自动登录…";
  done -> "✓ 登录成功!已抓取到 N 门课程、M 项任务。" + 按钮「打开速查窗口 →」
  (打开/前置速查窗口并 `Page().Reload()` 已有速查页,让新数据立刻出现);
  失败 -> 原因 + 常见排查提示 + 按钮「重试」;
- 窗口角色新增 `roleLogin`(角色表/去重/关闭行为/托盘与另两类一致);
  `openWindow()` 在没有快照时改为打开登录窗口;`runShell` 首次运行直接进登录窗口
  (不再先开速查页再被服务端 303 到 /login);
- 站内 `/login` 链接(速查页横幅「重新登录 →」等)一律开独立登录窗口、不把当前窗口
  换页;带 `from=banner` 时副标题改为"登录状态已失效…";
- 设置页登录状态卡新增「重新登录…」按钮 -> 打开登录窗口(补上 P1 时缺的入口)。

**实测**
- `go test -short -run "TestLoginNative|TestSettingsNative"` 全过;`mygo vet .` 通过;
- 真窗口 e2e(`-tags e2e` + `mygo-automation`):空目录首次运行直接是原生登录窗口
  (`snapshot -i` 列出 `key=settings / sid / pwd / start`,截图与网页版观感一致);
  点 `key=settings` 打开原生设置窗口;已有快照时速查页点「重新登录 →」打开原生登录窗口
  (速查页留在原地);`--web-login` 退回网页登录页(`url=mygo://localhost/login`);
- 全量 `go test -short .` 通过。

**待办**
- 真实登录流程(`runLogin` 开可见 Edge 等扫码/验证码)未在实机走完整一遍:
  编排由单测覆盖,底层沿用现成 `runLogin`,建议真人用一次真实账号确认;
- P3 速查页仍是网页(`web/dashboard.html` + `/api/*`);`web/login.html` 暂留作兜底。

## 10. P3 实施记录:速查页已换成原生 UI(三页全量原生)

在 P1/P2 之上把速查页(原 web/dashboard.html + /api/*)也换成了原生视图。
兜底:`--web-dashboard` / `YANHEK_WEB_DASHBOARD=1` 退回网页版速查页。

**代码**
- `dashboard_native.go`:dashRow/dashVM、`dashFilter/dashCountRows/dashPlatforms/dashKinds`
  等纯函数(与网页版筛选/计数口径一一对应)、`dashBackend`、`dashboardNativeView`、
  `openNativeDashboardWindow`;
- `htmlmd.go`:把"作业要求原文"的 HTML 转 Markdown(`<p>/<br>/<li>/<strong>/<a>` 保留,
  `<img>` 转文字链接、`<embed>/<iframe>` 转"在作业页查看"链接,其余标签只留文字),
  交给 `ui/markdown` 渲染(可选中/复制);
- `dashboard_native_test.go` + `htmlmd_test.go`:13 + 2 条 `ui.Tester`/单测。

**与网页版的对应关系**
- 顶部:标题 + 数据截至(刷新中显示"抓取中…")+ 设置 + 刷新数据(轮询 `refreshRunning`) ;
- 登录失效横幅(红色卡片)+「重新登录 →」开登录窗口;5 分钟对一次状态;
- 筛选胶囊:来源单选(再点取消)、类型多选、计数口径与网页版一致(来源看当前类型、
  类型看当前来源)、清除筛选、空态(条件 + 退路);
- 主卡片:最近一项大号倒计时(每秒 tick)/"另有 N 项…"/"全部任务已完成"/筛选空态;
- 分组:已过期未提交(红点)/3 天内截止/7 天内截止/更远期任务(默认 6 条 + 展开全部)/
  提交状态未知;右轨:已忽略(自动忽略不给恢复按钮)/已完成(默认 6 条 + 展开全部);
- 行:标题链接 + 平台标签 + 课程·类型(+ 无需提交)+ 日期/剩余时间 + 详情(展开 markdown,
  >800 字截断并提示)/打开 ↗/忽略(已忽略行是恢复);
- 页脚:数据源说明 + 当前自动巡检设置。
- 标题配色对齐网页版 `.r-title` / `.hero-title`:正文色(黑),弱化行(已完成/已忽略)
  用 muted + 字重 400;`ui.Link` 默认是强调色(蓝),要显式 `s.TextColor(Palette.Text)`
  并给 `s.Hover(s.TextColor(...))`(保留 Link 自带的 hover 下划线)。
- 图标:`icons_native.go` 把网页版的 `ICON_PATHS`(arrow/ext/chevD/chevU/chevrons/
  eyeOff/undo)、标题栏时钟标(`iconMark`)与登录页的齿轮(设置)搬成了 `ui.Icon`/
  `ui.Image`(`ui.MustParseSVG` 包初始化解析一次,24×24 描边 1.8、`currentColor`
  随文字色);行内动作由文字按钮改为图标按钮(透明底、hover 浅底、28px 命中区),
  无障碍名走 `.Label("任务说明" / "在新标签页打开任务" / "忽略此任务" / "取消忽略")`
  —— 图标对读屏不可见,必须给 Label;自动化 Key 不变。
- 行距:每行上下 padding 6 → 11(对齐网页版 `.row`),并加 `s.BorderWidth(0,0,1,0)`
  细分隔线(--rule #f0f0f0);Golden 基准已随之重生成。
- 像素回归:`TestDashNativeGolden`(`testdata/dashboard.png`,固定样例数据 + 固定虚拟时钟,
  1000×820,~90 KB);`MYGO_UPDATE_GOLDEN=1 go test -run TestDashNativeGolden .` 更新基准,
  失败时写 `dashboard.got.png`。实测把标题改回强调色 → 2578/820000 像素不同即失败。
  基准依赖平台字体,换机器/改字体后需重新生成;同机连跑两次一致。

**有意为之的差异**
- 网页版整行可点;原生版行本身不可点(标题即链接 + 「打开 ↗」按钮),避免按钮嵌在
  可点行里的冒泡问题;
- 分组头把"标题 + N 项"合成一段文字;
- 作业要求里的 `<img>` 不联网加载(转成链接,点开看原图)。

**e2e 踩到并修掉的两个原生 UI 布局坑(都写进 AGENTS 了)**
1. `s.NoWrap` 只"不折行",**不截断**;单行省略要用 `s.SingleLine(true)`
   (可把文本挤压到没,省略号由它/MaxLines 触发;`s.Ellipsis` 只是换省略号字符);
2. `Grow(1)` 的列要加 `s.MinWidth(0)` 才肯收缩,否则长标题按 min-content 撑宽
   —— 右轨(已忽略/已完成)被整列挤出窗口(测试里体现为"恢复按钮点不到")。

**实测**
- `go test -short`:新增 15 条(渲染/筛选多选/来源单选与空态/详情展开折叠/忽略与恢复/
  展开全部/刷新轮询/横幅与设置/打开 URL/空数据/筛选纯函数/格式化/hero 计数/HTML→MD);
- `go vet ./...`、`mygo vet .` 通过;
- 真窗口 e2e(`-tags e2e` + `mygo-automation`):`snapshot -i` 列出 `key=settings/refresh/
  source-*/kind-*/detail-*/ignore-*/title-*`;`press key=source-乐学` 后 diff
  `已完成 71 项 → 48 项`;`press key=detail-22532#1309` 展开出 markdown 正文;截图确认
  双列布局、右轨不重叠、选中 chip 悬停配色正确;
- exe(v0.10.2 + P1/P2/P3)18.4 MiB。

**待办(收尾 P4)**
- 真人确认滚动手感与观感;删除 `web/` 三页与 `server.go` 的页面/协议层
  (`--web-*` 兜底保留到下一版或直接删,由发布决定);
- 详情里的远程图片仍不内联显示(链接替代)。

## 11. 升级到 mygo v1.0.0-beta.15(依赖与 API 核对)

**唯一破坏性变更命中了本项目的一处**:自定义协议从 `mygo.Protocol.Handle` 移到
独立包 `protocol.Handle`(`github.com/egoist/mygo/protocol`)——`shell.go` 改一行
import + 调用即可;顺带 `golang.org/x/net` 从间接依赖里消失(根包不再引入 net/http)。
其余我们使用的 API(`NewWindow/WindowOptions/Content: ui.View/NewTray/RequestSingleInstanceLock/
OnSecondInstance/WebViewAvailable/Shell.OpenExternal/Screen.Displays/Secrets 未用` 等)
与 `ui`/`style`/`ui/markdown`/`ui/golden`/`plugins/automation` 的调用全部无需改动,
`go test -short`(含 Golden)与 `mygo vet .` 一次通过。

**用上新版特性的一处**:beta.15 起 `ui.Tester.Texts()` 会列出输入框/文本域的当前内容
(密码显示为掩码 `••••••`)。测试据此加强:
- 设置页:学号预填可见;输入密码后界面文本里绝不出现明文、只有掩码;保存成功后掩码消失(已清空);
- 登录页:已保存凭据时学号预填;填写密码后同样断言"无明文 + 有掩码",保存后清空。

**评估后未采用的**:`s.TextBoxTrim`/`FontMetrics`(排版微调,现观感已够)、
`Page.OnConsoleMessage`/`PageOptions.HighRefreshRate`(仅网页兜底窗口)、
`Router`/`Store`/`Async`(无对应需求)。Windows「恢复窗口时自动收进工作区」的新修复
与我们 `shell.go` 的 `fitOnScreen` 重叠——保留后者(它还负责默认尺寸收敛与居中),
行为不变。

**配套**:本机 `build/spike-native/bin/mygo.exe` 与 `mygo-automation.exe` 已按 beta.15
重编(spike 独立模块也同步到 beta.15);`-tags e2e` 真窗口验证通过(筛选、开设置窗、
退出);exe 18.72 MiB(beta.14 时 18.43 MiB)。

## 12. P4 收尾记录:删掉网页层与兜底开关(三窗全原生)

**删除**
- `web/` 整目录(dashboard.html / login.html / settings.html / app.css);
- `server.go`:整份 HTTP 页面/接口层(embeds、`apiData`、`renderPage`、`marshalNoEscape`、
  `sendJSON/sendText`、`newMux` 与全部 `/api/*` 路由);保留下来的刷新状态机移到
  `refresh.go`(`startRefresh/runRefresh/refreshRunning/setLoginRequired/loginRequired/
  refreshDays/writeReportsFromSnapshot`);`jrow/jrows` 移进 `dashboard_native.go`;
- `shell.go` 的自定义协议注册(`protocol.Handle`)、导航拦截(`keepAppNavigation`/
  `roleOfURL`/`appPath`/`navDecision`/`isExternalURL`)、`WebViewAvailable` 预检;
- 三个 `--web-dashboard/--web-settings/--web-login` 开关与 `YANHEK_WEB_*` 环境变量;
- 网页版测试:`server_test.go`、`filter_e2e_test.go`、`ui_e2e_test.go`、`uidump_test.go`
  及 settings/autologin 里的 HTTP/浏览器用例。

**迁移后的测试覆盖(不是简单删掉)**
- `refresh_test.go`:忽略标记往返;`loadDashVM` 数据契约(分组/key/auto 标记/HTML→MD);
  登录状态快照 + 未知数据源拒绝;刷新位互斥与 `loginRequired` 读写;
- `settings_test.go`:新增 `TestRealSaveSettingsForm`(非法时间被拒、保存后凭据密文落盘)、
  `TestRealSaveLoginCreds`(只填一项不落盘、两项才存、去空白、只填密码补全学号、沿用规则);
- `dashboard_native_test.go`:补多选叠加/取消断言(原网页版 E2E 的意图);
- `shell_test.go` 只留 `TestHasArg`;`autologin_test.go` 删 HTTP 版视图测试(直连版
  `TestSettingsViewHidesPassword` 已覆盖)。

**结果**
- 三个窗口不再有网页,程序**完全不需要 WebView2 运行时**(抓取仍用系统 Edge);
- 依赖里去掉 `protocol`/`net/http` 相关页面层;exe 体积见构建输出(本次清理后);
- `go vet`、`mygo vet .`、全量 `go test -short`(含 Golden)通过;`-tags e2e`
  真窗口验证三窗打开/筛选/退出正常。

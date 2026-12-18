# AGENTS.md

## 程序功能(一句话)

北理工乐学(zy-cdc)+ 智慧树(共享课、智慧课程)的 DDL 监控:单文件 Go exe 抓取本人课程作业/考试/话题讨论截止日期,本地服务 + 托盘 + 速查窗口,可选每日 9:00 通知。程序名与 exe 名沿用旧称「延河课堂 DDL」(`appTitle`),延河课堂(aita.yanhekt.cn)已不再是数据源。详细说明见 [README.md](README.md),平台接口细节见 [docs/zhihuishu-api.md](docs/zhihuishu-api.md) 与 [docs/zy-cdc-api.md](docs/zy-cdc-api.md)(乐学 zy-cdc 端点与新旧前端路由)。

## 项目结构与调试

```
yanhektddl-mon/
├─ main.go               # 入口:参数分发;go:embed web/ 页面
├─ browser.go / js.go    # 抓取:chromedp 驱动系统 Edge;平台接口 JS 片段
├─ eclass_http.go        # 乐学纯 HTTP 采集(深扫不开浏览器)
├─ session_jar.go        # 两平台共用的加密 cookie 罐(CAS/Keycloak 层也存)
├─ zhihuishu.go          # 智慧树:secretStr 加密、登录探测、智慧课程(作业/考试/话题讨论)
├─ zhihuishu_share.go    # 智慧树共享课:recruitId 编码、Go 侧 HTTP、网关预热
├─ normalize.go          # 数据归一:三路来源的 end/id/kind/status/url 抹平成同一套
├─ report.go / types.go  # 数据模型、临期分组规则、Markdown/CSV 报告
├─ server.go             # 页面与 /api/* 路由(经 mygo 自定义协议 mygo:// 提供,不开端口)
├─ shell.go / tray.go    # 桌面外壳:窗口/托盘/单实例/关闭行为(mygo)
├─ settings_native.go    # 设置窗口的原生 UI 版(mygo/ui);--web-settings 退回网页版
├─ login_native.go       # 登录向导的原生 UI 版(mygo/ui);--web-login 退回网页版
├─ dashboard_native.go   # 速查页的原生 UI 版(mygo/ui);--web-dashboard 退回网页版
├─ htmlmd.go             # 作业要求 HTML → Markdown(给 ui/markdown 渲染)
├─ automation_e2e.go     # 仅 -tags e2e 构建时链接 mygo automation 插件
├─ login.go              # 首次登录向导
├─ autologin.go          # 自动登录(默认开,填了凭据才生效):乐学填统一身份认证表单
├─ autologin_state.go    # 自动登录被拒后的落盘退避
├─ secret_windows.go     # 凭据加密 DPAPI(CryptProtectData);secret_other.go 为非 Windows 占位
├─ loginstate.go         # 三路数据源登录态记录(login_status.json)+ 设置页「检查登录状态」
├─ platform_windows.go   # Win32 适配:控制台/DPI/错误弹框/子进程隐藏(纯 syscall,禁止引入 CGO)
├─ platform_other.go     # 非 Windows 占位
├─ web/                  # dashboard.html / login.html / settings.html / app.css(三页共用样式,构建时嵌入 exe)
├─ assets/               # app.ico(托盘与 exe 图标)
├─ installer/            # installer.iss + build-installer.ps1(输出 dist/ 安装包)
├─ scripts/              # 便携版 bat(GBK 编码!勿转 UTF-8)
├─ tools/                # make_icon.py 等离线工具
├─ legacy_python/        # 旧 Python 实现存档,不维护
├─ docs/                 # 平台接口调研笔记(zhihuishu-api.md、zy-cdc-api.md)、mygo 迁移评估与实施记录
└─ build/ dist/          # 构建产物,已 gitignore,不入库
```

调试方法(按需选用):

```powershell
go build -trimpath -ldflags "-s -w -X main.version=0.3.1" -o yanhektddl.exe .
go vet ./...                                   # 静态检查,提交前必过
go test -run "TestBrowserSmoke|TestReopenSequence" -v .   # 真实起停 headless Edge,无需登录
go test -short .                              # 单元测试(跳过联网冒烟)
go test -run "TestAesSecretVectors|TestZhs" -v .   # 智慧树签名/映射/未登录判定

go build -trimpath -ldflags "-s -w -X main.version=<版本>" -o build/yanhektddl.exe .   # 调试时别污染仓库根目录的 exe
./build/yanhektddl.exe --fetch        # 全链路验收(注意 build/ 下是另一份 browser_profile)

./yanhektddl.exe --fetch --visible    # 可见浏览器窗口,排查登录/抓取问题
./yanhektddl.exe --from-json           # 不联网,用 ddl_data.json 离线复算报告
./yanhektddl.exe                       # 桌面模式;异常看同目录 server.log
./build/yanhektddl.exe --settings      # 桌面模式,直接开(原生)设置窗口
./build/yanhektddl.exe --settings --web-settings   # 设置窗口退回网页版(试点期兜底)
./build/yanhektddl.exe --web-login                  # 登录向导退回网页版(首次运行空目录可测)
./build/yanhektddl.exe --web-dashboard              # 速查页退回网页版
go test -short -run "TestSettingsNative|TestLoginNative|TestDash|TestHTMLToMarkdown|TestRoleOfURL|TestNavDecision" -v .   # 无窗口 UI/窗口逻辑测试
go test -run TestDashNativeGolden .                     # 速查页像素回归(基准 testdata/dashboard.png)
MYGO_UPDATE_GOLDEN=1 go test -run TestDashNativeGolden .   # 改样式/换字体后重生成基准(失败会留 .got.png)
Get-Content server.log -Tail 20         # 服务是否存活/窗口与托盘日志
.\yanhektddl.exe --quit                # 通知运行中的实例退出(走 mygo 单实例通道,无端口)
./installer/build-installer.ps1        # 产出 dist/yanhektddl-setup-<版本>.exe
```

常见排错:抓取失败先看 `server.log`;"chrome failed to start" 多为 profile 锁残留,程序已内置清锁重试,仍失败就杀掉命令行含 `browser_profile` 的 msedge 进程后重试。窗口打不开/一片空白时先看日志有没有「未检测到 Microsoft Edge WebView2 运行时」。

桌面外壳(mygo)约定:

- 窗口、托盘、单实例、关闭行为都在 `shell.go` / `tray.go`,页面与 `/api/*` 仍由
  `server.go` 的 `newMux()` 提供,**但通过 `mygo.Protocol.Handle("mygo", newMux())`
  走自定义协议,不监听端口**。不要为了"方便调试"再把 HTTP 服务加回来。
- "关闭窗口是否退出"只由窗口回调判定(`watchWindow`):`留在托盘` = `OnClose` 拦成
  `Hide()`,`关闭即退出` = 放行关闭并在最后一个窗口消失后 `quitApp()`。
  不要再引入 SSE 长连接计数或 Watchdog(WebView2 还会缓冲长连接响应)。
- `--quit` / 二次启动都走 mygo 的单实例通道(`RequestSingleInstanceLock` +
  `OnSecondInstance`),没有 `/api/quit`、`/api/open` 这类端口接口。
- 外站链接由 `keepAppNavigation` 交给系统浏览器;窗口只停在本程序自己的页面上。
- **窗口角色 = 当前页面**(`roleOfURL`),不是"谁创建的":页面之间是窗口内
  普通导航,任何按创建意图记账的写法都会漂移。新增窗口入口一律走
  `openWindow` / `openSettingsWindow`(内部按角色查,已存在则前置),
  同类页面只能有一个窗口;`/login` 是临时页,不参与去重。
- 程序自己关窗口用 `dismissWindow`(`Destroy`),不要用 `Close`:后者会走
  `OnClose`,在"留在托盘"模式下会被拦成 `Hide`,窗口关不掉、角色表也清不干净。
  细节与实机验证见 `docs/window-dedupe-fix.md`。
- 三个窗口(速查 `dashboard_native.go` / 设置 `settings_native.go` / 登录 `login_native.go`)
  都已是**原生 UI**(`mygo/ui`);网页版保留 `--web-dashboard` / `--web-settings` /
  `--web-login` 三个兜底开关(对应环境变量 `YANHEK_WEB_*` =1)。
  窗口角色:`roleDashboard` / `roleSettings` / `roleLogin`,同类窗口唯一;
  还没有快照时 `openWindow()` 会转去开登录窗口。
- 原生 UI 布局两个坑:`s.NoWrap` 只不折行不截断,单行省略要用 `s.SingleLine(true)`;
  `Grow(1)` 的列要加 `s.MinWidth(0)` 才会收缩(否则长标题把整列撑出窗口)。
  自定义底色的按钮必须成对声明 `s.Hover/s.Pressed` 的 Background+TextColor(见 §8 文档)。
  原生视图的约定:交互元素带稳定 `Key`(给无障碍/automation/e2e);长任务走 goroutine +
  `ctx.Post` 回主线程,别阻塞按钮回调;视图测试用 `ui.NewTester`(`settings_native_test.go`
  用 fake backend,不碰磁盘不起浏览器);改完跑 `build/spike-native/bin/mygo.exe vet .`
  (本机工具,未入库)与 `-tags e2e` 的 automation 真窗口检查。评估与 P1 记录见
  `docs/native-ui-feasibility.md`。日志里出现 "[智慧树] 未登录或会话失效" 说明该数据源没登记:`--fetch --visible` 或登录向导会依次给乐学(必需)→智慧树(可选)两次登录机会,已登录的会自动跳过提示;不登录只是少一个数据源。

## Git 操作规范

**何时 commit**:完成一个完整、可验证的功能或修复(构建通过、相关测试通过、涉及安装包/托盘/服务的改动已在实机验证)后立即提交;一次 commit 只做一件事,不要把无关改动混进来。提交信息用中文,首行为标题,正文说明动机与验证结果。

**commit 前检查**:

```powershell
git status --short   # 逐条确认,重点排查不该入库的文件
```

- 二进制与产物不入库:`*.exe`、`build/`、`dist/`、`rsrc.syso`、`browser_profile/`、`ddl_data.json`、`ddl_report.*`、`server.log`(应被 .gitignore 挡住;出现即说明 ignore 规则有漏洞,先修 .gitignore)
- 尤其警惕 **MSVC/MinGW 编译器误产的 .exe/.dll/.obj/.pdb**、编辑器临时文件——这类"无关二进制"一旦进了历史就很难清掉
- `scripts/*.bat` 是 GBK+CRLF 编码敏感文件,若 status 里出现异常改动,先确认不是编辑器擅自转码
- `git add` 后再看一次 `git status --short`,确认暂存区没有夹带

**commit 后 push**:本地提交后立即 `git push` 到 origin(main 分支),不要攒多个提交;推送失败先解决冲突/权限,不要绕过。

## 发布 Release(gh CLI)

前提:三处版本号已统一(见上文),且 `git status` 干净、代码已推送到 main。

```powershell
# 0) 用 PowerShell 7(pwsh)执行,不要用 Windows PowerShell 5.1:
#    build-installer.ps1 是无 BOM 的 UTF-8,5.1 按 ANSI 读取,会在中文字符串处
#    报「字符串缺少终止符 / 缺少结束的 }」而编译失败(不是脚本坏了)。
# 1) 构建:一条脚本同时产出两个资产
#      dist\yanhektddl-setup-<ver>.exe        安装包(Inno)
#      dist\yanhektddl-<ver>-portable.zip     便携版(exe + 便携 bat + 使用说明,deflate 最高级)
#    不再单独发布原始 exe:三个下载入口只会让用户更犹豫,zip 比原始 exe 小 59%。
pwsh -NoProfile -ExecutionPolicy Bypass -File installer/build-installer.ps1 -Version 0.4.1

# 2) 写发布说明(临时 md,用完删除),面向用户可读:
#    下载对照表(安装包推荐/便携 zip)、本版亮点、环境要求

# 3) 创建 release(gh 会自动在 main 上建同名标签)
gh release create v0.4.1 dist\yanhektddl-setup-0.4.1.exe dist\yanhektddl-0.4.1-portable.zip `
  -R Dayu-L/yanhektddl-mon --target main `
  --title "v0.4.1 —— <一句话标题>" --notes-file 临时.md

# 4) 发布后发现遗漏:重新构建后覆盖资产(不改标签)
gh release upload v0.4.1 dist\yanhektddl-setup-0.4.1.exe -R Dayu-L/yanhektddl-mon --clobber
```

验证:`gh release view v0.4.1 -R Dayu-L/yanhektddl-mon` 资产齐全、非 draft、非 prerelease。
注意:gh 需对该仓库有 release 写权限,报 403 时先 `gh auth status` 检查账号/token。

## 其他约定

- 版本号三处同源:`main.go` 的 `version`、`installer/installer.iss`、`installer/build-installer.ps1`;发布时统一改动,或用 `./installer/build-installer.ps1 -Version x.y.z` 一次注入
- 新增 Windows 能力优先写进 `platform_windows.go`(纯 syscall);**禁止引入需要 CGO 的依赖**(本机无 gcc,且会破坏单文件分发)
- 抓取逻辑改动的验收标准:`--fetch` 全链路真实跑通,不是"编译通过"
- 新增数据源一律「尽力而为」:未登录/接口异常只能记日志跳过(参考 `browser.go` 阶段 4 + `logZhsSkip`),不得让乐学的核心流程失败
- **只有一种扫描模式(全量)**。`/api/refresh`(速查页「刷新数据」)、定时巡检、登录后补抓
  走的都是同一套 `collectSnapshotBackground(days)`,没有浅扫/深扫之分,也没有
  `deep` 参数、`--deep` 开关、`/api/status` 的 `deep` 字段。刷新位由 `startRefresh` 抢占,并发回 409。
- 因为每轮都是全量,快照**整体覆盖**:不存在"本轮没返回就沿用上一轮"的项。某个数据源
  本次没取到(未登录/接口异常),它的任务就不会出现在这一轮快照里 —— 如实反映现状,
  由 `recordSource` 在设置页标出该源的登录状态,不再用 `carryOverItems` 兜底。

后台流程(刷新 / 定时巡检 / 保温 ping)**不得**自己弹登录窗口:会话失效只记状态并把
`login_required` 置真,登录一律由用户主动触发(设置页单源登录 / 登录向导 / `--fetch`)。
边界由 `loginPolicy{tryAuto, allowPrompt}` 两个开关表达:`tryAuto` 允许在 headless 会话里
用保存的账号静默自愈(不弹窗,定时巡检也开),`allowPrompt` 才允许关掉 headless 换可见窗口
等人补验证码(只有用户主动跑的命令行才有)。别再退回"一个布尔同时管两件事"的写法。

自动登录默认开(`defaultSettings`),但 `AutoLogin=true` 并不等于会动手:真正的开关是
`autoLoginCreds()` 有没有凭据。所以 `normalizeSettings` **不校验**"勾了自动登录却没填凭据"
—— 否则新装用户连检测时间都存不下去。首次运行向导(login.html 的「推荐:用学号密码自动登录」)
是收集凭据的主入口,设置页是补填入口。

自动登录被拒(账号密码不对)会落盘到 `autologin_state.json` 并按次数指数退避
(30 分钟 → 2 小时 → 6 小时 → 封顶一天一次):保温每 10 分钟一次,没有这层退避就是
每小时 6 次错误密码。自动登录成功 / 手动登录成功 / 重填密码都会清零。

乐学采集优先走纯 HTTP(`eclass_http.go`),凭据是 `session_jar.go` 那份加密 cookie 罐
(`settings.json` 的 `session_cookies_enc`):有效期内整轮扫描 61 个请求并发打、约 1-2 秒,
**不起浏览器**;
失效才回落到浏览器会话,成功后 `captureCookiesFromBrowser` 把整罐(含 CAS/Keycloak 层)存回来。
改动这条链路时注意三点:
- 「会话失效」和「网络错误」必须分开判(`isEclassAuthFailure` / `errNotLoggedIn`),只有前者能清 cookie;
- 客户端要跟随重定向(≤12 跳):乐学的静默续期就是一条 /api → Keycloak → sso 的重定向链;
- 落盘比较必须用明文(DPAPI 每次密文都不同),否则每个带 Set-Cookie 的响应都会写一次盘。

同一份罐也存智慧树的 cookie(`cookieScope` = `bit.edu.cn` + `zhihuishu.com`),所以:
- 判「要不要试纯 HTTP」得按平台自己的域判(`jar.hasScope("bit.edu.cn")`),
  不能再看「罐里有没有东西」(只登了智慧树时乐学会白试一轮);
- 智慧树登录态探测默认走纯 HTTP(`zhsLoginStateHTTP`,实测 50-200ms),
  只有罐里还没有智慧树 cookie 时才开页面;
- `captureCookiesFromBrowser` 用 `Storage.getCookies`,**不要用** `Network.getCookies`
  不带 `urls` 的老形式 —— 后者只返回当前页面看得到的 cookie(页面在 about:blank 时返回 0 个)。

智慧树导航约定(`browser.go`):
- `navigate`(等 load)只留给乐学的 JSON 工作页;智慧树一律用 `navigateFast` /
  `navigateReady`。这些页面都是 SPA、未登录还会自己跳登录页,等 load 实测能被拖到 20 秒,
  而真正需要的只是新的执行上下文可用(0.1-0.5 秒)。
- 需要第二个标签页时用 `siblingTab()`;它的父上下文 **必须是浏览器上下文**(`s.tab`),
  传 allocator 会让 chromedp 新启一个浏览器进程(报 "chrome failed to start")。
- 共享课的网关预热先打一次真实请求,通了就完全不碰页面;不通才开页面并按「请求真能通」轮询,
  不再有固定 `Sleep(4s)`。细节与实测数据见 `docs/zhihuishu-api.md` §7。

新增数据源时同步 `loginstate.go`:`recordSource` 记一份最近结论,设置页的登录状态与
「检查登录状态」才会覆盖到它(键名在 `sourceXxx` 常量里加)。

新增数据源必须在采集出口经过 `normalize.go` 的 `normalizeItem`/`normalizeCourse`
  (时间统一北京时间、id 字符串、kind 规范值、status 显式、url 最终地址),不得把平台特有格式写进快照;
  数据源自身的类型名(如 `ai_homework`)在 `canonicalKind` 里映射到规范值即可
- 新增数据源时必须给 `Row.Platform` / `Course.Platform` 赋值(速查页据此打标签与筛选),并在 `docs/` 同步实测结论
- 平台密钥、签名算法等平台常量集中在对应源文件头部(如 `zhihuishu.go` 的 `zhsSiteAESKey`),并在 `docs/` 记下实测依据;平台换包失效时先查这类常量

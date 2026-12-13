# 迁移到 mygo 框架:前期计划

> 目标框架:<https://github.com/egoist/mygo>(v1.0.0-beta.12,Go 1.27.3+,纯 Go 无 CGO,MIT)
> 本文只做迁移前评估与拆解,不含代码改动。评估日期:基于本仓库 `0.9.0`(c276404)。

---

## 1. 结论摘要

| 项 | 结论 |
|---|---|
| 是否值得迁移 | **值得,但要分两阶段做**。当前"本地 HTTP + 系统 Edge `--app` 窗口 + 自绘 Win32 托盘/窗口 hack"的组合是本项目最大的复杂度来源(`platform_windows.go` 17KB 里大半是窗口枚举、HICON 精确渲染、DPI 修正),mygo 直接把这几块变成受支持的 API |
| 推荐路线 | **阶段 A「换外壳」**(保留 HTTP 服务与全部页面 → 只把 Edge 窗口/托盘换成 mygo)→ 稳定发布一版后,再决定是否做**阶段 B「去 HTTP 化」**(mygo 自定义协议 + 绑定方法替换 `/api/*` 与 SSE) |
| 不建议 | 一步到位重写。mygo 仍是 beta,前端 3 个页面共 62KB 内联 JS 全部改成绑定调用,风险与收益不匹配 |
| 关键前置风险 | ① mygo 是 beta(API 可能破坏性变更);② Windows 10 需 WebView2 Runtime;③ 无窗口的 `--notify` 进程能否发通知待实测;④ 计划任务/CLI 模式的 stdout 在 mygo 构建产物下是否还可见 |
| 粗估工作量 | 阶段 A 约 5–8 人日(含 spike);阶段 B 追加 6–10 人日;发布/兼容收尾 2 人日 |

迁移后**必须保持不变**的产品契约:

- 单文件 exe、绿色免安装运行、双击即托盘常驻;
- `--fetch / --notify / --from-json / --install-task / --version` 等 CLI 行为与 stdout 输出;
- 抓取链路(chromedp 驱动系统 Edge)完全不动——mygo 的 WebView2 与抓取用的 Edge 是两个独立进程;
- 数据文件格式(`ddl_data.json`、`settings.json`、`login_status.json`、`ignored` 列表)向后兼容。

---

## 2. 现状盘点:哪些部分被 mygo 覆盖

| 模块 | 现状实现 | mygo 对应能力 | 处置 |
|---|---|---|---|
| `desktop.go` 打开速查/设置窗口 | `msedge.exe --app=URL --window-size=...` | `mygo.NewWindow(WindowOptions{URL,Width,Height,StateKey})` | **替换**,并顺带获得窗口尺寸记忆(`StateKey`) |
| `platform_windows.go::focusExistingAppWindow / closeAppWindows / applyWindowIconSoon` | `EnumWindows` 按标题找窗口、`WM_CLOSE`、`WM_SETICON` | 直接持有 `*mygo.Window`:`.Focus()/.Restore()/.Hide()/.Close()/.Destroy()` | **删除**(约 200 行) |
| `platform_windows.go::fixTrayIcon` + `assets/tray/*.png` 8 档 | 自建 HICON + `Shell_NotifyIcon(NIM_MODIFY)` 绕开 systray 的 DPI 缺陷 | `mygo.NewTray(TrayOptions{Icon: png})`,框架自己处理 DPI | **删除**hack,只保留 1 张 32×32 PNG |
| `tray.go` | `energye/systray` + 超时兜底 + `systray.Quit` | `mygo.NewTray` + `Menu`(`RoleQuit`)+ `Tray.OnClick` | **替换** |
| `platform_windows.go::enableHiDPI` | 进程级 `SetProcessDpiAwarenessContext` | mygo 构建产物自带 PMv2 manifest | 桌面模式下删除;**自建构建时需保留** |
| `platform_windows.go::acquireSingleInstance` | `CreateMutex` + 端口探测 `wakeExisting` | `mygo.App.RequestSingleInstanceLock()` + `OnSecondInstance(args)` | **替换**(内核级锁 + 命令行传递,免端口探测) |
| `server.go` SSE `/api/live` + `startLivenessWatchdog` | 用 `EventSource` 长连接数窗口存活,全断开即退出 | `win.OnClosed` / 窗口切片计数 | 阶段 A 保留;阶段 B 删除 |
| `server.go` 全部 `/api/*` + `renderPage` 服务端注入 | `net/http` + `/*__DATA__*/ null` 花括号注入 | 阶段 B:`mygo.Bind` 服务 + `mygo.Protocol.Handle` | 阶段 B 处理 |
| `notify.go` | PowerShell `NotifyIcon` 气泡(16 秒后台进程) | `mygo.NewNotification(...).Show()` | 托盘/窗口场景替换;**计划任务场景待验证** |
| `secret_windows.go` DPAPI | `CryptProtectData` 加密 `settings.json` 里的密码 | `mygo.Secrets`(Windows 走凭据管理器,上限 2560 字节) | 可替换,需一次性迁移逻辑 |
| `task.go` `schtasks` 每日 9:00 | `schtasks /Create /TR "exe --fetch --days 3 --notify"` | 无对应(mygo 只有"开机自启") | **保留**,仅确认新 exe 路径与参数不变 |
| 安装包 `installer/*.iss` | Inno Setup,写注册表/开始菜单/卸载项 | `mygo build` 产出 NSIS `*-setup-<ver>-<arch>.exe`(per-user 装到 `%LOCALAPPDATA%\Programs\`) | 阶段 A 保留 Inno,阶段 C 再评估二选一 |
| 自动更新 | 无 | `updates` + `mygo keygen` 签名更新、github releases、delta | **新能力**,放在阶段 C,不在本次迁移范围内 |
| `browser.go` / `zhihuishu*.go` / `normalize.go` / `report.go` | chromedp + 数据归一 | 无关系 | **不动** |

现状复杂度集中度(可删代码量):

```
platform_windows.go  17.0 KB  -> 约 6 KB(保留 console/msgbox/hiddenWindow/killStaleBrowsers)
desktop.go            8.9 KB  -> 约 3 KB
tray.go               5.6 KB  -> 约 1.5 KB
server.go SSE+watchdog ~1.5 KB -> 0(阶段 B)
notify.go             0.8 KB  -> 0.3 KB
```

---

## 3. 目标架构

### 阶段 A(推荐先做,1–2 个版本周期)

> 实施时走得更彻底:本地 HTTP 端口一并去掉(见 §8 实施记录),
> 下面这张图保留为「最小改动版」的原始设计,便于对照。

```
main.go ─ CLI 路径(--fetch/--notify/--from-json/...):不初始化 mygo,行为不变
        └ 桌面路径:
             mygo.App.RequestSingleInstanceLock()
             mygo.App.WhenReady:
                 startKeepAlive() / newMux(port) 起本地 HTTP(仅 127.0.0.1)
                 mygo.NewTray(...)   —— 打开速查 / 设置 / 退出
                 openWindow(): mygo.NewWindow{URL:"http://127.0.0.1:8765/"}
                 openSettings(): mygo.NewWindow{URL:"http://127.0.0.1:8765/settings"}
                 win.OnClose -> 读 settings.close_behavior:tray=>Hide+PreventDefault,exit=>App.Quit
             mygo.App.Run()
```

前端**零改动**(`fetch` / `EventSource` 照旧,同源)。mygo 只负责"窗口 + 托盘 + 生命周期 + 单实例"。
注意:此阶段页面不在 mygo 的 trusted origin 内(只有 frontend/自定义协议/dev 的 localhost 页面能调用 Go 方法),这正好符合"不引入绑定"的现状。

### 阶段 B(可选,阶段 A 稳定后)

```
mygo.SetFrontend(embed/web)              // 三页 + app.css 变成静态前端
mygo.Protocol.HandleFunc("api", ...)     // 可选:图片/图标
mygo.Bind(API{})                          // /api/data /status /refresh /ignore /settings /login* 全部方法化
page: 移除 /*__DATA__*/ 注入与 EventSource,改用生成的 mygo.ts 客户端
       最后清掉 net/http 服务、renderPage、SSE、端口探测
```

---

## 4. 必须先验证的技术点(Spike,带通过标准)

每项 0.5 人日以内,失败即调整方案,全部通过才进入阶段 A 编码。

| # | Spike | 通过标准 | 失败时的退路 |
|---|---|---|---|
| S1 | **窗口加载本地 HTTP** | mygo 窗口内 `fetch('/api/data')` 与 `EventSource('/api/live')` 均正常,SSE 长连接不被 WebView2 缓冲 | 改用 `mygo://` 自定义协议(但 SSE 在 WebView2 自定义协议下**不可用**,则阶段 A 直接跳 B,存活探测改 `OnClosed`) |
| S2 | **托盘常驻** | 隐藏窗口 + 托盘菜单长期存活;`Hide()` 后进程不被回收(`OnWindowAllClosed` 不触发退出) | 保留 1 个最小化隐藏窗口作为"钉子" |
| S3 | **无窗口进程发通知** | `xxx.exe --fetch --notify` 在计划任务里能弹出通知(mygo `NewNotification`),进程 ~1 秒内退出 | 保留现有 PowerShell 气泡(仅 `--notify` 用) |
| S4 | **CLI stdout** | 控制台子系统 exe(`go build` + 自有 `rsrc.syso`)里 mygo 正常工作;`--fetch` 仍能在终端打印 | 桌面模式不再 `FreeConsole`;或 `AttachConsole(ATTACH_PARENT_PROCESS)` 后重开 stdout |
| S5 | **WebView2 可用性** | Win11 开箱可用;确认 `mygo.WebViewAvailable()` 在无 Runtime 的 Win10 返回 false 且不崩 | 检测失败时回退到旧的 Edge `--app` 路径(保留代码 1–2 个版本) |
| S6 | **构建与体积** | `go build` + mygo 库 ≤ 15 MB;冷启动 ≤ Edge `--app`;空载内存对比不倒退明显 | 若明显倒退,阶段 B 改用原生 UI(`ui` 包)做设置页 |
| S7 | **单实例 + 二次启动** | 双击第二个 exe 把已有窗口前置;`--fetch` 不被单实例拦截;`--quit` 语义仍可达成 | `--quit` 走 mygo `OnSecondInstance` 传参 `--quit` |
| S8 | **Secrets 迁移** | 老 `PasswordEnc` 解出后写入 `mygo.Secrets`,再删字段;全新安装也可用 | 保留 DPAPI 双写一个版本 |
| S9 | **mygo 版本固定** | `go.mod` 锁 `v1.0.0-beta.12`,记录升级检查项;`go vet ./...` 通过 | 用适配层 `internal/shell` 包住 mygo 调用,便于替换 |

补充事实(来自官方文档,决策依据):

- 托盘图标**不会**让 app 存活;最后一个窗口关闭即退出,除非注册 `OnWindowAllClosed`。→ "关闭窗口 → 留在托盘"必须用 `Hide()`,不是 `Close()`。
- Windows 自定义协议 (`mygo://` 实为 `http://mygo.localhost`)下,WebView2 逐个响应、首 1MB 缓冲,**长连接/SSE 不可用**,实时更新要用 `mygo` 事件。
- Windows 应用若要 webview,需 WebView2 Runtime(Win11 自带;Win10 需另装);纯原生 UI 窗口不需要。
- `mygo build` 会产出 NSIS 安装包并自带 icon/version/manifest 的 `.syso`;**自带 `.syso` 可覆盖**,因此可继续用 `go build` + 现有 Inno 流程(不引入 Bun/CLI 也能用,`mygo.SetFrontend(embed.FS)`)。

---

## 5. 分阶段计划

### 阶段 0:Spike(2–3 人日)

- 分支 `spike/mygo-shell`:只引入 `github.com/egoist/mygo`,写一个 80 行的最小窗口 + 托盘 + HTTP 加载 demo,逐项跑 S1–S7。
- 产出 `docs/mygo-spike-report.md`(实测数据:体积、启动时间、内存、截图)。
- **决策点**:S1 通过 → 走阶段 A;S1 失败 → 直接进阶段 B(窗口 + 自定义协议 + 绑定),SSE 换成 `OnClosed`。

### 阶段 1:外壳替换(3–5 人日)

> 实际执行结果见 §8,下表是当时的计划,差异主要有三处:删掉端口、
> 删掉 SSE、多改了「外站链接交给系统浏览器」。

改动清单:

| 文件 | 动作 |
|---|---|
| `go.mod` | + `github.com/egoist/mygo`(固定 beta 版本) |
| `shell.go`(新) | 适配层:`openDashboard() / openSettings() / hideOrClose(win) / runShell()`;mygo 调用全部经此,便于回退 |
| `desktop.go` | `openWindowTo` / `openSettingsWindow` 改调 `shell.open*`;`shutdownAndExit` 改 `mygo.App.Quit()`;`wakeExisting` 改 `App.OnSecondInstance`;`probeOurs/listenAvailable` 保留(端口仍需要) |
| `tray.go` | 换成 `mygo.NewTray` + `Menu`;删 `loadTrayIconSet/pickTrayIcon/resizeBox/fixTrayIcon` 及 `assets/tray/tray_*.png` 多余档位(留 32) |
| `platform_windows.go` | 删 `enableHiDPI`(桌面路径)、`acquireSingleInstance`、`findAppWindows/closeAppWindows/focusExistingAppWindow/applyWindowIconSoon/setAppWindowIcon/appWindowIcon/trayEnumProc/createTrayHICON/*`;保留 `freeConsole/utf8Console/msgBox/hiddenWindow/killStaleBrowsers` |
| `platform_other.go` | 同步瘦身,保持非 Windows 可编译 |
| `server.go` | 阶段 A 不动(`/api/live` 与 watchdog 继续用) |
| `main.go` | 桌面路径改为 `shell.runShell()`,其余 CLI 分支不变;新增 `--quit` 走单实例通道的实现(可选) |
| `settings.go` | `close_behavior` 语义接线到 `win.OnClose` |
| `notify.go` | 托盘/界面场景改 `mygo.NewNotification`;`--notify`(计划任务)按 S3 结论决定是否保留 PowerShell |
| `installer/` | 不变;`build-installer.ps1` 只改版本号与 go build 参数(若 mygo 需要 manifest,合并进 `rsrc.syso`) |

验收:

1. `go vet ./... && go test -short .` 通过;
2. `--fetch` 全链路真实跑通(AGENTS.md 的硬标准);
3. 桌面模式实机:双击 → 托盘 + 速查窗口;关闭窗口按设置命中"留托盘/退出";二次双击前置窗口;托盘三菜单可用;窗口图标与托盘图标清晰(250% 缩放);
4. 计划任务 `--fetch --notify` 能弹通知并正常退出;
5. 卸载/重装不丢 `settings.json`、`ddl_data.json`;
6. `server.log` 无新增异常;`dist/` 体积记录对比基线。

### 阶段 2:去 HTTP 化(可选,6–10 人日)

前置:阶段 1 发布 1 个版本,无回滚需求。

1. `web/` 目录改为 `frontend/` 静态资源,`mygo.SetFrontend(embed)`;删 `renderPage` 注入,页面首屏改为 `await API.data()`;
2. `mygo.Bind(apiService)`:把 `server.go` 的 14 个 `/api/*` handler 一对一变成方法(入参出参结构体复用 `jrow`/`SettingsView`),`startRefresh` 的 409 语义改成返回 error;
3. `EventSource` → `mygo` 事件(刷新进度、登录状态、`deep` 标志);
4. 删 `net/http`、`newMux`、`liveServe`、`startLivenessWatchdog`、端口探测、`probeOurs`、`wakeExisting`;
5. 单实例 + `--quit` 全走 mygo;
6. 安全收益:不再有本地监听端口,其他本机进程无法再 `POST /api/quit`。

### 阶段 3:发布与收尾(1–2 人日)

- 版本号 `0.10.0`(三处同源),README/AGENTS.md 更新架构说明(删掉 `--app` 与 Win32 相关排错段);
- 发布前 `git tag` 打 `v0.9.x` 作为旧架构回滚点;
- Release notes 明示:需要 WebView2(Win11 自带;Win10 若缺失,程序回退到浏览器窗口并提示);
- 保留 `--legacy-window` 开关 1–2 个版本(走旧 Edge `--app`),出问题可现场救;

### 阶段 4(独立议题,不在本次范围)

- 安装包从 Inno 换 `mygo build` 的 NSIS(per-user 安装 + 自动更新 + delta);
- 迁移到 mygo updater 需要签名密钥与 release 资产格式变更,建议单独版本做。

---

## 6. 风险与回退

| 风险 | 影响 | 缓解 |
|---|---|---|
| mygo beta,API 破坏性变更 | 升级即编译失败 | 固定版本 + `shell.go` 适配层 + CI 里 `go vet`/`-short` 测试;升级作为一个独立 commit 处理 |
| WebView2 缺失(Win10 精简镜像/教育版) | 双击无窗口 | `mygo.WebViewAvailable()` 预检 → 回退 `--app` 旧路径 + 提示安装 Runtime |
| WebView2 会话/缓存与 Edge `--app` 不同 | 页面登录态/本地存储差异(当前页面几乎不用 `localStorage`,风险低) | 关键数据一律留在 Go 侧文件,前端只读 |
| SSE 在 WebView2 内被缓冲 | 存活探测失效,服务"关不掉" | S1 先测;失败则阶段 A 直接改用 `OnClosed` 计数(阶段 B 的方案提前) |
| 计划任务无窗口进程通知失败 | 每日提醒丢失 | 保留 PowerShell 气泡(现状实现),仅在托盘场景升级 |
| 单文件/免安装体验倒退(`mygo build` 安装到 Program Files 类目录) | 绿色版用户受影响 | 阶段 A 仍用 `go build` + 现有 Inno/便携版 bat,不改分发形态 |
| 数据目录语义变化 | 用户历史数据"丢失" | 阶段 A 不改路径;若引入 `App.Path(PathUserData)`,先写迁移(读旧位置→写新位置→留旧文件) |
| 体积/启动/内存倒退 | 体验下降 | S6 记录基线,超阈值就不做原生 UI 之外的扩展 |

---

## 7. 待你决策的问题

1. **阶段 A 后是否继续阶段 B?**(B 才有"无本地端口 + 类型安全 IPC + 事件"的收益,但重写 3 个页面前端)
2. **`--notify` 通知**要升级成 mygo 通知,还是保持 PowerShell 气泡(零风险)?
3. **安装包**是否换 `mygo build` 的 NSIS + 自带自动更新?换则用户需重装一次(卸载旧 Inno 版本)。
4. **是否引入 Bun/TypeScript**?不引入可用 `SetFrontend(embed.FS)` + 纯 JS,保持现有零 npm 工具链;引入则获得生成的 `mygo.ts` 客户端与 `mygo dev` 热更新。
5. **是否顺带做跨平台**(macOS/Linux)?mygo 具备,但 chromedp 抓取链路与 Edge 强绑定,跨平台是独立的大工程,建议明确排除。

---

## 8. 实施记录(阶段 A,已完成)

实际情况:阶段 A 比原计划走得更彻底——直接把「本地 HTTP 端口」也去掉了,
即阶段 A 与阶段 B 的**外壳部分**合并完成,只剩「页面改成绑定调用」没做
(也没必要做:`fetch("/api/…")` 在自定义协议下同源照常工作)。

### 落地内容

| 模块 | 现状 |
|---|---|
| 页面入口 | `mygo.Protocol.Handle("mygo", newMux())`:页面与 `/api/*` 同走 `mygo://localhost`(Windows 上 `http://mygo.localhost`),**不再监听 8765-8769** |
| 窗口 | `mygo.NewWindow`(`/`、`/settings`),`StateKey` 记住位置大小;换过显示器/缩放后由 `fitOnScreen` 收回工作区 |
| 托盘 | `mygo.NewTray` + 菜单(打开窗口 / 设置… / 退出),左键单击打开窗口;图标只留一张 64px PNG |
| 单实例 / `--quit` | `RequestSingleInstanceLock` + `OnSecondInstance`;`--quit` 通过单实例通道转交,不依赖端口 |
| 窗口存活 | 窗口 `OnClose`/`OnClosed` 回调(`watchWindow`),SSE 计数看门狗删除 |
| 外站链接 | `keepAppNavigation`:`target="_blank"`/`window.open` 与当前窗口的跳转都交给系统浏览器 |
| 前端 | 仅删掉三处 `new EventSource('/api/live')`,其余脚本零改动 |
| 删除的代码 | `desktop.go`(整体)、`platform_windows.go` 的窗口枚举/HICON/互斥量(约 380 行)、`/api/live`、`/api/open`、`/api/quit`、`probeApp` 与它的测试、`tray_icon_test.go`、`energye/systray` 依赖 |
| 依赖 | `github.com/egoist/mygo v1.0.0-beta.12`(固定版本);移除 `energye/systray`、`godbus` |

### 实测结果(本机 Win11 4K@250%)

- `go build` 产物 11.0 MB(迁移前 9.4 MB),冷启动即出窗口,主进程空载约 40 MB;
- 速查页在 WebView2 里完整渲染,`fetch("/api/data")`、倒计时、筛选、忽略全部正常;
- 关闭窗口 → 隐藏到托盘(日志「速查窗口已最小化到托盘」,进程存活);
- 再次双击 exe → 命令行转交,隐藏的窗口被叫回(进程仍只有一个);
- `--quit` → 打印「已通知服务退出」,进程退出;
- `--from-json`、`--fetch`(真实抓取 16 门课 / 乐学 / 深度扫描 / 智慧树)均照常通过;
- `go vet`、`go test -short`、`GOOS=linux go build` 均通过。

### 仍未覆盖 / 后续

- 托盘右键菜单与「设置…」窗口只做了启动与日志验证,需要在实机上点一遍
  (菜单项来自 mygo,点击路径与旧版一致:打开/前置窗口);
- `--notify`(计划任务)仍走 PowerShell 气泡,mygo 通知未启用(需要 app 事件循环);
- 安装包仍是 Inno Setup;`mygo build` 的 NSIS + 自动更新留到独立版本;
- mygo 为 beta:升级需单独提交,并重跑上面的实测清单。

## 9. 一页版时间线

```
W1  阶段 0  Spike + 报告 + 决策(2–3d)
W2  阶段 1  窗口/托盘/单实例替换,CLI 与抓取回归(3–5d)
W3  阶段 1  实机验收(高 DPI、计划任务、二次启动、卸载重装)+ 发布 0.10.0
W4+ 阶段 2  自定义协议 + 绑定 + 删 HTTP(可选,6–10d)
    阶段 4  安装包/自动更新(独立版本)
```

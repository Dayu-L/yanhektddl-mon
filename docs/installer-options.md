# 安装包方案评估(Inno Setup / NSIS / MSI / MSIX / Velopack)

> 评估时间:0.10.0(mygo 外壳)之后。本文只比安装/分发栈,不含抓取或 UI。
> 现状:`installer/installer.iss`(Inno Setup 6,per-user 免管理员)+ 便携版 bat。

## 0. 结论

1. **短期继续用 Inno Setup,不换安装栈。** 本项目有三条"非标准安装诉求"
   (注册计划任务、卸载前杀主进程+孤儿 Edge、询问保留数据),Inno 用
   `[Tasks]/[Run]/[UninstallRun]/[Code]` 四段声明就写完了;换成别家要么重写
   一遍脚本,要么根本做不到。
2. **自动更新单独解决,不要为了更新而换安装器。** 推荐"Inno + 自研静默升级"
   (约 1 人日):查 GitHub Release → 下载 → 校验 → 退出 → `/VERYSILENT` 覆盖安装
   → 重启。ABI 稳定的单个 exe,不做 delta 也只多下 11 MB。
3. **只有当"要做 delta + 框架内置更新窗口 + 跨平台统一"时,才整体切到
   `mygo build` 的 NSIS。** 有明确前置代价(GUI 子系统导致 CLI 无控制台、
   老用户迁移、私钥保管),见 §4 路线 B。
4. **不选**:MSIX(不能自定义安装动作、需签名证书)、WiX/MSI(管理员安装、
   自定义动作是反模式)、Squirrel.Windows(已归档,由 Velopack 接替)、
   单独手写 NSIS(与 Inno 能力相当,但没有额外收益)。

## 1. 本项目的安装包硬需求

来自 `installer/installer.iss` 的实际行为:

| # | 需求 | 说明 |
|---|---|---|
| R1 | 免管理员、装到用户可写目录 | `{localappdata}\Programs\YanhektDDL`;运行数据(`browser_profile/`、报告)就写在 exe 旁,且将来自动更新要求安装目录可写 |
| R2 | 安装时**按勾选**注册计划任务 | `[Tasks] dailytask` → `[Run] --install-task`(静默) |
| R3 | 卸载时先杀主进程,再删计划任务,再删文件 | `[UninstallRun]` + `[Code]` 里额外清掉"命令行带本程序 browser_profile 的 msedge/chrome"(强杀主进程后的孤儿) |
| R4 | 卸载时**询问**是否保留数据,静默卸载默认保留 | `[Code] CurUninstallStepChanged` |
| R5 | 中文界面、许可页、桌面图标可选、装完启动 | Inno 内置 |
| R6 | 体积小、压缩好 | 安装包约 5 MB(lzma2/max;0.9.0 的 9.4 MB exe 压到 4.8 MB) |
| R7 | 可静默安装/卸载 | 自动更新与批量部署的前提 |
| R8 | 与 GitHub Release 资产命名/校验配合 | `yanhektddl-setup-<版本>.exe` |

## 2. 候选矩阵

| 维度 | Inno Setup 6 | NSIS 3.12(含 `mygo build` 包装) | WiX/MSI | MSIX | Velopack | 便携 zip |
|---|---|---|---|---|---|---|
| R1 免管理员 per-user | ✅ 原生(`PrivilegesRequired=lowest`) | ✅ | ⚠️ per-user MSI 可行但别扭 | ✅ | ✅ | ✅(无需安装) |
| R2 安装时跑外部命令 | ✅ `[Run]` | ✅ `ExecWait` | ❌ 自定义动作需 CA,反模式 | ❌ MSIX 不执行安装脚本 | ✅ 安装钩子 | — |
| R3 卸载前清理进程 | ✅ `[UninstallRun]`+Code | ✅ 脚本 | ⚠️ 需 CA | ⚠️ 无 | ✅ | — |
| R4 卸载询问保留数据 | ✅ `MsgBox` | ✅ `MessageBox` | ⚠️ | ⚠️ | ⚠️ 由应用自己管 | — |
| R5 中文/许可/图标 | ✅ 内置 | ✅ MUI2 | ✅ | ✅ | ⚠️ 少 | — |
| R7 静默安装 | ✅ `/VERYSILENT` | ✅ `/S` | ✅ `msiexec /qn` | ✅ | ✅ | — |
| 内置自动更新 | ❌ | ✅(仅 `mygo build` 生成的那套:签名 + delta) | ❌ | ⚠️(需 App Installer) | ✅(delta) | ❌ |
| 额外工具链 | 1 个 ISCC | 无(mygo 自动下载 NSIS) | WiX SDK | MakeAppx + 证书 | **.NET 8 SDK**(`dotnet tool install -g vpk`) | 无 |
| 与现状的迁移成本 | 0 | 中(脚本 + 老用户) | 高 | 高(证书) | 中高(换安装器) | 0 |
| 维护活跃度 | 活跃 | 活跃(脚本语言古老) | 活跃 | 平台内置 | 活跃(Squirrel 的接替者) | — |

## 3. 逐个评估

### Inno Setup(当前)

- 优点:R1/R3/R4 都是"一行声明";Pascal 脚本能直接 `Exec` PowerShell 清孤儿进程;
  中文语言包齐;`/VERYSILENT` 与脚本里的 `UninstallSilent` 分支正好配合自动更新;
  构建就一条 `ISCC`,CI 与本地同构。
- 缺点:**没有内置自动更新**(要自己写或上 WinSparkle);许可宽松但非标准开源协议
  (可自由分发安装包);SmartScreen 同样按签名算。
- 判断:**保持**。它是本项目当前唯一"零妥协"的选项。

### NSIS(自写 / `mygo build` 生成)

- 自写 NSIS 与 Inno 能力等价,但脚本语言更底层(栈操作、`Section`、宏),
  没有增量收益 → 不值得为它重写一遍。
- `mygo build` 生成的那套 NSIS 才有价值:**顺带得到签名更新、delta、更新窗口**,
  并且安装/卸载入口(开始菜单、设置-应用、卸载器)由框架维护。
- 代价见 §4 路线 B,其中**最硬的一条是 GUI 子系统**:
  `mygo build` 对 Windows 固定加 `-H=windowsgui`(源码 `cmd/mygo/build.go`),
  而本项目 `--fetch/--notify/--version/--from-json` 依赖 stdout,必须补
  `AttachConsole(ATTACH_PARENT_PROCESS)` 并回归计划任务路径。
- 判断:**仅在做自动更新时才考虑**,且先完成前置改造。

### WiX / MSI

- 优点:企业批量部署、`msiexec` 标准化、可靠的回滚。
- 缺点:典型 MSI 是 per-machine(要管理员);per-user MSI 要自造 ICE/属性组合;
  R2/R3 这类"安装时执行外部命令"必须进 CustomAction,而官方文档反复提醒
  CustomAction 应尽量避免(难调试、破坏事务性回滚);
  编写与调试成本远高于两个 exe 安装器。
- 判断:**本项目受众(学生、自装、无管理员)不适用。**

### MSIX

- 优点:现代打包、干净卸载、受管环境友好。
- 缺点:包必须签名(侧载要信任证书),**安装过程不能执行脚本** → R2 做不到,
  只能退化成"首次运行再注册计划任务";`browser_profile`/报告这类"数据写在
  安装目录旁"的习惯也要改成 `%LOCALAPPDATA%`。改动面大、收益小。
- 判断:**不选。**

### Velopack

- 优点:专门做"安装 + 自动更新"的现代框架,Squirrel.Windows / Clowd.Squirrel 的
  继任路线(官方提供迁移指引);delta 用 Zstandard;一条 `vpk pack` 出安装包、
  增量、便携包;生态活跃。
- 缺点:CLI 是 **.NET 8 工具**(`dotnet tool install -g vpk`),本项目目前没有
  .NET 工具链,为一件事引入整条链;它的包管理器/更新模型会取代 Inno,等于
  换安装栈 + 学习新模型;对单个 exe 的 Go 程序属于"杀鸡用牛刀"。
- 判断:**如果将来要跨平台统一更新(Windows + macOS + Linux)再考虑**;当前不选。

### 便携 zip(已有)

保留。它是"不想装东西"的用户和机房环境的兜底,与安装包互不影响。

## 4. 两条可行路线

### 路线 A(推荐):Inno 保持不动 + 自研静默升级

流程:启动后延迟若干分钟(或每天一次)请求
`https://api.github.com/repos/Dayu-L/yanhektddl-mon/releases/latest`
→ 比较 `main.version` → 有新版本则下载 `yanhektddl-setup-<ver>.exe` 到
`%TEMP%` → 校验 SHA-256(GitHub API 的 asset `digest`,或发布时附带
`.sha256` 文件)→ 提示"发现新版本"(可设置里选自动)→ 退出应用
→ `setup.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART` → 重启新版本。

要点:

- 安装前**必须自行退出**(exe 文件被占用时 Inno 无法覆盖);退出走现有
  `quitApp()` 即可,安装器 `[UninstallRun]` 的 taskkill 只在卸载时生效;
- 静默安装会走我们自己的 `UninstallSilent` 分支 → 默认保留数据,行为正确;
- 不做 delta:增量收益对 11 MB 的包意义有限,换来的是复杂度;
- 计划任务指向 exe 路径(安装目录不变),升级后自动继续有效;
- 失败要静默(日志一行),不能因为更新检查失败影响启动。

工作量:更新检查/下载/校验/静默安装/重启 ≈ 1 人日;发布脚本产出
`.sha256` + 设置页开关 ≈ 0.5 人日。

### 路线 B:切 `mygo build`(NSIS + 签名更新 + delta)

前置条件(缺一不可):

1. **控制台**:补 `AttachConsole(ATTACH_PARENT_PROCESS)` + 重开 stdout/stderr,
   回归 `--version / --fetch / --from-json / --install-task` 与计划任务;
2. **老用户迁移**:读 `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall`
   里的旧 Inno 卸载串,`customInit` 阶段 `/VERYSILENT` 静默卸旧版(数据保留),
   再装 NSIS;两级安装器目录不同(`YanhektDDL` vs mygo 的 slug 目录)时尤其要处理;
3. **NSIS 钩子**:`windows.installerInclude` →
   `customInstall`(`ExecWait "$INSTDIR\yanhektddl.exe" --install-task`)、
   `customUnInstallBefore`(taskkill + `--uninstall-task`)、
   `customUnInstall`(询问是否保留数据);
4. **私钥管理**:`mygo keygen` 生成的 `mygo-update.key` 只放发布机/密钥库
   (仓库里只放公钥);丢失即所有在线用户断更;
5. **发布流程改造**:`mygo build -upload`(或手动上传)产出
   `*-setup-<ver>-amd64.exe` + `update-windows-amd64.json` + delta 资产;
   现有 `gh release create` 需要跟着改资产清单。

工作量:3–5 人日 + 一轮"0.9.x(Inno)→ 新版(NSIS)升级"实机验证。

## 5. 与签名无关的那件事

无论选 Inno 还是 NSIS,未签名的安装包在 SmartScreen 下都会提示"未知发布者";
对下载量大的项目,这是比安装器选择更大的摩擦点。可选项:
证书自签(无效)/ OV 代码签名证书 / Azure Trusted Signing(按量,较便宜)。
两条路线都能接签名:`installer.iss` 用 `SignTool=`,mygo 用
`windows.certificate` 或 `windows.signCommand`。

## 6. 建议排期

| 版本 | 安装/分发 | 说明 |
|---|---|---|
| 0.10.x(已发布形态) | Inno 现状 | 先让 mygo 外壳稳定,安装栈不动 |
| 0.11 | Inno + 自研静默升级(路线 A) | 用户价值最大、风险最小的一步 |
| 0.12 及以后 | 视需要再评估路线 B(delta + 统一更新) | 前提是把 §4 的五条前置做完 |

## 7. 附:便携版要不要压缩成 7z / xz

提案是发布时额外给一个 `yanhektddl-<ver>.7z` 或 `yanhektddl-<ver>.exe.xz`。
动机合理(11.03 MiB 的 exe 在校园网/GitHub 上要下好几分钟),但**格式选错了**。

### 7.1 实测(0.10.0 的 exe,11,566,080 字节)

| 形态 | 大小 | 相对原始 | 解压方式 |
|---|---|---|---|
| `yanhektddl-0.10.0.exe`(现状) | 11.03 MiB | 100% | 双击直接跑 |
| `…-portable.zip`(deflate -9) | 4.51 MiB | 41% | **双击;Win7+ 全都行** |
| `…-0.10.0.7z`(LZMA2) | ≈3.5 MiB | ≈32% | Win11 23H2+ 双击;Win10 要装 7-Zip |
| `…-0.10.0.exe.xz`(xz -9) | 3.50 MiB | 32% | 资源管理器不认裸 `.xz`,要 7-Zip 或 `tar -xf` |
| `yanhektddl-setup-0.10.0.exe`(Inno) | 5.36 MiB | 49% | 安装包里就有同一个 exe |

结论:7z/xz 只比 zip 省 **1.0 MiB**(32% vs 41%),换来的是"Win10 用户解不开"
和"双扩展名看着像恶意样本"。

### 7.2 利与弊

- 利:下载体积降到 1/3,弱网/校园网差别明显(50 KB/s 下 4 分钟 → 1.5 分钟);
  顺带能把便携版要用到的 bat 一起塞进压缩包。
- 弊:
  1. **多一步解压**,"下载完打不开"会变成新的 FAQ;`.exe.xz` 尤其坑:
     Windows 资源管理器连 Win11 都只认 `.tar.xz`,不认裸 `.xz`,
     用户得装 7-Zip 或记 `tar -xf`。
  2. `.exe.xz` / `.exe.7z` 这类**双扩展名**是恶意样本的常见形态,部分浏览器与
     杀软会额外提示,收益是 1 MiB,不值。
  3. 将来自动更新要消费发布资产:Go 标准库只有 zip(`archive/zip`、`gzip`、
     `flate`),xz/7z 得引第三方解码器;zip 天生兼容。
  4. 安装包本来就比便携 zip 大不到哪去(5.36 vs 4.51 MiB),"省流量"的收益
     只在便携线路上成立。

### 7.3 建议

1. **要压缩就选 zip**,命名 `yanhektddl-<ver>-portable.zip`,里面放
   `yanhektddl.exe` + 便携 bat + `使用说明.txt`(指向 README)。
   已落地:`build-installer.ps1` 的第 5 步用 .NET `SmallestSize` 打包,构建时一并产出。
2. 资产表维持两个:安装包(推荐)+ 便携 zip。**不要再单列原始 exe**,
   否则同一程序三个下载入口,用户只会更犹豫;真要给脚本/更新器用,
   用安装包或 zip 都够。
3. 若嫌"多一个资产":极端情况下只发安装包(5.36 MiB),README 补一句
   "免管理员安装后把安装目录整体拷走就是便携版"(数据本来就写在 exe 旁)。
   这最省事,但要多解释一句,不如 zip 直观。
4. **不要**用 UPX 压 exe(杀软误报、破坏 Authenticode 签名),也**不要**
   用 7z 自解压 SFX(形似恶意样本,SmartScreen 更凶)。
5. 发布流程改动很小:`build-installer.ps1` 末尾用
   `python -c "import zipfile..."`(或 `Compress-Archive`,体积略大)打 zip,
   `gh release create` 资产换成 zip,notes 下载表加一行;顺手把
   SHA-256 写进 notes。

压缩与自动更新互不影响:路线 A 的更新器下载的是**安装包**,不是便携包。

### 7.4 打 zip 不需要外部程序

三种零依赖做法都实测过(同一个 11.03 MiB 的 exe):

| 方式 | 产物大小 | 耗时 | 说明 |
|---|---|---|---|
| `Compress-Archive`(pwsh 内置) | 4,856,296 B(4.63 MiB) | 0.9 s | 压缩级别固定 Optimal,比下面的略大 2.6% |
| `[IO.Compression.ZipFile]::CreateFromDirectory(..., SmallestSize, ...)` | 4,733,142 B(4.51 MiB) | 0.7 s | **推荐**:deflate 最高级,等同 `python zipfile -9`(4,731,997 B) |
| `go run` 一个 `archive/zip` + `flate.BestCompression` 小工具 | ≈4.73 MB | 多一次编译 | 仓库是 Go,但构建脚本是 PowerShell,没必要多跑一趟 |
| `7z.exe` | — | — | **只有坚持出 .7z(LZMA2,3.5 MiB)才需要**;这正是本文不推荐 .7z 的原因之一 |

推荐的构建片段(在 `build-installer.ps1` 末尾):

```powershell
Add-Type -AssemblyName System.IO.Compression.FileSystem
$staging = Join-Path $env:TEMP "ddl-portable-$Version"
New-Item -ItemType Directory $staging -Force | Out-Null
Copy-Item (Join-Path $root "build\yanhektddl.exe") (Join-Path $staging "yanhektddl.exe")
Copy-Item (Join-Path $root "scripts\*.bat") $staging
[System.IO.Compression.ZipFile]::CreateFromDirectory(
  $staging, (Join-Path $dist "yanhektddl-$Version-portable.zip"),
  [System.IO.Compression.CompressionLevel]::SmallestSize, $false,
  [System.Text.Encoding]::UTF8)   # 中文文件名(bat)按 UTF-8 标记,Win10+ 与 7-Zip 都认
```

一个必须避开的坑:**zip 里不要用 LZMA / BZip2**。`python zipfile.ZIP_LZMA` 能压到
3.49 MiB,但 Windows 的 zip 栈只支持 deflate/store,实测解压直接报
`The archive entry was compressed using LZMA and is not supported`。
zip 必须是 deflate 或 store。

顺带:资源管理器解压会给解出的 exe 打 Mark-of-the-Web,与直接下载 exe 一样,
不会让 SmartScreen 变严也不会变松。

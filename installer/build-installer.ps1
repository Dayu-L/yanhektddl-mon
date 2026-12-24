# 构建 Windows 发布物:
#   dist\yanhektddl-setup-<版本>.exe          安装包(Inno Setup)
#   dist\yanhektddl-<版本>-portable.zip       便携版(单 exe + 便携脚本,deflate 最高级)
# 用法:pwsh installer\build-installer.ps1 [-Version 0.4.0]
param([string]$Version = "0.11.0")

$ErrorActionPreference = "Stop"
# 脚本位于 installer\ 子目录,项目根目录是其父目录
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root

# 1) 找 ISCC(Inno Setup 编译器)
$iscc = @(
    "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe",
    "C:\Program Files (x86)\Inno Setup 6\ISCC.exe",
    "C:\Program Files\Inno Setup 6\ISCC.exe",
    "C:\Program Files\Inno Setup 7\ISCC.exe"
) | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $iscc) {
    $cmd = Get-Command iscc -ErrorAction SilentlyContinue
    if ($cmd) { $iscc = $cmd.Source }
}
if (-not $iscc) {
    Write-Host "未找到 Inno Setup,正在经 winget 安装 Inno Setup 6 …" -ForegroundColor Yellow
    winget install --id JRSoftware.InnoSetup -e --accept-source-agreements --accept-package-agreements
    $iscc = @(
        "C:\Program Files (x86)\Inno Setup 6\ISCC.exe",
        "C:\Program Files\Inno Setup 6\ISCC.exe"
    ) | Where-Object { Test-Path $_ } | Select-Object -First 1
    if (-not $iscc) { throw "Inno Setup 安装失败,请手动安装后重试" }
}

# 2) 生成 exe 图标资源(rsrc -> rsrc.syso,go build 自动打入)
$ico = Join-Path $root "assets\app.ico"
if (Test-Path $ico) {
    $rsrc = Join-Path $env:USERPROFILE "go\bin\rsrc.exe"
    if (-not (Test-Path $rsrc)) {
        Write-Host ">> go install rsrc" -ForegroundColor Cyan
        go install github.com/akavel/rsrc@latest
    }
    if (Test-Path $rsrc) {
        & $rsrc -ico $ico -o (Join-Path $root "rsrc.syso")
        Write-Host ">> 已生成 rsrc.syso(应用图标)" -ForegroundColor Cyan
    }
}

# 3) 构建 Go 主程序
New-Item -ItemType Directory -Force -Path (Join-Path $root "build") | Out-Null
Write-Host ">> go build yanhektddl.exe" -ForegroundColor Cyan
go build -trimpath -ldflags "-s -w -X main.version=$Version" -o (Join-Path $root "build\yanhektddl.exe") .
if ($LASTEXITCODE -ne 0) { throw "go build 失败" }

# 4) 编译安装包
Write-Host ">> ISCC installer.iss (v$Version)" -ForegroundColor Cyan
& $iscc "/DMyAppVersion=$Version" (Join-Path $PSScriptRoot "installer.iss") | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Inno Setup 编译失败" }

$out = Join-Path $root "dist\yanhektddl-setup-$Version.exe"

# 5) 便携版 zip:单 exe + 便携脚本 + 说明。
#    用 .NET 自带的 deflate 最高级(SmallestSize),不依赖 7z.exe;体积约为 exe 的 41%。
#    注意:zip 条目必须 deflate/store,不能用 LZMA/BZip2 —— Windows 的资源管理器
#    与 Expand-Archive 都不认,用户会"下载完打不开"。
Write-Host ">> 打包便携版 zip" -ForegroundColor Cyan
Add-Type -AssemblyName System.IO.Compression.FileSystem
$staging = Join-Path $env:TEMP "yanhektddl-portable-$Version"
if (Test-Path $staging) { Remove-Item $staging -Recurse -Force }
New-Item -ItemType Directory -Force -Path $staging | Out-Null
Copy-Item (Join-Path $root "build\yanhektddl.exe") (Join-Path $staging "yanhektddl.exe")
Get-ChildItem (Join-Path $root "scripts") -Filter *.bat -ErrorAction SilentlyContinue |
    Copy-Item -Destination $staging -Force

$readme = @"
延河课堂 DDL 便携版 v$Version

1. 双击 yanhektddl.exe 即可使用(无需安装;首次运行会打开登录向导)。
2. 想要桌面快捷方式:双击「创建桌面快捷方式.bat」。
3. 不想用了:先在托盘右键「退出」,再双击「卸载.bat」清理计划任务与快捷方式,
   最后把整个文件夹删掉即可。
4. 登录会话、课程与作业数据都只保存在本文件夹内,不会上传任何服务器。
5. 完整说明与更新:https://github.com/Dayu-L/yanhektddl-mon

运行环境:Windows 10/11 64 位;窗口需要 Microsoft Edge WebView2 运行时
(Win11 自带),抓取数据用系统自带的 Microsoft Edge。
"@
# 与 scripts/*.bat 保持一致:GBK + CRLF,老版记事本/cmd type 都不会乱码
[IO.File]::WriteAllText((Join-Path $staging "使用说明.txt"), ($readme -replace "`n", "`r`n"),
    [Text.Encoding]::GetEncoding(936))

$zip = Join-Path $root "dist\yanhektddl-$Version-portable.zip"
if (Test-Path $zip) { Remove-Item $zip -Force }
[IO.Compression.ZipFile]::CreateFromDirectory($staging, $zip,
    [IO.Compression.CompressionLevel]::SmallestSize, $false, [Text.Encoding]::UTF8)
if ($LASTEXITCODE -ne 0) { throw "便携版 zip 打包失败" }
Remove-Item $staging -Recurse -Force

Write-Host ("完成:{0}" -f $out) -ForegroundColor Green
Write-Host ("完成:{0}({1:N2} MiB)" -f $zip, ((Get-Item $zip).Length / 1MB)) -ForegroundColor Green

; 延河课堂 DDL —— Inno Setup 安装包脚本
; 构建:.\\build-installer.ps1(内部调用 ISCC 编译本文件)
;
; 设计要点:
;   - PrivilegesRequired=lowest:无需 UAC/管理员,普通用户双击即装
;   - 安装到 {localappdata}\Programs\YanhektDDL(Chrome 式用户目录,
;     用户可写 -> 运行数据(browser_profile/ 报告)可直接放在 exe 旁)
;   - 注册标准"应用与功能"卸载入口;卸载时自动停进程、删计划任务
;   - 卸载后保留登录数据与报告,由用户确认后手动删除(隐私自决)

#define MyAppName "延河课堂 DDL"
; 版本号可由 build-installer.ps1 经 /D 传入,缺省 0.4.0
#ifndef MyAppVersion
#define MyAppVersion "0.11.0"
#endif
#define MyAppPublisher "Dayu-L"
#define MyAppExeName "yanhektddl.exe"

[Setup]
AppId={{7F2A8B1C-9D3E-4A55-BC07-ED41A9C2D6E4}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
UninstallDisplayName={#MyAppName}
DefaultDirName={localappdata}\Programs\YanhektDDL
PrivilegesRequired=lowest
DisableProgramGroupPage=yes
WizardStyle=modern
OutputDir=..\dist
OutputBaseFilename=yanhektddl-setup-{#MyAppVersion}
Compression=lzma2/max
SolidCompression=yes
ArchitecturesInstallIn64BitMode=x64compatible
LicenseFile=..\LICENSE
SetupIconFile=..\assets\app.ico
UninstallDisplayIcon={app}\app.ico

[Languages]
Name: "chinese"; MessagesFile: "ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式(&D)"; Flags: checkedonce

[Files]
Source: "..\build\yanhektddl.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\assets\app.ico"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; IconFilename: "{app}\app.ico"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; IconFilename: "{app}\app.ico"; Tasks: desktopicon

[Run]
; 安装完成后启动(复选框)
Filename: "{app}\{#MyAppExeName}"; Description: "启动 {#MyAppName}"; \
  Flags: nowait postinstall skipifsilent

[UninstallRun]
; 计划任务直接删(不依赖 exe 还能正常启动);进程与孤儿浏览器由 [Code] 清理
Filename: "schtasks"; Parameters: "/Delete /TN YanhektDDLMonitor /F"; Flags: runhidden; RunOnceId: "DelTask"

[UninstallDelete]
; 登录数据(下述 [Code] 会询问)除外,只自动删程序日志
Type: files; Name: "{app}\server.log"

[Code]
// 停掉本目录的主程序 + 占用本目录 browser_profile 的抓取浏览器。
// 先 --quit 优雅退出;再按可执行文件路径精确兜底强杀(避免误杀其它目录的便携版),
// 顺带清掉强杀主程序后遗留的孤儿 Edge,并等进程退出后返回,避免删数据时仍被文件锁。
procedure KillAppAndStaleBrowsers;
var
  rc: Integer;
  killScript: string;
  ps1: string;
begin
  if FileExists(ExpandConstant('{app}\{#MyAppExeName}')) then
    Exec(ExpandConstant('{app}\{#MyAppExeName}'), '--quit', '', SW_HIDE,
      ewWaitUntilTerminated, rc);

  killScript :=
    'param([string]$AppDir)' + #13#10 +
    '$exe = Join-Path $AppDir "yanhektddl.exe"' + #13#10 +
    '$prof = Join-Path $AppDir "browser_profile"' + #13#10 +
    'Get-CimInstance Win32_Process | Where-Object {' + #13#10 +
    '  ($_.Name -eq "yanhektddl.exe" -and $_.ExecutablePath -ieq $exe) -or' + #13#10 +
    '  (($_.Name -eq "msedge.exe" -or $_.Name -eq "chrome.exe") -and $_.CommandLine -like ("*" + $prof + "*"))' + #13#10 +
    '} | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue; Wait-Process -Id $_.ProcessId -Timeout 3 -ErrorAction SilentlyContinue }' + #13#10;
  ps1 := ExpandConstant('{tmp}\yanhekt-kill.ps1');
  if SaveStringToFile(ps1, killScript, False) then
  begin
    Exec('powershell.exe',
      '-NoProfile -ExecutionPolicy Bypass -File "' + ps1 + '" "' + ExpandConstant('{app}') + '"',
      '', SW_HIDE, ewWaitUntilTerminated, rc);
    DeleteFile(ps1);
  end;
end;

// 覆盖安装/升级前先停旧版本,避免托盘程序占住 exe 导致替换失败
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  KillAppAndStaleBrowsers;
  Result := '';
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep <> usUninstall then exit;
  KillAppAndStaleBrowsers;
  // 静默卸载(/VERYSILENT)不弹窗,默认保留数据
  if UninstallSilent then exit;
  if MsgBox('是否保留用户数据?'
      + #13#10 + '保留:browser_profile(登录会话)、settings.json(设置/凭据)、ddl_data.json、ddl_report.*(推荐)'
      + #13#10 + '删除:以上全部数据一并清除,卸载后不残留任何数据',
      mbConfirmation, MB_YESNO) = IDNO then
  begin
    DelTree(ExpandConstant('{app}\browser_profile'), True, True, True);
    DeleteFile(ExpandConstant('{app}\ddl_data.json'));
    DeleteFile(ExpandConstant('{app}\ddl_report.md'));
    DeleteFile(ExpandConstant('{app}\ddl_report.csv'));
    DeleteFile(ExpandConstant('{app}\settings.json'));
    DeleteFile(ExpandConstant('{app}\login_status.json'));
    DeleteFile(ExpandConstant('{app}\ignored.json'));
    DeleteFile(ExpandConstant('{app}\autologin_state.json'));
    DelTree(ExpandConstant('{localappdata}\YanhektDDL'), True, True, True);
  end;
end;

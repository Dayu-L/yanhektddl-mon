@echo off
rem NOTE: keep ANSI(GBK)+CRLF; do NOT re-save as UTF-8.
title 延河课堂 DDL - 清理计划任务与快捷方式
echo ============================================================
echo  将执行以下清理:
echo    1. 退出本目录正在运行的 yanhektddl.exe 及其抓取浏览器
echo    2. 删除每日 9:00 巡检计划任务
echo    3. 删除桌面快捷方式
echo ============================================================
set /p CONFIRM=确认清理请输入 y 回车:
if /i not "%CONFIRM%"=="y" (
  echo 已取消,未做任何更改。
  pause
  exit /b 0
)
if exist "%~dp0yanhektddl.exe" (
  "%~dp0yanhektddl.exe" --quit >nul 2>&1
)
set "APP_DIR=%~dp0"
powershell -NoProfile -Command "$app = $env:APP_DIR.TrimEnd('\'); $exe = Join-Path $app 'yanhektddl.exe'; $prof = Join-Path $app 'browser_profile'; Get-CimInstance Win32_Process | Where-Object { ($_.Name -eq 'yanhektddl.exe' -and $_.ExecutablePath -ieq $exe) -or (($_.Name -eq 'msedge.exe' -or $_.Name -eq 'chrome.exe') -and $_.CommandLine -like ('*' + $prof + '*')) } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue; Wait-Process -Id $_.ProcessId -Timeout 3 -ErrorAction SilentlyContinue }" >nul 2>&1
schtasks /Delete /TN YanhektDDLMonitor /F >nul 2>&1
del "%USERPROFILE%\Desktop\延河课堂DDL.lnk" >nul 2>&1
echo.
echo 清理完成。登录会话、设置与报告都在本目录,确认无需保留后
echo 手动删除整个文件夹即可彻底清除:
echo   %~dp0
echo.
pause

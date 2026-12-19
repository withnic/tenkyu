@echo off
rem Double-click to build the tenkyu portable into dist\.
where pwsh >nul 2>nul
if %errorlevel%==0 (set "PS=pwsh") else (set "PS=powershell")
%PS% -NoProfile -ExecutionPolicy Bypass -File "%~dp0build.ps1" -Target portable
set "RC=%errorlevel%"
if not "%RC%"=="0" echo. & echo FAILED (exit code %RC%)
pause
exit /b %RC%

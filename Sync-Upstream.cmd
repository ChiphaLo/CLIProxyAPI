@echo off
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0Sync-Upstream.ps1" -Push
set "result=%errorlevel%"
pause
exit /b %result%

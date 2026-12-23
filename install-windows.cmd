@echo off
setlocal
if not "%~1"=="" goto script
if exist "%~dp0media\ChatGPT-*.msix" goto script
"%~dp0AIBJ Codex Connect.exe"
exit /b %ERRORLEVEL%

:script
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -File "%~dp0install-windows.ps1" %*
set "result=%ERRORLEVEL%"
if not "%result%"=="0" pause
exit /b %result%

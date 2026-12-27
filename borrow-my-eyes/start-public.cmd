@echo off
setlocal
cd /d "%~dp0"
chcp 65001 >nul
call npm.cmd --prefix web run build || goto failed
go run ./cmd/launcher --tunnel
if not errorlevel 1 exit /b 0
:failed
pause
exit /b 1

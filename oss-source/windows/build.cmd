@echo off
setlocal
cd /d "%~dp0.."
powershell -NoLogo -NoProfile -File tools/build-windows.ps1 %*
exit /b %errorlevel%

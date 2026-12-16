@echo off
setlocal
cd /d "%~dp0"
set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
if not exist dist mkdir dist
go build -trimpath -ldflags="-s -w -H windowsgui" -o dist\OpenCode-Studio-Go-0.14.2-dev.exe .
if errorlevel 1 exit /b 1
echo Build complete: dist\OpenCode-Studio-Go-0.14.2-dev.exe

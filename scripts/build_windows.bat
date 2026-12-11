@echo off
setlocal
cd /d "%~dp0.."
rem Preserve other platform builds when compiling on Windows.
if not exist "dist\bin" mkdir "dist\bin"
go version || exit /b 1
rem The Git tag is the only release version source; source ZIPs build as 0.0.0-dev.
set "JEYVO_BUILD_VERSION="
for /f "usebackq delims=" %%V in (`python scripts\version.py --build`) do set "JEYVO_BUILD_VERSION=%%V"
if not defined JEYVO_BUILD_VERSION (
  echo Could not resolve version. Install Python 3. 1>&2
  exit /b 1
)
set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
go build -trimpath -buildvcs=false -ldflags "-s -w -H windowsgui -X main.version=%JEYVO_BUILD_VERSION%" -o dist\bin\Jeyvo.exe .\cmd\jeyvo || exit /b 1
echo Ready: dist\bin\Jeyvo.exe ^(tray, server, media^)

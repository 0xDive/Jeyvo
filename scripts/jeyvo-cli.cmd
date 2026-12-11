@echo off
REM Run the single Windows GUI-subsystem EXE synchronously, including its exit code.
REM Usage: scripts\jeyvo-cli.cmd media --input video.mp4 --output-dir converted
setlocal
set "APP=%~dp0..\dist\bin\Jeyvo.exe"
if not exist "%APP%" set "APP=%~dp0Jeyvo.exe"
if not exist "%APP%" (echo Jeyvo.exe not found. 1>&2 & exit /b 1)
start "" /wait "%APP%" %*
exit /b %errorlevel%

@echo off
rem Switch the console to UTF-8; otherwise any non-ASCII text in this file may be garbled in a GBK terminal.
chcp 65001 >nul 2>&1
rem ARTEX supervisor startup script (Windows)
rem
rem Usage:
rem   start.bat                  Run in foreground (Ctrl-C to stop)
rem   start.bat -addr :9000      Pass additional arguments unchanged to artex
rem
rem Its only job is to start artex.exe and decide whether to restart it based on its exit code.
rem
rem   0      Normal user stop       -> exit loop
rem   75     Program requested restart -> restart immediately (the page requested an update or rollback)
rem   Other  Crash                  -> restart with backoff (1->2->4...up to 60 seconds)
rem
rem Downloads, SHA256 verification, and replacement are handled by artex itself at startup
rem (selfupdate package). This script stays simple; see the notes at the top of start.sh.

setlocal enabledelayedexpansion
cd /d "%~dp0"

set "BIN=artex.exe"
if not exist "%BIN%" (
	echo [artex] Executable not found: %BIN% 1>&2
	exit /b 1
)

set "RESTART_CODE=75"
set "MAX_DELAY=60"
set /a delay=1

:loop
"%BIN%" %*
set "code=!ERRORLEVEL!"

if "!code!"=="0" (
	echo [artex] Exited normally
	exit /b 0
)

if "!code!"=="%RESTART_CODE%" (
	rem Update/rollback is ready; artex completes replacement at startup after relaunch.
	echo [artex] Restart requested (applying new version)...
	set /a delay=1
	goto loop
)

echo [artex] Exited abnormally ^(code=!code!^), restarting in !delay!s 1>&2
rem timeout may fail in redirected consoles; use ping as a fallback (N seconds requires N+1 pings).
set /a pings=!delay!+1
ping -n !pings! 127.0.0.1 >nul 2>&1
set /a delay=!delay!*2
if !delay! gtr %MAX_DELAY% set /a delay=%MAX_DELAY%
goto loop

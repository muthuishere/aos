@echo off
rem The real aos browser-ext server on Windows: start, share, idle stop,
rem uninstall. Opens no window, starts no browser, needs no focus; its files
rem are in a temp folder. Expects aos.exe, browserext.test.exe and
rem appbridge.test.exe next to it (see README.md).
setlocal
set AOS_NO_SKILL_AUTOINSTALL=1
set AOS_BROWSER_EXT_PROGRAM=%~dp0aos.exe
"%~dp0appbridge.test.exe" -test.v > "%~dp0browserext-results.txt" 2>&1
set first=%errorlevel%
"%~dp0browserext.test.exe" -test.v -test.run TestServerProcess >> "%~dp0browserext-results.txt" 2>&1
set second=%errorlevel%
type "%~dp0browserext-results.txt"
if not %first%==0 exit /b %first%
exit /b %second%

@echo off
rem Live Windows check: run in a desktop session with show.exe next to this
rem file (build it on any OS, see README.md).
setlocal
set AOS_NO_SKILL_AUTOINSTALL=1
"%~dp0show.exe" %*
exit /b %ERRORLEVEL%

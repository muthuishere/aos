@echo off
rem Live check of aos env: run with aos.exe and env.exe next to this file
rem (build them on any OS, see README.md). -global needs an administrator.
setlocal
set AOS_NO_SKILL_AUTOINSTALL=1
"%~dp0env.exe" %*
exit /b %ERRORLEVEL%

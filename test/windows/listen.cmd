@echo off
rem Live Windows check of built-in speech (aos listen --engine=os): run with
rem listen.exe next to this file, then speak for 5 seconds. Paste the output back.
rem   listen.cmd [language] [seconds]
setlocal
"%~dp0listen.exe" %*
exit /b %ERRORLEVEL%

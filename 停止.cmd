@echo off
call "%~dp0gateway.cmd" stop-all
if errorlevel 1 pause

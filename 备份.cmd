@echo off
call "%~dp0gateway.cmd" backup
if errorlevel 1 pause

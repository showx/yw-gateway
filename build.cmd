@echo off
call "%~dp0gateway.cmd" build
if errorlevel 1 pause

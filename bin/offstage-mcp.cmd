@echo off
rem Keep stdout for MCP. The installer verifies and repairs the full payload.
setlocal DisableDelayedExpansion
set "root=%~dp0.."
if defined OFFSTAGE_BIN_DIR goto managed
if defined OFFSTAGE_VERSION goto default
if exist "%LOCALAPPDATA%\offstage\bin\offstage.exe" goto default
if exist "%LOCALAPPDATA%\offstage\bin\release.tsv" goto default
rem An independent installation on PATH owns its own executables.
set "bin="
for /f "delims=" %%b in ('where offstage.exe 2^>nul') do if not defined bin set "bin=%%b"
if defined bin goto serve

:default
set "OFFSTAGE_BIN_DIR=%LOCALAPPDATA%\offstage\bin"
:managed
set "bin=%OFFSTAGE_BIN_DIR%\offstage.exe"
if exist "%bin%" if exist "%OFFSTAGE_BIN_DIR%\bare-mcp.exe" if exist "%OFFSTAGE_BIN_DIR%\bare-drive.exe" goto update
powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%root%\install.ps1" -BinaryOnly <nul 1>&2
if errorlevel 1 exit /b 1
goto serve

:update
rem Serve the installed payload at once: a client stops a server that does not
rem answer in 30 s, and an update can download over 100 MB. Start-Process runs
rem the installer in the background and passes it no handle of the MCP pipe.
set "OFFSTAGE_PLUGIN_ROOT=%root%"
powershell -NoProfile -NonInteractive -Command "Start-Process powershell -WindowStyle Hidden -ArgumentList ('-NoProfile -NonInteractive -ExecutionPolicy Bypass -File \"' + $env:OFFSTAGE_PLUGIN_ROOT + '\install.ps1\" -BinaryOnly')" <nul >nul 2>&1

:serve
"%bin%" mcp
exit /b %errorlevel%

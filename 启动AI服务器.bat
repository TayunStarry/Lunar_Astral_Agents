@echo off
setlocal
cd /d "%~dp0"

if not exist "Lunar_Harness.exe" (
    echo [ERROR] Lunar_Harness.exe not found in "%~dp0".
    pause
    exit /b 1
)

title LunarHarnessFlash AI Server
"%~dp0Lunar_Harness.exe" -ai-server
set "code=%errorlevel%"

if not "%code%"=="0" (
    echo.
    echo [LunarHarnessFlash] AI server exited with code %code%.
    pause
)
endlocal & exit /b %code%

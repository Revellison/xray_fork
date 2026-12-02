@echo off
rem Builds the fork for Windows, Linux and Android into build_assets\.
rem Double-click it, or run "build.bat nopause" from a terminal.
rem Needs Go; Android also needs the NDK (Android Studio: SDK Manager, SDK Tools, NDK).
rem Flags match .github/workflows/fork-release.yml.
setlocal EnableExtensions
cd /d "%~dp0"

set "FAILED="
set "OUT=build_assets"

where go >nul 2>nul
if errorlevel 1 (
    echo ERROR: Go is not installed or not in PATH. Get it from https://go.dev/dl/
    set "FAILED=1"
    goto :end
)

set "SHA=local"
for /f %%i in ('git rev-parse --short^=7 HEAD 2^>nul') do set "SHA=%%i"
set "LDFLAGS=-X github.com/xtls/xray-core/core.build=fork-%SHA% -s -w -buildid="

call :find_ndk

call :build windows amd64 xray.exe
call :build windows arm64 xray.exe
call :build linux amd64 xray
call :build linux arm64 xray
call :build_android arm64 aarch64-linux-android24
call :build_android amd64 x86_64-linux-android24

:end
echo.
if defined FAILED (
    echo DONE WITH ERRORS, see above.
) else (
    echo ALL DONE. Binaries are in "%CD%\%OUT%"
)
if /i not "%~1"=="nopause" pause
if defined FAILED exit /b 1
exit /b 0

:build
set "GOOS=%1"
set "GOARCH=%2"
set "CGO_ENABLED=0"
echo [%1-%2] building...
go build -o "%OUT%\%1-%2\%3" -trimpath -buildvcs=false -gcflags="all=-l=4" -ldflags="%LDFLAGS%" ./main
if errorlevel 1 (
    echo [%1-%2] FAILED
    set "FAILED=1"
) else (
    echo [%1-%2] OK: %OUT%\%1-%2\%3
)
exit /b 0

:build_android
if not defined NDK_BIN (
    echo [android-%1] FAILED: Android NDK not found. Install it or set ANDROID_NDK_HOME.
    set "FAILED=1"
    exit /b 0
)
set "GOOS=android"
set "GOARCH=%1"
set "CGO_ENABLED=1"
set CC="%NDK_BIN%\clang.exe" --target=%2
echo [android-%1] building...
go build -o "%OUT%\android-%1\xray" -trimpath -buildvcs=false -gcflags="all=-l=4" -ldflags="%LDFLAGS% -checklinkname=0 -extldflags=-Wl,--pack-dyn-relocs=android" ./main
if errorlevel 1 (
    echo [android-%1] FAILED
    set "FAILED=1"
) else (
    echo [android-%1] OK: %OUT%\android-%1\xray
)
exit /b 0

:find_ndk
set "NDK_BIN="
for %%d in ("%ANDROID_NDK_HOME%" "%ANDROID_NDK_ROOT%") do call :try_ndk "%%~d"
if defined NDK_BIN exit /b 0
rem Several versions may be installed: the last one found wins.
for %%s in ("%ANDROID_HOME%" "%ANDROID_SDK_ROOT%" "%LOCALAPPDATA%\Android\Sdk") do (
    if not "%%~s"=="" if exist "%%~s\ndk" for /d %%v in ("%%~s\ndk\*") do call :try_ndk "%%~v"
)
exit /b 0

:try_ndk
if "%~1"=="" exit /b 0
if exist "%~1\toolchains\llvm\prebuilt\windows-x86_64\bin\clang.exe" set "NDK_BIN=%~1\toolchains\llvm\prebuilt\windows-x86_64\bin"
exit /b 0

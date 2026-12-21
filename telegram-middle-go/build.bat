@echo OFF
REM Build opsbot-server.exe (Go middle server)
REM Usage:
REM   build.bat
REM   build.bat web
REM   build.bat -o dist\opsbot-server.exe

setlocal EnableExtensions EnableDelayedExpansion
cd /d "%~dp0"
if errorlevel 1 (
  echo [build] cannot cd to script directory
  goto :fail
)

set "PAUSE_AT_END=0"
echo.%cmdcmdline% | "%SystemRoot%\System32\findstr.exe" /I /C:"%~nx0" >nul 2>nul
if not errorlevel 1 set "PAUSE_AT_END=1"

set "GO_BIN="
if exist "D:\Tools\Go\bin\go.exe" set "GO_BIN=D:\Tools\Go\bin\go.exe"
if not defined GO_BIN if exist "D:\tools\go1.27\bin\go.exe" set "GO_BIN=D:\tools\go1.27\bin\go.exe"
if not defined GO_BIN (
  for /f "delims=" %%G in ('where go 2^>nul') do (
    if not defined GO_BIN set "GO_BIN=%%G"
  )
)
if not defined GO_BIN (
  echo [build] go not found. Install Go or add it to PATH.
  goto :fail
)

set "OUT=%~dp0dist\opsbot-server.exe"
set "DO_WEB=0"

:parse_args
if "%~1"=="" goto :args_done
if /I "%~1"=="web" (
  set "DO_WEB=1"
  shift /1
  goto :parse_args
)
if /I "%~1"=="-o" (
  if "%~2"=="" (
    echo [build] -o needs an output path
    goto :fail
  )
  set "OUT=%~f2"
  shift /1
  shift /1
  goto :parse_args
)
echo [build] unknown arg: %~1
echo         usage: build.bat [web] [-o path]
goto :fail

:args_done
if "!DO_WEB!"=="1" (
  echo [build] building admin web ...
  if not exist "web\package.json" (
    echo [build] missing web\package.json
    goto :fail
  )
  pushd web
  call npm run build
  if errorlevel 1 (
    popd
    echo [build] web build failed
    goto :fail
  )
  popd
)

for %%I in ("!OUT!") do (
  if not "%%~dpI"=="" if not exist "%%~dpI" mkdir "%%~dpI"
)

echo [build] "!GO_BIN!" build -o "!OUT!" .\cmd\server
"!GO_BIN!" build -o "!OUT!" .\cmd\server
if errorlevel 1 (
  echo [build] compile failed
  echo [build] if the exe is locked, stop the running opsbot-server and retry.
  goto :fail
)

for %%I in ("!OUT!") do (
  echo [build] OK  %%~fI  ^(%%~zI bytes^)
)
goto :ok

:ok
if "!PAUSE_AT_END!"=="1" pause
endlocal
exit /b 0

:fail
if "!PAUSE_AT_END!"=="1" pause
endlocal
exit /b 1

@echo off
chcp 65001 >nul
REM (不使用延迟变量，避免 ! 被吞)
cd /d "%~dp0"
title JJ助手 · 启动

echo ==========================================
echo            JJ象棋助手 · 一键启动
echo ==========================================
echo.

REM ---------- 0. 结束已在运行的旧实例（避免端口 8899/8900 占用） ----------
powershell -NoProfile -ExecutionPolicy Bypass -Command "$p = Get-Process chessmaster -ErrorAction SilentlyContinue; if ($p) { Write-Host '[!] 发现已在运行的实例，正在关闭...'; $p | ForEach-Object { $_.CloseMainWindow() | Out-Null }; Start-Sleep -Seconds 4; Get-Process chessmaster -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep -Seconds 2 }" 2>nul

REM ---------- 1. 环境自检 ----------
if not exist "chessmaster.exe" (
    echo [x] 未找到 chessmaster.exe，请把本脚本放在程序目录下运行
    pause & exit /b 1
)
if not exist "ca.crt" (
    echo [!] 未找到 ca.crt：首次运行会自动生成，生成后再执行 install_cert.bat 安装信任
    echo.
)
powershell -NoProfile -ExecutionPolicy Bypass -Command "if (-not (Get-ChildItem Cert:\CurrentUser\Root | Where-Object { $_.Subject -like '*ChessMaster MITM CA*' })) { Write-Host '[!] 根证书未安装：微信里的 HTTPS 会解密失败，请右键 install_cert.bat -> 以管理员身份运行' }" 2>nul
if not exist "sounds\win.wav" echo [!] 未找到 sounds\win.wav，对局结束不会有胜利音效

REM ---------- 2. 启动 ----------
echo [1/3] 启动代理(8899) + 推荐引擎 + Web面板(8900)...
start "" "chessmaster.exe" -proxy :8899 -logdir logs

echo [2/3] 等待面板就绪（最多 25 秒）...
powershell -NoProfile -ExecutionPolicy Bypass -Command "$ok=$false; for($i=0;$i -lt 25;$i++){ try { $r=Invoke-WebRequest -Uri 'http://127.0.0.1:8900/' -UseBasicParsing -TimeoutSec 2 -ErrorAction Stop; if($r.StatusCode -eq 200){$ok=$true;break} } catch {}; Start-Sleep -Seconds 1 }; if($ok){ exit 0 } else { exit 1 }"
if errorlevel 1 (
    echo.
    echo [x] 面板未就绪，启动可能失败。请查看刚弹出的程序窗口里的报错
    echo     常见原因：端口 8899/8900 被占用、pikafish 引擎文件缺失
    pause & exit /b 1
)

echo [3/3] 打开棋盘面板...
start "" "http://127.0.0.1:8900"

echo.
echo ------------------------------------------
echo  启动完成。请按这个顺序操作：
echo    1. 把微信里的 JJ象棋 小程序【彻底关掉】
echo    2. 重新打开小程序，进到大堂
echo    3. 进对局落子，面板即显示局面 + 推荐箭头
echo.
echo  关键：必须"先开本工具，再重开小程序"，
echo        旧的对局连接不会改走代理，抓不到数据。
echo ------------------------------------------
echo.
echo 本窗口可以关闭，不影响程序运行。按任意键退出...
pause >nul
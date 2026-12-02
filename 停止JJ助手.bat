@echo off
chcp 65001 >nul
cd /d "%~dp0"
title JJ助手 · 停止

echo ==========================================
echo            JJ象棋助手 · 一键停止
echo ==========================================
echo.

echo [1/2] 停止 chessmaster.exe（先尝试正常退出，以便自动还原代理）...
taskkill /IM chessmaster.exe >nul 2>&1
ping -n 6 127.0.0.1 >nul
taskkill /F /IM chessmaster.exe >nul 2>&1
ping -n 3 127.0.0.1 >nul

echo [2/2] 还原系统代理（关闭代理，服务器指回 127.0.0.1:7890）...
powershell -NoProfile -ExecutionPolicy Bypass -Command "$k='HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'; Set-ItemProperty -Path $k -Name ProxyEnable -Value 0 -Type DWord; Set-ItemProperty -Path $k -Name ProxyServer -Value '127.0.0.1:7890'; Write-Host ('    ProxyEnable=' + (Get-ItemProperty -Path $k).ProxyEnable + '  ProxyServer=' + (Get-ItemProperty -Path $k).ProxyServer)"

echo.
echo 检查残留...
powershell -NoProfile -ExecutionPolicy Bypass -Command "$p=Get-Process chessmaster, pikafish-avx2 -ErrorAction SilentlyContinue; if($p){ $p | ForEach-Object { Write-Host ('    [!] 仍在运行: ' + $_.ProcessName + ' PID ' + $_.Id) } } else { Write-Host '    进程已全部退出' }; $l=(Get-NetTCPConnection -LocalPort 8899 -State Listen -ErrorAction SilentlyContinue); if($l){ Write-Host '    [!] 8899 端口仍被占用' } else { Write-Host '    8899 端口已释放' }"

echo.
echo 已停止。系统代理已关闭（还原为你原来的配置）。
echo.
echo 注意：如果之前强杀过进程导致代理没还原，本脚本第 2 步同样能修好。
pause >nul
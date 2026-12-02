<img width="1510" height="1080" alt="dcb8235fccb11e040ad392e5c10bd657" src="https://github.com/user-attachments/assets/877edf2c-ee6c-4f8c-a82d-fd248c015a79" />

# JJ助手

一款象棋辅助软件，支持微信小程序平台的 JJ 象棋，可通过 web 页面查看推荐走法，简单直观。

通过 HTTP/HTTPS 中间人代理拦截小程序对局协议，结合 Pikafish 引擎实时给出推荐着法，并在浏览器里同步显示棋盘与思考结果。

---

## 功能

- ✅ 自动开启 / 还原 Windows 系统代理，无需手动配置浏览器
- ✅ HTTPS 中间人解密，自动签发动态证书
- ✅ 解析微信小程序对局报文
- ✅ 调用 Pikafish 引擎实时计算最佳着法
- ✅ 悔棋自愈：解析 `chessregretex_ack_msg` / `chessrespondregretex_ack_msg`，悔棋生效（result=1）时精确回退到发起方最后一步之前；配合走子方一致性校验兜底，推荐始终针对我方（控制台可见 `[悔棋]` / `[自愈]` 日志）
- ✅ 锦标赛支持：对局结束识别 `chesssurrender_ack_msg`（认输）/ `chessrespondresultex_ack_msg`（结算）/ `chessgameover_ack_msg`（绝杀/超时）/ `chesspeace_ack_msg`（和棋）；每轮开始（`enterround_ack_msg` / `chesslayoutbegin_ack_msg`）自动重置棋盘并更新席位，Web 页面显示胜负结果横幅，托管模式轮间自动暂停、开局自动恢复
- ✅ 内嵌 Web 棋盘可视化（`http://127.0.0.1:8900`），中文棋子 + 推荐箭头
- ✅ 托管模式：引擎算完推荐后自动替你走棋（WebSocket 注入走棋报文），支持 Web 开关按钮 / `-auto` 启动参数，延迟 1~3 秒近似人类节奏，开启期间自动屏蔽手动操作避免双走冲突

---

## 快速上手

### Step 1. 首次运行 → 生成 CA 证书

双击 `chessmaster.exe`，会在当前目录自动生成：
- `ca.crt` — CA 根证书（公开）
- `ca.key` — CA 私钥（**严禁泄露**，泄露等同于本机 HTTPS 完全裸奔）

> 这一步只是让程序把证书生成出来。第一次启动时由于证书还未被系统信任，HTTPS 会失败，先 `Ctrl+C` 退出即可，下一步再装证书。

### Step 2. 安装 CA 证书到系统受信任根

**右键** `install_cert.bat` → **以管理员身份运行**。

脚本本质上是调用：
```powershell
certutil -addstore -f "ROOT" "ca.crt"
```
把 `ChessMaster MITM CA` 装进 Windows「受信任的根证书颁发机构」，之后微信小程序的 HTTPS 流量才能被解密。

✅ 看到 `证书 "ChessMaster MITM CA" 已添加到存储区` 即成功。

### Step 3. 启动主程序

再次双击 `chessmaster.exe`，会自动完成：
1. ✓ 加载 `ca.crt` / `ca.key`
2. ✓ 启动 Pikafish 引擎（`pikafish/pikafish-avx2.exe`）
3. ✓ 监听代理端口 `127.0.0.1:8899`
4. ✓ 启动 Web 可视化 `http://127.0.0.1:8900`
5. ✓ 修改 Windows 系统代理 → 指向 `127.0.0.1:8899`
6. ✓ 自动弹出独立的棋盘窗口（用 Edge / Chrome 的 `--app` 模式）

控制台输出形如：
```
✓ CA 证书: ca.crt
✓ 日志目录: logs\
✓ 引擎推荐: 已启用 (自动识别、思考3000ms、4线程)
✓ 代理监听: 127.0.0.1:8899
✓ Web 棋盘可视化: http://127.0.0.1:8900
✓ Windows 系统代理已自动开启 → 127.0.0.1:8899
```

### Step 4. 打开微信小程序对弈

在 PC 微信里打开 JJ 象棋，进入一局对局。
浏览器棋盘窗口会实时显示：
- 棋盘当前局面（自动按我方颜色翻转视角）
- 上一步着法（淡黄色高亮）
- 引擎推荐着法（绿色起点 + 红色终点 + 红色箭头）
- 行棋历史

> 💡 **托管模式**：在 Web 棋盘窗口右侧面板点「开启托管」，或启动时加 `-auto` 参数，
> 引擎会在轮到你时自动走棋（延迟 1~3 秒）。托管期间请勿在微信里手动操作。
> 想接管回来随时点「关闭托管」。

### Step 5. 退出

在主控制台按 `Ctrl+C`，或直接点窗口右上角 ❌：
- 系统代理自动还原到启动前的状态
- Web 棋盘窗口自动关闭
- 引擎进程自动结束

---

## 命令行参数

直接双击使用默认值即可。需要自定义时在 PowerShell 里运行：

```powershell
.\chessmaster.exe -movetime 5000 -threads 8
```

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `-proxy` | `:8899` | 代理监听地址 |
| `-web` | `:8900` | Web 可视化监听地址（设为空字符串可禁用） |
| `-engineexe` | `pikafish/pikafish-avx2.exe` | Pikafish 可执行文件路径 |
| `-movetime` | `3000` | 引擎单步思考毫秒数 |
| `-threads` | `4` | 引擎使用的 CPU 线程数 |
| `-auto` | `false` | 启动即开启托管模式（引擎自动走棋） |
| `-myseat` | `-1` | 我方席位（0=黑 1=红 -1=自动识别） |
| `-advisor` | `true` | 是否启用引擎推荐 |
| `-logdir` | `logs` | 日志输出目录 |
| `-maxmb` | `20` | 单个日志文件大小上限（MB） |
| `-enginetest` | `false` | 仅测试引擎调用后退出，不启动代理 |

测试引擎是否就绪（不开代理、不动系统设置）：
```powershell
.\chessmaster.exe -enginetest
```

---

## 卸载

1. 关闭 `chessmaster.exe`（系统代理会自动还原）
2. 删除信任的 CA 证书：
   ```powershell
   certutil -delstore "ROOT" "ChessMaster MITM CA"
   ```
   或在 `运行 → certmgr.msc → 受信任的根证书颁发机构 → 证书` 里手动删除
3. 删除整个 ChessMaster 目录即可

## 项目结构（开发者）

```
cert/        ← CA 根证书生成 + 动态子证书签发（带缓存）
proxy/       ← HTTP / HTTPS / WebSocket 中间人代理 + 托管模式（autoplay.go：走棋报文注入）
sysproxy/    ← Windows 系统代理读写（注册表 + WinINet 通知）
engine/      ← Pikafish UCI 协议封装 + 局面追踪 + 推荐 Advisor（含托管回调/首手触发）
webui/       ← 内嵌静态资源 + SSE 推送实时快照 + 托管开关接口 + 浏览器自启动器
logger/      ← HTTP/WS 报文落盘 + HTTP 错误日志独立文件
console_windows.go  ← 注册 Win32 ConsoleCtrlHandler 处理 X 关闭
```

构建：
```powershell
go build -o chessmaster.exe .
```

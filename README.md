<img width="1510" height="1080" alt="dcb8235fccb11e040ad392e5c10bd657" src="https://github.com/user-attachments/assets/877edf2c-ee6c-4f8c-a82d-fd248c015a79" />

# 象棋助手（JJ 象棋 / 天天象棋）

一款中国象棋辅助软件，支持微信小程序平台的 **JJ 象棋** 与腾讯 **天天象棋**（微信小游戏），可通过 web 页面查看推荐走法，简单直观。

通过 HTTP/HTTPS 中间人代理拦截小程序对局协议，结合 Pikafish 引擎实时给出推荐着法，并在浏览器里同步显示棋盘与思考结果。

两个平台共用同一套后台与报文格式（`[4 字节 header][4 字节 JSON 长度][JSON]`，字段与坐标系一致），差异只在于客户端上行帧头，由 `platform` 包做薄适配；运行时各自使用**独立的引擎进程与棋盘状态**，互不串扰。

---

## 功能

- ✅ 双平台支持：JJ 象棋 / 天天象棋（腾讯版），可在同一份程序内按需启用
- ✅ 自动开启 / 还原 Windows 系统代理，无需手动配置浏览器
- ✅ HTTPS 中间人解密，自动签发动态证书
- ✅ 解析微信小程序对局报文（统一解包 + 走棋/轮次解析 + 轮次链校验）
- ✅ 调用 Pikafish 引擎实时计算最佳着法，支持开局库 `book.json`（命中开局库时直接取库着）
- ✅ 悔棋自愈：解析 `chessregretex_ack_msg` / `chessrespondregretex_ack_msg`，悔棋生效（result=1）时精确回退到发起方最后一步之前；配合走子方一致性校验兜底，推荐始终针对我方（控制台可见 `[悔棋]` / `[自愈]` 日志）
- ✅ 锦标赛支持：对局结束识别 `chesssurrender_ack_msg`（认输）/ `chessrespondresultex_ack_msg`（结算）/ `chessgameover_ack_msg`（绝杀/超时）/ `chesspeace_ack_msg`（和棋）；每轮开始（`enterround_ack_msg` / `chesslayoutbegin_ack_msg`）自动重置棋盘并更新席位，Web 页面显示胜负结果横幅，托管模式轮间自动暂停、开局自动恢复
- ✅ 内嵌 Web 棋盘可视化（`http://127.0.0.1:8900`），中文棋子 + 推荐箭头；面板显示当前平台与对局信息，窗口标题随平台变化
- ✅ 对局结束音效：`sounds\win.wav` / `sounds\lose.wav`（可选 `draw.wav`），文件不存在时静默跳过
- ✅ 托管模式（**仅 JJ 象棋**）：引擎算完推荐后自动替你走棋（WebSocket 注入走棋报文），支持 Web 开关按钮 / `-auto` 启动参数，延迟 0.15~0.45 秒近似人类节奏，开启期间自动屏蔽手动操作避免双走冲突
- ✅ 天天象棋为**只读推荐**：`-qqmitm` 启动后实时识别棋盘并给出推荐，暂不支持自动托管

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

推荐直接双击对应脚本（会自动结束旧实例、检查证书与引擎文件、等待面板就绪并打开棋盘页）：

| 场景 | 脚本 |
| --- | --- |
| JJ 象棋（默认，含托管） | `启动JJ助手.bat` |
| 天天象棋（腾讯版，只读推荐） | `启动天天象棋抓帧.bat`（等价于 `chessmaster.exe -qqmitm`） |
| 只抓包、不开面板 | `启动抓包工具.bat` |
| 停止并还原系统代理 | `停止JJ助手.bat` |

手动启动时程序会自动完成：

1. ✓ 加载 `ca.crt` / `ca.key`
2. ✓ 加载开局库（若存在 `book.json`）
3. ✓ 启动 Pikafish 引擎（`pikafish/pikafish-avx2.exe`）
4. ✓ 监听代理端口 `127.0.0.1:8899`
5. ✓ 启动 Web 可视化 `http://127.0.0.1:8900`
6. ✓ 修改 Windows 系统代理 → 指向 `127.0.0.1:8899`
7. ✓ 自动弹出独立的棋盘窗口（用 Edge / Chrome 的 `--app` 模式）

控制台输出形如：

```
✓ CA 证书: ca.crt
✓ 日志目录: logs\
✓ 控制台日志: logs\console_20261202.log
✓ 开局库: <N> 个局面（book.json）
✓ 引擎推荐: 已启用 (自动识别、思考上限3000ms，按场次自动缩短、4线程)
✓ 托管模式: 关闭 (引擎自动走棋, 延迟0.15~0.45s, -auto 启动即开)
✓ 代理监听: 127.0.0.1:8899
✓ Web 棋盘可视化: http://127.0.0.1:8900
✓ Windows 系统代理已自动开启 → 127.0.0.1:8899
```

### Step 4. 打开微信小程序对弈

在 PC 微信里打开对应小程序（JJ 象棋 / 天天象棋），进入一局对局。
浏览器棋盘窗口会实时显示：

- 棋盘当前局面（自动按我方颜色翻转视角）
- 上一步着法（淡黄色高亮）
- 引擎推荐着法（绿色起点 + 红色终点 + 红色箭头）
- 行棋历史

> 💡 **必须在启动本工具之后重新打开小程序**。已经建立的对局长连接不会改走代理，抓不到数据。
>
> 💡 **托管模式（仅 JJ）**：在 Web 棋盘窗口右侧面板点「开启托管」，或启动时加 `-auto` 参数，
> 引擎会在轮到你时自动走棋（延迟 0.15~0.45 秒）。托管期间请勿在微信里手动操作。
> 想接管回来随时点「关闭托管」。

### Step 5. 退出

在主控制台按 `Ctrl+C`，或直接点窗口右上角 ❌，或双击 `停止JJ助手.bat`：

- 系统代理自动还原到启动前的状态
- Web 棋盘窗口自动关闭
- 引擎进程自动结束

---

## 命令行参数

直接双击使用默认值即可。需要自定义时在 PowerShell 里运行：

```powershell
.\chessmaster.exe -movetime 5000 -threads 8
.\chessmaster.exe -qqmitm            # 只启用天天象棋推荐
```

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `-proxy` | `:8899` | 代理监听地址 |
| `-web` | `:8900` | Web 可视化监听地址（设为空字符串可禁用） |
| `-engineexe` | `pikafish/pikafish-avx2.exe` | Pikafish 可执行文件路径 |
| `-book` | `book.json` | 开局库文件（设为空字符串则不使用） |
| `-movetime` | `3000` | 引擎单步思考时长上限（毫秒，快棋会按场次自动缩短） |
| `-threads` | `4` | 引擎使用的 CPU 线程数 |
| `-auto` | `false` | 启动即开启托管模式（仅 JJ 象棋） |
| `-qqmitm` | `false` | 启用天天象棋（腾讯版）解密与推荐，独立引擎、不托管 |
| `-myseat` | `-1` | 我方席位（0=黑 1=红 -1=进入对局后自动识别） |
| `-advisor` | `true` | 是否启用引擎推荐 |
| `-logdir` | `logs` | 日志输出目录 |
| `-maxmb` | `20` | 单个日志文件大小上限（MB） |
| `-enginetest` | `false` | 仅测试引擎调用后退出，不启动代理 |

测试引擎是否就绪（不开代理、不动系统设置）：

```powershell
.\chessmaster.exe -enginetest
```

---

## 日志

所有报文与调试信息落在 `-logdir` 指定目录（默认 `logs\`）：

| 文件 | 内容 |
| --- | --- |
| `http_YYYY-MM-DD.jsonl` | HTTP / HTTPS 请求 |
| `ws_YYYY-MM-DD.jsonl` | WebSocket 帧 |
| `chess_YYYY-MM-DD.jsonl` | 解析出的走棋记录 |
| `console_YYYYMMDD.log` | 控制台完整输出（`[platform]` / `[行棋]` / `[托管]` 等） |
| `tt_frames_YYYY-MM-DD.bin` | 天天象棋对局原始帧（`-qqmitm` 时） |
| `tt_ws_req/tt_ws_resp_*.bin` | 天天象棋 WebSocket 原始请求 / 响应 |

---

## 卸载

1. 关闭 `chessmaster.exe`（系统代理会自动还原）
2. 删除信任的 CA 证书：
   ```powershell
   certutil -delstore "ROOT" "ChessMaster MITM CA"
   ```
   或在 `运行 → certmgr.msc → 受信任的根证书颁发机构 → 证书` 里手动删除
3. 删除整个程序目录即可

## 项目结构（开发者）

```
cert/        ← CA 根证书生成 + 动态子证书签发（带缓存）
proxy/       ← HTTP / HTTPS / WebSocket 中间人代理 + 托管注入（autoplay.go）+ 天天象棋 MITM（qq.go）
platform/    ← 平台抽象：帧解包、走棋解析、轮次校验、TT/JJ 适配器（testdata 含真实回放样本）
qqproto/     ← 天天象棋/QQ 协议编解码（JCE、会话、棋盘、加密）
engine/      ← Pikafish UCI 封装 + 局面追踪 + 开局库 + 推荐 Advisor（含悔棋自愈/托管回调）
webui/       ← 内嵌静态资源 + SSE 实时快照 + 平台切换接口 + 浏览器自启动器
sysproxy/    ← Windows 系统代理读写（注册表 + WinINet 通知）
logger/      ← HTTP/WS 报文落盘 + HTTP 错误日志独立文件
sound/       ← 对局结果音效播放
qipu/        ← 棋谱开局库（books/*.json + index.json）
cmd/         ← 辅助命令（mkbook 生成开局库、qipu2book 棋谱转换）
tools/       ← 数据导入脚本
docs/        ← 双平台适配说明、技术实现文档
console_windows.go  ← 注册 Win32 ConsoleCtrlHandler 处理 X 关闭
```

构建：

```powershell
go build -o chessmaster.exe .
```

运行测试：

```powershell
go test ./...
```

> 注：`dist/`（便携打包产物）、`logs/`、根目录 `chessmaster*.exe` 均为本地构建/调试产物，已在 `.gitignore` 中排除，不入库。

# NapCat 安装与对接

NapCat 是 QQ 的 OneBot 11 协议端：登录 QQ、收发消息，并把事件以 HTTP/WebSocket 暴露给外部程序。YaraFlow 内置适配器以 **正向 WebSocket** 收事件、以 **HTTP API** 发消息，随主程序一起启动。

> 本文档信息核实日期：**2026-11-05**，核实对象为 **NapCat v4.18.42**（2026-10-30 发布）。安装包结构与配置字段名均来自官方文档、GitHub Releases API 以及解压后包内 `napcat.mjs` 的 schema 定义（链接见文末）。NapCat 迭代较快，版本变化后请以官方页面为准。

## 0. 一句话流程

```powershell
# 在 YaraFlow 仓库根目录执行（Node.js 18+，需已安装 QQ）
node scripts/setup-napcat.mjs --qq 123456789
```

脚本会下载官方包并解压到 `.\napcat`，生成 `napcat\config\onebot11_<QQ号>.json`（HTTP `3000` + 正向 WS `3001`、消息格式 `array`、两个服务共用同一个 token），并把这两个地址和 token 显式同步到 `local_data\lunar_config.json` 的 `qq_adapter`（已存在的非空值不会被覆盖），末尾还会自检 `napcat_http_url` 是否为空。然后：

1. 双击 `napcat\launcher.bat`（Windows 10 用 `launcher-win10.bat`）；
2. 浏览器打开 `http://127.0.0.1:6099/webui`，用手机 QQ 扫码登录；
3. 本项目的服务器地址**默认已对齐，无需手填**：

| 项目 | 地址 |
|------|------|
| NapCat HTTP（发消息） | `http://127.0.0.1:3000` |
| NapCat 正向 WS（收事件） | `ws://127.0.0.1:3001` |
| YaraFlow 内置适配器 → 主程序 | `http://127.0.0.1:36789`、`ws://127.0.0.1:36789/ws` |

## 1. 一键脚本

### 1.1 前置条件

- Windows 10/11，Node.js 18 及以上；
- 默认 `-Package shell` 需要**本机已安装 QQ**（包内不含 QQ 本体，靠 `NapCatWinBootMain.exe` 注入已安装的 QQ）；
- 未安装 QQ 用 `-Package onekey`：包内是 `NapCatInstaller.exe`，运行后会**下载并安装 QQ 与 NapCat**，这一步是 GUI 操作，脚本无法替代。

### 1.2 常用用法

```powershell
# 默认：便携 Shell 包 + 本机回环 + 端口 3000/3001
node scripts/setup-napcat.mjs --qq 123456789

# 装到指定目录
node scripts/setup-napcat.mjs --qq 123456789 --dest D:\NapCat

# 没有 QQ 本体，用一键安装器（安装完成后需再跑一次指向安装目录）
node scripts/setup-napcat.mjs --qq 123456789 --package onekey

# HTTP/WS 改端口（脚本会把新端口与同一个 token 一并写进 lunar_config.json 的 qq_adapter）
node scripts/setup-napcat.mjs --qq 123456789 --http-port 4000 --ws-port 4001

# 跨机器/公网部署：必须设置 token，并限制来源 IP
node scripts/setup-napcat.mjs --qq 123456789 --bind-host 0.0.0.0 --token <你的token>

# 已用浏览器手动下载了官方包：离线使用本地文件
node scripts/setup-napcat.mjs --qq 123456789 --zip-path D:\NapCat.Shell.zip

# 覆盖已存在的 onebot11 配置（默认不覆盖，覆盖前自动备份）
node scripts/setup-napcat.mjs --qq 123456789 --force
```

参数一览：

| 参数 | 默认 | 说明 |
|------|------|------|
| `-QQ` | 必填 | 5-12 位数字，用于命名 `onebot11_<QQ号>.json` |
| `-Dest` | `.\napcat` | 安装目录；已存在 `launcher.bat` / `NapCatInstaller.exe` 时跳过下载解压 |
| `-Package` | `shell` | `shell`（需已装 QQ）或 `onekey`（GUI 安装器） |
| `-Version` | `v4.18.42` | 发行标签，脚本内置该版本两个包的 SHA256 |
| `-HttpPort` / `-WsPort` | `3000` / `3001` | 必须与 `qq_adapter` 的 `napcat_http_url` / `napcat_ws_server` 一致 |
| `-BindHost` | `127.0.0.1` | 监听地址；`0.0.0.0` 表示对外，必须配 `-Token` |
| `-Token` | 空 | HTTP 与 WS 共用；必须与 `qq_adapter.napcat_ws_token` 完全一致 |
| `-Force` | 关 | 覆盖已有 `onebot11_<QQ号>.json`（先备份为 `.bak-<时间戳>`） |
| `-NoMirror` / `-Mirror` | 关 / 无 | GitHub 下载域不可达时默认回退 `gh-proxy.com`、`ghproxy.net`；`-NoMirror` 只走官方地址 |
| `-ZipPath` | 无 | 使用本地官方压缩包，跳过下载 |
| `-Sha256` | 无 | 指定期望摘要；默认用脚本内置摘要校验 |

### 1.3 脚本行为与失败处理

1. 下载官方资产（`github.com/NapNeko/NapCatQQ/releases/download/<版本>/<包名>`）。若官方域名不可达，按顺序回退镜像——**包本身仍是官方产物**，用官方摘要校验；
2. 校验 SHA256（默认版本内置摘要；自定义版本可传 `-Sha256`，否则只做压缩包结构校验并**打印警告**）；
3. 校验包内必须存在 `launcher.bat`、`napcat.mjs`、`config/napcat.json`（Shell）或 `NapCatInstaller.exe`（OneKey）；
4. 解压并写入 `config/onebot11_<QQ号>.json`，写后立即回读自检（数组结构、端口）；
5. 任何一步失败都会**明确报错并以退出码 1 结束**，不会静默跳过；下载失败会提示改用 `-ZipPath`。

## 2. 官方发行物（v4.18.42 实测）

来源：[GitHub Releases v4.18.42](https://github.com/NapNeko/NapCatQQ/releases/tag/v4.18.42)（API 查询日期 2026-11-05）。

| 文件 | 大小 | SHA256（官方 API） | 用途 | 依赖 QQ |
|------|------|-------------------|------|---------|
| `NapCat.Shell.zip` | 35,967,555 | `02e5ff0f…08b2829d` | 便携 Shell 包，解压即用 | 是，需自行安装 QQ |
| `NapCat.Shell.Windows.OneKey.zip` | 994,134 | `46c3ec15…627f39c` | Windows 一键安装器（GUI） | 否，安装器自动下载 QQ |
| `NapCat.Shell.Windows.Node.zip` | 124,162,399 | — | Windows Node 运行包 | 视包内说明 |
| `NapCat.Framework.zip` | 36,823,348 | — | LiteLoaderQQNT 插件包 | 是，需已有 LiteLoaderQQNT |

> 结论：**Windows 没有“完全免安装、含 QQ 本体、双击即用”的包**。`OneKey` 只是安装器（994 KB，内含 `NapCatInstaller.exe` + `7z.exe` + `bootmain/`），运行时需要联网下载 QQ；`Shell` 是绿色解压包，但依赖本机已装 QQ。

`NapCat.Shell.zip` 解压后的关键结构（实测）：

```text
NapCat.Shell\
├── launcher.bat              # 启动（Windows 10 用 launcher-win10.bat）
├── launcher-user.bat / launcher-win10-user.bat
├── launcher-elevate.ps1
├── napcat.mjs                # 主程序
├── loadNapCat.js
├── NapCatWinBootMain.exe / NapCatWinBootHook.dll
├── config\
│   └── napcat.json           # NapCat 自身设置
├── native\ / worker\ / static\ / node_modules\
```

`NapCat.Shell.Windows.OneKey.zip` 解压后的关键结构（实测）：

```text
OneKey\
├── NapCatInstaller.exe       # 双击运行，下载安装 QQ 与 NapCat
├── 7z.exe / 7z.dll
└── bootmain\
    ├── napcat.bat / napcat.quick.bat / napcat.kill.qq.bat
    └── NapCatWinBootMain.exe / NapCatWinBootHook.dll
```

安装完成后进入 `NapCat.XXXX.Shell` 目录，用其中的 `napcat.bat` 启动；此时再执行：

```powershell
node scripts/setup-napcat.mjs --qq 123456789 --dest "<安装目录>\NapCat.XXXX.Shell"
```

### 关于 QQ 版本

官方安装页不给固定 QQ 版本号：`Shell` 包要求自行安装 QQ，`OneKey` 自动部署配套 QQ，`Framework` 要求已有 LiteLoaderQQNT 并确认其支持当前 QQ（来源：[Shell 安装](https://napneko.github.io/guide/boot/Shell)、[Framework](https://napneko.github.io/guide/boot/Framework)）。遇到启动即退出、注入失败：优先换 `OneKey`，或按官方文档核对 QQ 与 NapCat 的兼容版本，不要混用不同来源的 QQ 与 NapCat。

### 手动安装（不用脚本时）

1. 安装 QQ；
2. 解压 `NapCat.Shell.zip`；
3. 双击 `launcher.bat`（Windows 10 用 `launcher-win10.bat`），可传 QQ 号快速登录：`launcher.bat 123456789`（占位示例）；
4. 按控制台提示登录 QQ、打开 WebUI，再按第 4 节配置 OneBot。

Linux 有一键安装脚本（apt/dnf，amd64/arm64），安装到 `~/Napcat`，详见 [Shell 安装](https://napneko.github.io/guide/boot/Shell)。

## 3. 登录与 WebUI

启动后在日志里找形如：

```text
[NapCat] [WebUi] WebUi User Panel Url: http://127.0.0.1:6099/webui?token=xxxxx
```

- 默认端口 `6099`；被占用会自动 +1（最多 100 次），实际端口看启动日志；设为 `0` 会禁用 WebUI；
- 令牌也可在 `config/webui.json` 的 `token` 字段找到；
- 打开页面后用手机 QQ 扫码；**扫码后 WebUI token 会刷新**，需从控制台日志/`config/webui.json` 重新获取并修改密码。

来源：[WebUI 配置指南](https://napneko.github.io/config/basic)。

## 4. 配置 OneBot 11（对接 YaraFlow 内置适配器）

`YaraFlow 内置适配器` 同时使用 NapCat 的 **HTTP API**（发送消息、管理群、查询资料）和 **正向 WebSocket**（接收事件），因此需要 **两个** 服务。脚本生成的 `config/onebot11_<QQ号>.json` 已经写好这两个服务，下面只作说明与手动改法。

### 4.1 字段结构（v4.18.42 实测）

配置文件路径：`<NapCat 目录>/config/onebot11_<QQ号>.json`（无该文件时回退 `onebot11.json`），自 v4.5.3 起支持。字段名来自包内 `napcat.mjs` 的 schema 定义：

```jsonc
{
  "network": {
    "httpServers": [
      {
        "name": "yaraflow-http",
        "enable": true,
        "port": 3000,
        "host": "127.0.0.1",
        "enableCors": true,
        "enableWebsocket": false,
        "messagePostFormat": "array",
        "token": "",
        "debug": false
      }
    ],
    "httpSseServers": [],
    "httpClients": [],
    "websocketServers": [
      {
        "name": "yaraflow-ws",
        "enable": true,
        "host": "127.0.0.1",
        "port": 3001,
        "messagePostFormat": "array",
        "reportSelfMessage": false,
        "token": "",
        "enableForcePushEvent": true,
        "debug": false,
        "heartInterval": 30000
      }
    ],
    "websocketClients": [],
    "plugins": []
  },
  "musicSignUrl": "",
  "enableLocalFile2Url": false,
  "parseMultMsg": false,
  "imageDownloadProxy": ""
}
```

> 实际文件不要写注释（部分版本会解析失败）。`timeout` 段可省略（有默认值）。

### 4.2 方式一：WebUI

「网络配置 → 新建」，分别创建：

**① HTTP 服务器**（NapCat 作为服务端，供适配器 `send_group_msg` 等调用）：启用并勾选「保存时启用」，Host `127.0.0.1`，Port `3000`，消息格式 `Array`，Token 与 WS 一致。

**② WebSocket 服务器（正向 WS）**（NapCat 推送事件）：启用并勾选「保存时启用」，Host `127.0.0.1`，Port `3001`，消息格式 `Array`，Token 与 HTTP 一致，心跳 `30000`。

保存后，`YaraFlow 内置适配器` 会自动重连并打印 `成功连接到 napcat`。

### 4.3 正向 WS 还是反向 WS

| 类型 | 谁主动连接 | 本方案 |
|------|-----------|--------|
| WebSocket **服务端**（正向 WS） | 适配器主动连 NapCat | ✅ 用这个 |
| WebSocket **客户端**（反向 WS） | NapCat 主动连外部服务端 | ❌ 适配器不监听给 NapCat 连的端口 |

`YaraFlow 内置适配器` 的定位是客户端：它主动连 NapCat，也主动连 YaraFlow。因此**必须用正向 WS**；反向 WS 只有在你接入其他自带 WS 服务端的框架时才需要。

### 4.4 鉴权

OneBot 11 规定：配置了 access token 时，客户端握手需带 `Authorization: Bearer <token>`（来源：[OneBot 11 鉴权](https://283375.github.io/onebot_v11_vitepress/communication/authorization.html)）。`YaraFlow 内置适配器` 正是这样发送 `napcat_ws_token` 的，所以：

- NapCat 的 HTTP、WS 两个 Token 与 `qq_adapter.napcat_ws_token` 必须**完全一致**（含大小写/空格）；
- 本机回环可以都留空；
- **只要 NapCat 对公网开放，就必须设置 Token**，并限制来源 IP。

## 5. 与 YaraFlow 的默认值对照

| 项 | NapCat | YaraFlow 内置适配器（`local_data/lunar_config.json`） |
|----|--------|--------------------------------------------------|
| HTTP API | HTTP 服务器 `host:port`，默认 `127.0.0.1:3000` | `qq_adapter.napcat_http_url = http://127.0.0.1:3000`（留空时按 WS 端口推导；两端口不同必须显式填写） |
| 正向 WS | WebSocket 服务器 `host:port`，默认 `127.0.0.1:3001` | `qq_adapter.napcat_ws_server = ws://127.0.0.1:3001` |
| 鉴权 | 两个服务各自的 Token | `qq_adapter.napcat_ws_token`（HTTP 与 WS 都用它） |
| 消息格式 | `array` | 无对应项，适配器固定按数组解析 |
| 机器人 QQ | 登录的账号 | 主程序 `config.yaml` 的 `bot.qq`（展示/触发判断用） |

改端口时要同步改对应字段；改 YaraFlow 的 `lunar_port` 时要同步改 `lunar_core_url` 与 `lunar_ws_server`。

> HTTP 与 WS 是两个独立监听端口（官方默认即 `3000` / `3001`）。只配 WS 能收消息但所有回复发送失败，这是最常见的“半连通”故障。

## 6. 常见坑

| 现象 | 原因与处理 |
|------|------------|
| 端口被占用 | `Get-NetTCPConnection -LocalPort 3000,3001,6099 -ErrorAction SilentlyContinue` 查占用；换端口后要同步改 `onebot11_<QQ>.json` 与 `qq_adapter`。WebUI 6099 被占用会自动 +1，实际端口看日志 |
| 启动后没有 WebUI 地址 | 看启动日志；端口设为 `0` 会禁用 WebUI；日志级别过低也会吞掉提示 |
| 扫码后 WebUI 令牌失效 | 官方行为：扫码刷新 token，重新从日志/`config/webui.json` 获取 |
| 适配器连不上 NapCat | ①未扫码登录；②正向 WS 未启用或未勾「保存时启用」；③端口不一致；④token 不一致；⑤`host` 填 `127.0.0.1` 但适配器在另一台机器 |
| 能收到消息却发不出回复 | HTTP 服务器未启用、`napcat_http_url` 端口不对、或 HTTP Token 与 `napcat_ws_token` 不一致 |
| 连上了但收不到群消息 | 消息格式不是 `array`；`group_list` 未加群号；机器人不在群/被禁言；`ban_qq_bot` 误过滤 |
| 群名/成员缺失 | 适配器用 `napcat_http_url` 调 `get_group_info` / `get_group_member_list`；HTTP 不可用时同时会导致发送失败 |
| 启动即退出 / 注入失败 | QQ 与 NapCat 版本不匹配，或 QQ 未安装/被更新。换 `OneKey` 或按官方兼容说明重装，别混用不同来源 |
| 云服务器部署 | 只有适配器在另一台机器时才需放行 `3000`/`3001`（入站），并务必设置 Token + 安全组限制来源 IP；`6099` 仅管理用，建议只开给本机/跳板机。服务器需允许**出站**访问 QQ 服务，否则登录失败 |
| 一键脚本下载失败 | 官方 GitHub 下载域在部分网络不可达；脚本已自动回退镜像。若全失败，浏览器手动下载后用 `-ZipPath`。`-NoMirror` 可强制只走官方 |

更多见 [troubleshooting.md](troubleshooting.md)。

## 来源（核实日期 2026-11-05）

- [NapCat Releases v4.18.42](https://github.com/NapNeko/NapCatQQ/releases/tag/v4.18.42)（资产名、大小、SHA256 来自 GitHub Releases API）
- [安装包说明](https://napneko.github.io/guide/boot/release)
- [Shell 安装（Windows 手动 / 一键 / Linux）](https://napneko.github.io/guide/boot/Shell)
- [Framework 安装](https://napneko.github.io/guide/boot/Framework)
- [WebUI 配置指南（onebot11 配置文件字段）](https://napneko.github.io/config/basic)
- [高级配置（QQ/PacketBackend 兼容版本）](https://napneko.github.io/config/advanced)
- [OneBot 11 鉴权](https://283375.github.io/onebot_v11_vitepress/communication/authorization.html)

> 包内字段与结构以解压后的 `napcat.mjs` schema 为准，已与官方文档交叉核对。

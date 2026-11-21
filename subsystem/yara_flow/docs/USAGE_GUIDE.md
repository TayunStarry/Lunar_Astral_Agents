# YaraFlow 使用教程

本文档面向希望把 **YaraFlow** 跑起来并接入 **QQ** 的用户。YaraFlow 本身不直接连 QQ，它依赖 **NapCat**（OneBot 11 协议端）转发 QQ 消息；QQ 适配器已并入 YaraFlow 主程序，不需要单独启动 `bridge_adapter.exe`。

整体链路如下：

```
QQ客户端 <──> NapCat <──> YaraFlow 内置适配器 <──> YaraFlow 主程序
             (OneBot 11)   (本地HTTP/WS转发)      (对话决策/回复/记忆)
```

---

## 一、核心概念

| 组件 | 作用 | 对应程序 |
|------|------|----------|
| **NapCat** | QQ 协议端，负责登录 QQ、收发消息，并把消息转成 OneBot 11 标准格式暴露出来 | `napcat`（你自己装的） |
| **bridge_adapter** | 把 NapCat 的 OneBot 消息转发给 YaraFlow，也把 YaraFlow 的回复发回 QQ | `bridge_adapter.exe`（与 YaraFlow.exe 同目录） |
| **YaraFlow** | 智能对话核心：决策、联网、记忆、插件、回复生成 | `YaraFlow.exe` |

> **一个前提**：YaraFlow 使用的 QQ 号，是在 NapCat 里登录的那个号。聊天过程中 NapCat、bridge_adapter、YaraFlow **三个进程需要同时运行**。

---

## 二、编译

```powershell
# YaraFlow（在 YaraFlow 目录下）
.\build.ps1

# bridge_adapter（在 subsystem/bridge_adapter 目录下）
.\build.ps1
```

编译产物：
- `YaraFlow.exe`（输出到 YaraFlow 的**上一级目录**，即 `build.ps1` 所在目录的父目录）
- `bridge_adapter.exe`（两者放在同一目录）

> **启动目录**：`YaraFlow.exe` 必须从它所在目录启动（YaraFlow 的上一级）。配置里的运行时路径统一写成 `./YaraFlow/...`（[config.go](../internal/config/config.go#L416)、[auth.go](../internal/webui/auth.go#L27)），若在 YaraFlow 目录内启动，会多套一层生成 `YaraFlow\YaraFlow\`，日志/数据库/token 会写到错误位置。

Windows 需要 GCC（MinGW-w64）；构建脚本会自动装 rsrc。

---

## 三、对接 NapCat（重点）

### 3.1 在 NapCat 里新建一个服务

打开 **NapCat 的 WebUI → 网络配置 → 新建**，按下面填：

| NapCat 字段 | 填值 |
|------------|------|
| 网络类型（协议） | WebSocket 服务器 / WS 服务器（正向 WS） |
| Host | `0.0.0.0`（或 `127.0.0.1`） |
| Port | `3001` |
| 消息格式 | `Array` |
| 鉴权 Token | `你的Token`（你自己设） |

### 3.2 把 NapCat 配置写进 YaraFlow/bridge_adapter 配置

配置文件：`local_data/lunar_config.json`，编辑其中的 `qq_adapter` 栏：

```json
"qq_adapter": {
  "napcat_ws_server": "ws://127.0.0.1:3001",   // 连 NapCat 的 WS 地址，Host:Port 用 ws:// 前缀
  "napcat_ws_token": "你的Token",              // 对应 NapCat 里的鉴权 Token
  "lunar_core_url": "http://127.0.0.1:36789",  // YaraFlow 的 HTTP 服务地址
  "lunar_ws_server": "ws://127.0.0.1:36789/ws",// YaraFlow 的 WebSocket 地址
  "log_level": "info",
  "group_list_type": "whitelist",              // whitelist：只监听下面列出的群
  "group_list": ["群号1", "群号2"],             // 要监听的群号（QQ 群号）
  "ban_qq_bot": true,                          // 是否屏蔽 QQ 官方机器人
  "blocked_user_ids": ["黑名单QQ号"],           // 这些用户的消息直接忽略
  "blocked_group_ids": ["黑名单群号"]           // 这些群的消息直接忽略
}
```

**字段 ↔ NapCat 对应关系**

| 配置字段 | 含义 | NapCat 里对应 |
|----------|------|---------------|
| `napcat_ws_server` | 连 NapCat 的 WS 地址 | NapCat **网络配置**里的 Host:Port，前缀为 `ws://` |
| `napcat_ws_token` | 连 NapCat 的鉴权令牌 | NapCat 网络配置里的 **Token** |
| `napcat_ws_server` 的 port | bridge_adapter 用 `http://` 代替 `ws://` 调 NapCat 的 HTTP API | 同一个端口的 **HTTP Server** |
| `group_list` | YaraFlow 只在这几个群活动 | QQ 群的群号 |
| `group_list_type` | 拉黑/白名单模式 | 不涉及 NapCat，YaraFlow 自身过滤 |

> **重要**：NapCat 只需 1 个端口，bridge_adapter 既用它的 WebSocket（`ws://...端口`）收发事件，也用同一个端口的 HTTP API（`http://...端口`）调 `get_msg`/`get_group_member_info` 等。所以只需在 NapCat 建一个服务，两个地址是同一个端口。

### 3.3 启动顺序

1. 启动 **NapCat**（登录好 QQ 号）
2. 启动 **bridge_adapter.exe**
3. 启动 **YaraFlow.exe**（在 exe 所在目录执行，不要先 `cd` 进 YaraFlow 子目录）

三者缺一不可，顺序建议按上面来。

### 3.4 验证是否对接成功

- 看 **bridge_adapter 终端日志**：出现 `成功连接到 napcat`（或 `napcat 重连成功`）。
- 看 **bridge_adapter 终端日志**：收到群消息时打印 `收到了【群名】（群号）的消息`。
- 在群里发消息，看 YaraFlow 是否在 Web 仪表盘的"聊天与监控"页出现该消息，并（命中触发时）自动回复。

---

## 四、各模块启动后访问

| 服务 | 地址 |
|------|------|
| YaraFlow Web 仪表盘 | `http://localhost:8088`（默认，可用 `YARAFLOW_WEBUI_PORT` 覆盖） |
| Lunar HTTP 服务 | `http://localhost:36789`（可用 `YARAFLOW_LUNAR_PORT` 覆盖） |
| WebSocket | `ws://localhost:36789/ws` |
| 指标 / pprof | `http://localhost:8088/debug/vars` |

---

## 五、常用配置说明

YaraFlow 有 **两个配置文件**，别搞混：

| 文件 | 路径 | 管什么 |
|------|------|--------|
| **bridge_adapter 配置** | `local_data/lunar_config.json`（`qq_adapter` 栏） | NapCat 对接、监听的群/黑名单 |
| **YaraFlow 主程序配置** | `YaraFlow/configs/config.yaml` | 触发策略、机器人资料、记忆开关等 |

### 5.1 NapCat 对接（在 `local_data/lunar_config.json` 的 `qq_adapter` 栏）
见上文第三节，重点：`napcat_ws_server`、`napcat_ws_token`、`group_list`。

### 5.2 触发与回复（在 `YaraFlow/configs/config.yaml`）
```yaml
bot:
  qq: ""            # Bot QQ 号
  nickname: "语瞳"   # 机器人昵称

trigger:
  auto_reply: true      # 是否自动回复
  at_reply: true        # 被 @ 时是否必回
  base_frequency: 0.3   # 没被 @ 时随机回复的概率
```

### 5.3 模型（在 `local_data/lunar_config.json` 的 `yara_flow` 栏）
配置 API Key、Base URL、模型名等，用 Web 的"模型配置"页更直观。

---

## 六、常见问题

| 现象 | 排查 |
|------|------|
| bridge_adapter 提示连接 NapCat 失败 | 检查 NapCat 是否已启动、`napcat_ws_server` 端口与 NapCat 的 WS 端口是否一致、Token 是否一致 |
| 群消息进不来 | 确认 `group_list` 包含了该群号，且 `group_list_type` 是 `whitelist`；看终端是否打印"收到了消息" |
| 机器人一直不回 | 群内没触发；用 @ 机器人 测一下，或调高 `trigger.base_frequency` |
| 改了配置没生效 | bridge_adapter 支持热重载，改完 `local_data/lunar_config.json` 后重连即生效；若不确定就重启 bridge_adapter |
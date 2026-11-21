<div align="center">

# YaraFlow

基于 Go + React 的智能 QQ 机器人框架

多模型 LLM 调度 · 插件扩展 · 记忆系统 · 实时 Web 仪表盘

<p>
  <img src="https://img.shields.io/badge/Go-1.26+-00ADD8" alt="Go Version">
  <img src="https://img.shields.io/badge/React-18-61DAFB" alt="React">
  <img src="https://img.shields.io/github/license/TayunStarry/Lunar-Astral-Agents?label=License" alt="License">
  <img src="https://img.shields.io/badge/Status-In%20Development-yellow" alt="Status">
</p>

</div>

<img src="docs/avatar.png" align="right" width="40%" alt="语瞳" style="margin-left: 20px; margin-bottom: 20px; border-radius: 12px;">

## 特性一览

- **多轮推理决策** — 规划器自主决定调用工具、等待或直接回复
- **联网搜索** — 百度/搜狗/Bing/DuckDuckGo 多引擎级联，支持简易/常规/深度三种模式
- **群级串行处理** — 每群独立串行，群间完全并行，消息不串不丢
- **多模型角色分工** — Planner / Replyer / ToolUse / Embedding / VLM 各司其职，池化 + 熔断
- **记忆系统** — 原文档案 + 人物事实/情景/画像，语义 + 全文 + 原文加权融合（RRF）
- **TimingGate** — 纯规则评估是否适合插话（关键词匹配/@提及/图片检测/冷却期/频率控制），避免不合时宜的回复
- **插件系统** — Goja 沙箱，JS 编写，支持热加载 / 热重载 / 权限控制
- **黑话学习** — 自动识别未知词汇，LLM 推断词义并记录
- **Web 仪表盘** — 实时消息流、Prompt 预览、插件管理、模型配置、记忆调试

## 消息处理管线

```
消息进入 → 去重 → 预处理 → 门控 → 回复 → 消息发出
                    │          │
              图片/语音/表情   触发检查 → 过滤 → 命令
              视觉分析/ASR     TimingGate → 记忆检索 → 决策推理
                               ↓
                          Planner（多轮推理）
                          → 工具调用 / 联网搜索
                          → Replyer（回复生成 + 记忆摄入）
```

## 记忆系统

分四层：**近期上下文**（会话窗口内的原文，超长自动摘要）→ **原文档案**（`messages` + FTS5 trigram，可按群/人/时间翻原话）→ **提炼记忆**（`mem_facts` 人物事实、`mem_episodes` 情景、`mem_profiles` 画像）→ **整理**（后台定期合并相似情景，原记录只隐藏不删除）。

| 能力 | 说明 |
|------|------|
| 原文档案 | `messages` + `messages_fts`（trigram），`search_messages` 可翻某群某时间的原话 |
| 人物事实 | 白名单键 + 证据逐字回查 + 审核模型；`mem_facts` 用 `valid_from/valid_to` 版本化 |
| 情景记忆 | 对话与生活经历写入 `mem_episodes`，相似情景后台合并 |
| 人物画像 | `mem_profiles` 按人跨群聚合，每轮按预算注入 |
| 混合检索 | 语义 HNSW + FTS5 + 原文三路，按问题意图加权 RRF |
| 注入预算 | 画像每轮；事实 ≤3、情景 ≤2、原话 ≤2，总 ≤900 字 |
| 整理 | 每 30 分钟一次，余弦 ≥0.90、每组 ≤8、每次 ≤4 组；失败保留原记录 |

## 插件系统

基于 Goja（Go 实现的 ES5.1 引擎）与 LTP9 插件协议，四类可注册组件：

| 类型 | 用途 |
|------|------|
| Command | 正则匹配指令（如 `/help`） |
| Tool | 模型自主调用的工具（如天气查询） |
| Event | 消息管线事件订阅与拦截/观察 |
| API | 插件导出、跨插件调用接口 |

支持热加载、配置热重载、`permissions.key` 权限控制、安全沙箱隔离。详见 [插件系统](docs/PLUGIN_SYSTEM.md) 与 [插件开发指南](docs/PLUGIN_DEV_GUIDE.md)。

## Web 仪表盘

| 页面 | 功能 |
|------|------|
| 仪表盘 | 运行状态、消息统计、LLM 调用统计 |
| 主程序配置 | 机器人行为参数配置 |
| 模型配置 | LLM 模型与 API Provider 管理 |
| 适配器配置 | 平台适配器设置 |
| 插件管理 | 插件列表、加载/卸载/重载 |
| 插件配置 | 单个插件详细配置（可视化表单 + 源代码编辑） |
| 知识库 | 知识库/备忘录条目管理 |
| 记忆系统 | 记忆片段查看与调试、人物画像（增/改/删/导出） |
| 黑话词典 | 已学词汇列表与统计 |
| 聊天与监控 | 按群分组的实时消息流 + Prompt 预览 |
| 实时日志 | 实时日志流查看 |
| 背景设置 | 仪表盘背景图管理 |
| 表情包管理 | 表情包浏览与清理 |
| 瞳影 | 视觉自画像管理 |
| 本地聊天 | 本地与机器人对话测试 |

## 快速开始

### 环境要求

- Go 1.26+
- Node.js 18+
- GCC（Windows 需 MinGW-w64 或 TDM-GCC，用于 CGO）
- rsrc（Windows 图标编译，构建脚本自动安装）

### 编译

```powershell
# Windows
.\build.ps1

# 指定平台
.\build.ps1 -TargetOS linux -TargetArch amd64
```

### 配置

1. 首次运行自动从模板生成 `configs/config.yaml`
2. 模型配置在仓库根 `local_data/lunar_config.json` 的 `yara_flow` 栏目下
3. Prompt 模板在 `configs/prompts/` 目录

```yaml
bot:
  qq: ""            # Bot QQ 号
  nickname: "语瞳"   # 机器人昵称

trigger:
  auto_reply: true
  base_frequency: 0.3  # 随机回复概率

memory:
  enabled: true
```

### 运行

```powershell
# 在仓库根目录运行（build.ps1 把 YaraFlow.exe 输出到仓库根）
.\YaraFlow.exe
```

> 运行时目录固定为 `subsystem/yara_flow`（`configs/`、`data/`、`log/`、`plugins/` 都在这里）；
> 与主程序共享的 `local_data/lunar_config.json` 位于仓库根目录。
> QQ 适配器已并入主进程，随主程序一起启动，不再需要单独运行 `bridge_adapter.exe`。

启动后：
- Web 仪表盘：`http://localhost:8088`（默认端口，可用 `YARAFLOW_WEBUI_PORT` 覆盖）
- Lunar HTTP 服务：`http://localhost:36789`
- WebSocket：`ws://localhost:36789/ws`
- 指标端点：`http://localhost:8088/debug/vars`
- pprof：`http://localhost:8088/debug/pprof/`

## 项目结构

```
subsystem/yara_flow/
├── cmd/
│   ├── agent/          # 主程序入口（内含 QQ 适配器启动）
│   ├── browser-view/   # 浏览器视图调试工具
│   ├── native-view/    # 原生视图调试工具
│   └── giftest/        # 动图/贴纸调试工具
├── configs/
│   ├── prompts/        # Prompt 模板
│   ├── config_template.yaml
│   └── yara_config_template.json
├── docs/
│   ├── ARCHITECTURE.md
│   ├── PRD.md
│   ├── USAGE_GUIDE.md
│   ├── glossary.md
│   ├── PLUGIN_SYSTEM.md / PLUGIN_DEV_GUIDE.md / PLUGIN_AI_BOUNDARIES.md
│   ├── frontend-development-guide.md
│   ├── LOCAL_TTS_ENGINE_SPEC.md
│   ├── OFFICE_MODE.md / COMPUTER_USE_DESIGN.md
│   ├── agents/           # AI 开发辅助文档
│   ├── adr/              # 架构决策记录
│   ├── extension-modules/
│   ├── internal/         # 内部规划/研究（仅本地，不入库）
│   └── archive/          # 已归档过程记录（仅本地，不入库）
├── extensions/         # 扩展模块（DLC 子进程）
├── internal/
│   ├── bridge/         # QQ 适配器（NapCat ↔ Lunar WebSocket，进程内运行）
│   ├── backup/         # 备份恢复
│   ├── browser/        # 浏览器/WebView 启动
│   ├── bus/            # 事件总线
│   ├── chat/           # 会话管理
│   ├── computeruse/    # 桌面操作
│   ├── config/         # 配置加载与热更新
│   ├── dedupe/         # 消息去重
│   ├── download/       # 文件下载（含迅雷引擎）
│   ├── emoji/          # 表情包管理
│   ├── extension/      # 扩展模块管理器
│   ├── hook/           # Hook 系统
│   ├── jargon/         # 黑话/新词学习
│   ├── knowledge/      # 备忘录/知识库
│   ├── llm/            # LLM Provider、池化、熔断
│   ├── logger/         # 日志系统
│   ├── mcp/            # MCP 客户端
│   ├── metrics/        # 运行时指标
│   ├── monitor/        # SSE 监控数据
│   ├── personality/    # 情绪状态
│   ├── platform/       # 平台适配（Lunar Server）
│   ├── plugin/         # 插件系统引擎
│   ├── pool/           # HTTP 连接池
│   ├── processor/      # 消息处理管线（核心）
│   ├── psyche/         # 心灵系统（自主思考/办公/社区）
│   ├── search/         # 联网搜索引擎
│   ├── storage/        # 数据库与迁移
│   ├── tongshadow/     # 瞳影（视觉自画像）
│   ├── tracing/        # 分布式追踪
│   ├── tts/            # 本地 TTS 引擎与翻译资产
│   ├── voice/          # 语音处理
│   └── webui/          # Web 仪表盘后端 API
├── plugins/            # 插件目录
├── webui/              # React 前端
│   ├── src/
│   │   ├── components/
│   │   ├── pages/
│   │   ├── types/
│   │   └── lib/
│   └── embed.go
├── build.ps1
└── go.mod
```

## 技术栈

| 层 | 技术 |
|----|------|
| 后端 | Go 1.26 |
| 前端 | React 18 + TypeScript + Vite 6 |
| 样式 | TailwindCSS 3 |
| 图表 | Recharts |
| 数据库 | SQLite |
| 配置 | Viper (YAML) |
| 日志 | Zap |
| 插件引擎 | Goja (ES5.1) |
| 通信 | REST API + SSE + WebSocket |
| LLM | OpenAI 兼容 / Anthropic Messages / Gemini 原生协议 |

## 配置热更新

修改 `configs/config.yaml` 后自动重载，无需重启。

## License

MIT

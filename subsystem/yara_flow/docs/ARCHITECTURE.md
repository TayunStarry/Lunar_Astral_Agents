# YaraFlow 架构文档

本文档描述 YaraFlow 的整体架构、核心模块协作关系与数据流。

## 一、系统总览

YaraFlow 是一个基于 Go + React 的智能 QQ 机器人框架，核心设计目标：

- **群级串行处理**：每群独立串行，群间完全并行，消息不串不丢
- **多模型角色分工**：Planner / Replyer / ToolUse / Embedding / VLM 各司其职
- **插件扩展**：Goja JS 沙箱，热加载、权限控制、安全隔离
- **记忆系统**：原文档案 + 人物事实/情景/画像，语义 + 全文 + 原文加权融合

### 架构分层

```
┌─────────────────────────────────────────────────────────────┐
│                     Web 仪表盘 (React)                       │
└──────────────────────────┬──────────────────────────────────┘
                           │ REST + SSE
┌──────────────────────────┴──────────────────────────────────┐
│                    WebUI API 层 (webui/)                     │
├─────────────────────────────────────────────────────────────┤
│                     事件总线 (bus/)                          │
├──────────────┬──────────────┬──────────────┬────────────────┤
│  平台适配    │  消息处理    │   记忆系统    │   插件系统     │
│ (platform/)  │ (processor/) │  (memory/)   │  (plugin/)     │
├──────────────┼──────────────┼──────────────┼────────────────┤
│     LLM 调度      │   联网搜索    │   扩展模块    │   存储层     │
│    (llm/)         │  (search/)   │ (extension/) │ (storage/)  │
└───────────────────┴──────────────┴──────────────┴────────────┘
```

## 二、消息处理管线

这是系统的核心数据流，从消息进入到回复发出：

```
消息进入 (platform)
    │
    ▼
┌─────────────┐
│  去重 dedupe │ ── 5分钟窗口内重复消息拦截
└──────┬──────┘
       │
       ▼
┌─────────────────┐
│ 预处理 processor │ ── 图片视觉分析 / 语音 ASR / 表情包识别
└──────┬──────────┘
       │
       ▼
┌─────────────────────┐
│ GroupProcessor 门控  │ ── 群级串行：每群独立 goroutine
│ - 等待安静期(2s)     │    群间完全并行
│ - 取消息快照         │
└──────┬──────────────┘
       │
       ▼
┌─────────────────────┐
│ TriggerController   │ ── 触发检查：@机器人 / 昵称提及 / 随机
└──────┬──────────────┘
       │
       ▼
┌─────────────────────┐
│ TimingGate          │ ── 纯规则评估是否适合插话（关键词/@提及/图片/冷却/频率）
│ - 紧急度阈值         │    避免不合时宜的回复
│ - 冷却时间           │
└──────┬──────────────┘
       │
       ▼
┌─────────────────────┐
│ 记忆检索 memory      │ ── 向量检索 + 图谱 + 画像
│ - fusion_retriever  │    RRF 融合排序
└──────┬──────────────┘
       │
       ▼
┌─────────────────────┐
│ DecisionMaker       │ ── Planner 多轮推理
│ - decision_loop     │    决定：调用工具 / 等待 / 直接回复
│ - 工具执行          │
└──────┬──────────────┘
       │
       ▼
┌─────────────────────┐
│ ReplyGenerator      │ ── Replyer 生成回复
│ - 风格/角度选择      │    记忆摄入
│ - 质量评估          │
└──────┬──────────────┘
       │
       ▼
┌─────────────────────┐
│ 消息发送 platform   │ ── Hook 链 + 事件总线通知
└─────────────────────┘
```

### 关键设计：群级串行

`GroupProcessor` 是消息处理的核心调度器：

- 每个 `groupID` 拥有独立的 `groupRuntime` 和处理 goroutine
- 消息先缓存到 `pending` 切片，等待 2 秒安静期后取快照批量处理
- 批量消息中，前面的只做预处理（写入会话历史），最后一条走完整 Pipeline
- 处理进行中不会再次触发回复，新消息等下次处理
- 群运行时 2 小时无消息自动淘汰

## 三、核心模块

### 3.1 LLM 调度 (`internal/llm/`)

多模型角色分工，每个角色可配置多个模型，随机选择 + 熔断：

| 角色 | 用途 | 配置键 |
|------|------|--------|
| replyer | 主回复生成：日常聊天回复 | `model_task_config.replyer` |
| planner | 决策规划：意图识别与行为决策 | `model_task_config.planner` |
| tool_use | 聊天侧单步工具调用（不是办公循环） | `model_task_config.tool_use` |
| omni | 心灵自主循环：思考/日记/自我卡/主动发言/兴趣判断/看片总结 | `model_task_config.omni` |
| office | 办公循环：写文件、改代码、跑命令、多步任务。**要用聪明、长上下文的模型（建议 ≥128k），上下文太小或太弱的模型扛不住；`model_list` 为空 = 关闭办公**（不触发办公任务、不注册办公工具） | `model_task_config.office` |
| vlm | 视觉理解 | `model_task_config.vlm` |
| embedding | 文本向量化 | `model_task_config.embedding` |
| voice | 语音识别 | `model_task_config.voice` |

- **Provider 抽象**：支持 3 种协议（OpenAI 兼容、Anthropic Messages API、Gemini 原生）
- **连接池**：HTTP 连接复用，TLS 1.2+ 强制
- **熔断器**：三态机（Closed/Open/HalfOpen），滑动窗口失败计数

### 3.2 记忆系统 (`internal/memory/`)

当前实现以 SQLite 为唯一事实源，分四层：

| 层 | 存储 | 读取方式 |
|------|------|----------|
| 原文档案 | `messages` + `messages_fts`（trigram） | FTS 关键词 + 原文召回 |
| 人物事实 | `mem_facts` | HNSW 语义 + FTS，证据回查 |
| 情景记忆 | `mem_episodes` | HNSW 语义 + 时间/重要度排序 |
| 人物画像 | `mem_profiles` | 按 person_id 读取，跨群聚合 |

- **写入**：消息落库后进入 `mem_ingest_pending`，后台按 36 条/批抽取事实与情景；失败重试 3 次后放弃。
- **融合检索**：事实、情景、原文三路按问题意图加权 RRF（k=60）。
- **注入预算**：画像每轮；事实 ≤3、情景 ≤2、原话 ≤2，总 ≤900 字。
- **情景整理**：每 30 分钟一次，余弦 ≥0.90 的相似情景合并；原记录 `strength=0` 隐藏，不物理删除。
- **降级**：嵌入不可用时退回 FTS；FTS 不可用时退回最近条目。

> 知识图谱、TSM、singleflight、每 30 条写回已不在当前实现中；旧 `internal/tower` 已删除。

### 3.3 插件系统 (`internal/plugin/`)

基于 **LTP9 引擎**（Goja + 每插件独立事件循环）的 JS 沙箱，插件统一为 LTP9 单层包结构：

- **组件模型**：Command / Tool / Event / API 四类组件，全部由 JS 代码函数驱动注册（`engine.command.register` / `engine.tool.register` / `engine.event.subscribe` / `engine.export`），`metadata.json` 中的 `LTP9` 标签声明包身份
- **API 面**：以 `engine.*` 全局对象暴露能力（config / file / image / llm / send / http / network / encoding / crypto / platform / time / sleep 等），按 `permissions.key` 中的 `allow-*` 权限门控注入
- **权限模型**：`permissions.key` 由 `execute.js` 代码哈希（sha256）加密权限清单生成，未声明的 API 不注入；开发模式可跳过校验
- **热加载**：目录指纹对账（reconcile），周期扫描包目录 metadata/脚本/密钥/配置的 mtime 与大小，变化自动重载/卸载
- **安全沙箱**：插件加载 30 秒超时、路径遍历防护（文件操作限定插件 `data/` 目录）、`setTimeout`/`setInterval` 禁用（延时用同步 `engine.sleep(ms)`）
- **宿主接线**：主程序注入模型池（`engine.llm`）、发送通道（`engine.send`）、平台能力（`engine.platform`：禁言/撤回命令、用户解析）

详见 [插件系统架构](PLUGIN_SYSTEM.md) 和 [插件开发指南](PLUGIN_DEV_GUIDE.md)。

### 3.4 联网搜索 (`internal/search/`)

三种搜索深度，级联策略：

| 模式 | 说明 |
|------|------|
| simple | 简易搜索，快速返回摘要 |
| webpage | 常规搜索，抓取网页内容 |
| depth | 深度搜索，多轮子问题分解与校验 |

支持百度 / 搜狗 / Bing / DuckDuckGo 多引擎。

### 3.5 存储层 (`internal/storage/`)

- **SQLite** 单文件数据库
- **迁移系统**：版本化迁移（001-018），启动时自动应用
- **FTS5** 全文检索（消息内容、知识库）
- **Repository 模式**：`message_repo`、`user_manager`

## 四、事件驱动

`internal/bus/` 提供进程内事件总线，解耦模块通信：

| 事件 | 发布者 | 订阅者 |
|------|--------|--------|
| `message.received` | platform | 消息计数器 |
| `message.processed` | processor | 事件日志 |
| `decision.made` | processor | 事件日志 |
| `reply.generated` | processor | 事件日志 |
| `reply.sent` | processor | 事件日志 |
| `config.reloaded` | config.WatchConfig | ConfigReloader |

事件总线有 panic recovery，单个订阅者崩溃不影响其他订阅者。

## 五、配置热更新

`internal/config/` 基于 Viper 实现：

- 修改 `configs/config.yaml` 后自动重载（fsnotify 监听）
- 重载事件通过事件总线广播，各模块订阅后自行更新配置
- 模型配置在 `local_data/lunar_config.json` 的 `yara_flow` 栏目下

## 六、可观测性

| 维度 | 模块 | 说明 |
|------|------|------|
| 指标 | `internal/metrics/` | expvar 导出，`/debug/vars` 端点 |
| 监控 | `internal/monitor/` | SSE 推送处理阶段状态、Prompt 预览 |
| 追踪 | `internal/tracing/` | 轻量 Span，关联 trace_id |
| 日志 | `internal/logger/` | Zap 结构化日志，按日轮转 |

## 七、Web 仪表盘

前后端分离：

- **后端** (`internal/webui/`)：REST API + SSE 实时推送
- **前端** (`webui/`)：React 18 + TypeScript + Vite + TailwindCSS
- **鉴权**：Token 认证，24 小时自动轮换
- **页面**：Dashboard / Chat / Plugins / PluginConfig / ModelConfig / BotConfig / AdapterConfig / Memory / Knowledge / Jargon / Logs / Emoji / Background / TongShadow / LocalChat（共 15 个页面）

## 八、启动流程

`cmd/agent/main.go` 的 6 阶段启动：

1. **配置与基础设施**：config / logger / metrics / tracing / storage / llm
2. **记忆系统**：embedder / memoryStore / vectorStore / memoryManager
3. **会话与 Hook**：hook / chatManager / messageFilter
4. **机器人核心**：pluginManager / chatBot / knowledge / tongshadow / graphMemory
5. **事件总线**：bus.Init / 订阅注册 / config.WatchConfig
6. **启动服务**：platform.LunarServer / pluginManager.LoadAll / emoji / extension / webui

启动后监听 SIGINT/SIGTERM，30 秒超时优雅关闭。

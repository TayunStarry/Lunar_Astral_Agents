# 星月智能 · 系统文档

> 面向**家用小显存 Windows 台式机**的全模态桌面人格模拟智能体。
> 本目录是 `Lunar_Astral_Agents` 当前代码实现的权威说明：所有描述都以仓库里的 Go / CGO / C++ 源码为准，不描述历史方案。
> 仓库入口与快速开始见 [根 README](../../README.md)。

---

## 一、这套系统是什么

星月智能是一台"住在桌面上的两个人"：

- **月华**：多媒体艺术创作人格。聊天、绘画、写歌、演绎故事、看片、逛论坛、主动推送。
- **琉璃**：文件与配置操作人格。读写文件、整理资料、改配置、写故事、操作桌面、调用扩展应用。

两个人格共用同一套**眼睛（视觉理解）**、**记忆（远期记忆库）**、**双手（资源句柄与工具）**，但各自持有一份独立的**连续上下文（KV 快照）**，所以在长时间相处里，她们记得住"刚才说到哪"，也记得住"你以前说过什么"。

系统不依赖 Python：推理、服务、界面、构建全部由 **Go + CGO + C++** 完成，模型推理在本机 `selenode_runtime.dll` 内跑完。

---

## 二、七个核心机制（本目录的主线）

| 机制 | 一句话定位 | 详述 |
|---|---|---|
| **统一推理引擎** Selenode Unified Inference Runtime | 一个进程内的原生后端，同时承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐 / 三套 TTS / 歌词对齐 / 人声分离 | [03-统一推理引擎-Selenode.md](03-统一推理引擎-Selenode.md) |
| **核心主程序** Lunar Harness · Flash | 单链调度 + 人格回合 + 引擎直驱；轻上下文、快交接 | [02-核心主程序-LunarHarness-Flash.md](02-核心主程序-LunarHarness-Flash.md) |
| **资源句柄** Resource Handle | 文件、图片、音频、视频、动图、网页、记忆统一编址，模型只搬句柄不搬正文 | [05-资源句柄.md](05-资源句柄.md) |
| **KV 缓存快照** KV Cache Snapshot | 按"模型指纹 + 智能体标识"保存完整上下文，跨轮复用、跨模型切换仍可命中、可落盘跨重启 | [04-KV缓存快照.md](04-KV缓存快照.md) |
| **智能体阵列** Agent Matrix | 一族专职智能体接力完成一件任务，统一"四输入三输出"契约 | [06-智能体阵列.md](06-智能体阵列.md) |
| **远期记忆** Prospective Memory | 跨会话的语义记忆：分区、向量检索、运行时索引 + 主动查询、双人格共享 | [08-远期记忆.md](08-远期记忆.md) |
| **生活事件** Life Events | 只在人格互动回合按概率产出的生活背景素材，不生成聊天正文 | [12-生活事件系统.md](12-生活事件系统.md) |

---

## 三、阅读路径

**第一次接触这个项目**，按顺序读：

1. [01-系统全景.md](01-系统全景.md) —— 目标、边界、分层、全模态能力矩阵
2. [02-核心主程序-LunarHarness-Flash.md](02-核心主程序-LunarHarness-Flash.md) —— 进程怎么起来，一条消息怎么走完
3. [03-统一推理引擎-Selenode.md](03-统一推理引擎-Selenode.md) —— 模型怎么被装进显存、怎么被调度
4. [06-智能体阵列.md](06-智能体阵列.md) —— 智能体如何接力、契约是什么

**要改功能**：

- 改对话行为、提示词、输出格式 → 02、09
- 加一个智能体或工具 → 06、09
- 动 KV 缓存、显存策略 → 03、04
- 动文件、图片、音频的存取 → 05
- 动记忆索引、主动检索与写库 → 08
- 动生活事件、饭点、场景与随机内容 → 12
- 动绘画、音乐、演绎、日记 → 10
- 动扩展包、检索、观影、论坛、QQ → 07

**要发布**：11 + 附录 A。

---

## 四、术语表

| 术语 | 含义 | 代码位置 |
|---|---|---|
| 星月智能 | 产品名，桌面上的人格模拟智能体 | 仓库根 `README`、启动器 |
| 月枢 / Selenode | 统一推理引擎；一个 DLL 承载全部模态 | `subsystem/selenode_runtime/`（独立模块）、`cpp/` |
| Lunar Harness | 主程序（Go 进程），承载调度、服务、界面 | `subsystem/lunar_harness/` |
| Flash | 设计取向：上下文按需注入 + 交接从已有上下文续算 | 全局约定，不是单独模块 |
| 人格回合 | 一批消息只交给一个月华或琉璃回合处理 | `chain/persona` |
| 智能体 | `agents/<Name>/` 下的专职推理单元，唯一允许发起模型调用的位置 | `agents/`、`protocol/agentbase` |
| 聚合工具 | 一个工具用 `type` 分支承载一族能力，输入输出固定四进三出 | `protocol/agentdispatch` |
| 句柄 | `@D.003` 这类稳定引用，指向文件 / 图片 / 音频 / 视频 / 动图 / 网页 | `engine/resource` |
| KV 快照 | 某智能体上一次完整上下文的 KV 字节 + token 序列 | `cpp/include/kvstore/kv_store.h` |
| 块仓库 | 快照字节的内容寻址存储（`blocks/<sha>` + 每份快照一份 manifest） | `cpp/include/kvstore/kv_disk.h` |
| 热点名单 | 允许跨调用保留快照的非人格智能体 Top-K | `app/hot_agents.go` |
| 远期记忆 | 跨会话语义记忆库（区别于"本轮消息"） | `engine/memory` |
| 对话者记忆索引 | 运行时给出条数 / 最近发言时间 / 态度（仅真实用户），正文由人格按需检索 | `chain/persona/runtime_message.go` |
| 引擎直驱 | 外部 HTTP 请求直接进引擎，不排队、不占 Tick、不产生工具循环 | `subsystem/selenode_runtime/chat/direct.go` |

---

## 五、图示索引

文档内嵌的图分为两类：

- **Mermaid 图**：直接写在 Markdown 里，GitHub / Gitee / Typora / VS Code 均可渲染，适合流程与时序。
- **SVG 图**：放在 [`assets/`](assets/) 下，矢量、可缩放、随仓库分发，适合分层与结构。

| 图 | 出现在 |
|---|---|
| `assets/architecture-layers.svg` 分层架构 | 01 |
| `assets/modality-matrix.svg` 全模态矩阵 | 01、03 |
| `assets/request-flow.svg` 一条消息的完整旅程 | 02 |
| `assets/engine-slots.svg` 引擎槽位与显存 | 03 |
| `assets/kv-snapshot.svg` KV 快照生命周期 | 04 |
| `assets/handle-lifecycle.svg` 句柄生命周期 | 05 |
| `assets/agent-matrix.svg` 智能体阵列与四进三出 | 06 |
| `assets/memory-recall.svg` 远期记忆与主动检索 | 08 |

---

## 六、文档与代码的对应关系（硬约定）

- 文档只写**当前实现**。不写"曾经如何"、不写兼容分支、不写未来计划。
- 参数、默认值、上限一律从代码常量与 `local_data/config/*.yaml` 取，文档与代码冲突时以代码为准，并应当修正文档。
- 新增机制时，先改代码，再改本目录对应文档；跨文档引用用相对路径。
- 相关硬性规范在 `.trae/rules/`：`agent-chain-boundary.md`（谁可以调模型）、`development-constraints.md`（截断 / 记忆 / 迁移）、`life-chain-memory.md`（记忆写入与窗口轮转）、`life-events.md`（生活事件触发与内容边界）。

---

## 七、注释与命名约定

这套代码的注释只解释**为什么这样做、边界在哪里**，不记录"以前怎么做"。命名遵循以下约定：

| 对象 | 约定 | 示例 |
|---|---|---|
| Go 包 | 短、小写、单数，不叫 `util` / `common` | `agentbase`、`resourcehub`、`lyricsync` |
| 导出标识 | PascalCase；注释以标识名开头 | `Assemble`、`SynthesizeBase64` |
| 内部标识 | camelCase；避免 `Get` 前缀与无意义缩写 | `cacheKeyFor`、`resolveRefAudio` |
| 智能体 ID | snake_case，登记在 `protocol/agentinfo`，不得漂移 | `document_reader`、`music_shot` |
| 布尔 | `is` / `has` / `can` / `allow` 开头或明确的形容词 | `flashAttn`、`allowLAN`、`keepLoaded` |
| 资源句柄 | `@<类型码>.<序号>`，类型码大写单字母 | `@D.003`、`@I.021` |
| 配置键 | YAML 小写下划线；与 Go 字段一一对应 | `kv_cache_hot_agents`、`idle_unload_seconds` |

术语统一使用：**人格回合**（不是"思维链"）、**智能体**（不是"子模型"）、**句柄**（不是"文件 ID"）、**快照**（不是"缓存文件"）、**引擎直驱**（不是"直连模式"）。

---

## 八、项目流程参考

这三份不是系统实现文档，而是仓库的协作约定，保留在本目录供查阅：

- [domain.md](domain.md)：领域术语与架构决策约定
- [issue-tracker.md](issue-tracker.md)：用本地 Markdown 跟踪 Issue 的流程
- [triage-labels.md](triage-labels.md)：Issue 分诊标签词汇表

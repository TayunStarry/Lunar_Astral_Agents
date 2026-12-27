# 开发文档

> 这层写给维护者：模块职责、契约、常量与边界。用户文档在上一层 [../README.md](../README.md)。

> 所有描述以仓库里的 Go / CGO / C++ 源码为准，不描述历史方案。README 根目录的快速开始见 [仓库 README](../../../README.md)。

---

## 篇目

| # | 文档 | 讲什么 |
|---|---|---|
| 01 | [系统全景](01-系统全景.md) | 目标、四条硬边界、分层职责、进程与数据根、关键运行指标 |
| 02 | [核心主程序 Lunar Harness · Flash](02-核心主程序-LunarHarness-Flash.md) | 启动顺序、装配顺序、Tick 与三套体系、一条消息怎么走完 |
| 03 | [统一推理引擎 Selenode](03-统一推理引擎-Selenode.md) | 模型装载、槽位、C ABI、模态适配 |
| 04 | [KV 缓存快照](04-KV缓存快照.md) | 快照键、命中与恢复、落盘与预算 |
| 05 | [资源句柄](05-资源句柄.md) | 句柄文法、句柄库、入库与取回、回收 |
| 06 | [智能体阵列](06-智能体阵列.md) | 阵列全景、统一工具输入输出、接力模式、新增智能体清单 |
| 07 | [外部工具与扩展包](07-外部工具与扩展包.md) | 检索、观影、QQ、LTPX、桌面操作 |
| 08 | [远期记忆](08-远期记忆.md) | 分区、向量检索、运行时索引与主动检索 |
| 09 | [调度与智能体分层](09-调度与智能体分层.md) | Tick、回合、模型租约、分层边界 |
| 10 | [创作与音乐](10-创作与音乐.md) | 绘画、音乐、MV、日记 |
| 11 | [运行配置与构建部署](11-运行配置与构建部署.md) | 端口、配置、构建、部署、排障 |
| 12 | [生活事件系统](12-生活事件系统.md) | 触发条件、内容边界、与人格回合的关系 |
| 附录 A | [模型与参数参考](附录A-模型与参数参考.md) | 用途映射、模型清单、槽位推导、字段与默认值、常量速查（含 3 张图） |

> Priori-Routing 1 的工具模型与单文件 GGUF 格式规范属于模型项目文档，位于 `environment/training/docs/priori_routing/`。

用户向的配置速查在 [../附录-配置参考.md](../附录-配置参考.md)，两边的默认值同源，冲突以配置与代码为准。

---

## 阅读路径

**第一次接触这个项目**，按顺序读：

1. [01-系统全景](01-系统全景.md) —— 目标、边界、分层
2. [02-核心主程序](02-核心主程序-LunarHarness-Flash.md) —— 进程怎么起来，一条消息怎么走完
3. [03-统一推理引擎](03-统一推理引擎-Selenode.md) —— 模型怎么被装进显存、怎么被调度
4. [06-智能体阵列](06-智能体阵列.md) —— 智能体如何接力、契约是什么

**要改功能**：

- 改对话行为、提示词、输出格式 → 02、09
- 加一个智能体或工具 → 06、09
- 动 KV 缓存、显存策略 → 03、04
- 动文件、图片、音频的存取 → 05
- 动记忆索引、主动检索与写库 → 08
- 动生活事件、饭点、场景与随机内容 → 12
- 动 Priori-Routing 模型开发、训练与单文件权重格式 → `environment/training/docs/priori_routing/`
- 动绘画、音乐、日记 → 10
- 动扩展包、检索、观影、QQ → 07

**要发布**：11 + 附录 A。

---

## 术语表

| 术语 | 含义 | 代码位置 |
|---|---|---|
| 星月智能 | 产品名，桌面上的人格模拟智能体 | 仓库根 `README`、启动器 |
| 月枢 / Selenode | 统一推理引擎；一个 DLL 承载全部模态 | `subsystem/selenode_runtime/`（独立模块）、`cpp/` |
| Lunar Harness | 主程序（Go 进程），承载调度、服务、界面 | `subsystem/lunar_harness/` |
| Flash | 设计取向：上下文按需注入 + 交接从已有上下文续算 | 全局约定，不是单独模块 |
| 人格回合 | 一批消息只交给一个月华或琉璃回合处理 | `chain/persona` |
| 智能体 | `agents/<Name>/` 下的专职推理单元，唯一允许发起模型调用的位置 | `agents/`、`protocol/agentbase` |
| 聚合工具 | 一个带分支的工具用 `type` 选择分支；非分支工具不暴露 `type`，输入输出仍走统一原语 | `protocol/agentdispatch` |
| 句柄 | `@D.003` 这类稳定引用，指向文件 / 图片 / 音频 / 视频 / 动图 / 网页 | `engine/resource` |
| KV 快照 | 某智能体上一次完整上下文的 KV 字节 + token 序列 | `cpp/include/kvstore/kv_store.h` |
| 块仓库 | 快照字节的内容寻址存储（`blocks/<sha>` + 每份快照一份 manifest） | `cpp/include/kvstore/kv_disk.h` |
| KV 快照策略 | 仅人格智能体保留跨轮快照；非人格请求 `ckpt=0` 不写 SSD | `protocol/agentbase`、`engine/logbuf/kv_stats.go` |
| 远期记忆 | 跨会话语义记忆库（区别于"本轮消息"） | `engine/memory` |
| 对话者记忆索引 | 运行时给出条数 / 最近发言时间 / 态度（仅真实用户），正文由人格按需检索 | `chain/persona/runtime_message.go` |
| 引擎直驱 | 外部 HTTP 请求直接进引擎，不排队、不占 Tick、不产生工具循环 | `subsystem/selenode_runtime/chat/direct.go` |

---

## 硬约定

- 文档只写**当前实现**。不写"曾经如何"、不写兼容分支、不写未来计划。
- 参数、默认值、上限一律从代码常量与 `local_data/config/*.yaml` 取；文档与代码冲突时以代码为准，并应当修正文档。
- 新增机制时先改代码，再改本目录对应文档。
- 硬性规范在 `.trae/rules/`：`development-constraints.md`（全局硬约束）、`agent-chain-boundary.md`（谁可以调模型）、`life-chain-memory.md`（记忆与窗口轮转）、`life-events.md`（生活事件）、`backend-development-guide.md`（Go 后端）、`frontend-development-guide.md`（前端）、`prompt-authoring.md`（提示词）、`git-commit-message.md`（提交与推送）。

---

## 注释与命名约定

注释只解释**为什么这样做、边界在哪里**，不记录"以前怎么做"。命名约定：

| 对象 | 约定 | 示例 |
|---|---|---|
| Go 包 | 短、小写、单数，不叫 `util` / `common` | `agentbase`、`resourcehub`、`lyricsync` |
| 导出标识 | PascalCase；注释以标识名开头 | `Assemble`、`SynthesizeBase64` |
| 内部标识 | camelCase；避免 `Get` 前缀与无意义缩写 | `cacheKeyFor`、`resolveRefAudio` |
| 智能体 ID | snake_case，登记在 `protocol/agentinfo`，不得漂移 | `document_reader`、`music_shot` |
| 布尔 | `is` / `has` / `can` / `allow` 开头或明确的形容词 | `flashAttn`、`allowLAN`、`keepLoaded` |
| 资源句柄 | `@<类型码>.<序号>`，类型码大写单字母 | `@D.003`、`@I.021` |
| 配置键 | YAML 小写下划线；与 Go 字段一一对应 | `idle_unload_seconds`、`spec_draft_max` |

术语统一使用：**人格回合**（不是"思维链"）、**智能体**（不是"子模型"）、**句柄**（不是"文件 ID"）、**快照**（不是"缓存文件"）、**引擎直驱**（不是"直连模式"）。
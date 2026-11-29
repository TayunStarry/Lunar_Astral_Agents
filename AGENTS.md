## 框架定位：Lunar Harness Flash

`Lunar Harness` 是本项目的组织框架名；`Flash` 是框架的设计取向——轻量上下文密度 + 快速上下文交接。

月枢统一推理架构（Selenode Unified Inference Runtime，自编译 `Selenode`）在进程内承载 LLM / VLM / 嵌入 / ASR / 图像 / 音乐与三套 TTS，引擎按智能体保存**完整上下文 KV 快照**（提示词 + 已生成 token），并在模型卸载时把快照寄存到进程级注册表，同模型再次装载时恢复。因此 `Flash` 指：

- **轻**：上下文仍然按需注入，不靠常驻无关内容换缓存命中。
- **快**：智能体互调、模型切换都从已有上下文的末尾继续，不重复 prefill；A 智能体等 B 智能体返回后，直接续算。

它对设计取舍的约束：

- **上下文预算**：按需注入，不把整库记忆、全部历史或完整大文件一次性塞进上下文。
- **避免冗余注入**：同一资料只保留一个句柄；检索结果先去重再交给模型。
- **按需加载**：大文档先给目录与摘要，需要时定向读取；工具结果按智能体声明的上限返回结构化字段与句柄，不整篇回灌。
- **缓存口径**：上下文缓存是调度的一等原语。任何新增链/智能体都必须让上下文可命中，不得以降低命中率换取密度。

## 硬性架构约定

### 智能体与链边界

只有 `protocol/agentbase` 能发起模型推理；`chain/`、`engine/`、`server/`、`executors/` 一律不得自行构造模型请求、解析流式输出或持有 `StreamRequest`。链只负责编排与调用智能体。完整约束、自查命令、新增链/智能体清单与包级 Stream 现状见 `.trae/rules/agent-chain-boundary.md`。

### 调度：单链 + 人格回合 + 引擎直驱

- **单链**：调度只有 `chain/persona` 一条链，唯一 1 秒 Tick 驱动「对话（300）/ 分镜（200）/ 生活（100）」三套体系；`chain/life` 只做固定维护、生活规划与 B 站消息投递，不执行事件。
- **人格回合**：一批消息只交给一个月华或琉璃回合，由该人格用自然语言工具自行决定调用哪个子智能体；生活系统只产出规划设想，不执行事件。
- **引擎直驱**：`/agent/chat/completions` 由月枢引擎直驱（`engine/selenode/transport` 的 `DirectChat`），不排队、不占 Tick、不产生工具循环。
- 所有工具与智能体互动统一走 `protocol/agentdispatch` 的四输入三输出契约，一个能力一个工具；新增能力优先扩写既有工具的 `type` 枚举，不另起机制。

### 月枢统一推理架构（Selenode Unified Inference Runtime）

- 统一推理模块位于 `subsystem/lunar_harness/engine/selenode/`，一个进程内后端承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐与三套 TTS。
- **完整性约定**：推理能力连同其 Go 实现与 HTTP 端点都属于 `engine/selenode`（`runtime`、`scheduler`、`speech`、`transport`、`broadcaster`、`musicgen`、`config`、`native`、`httpapi`）。其他模块只允许调用这些包，不得在 `server/`、`engine/` 其他地方再实现模型调用机制；HTTP 层只注册路由。
- 模型清单由 `local_data/config/models.yaml` 声明（`engine/selenode/config`）：`id` / `kind`（llm、vlm、embedding、asr、music、image、tts、align、separate）/ `slot` / `backend` / 权重路径 / 上下文与采样参数。
- 原生层按序号产出 `local_data/engine/selenode_runtime_<序号>.dll`：1 对话、2 图像、3 Qwen3-TTS、4 OmniVoice、5 MiniMax Music 3（音乐）、6 歌词强制对齐与人声分离、9 GPT-SoVITS；对外统一为 `cpp/include/selenode_runtime.h` 的 `ht_*` C ABI。1~5 为 GGML 体系，6 为 GGML（对齐）+ ONNX Runtime（分离）混合，9 为 ONNX Runtime 体系（序号隔开，避免与 GGML 项目抢连续位）。
- 所有 CMake 构建树收敛到 `engine/selenode/build/`（`ggml`、`out`、`out_image`、`out_qwen_tts`、`out_omnivoice_tts`、`out_minimax_music`、`out_aligner`、`out_gpt_sovits`、`onnxruntime`、`smoke`）；单个库的增量构建运行对应 `build_*.ps1`。
- GPU 后端在 `ht_init` 时探测一次（CUDA → Vulkan → CPU），结果进程内固定；共享 ggml 同时编入 CUDA 与 Vulkan，模型只使用选定后端的设备，未选中的 GPU 后端不参与切层。

### KV 上下文驻留

- 每个智能体的模型请求必须携带稳定的 `Agent` 标识（由 `protocol/agentbase` 注入为原生引擎的 `cache_key`）；显示名只作兜底，同一智能体的标识不得漂移。
- 原生层按「模型指纹 + Agent 标识」保存快照：模型文件、上下文长度、KV 量化、FlashAttention 一致时才可复用；快照包含提示词与已生成 token。
- 模型卸载（切到视觉/绘图/音乐等占用 `gpu_generate` 槽位的模型）时，快照寄存到进程级注册表，同模型重新装载时恢复；禁止在卸载路径清空快照。
- `kv_prefix_cache_mb` 是每个模型的快照内存上限（MiB，默认 1024），`0` 关闭；快照按 LRU 淘汰，不能依赖它永久保存历史。
- 链与智能体不得自行拼接或缓存模型请求来「模拟」上下文连续性；连续性只由引擎快照与 `protocol/agentbase` 提供。

### 截断、记忆与版本迁移

以下四条为强制约束，完整判据与自查提示见 `.trae/rules/development-constraints.md`：

1. **文本截断**：默认禁止未经授权的截断；承担信息传递功能的文本必须完整整条传输，不得自行决定截断长度。仅平台/协议硬限制可在对外发布出口处限制并注明依据。
2. **生活系统记忆**：跨轮次记忆优先写统一记忆库（`engine/memory`）：聊天正文按发言人分区，作品经历按能力写固定分组（`GroupStoryboard`、`GroupDiary`），条目用 `ContextRecord` 记录对象/正文/链接；双人格共享同一份记忆与日记。禁止链内自建消息历史、摘要缓存或记忆 JSON；运行时消息不携带「刚才在做什么」这类活动状态。仅文件路径、句柄、任务断点、队列游标等操作性状态可自定义存储。细则见 `.trae/rules/life-chain-memory.md`。
3. **旧数据迁移**：只允许一次性、有明确终点的升级流程。当前在启动流程内的唯一升级是记忆库磁盘布局迁移（`engine/memory/migrate.go`：旧分片 → 按发言人分区，迁移后校验条数并写 `memory_layout.json`）；其他旧版数据升级一律用一次性外部脚本，脚本不入仓库、不进启动流程。主代码严禁旧版兼容分支、补列、字段别名与迁移开关。用户未明确要求前，宁可丢失旧版数据，也不保留旧版兼容。
4. **升级方向**：必须「旧版代码适配新版逻辑」，严禁新代码迁就旧版实现；不保留历史包袱、废弃分支、双写双读与版本嗅探。

## 项目流程约定

### Issue tracker

Issues tracked as local markdown files under `.scratch/`. See `local_data/references/issue-tracker.md`.

### Triage labels

Default label vocabulary (needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix). See `local_data/references/triage-labels.md`.

### Domain docs

领域术语与架构决策的约定见 `local_data/references/domain.md`。

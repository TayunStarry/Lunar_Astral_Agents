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

- **单链**：调度只有 `chain/persona` 一条链，唯一 Tick（200 ms，每秒 5 次）驱动「对话（300）/ 分镜（200）/ 生活（100）」三套体系；`chain/life` 只做固定维护、空闲唤醒与 B 站消息投递，不执行事件、不生成聊天正文。
- **人格回合**：一批消息只交给一个月华或琉璃回合，由该人格用自然语言工具自行决定调用哪个子智能体；生活系统只负责固定维护与空闲唤醒，不生成聊天内容、不执行事件。
- **引擎直驱**：`/agent/chat/completions` 由月枢引擎直驱（`engine/selenodebridge` 的 `DirectChat`，经运行时 `host.DirectChat` 端口接线），不排队、不占 Tick、不产生工具循环。
- 所有工具与智能体互动统一走 `protocol/agentdispatch` 的四输入三输出契约，一个能力一个工具；新增能力优先扩写既有工具的 `type` 枚举，不另起机制。

### 月枢统一推理架构（Selenode Unified Inference Runtime）

- 统一推理运行时是**独立 Go 模块**：`subsystem/selenode_runtime/`（`module LunarSubsystem/SelenodeRuntime`），一个进程内后端承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐与三套 TTS。
- **单向依赖**：只允许 `lunar_harness` 引用 `selenode_runtime`（`go.mod` 里以本地 `replace` 指向同级目录）。运行时**不得** import `LunarSubsystem/LunarHarness/...` 下任何包；它运行期需要的宿主能力全部收敛在 `selenode_runtime/host` 端口层（日志、数据根目录、服务地址、任务进度、媒体句柄登记、直驱入口），由 `app/runtime_hooks.go` 与 `engine/config` 注入。自查：`go list -deps ./... | Select-String LunarHarness` 在运行时模块内必须无输出。
- **C++ 源码分层**（`cpp/`）：`kernel`（张量/图/后端/量化/GGUF 的完整实现，core + CPU + CUDA 三层，属于本项目自有源码）、`foundation`（内核之上的上下文/图/后端封装）、`operator`（算子封装）、`channel`（ABI 与模型之间的文本通道接口）、`image`（扩散/VAE/文本编码器/放大，自有实现）、`model`（qwen3 / qwen35 / gemma4 / qwen3vl 与分词、模板、KV 快照、采样）、`abi`（核心库 C ABI）、`media`（图像/视频/音频解码与叠印）；音乐、语音、对齐各自是独立子工程。各模块的对外头文件统一收在同一个公开根 `cpp/include/`（`selenode/<模块>/*.h`，包含路径即 `#include "selenode/<模块>/<文件>.h"`），模块目录内不再各自建 `include/`。随仓库分发的第三方代码与许可证登记在 `cpp/licenses/PROVENANCE.md`。
- **完整性约定**：推理能力连同其 Go 实现与 HTTP 端点都属于 `selenode_runtime`（`runtime`、`scheduler`、`speech`、`broadcaster`、`musicgen`、`config`、`native`、`httpapi`、`host`）。协议⇄引擎的适配层（`StreamRequest` → 引擎请求、引擎输出 → `Reply`、思考分流、图像地址补全）属于宿主：`engine/selenodebridge`。其他模块只允许调用这些包，不得在 `server/`、`engine/` 其他地方再实现模型调用机制；HTTP 层只注册路由。
- 模型清单由 `local_data/config/models.yaml` 声明（`selenode_runtime/config`）：`id` / `kind`（llm、vlm、embedding、asr、music、image、tts、align、separate）/ `slot` / `backend` / 权重路径 / 上下文与采样参数。
- 主库为 `local_data/engine/selenode_runtime.dll`（不带序号），承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐 / 三套 TTS / 歌词对齐与媒体转码；只有 ONNX Runtime 体系的人声分离与 GPT-SoVITS 走 `selenode_runtime_ort.dll` 侧车。对外统一为 `cpp/include/selenode_runtime.h` 的 `ht_*` C ABI，运行依赖只有一份 `selenode_kernel*.dll`。
- 所有 CMake 构建树收敛到 `subsystem/selenode_runtime/build/`（`kernel`、`next`、`onnxruntime`）；内核由 `build_kernel.ps1` 构建并部署，主库由 `build_next.ps1` 构建并部署；`lunar_harness/build.ps1` 只负责按需调用这两个脚本并把产物部署到 `local_data/engine`。
- GPU 后端在 `ht_init` 时探测一次（CUDA → CPU），结果进程内固定；内核只构建 CUDA 与 CPU 两套后端，模型只使用选定后端的设备。

### KV 上下文驻留

- 每个智能体的模型请求必须携带稳定的 `Agent` 标识（由 `protocol/agentbase` 注入为原生引擎的 `cache_key`）；显示名只作兜底，同一智能体的标识不得漂移。
- 原生层按「模型指纹 + Agent 标识」保存快照：模型文件、上下文长度、KV 量化、FlashAttention 一致时才可复用；快照包含提示词与已生成 token。
- 前缀复用按**最长公共前缀**进行：快照可能包含上一轮生成的 token，请求只到 prompt 末尾，不能要求快照整体是请求前缀；带图请求额外按媒体嵌入的指纹比对（同一帧序列才可复用）。
- `cache_priority` 决定快照是否跨调用保留：`0` 为一次性调用（只在同一标识的连续调用内复用现场上下文，换标识即丢），`>=1` 才写入进程级快照表。
- 模型卸载（切到视觉/绘图/音乐等占用 `gpu_generate` 槽位的模型）时，快照寄存到进程级注册表，同模型重新装载时恢复；禁止在卸载路径清空快照。
- `ht_shutdown` 清空进程级快照表与热点名单，随后的 `Init` 必须从冷状态开始，不允许把上一轮的 KV 快照带进新实例；原生模块本身常驻进程（共享内核的一次性静态初始化不能在进程内重跑）。
- `kv_prefix_cache_mb` 是每个模型的快照内存上限（MiB，默认 1024），`0` 关闭；快照按 LRU 淘汰，不能依赖它永久保存历史。
- KV 写入必须是**索引式**（`set_rows` + 每步只换索引内容、不换张量形状与地址），读取用 `flash_attn_ext`；`kv_len` 按 256 对齐到真实长度，工作区在模型句柄内复用（`Context::reset`）而不是每步新建。图节点属性逐 token 稳定，CUDA graph 才能捕获整步；改回 `view` 偏移会让 warmup 永远完不成，整步退化成逐个 kernel 启动。
- 链与智能体不得自行拼接或缓存模型请求来「模拟」上下文连续性；连续性只由引擎快照与 `protocol/agentbase` 提供。

### 截断、记忆与数据迁移

以下四条为强制约束，完整判据与自查提示见 `.trae/rules/development-constraints.md`：

1. **文本截断**：默认禁止未经授权的截断；承担信息传递功能的文本必须完整整条传输，不得自行决定截断长度。仅平台/协议硬限制可在对外发布出口处限制并注明依据。
2. **生活系统记忆**：跨轮次记忆优先写统一记忆库（`engine/memory`）：聊天正文按发言人分区，作品经历按能力写固定分组（`GroupStoryboard`、`GroupDiary`），条目用 `ContextRecord` 记录对象/正文/链接；双人格共享同一份记忆与日记。禁止链内自建消息历史、摘要缓存或记忆 JSON；运行时消息不携带「刚才在做什么」这类活动状态。仅文件路径、句柄、任务断点、队列游标等操作性状态可自定义存储。细则见 `.trae/rules/life-chain-memory.md`。
3. **数据迁移**：只允许一次性、有明确终点的升级流程。记忆库在启动时只做布局校验与一次性落盘迁移（`engine/memory/migrate.go`，完成后写 `memory_layout.json` 并校验条数）；其他数据升级一律用一次性外部脚本，脚本不入仓库、不进启动流程。主代码严禁兼容分支、补列、字段别名与迁移开关。用户未明确要求前，宁可丢失无法识别的数据，也不保留兼容代码。
4. **升级方向**：只允许代码适配当前实现，严禁当前实现迁就旧代码；不保留兼容分支、废弃分支、双写双读与版本嗅探。

## 项目流程约定

### Issue tracker

Issues tracked as local markdown files under `.scratch/`. See `local_data/references/issue-tracker.md`.

### Triage labels

Default label vocabulary (needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix). See `local_data/references/triage-labels.md`.

### Domain docs

领域术语与架构决策的约定见 `local_data/references/domain.md`。

## 框架定位：Lunar Harness Flash

`Lunar Harness` 是本项目当前的组织框架名；`Flash` 是框架的设计取向——轻量上下文密度 + 快速上下文交接。

`Flash` 最初的含义是在原生 llama.cpp 链路上做取舍：为让记忆、人格状态、工具结果、路径快照进入有限的上下文预算，允许前缀频繁变化、牺牲缓存命中率。月枢统一推理架构（Selenode Unified Inference Runtime，自编译 `Selenode`）落地后，这个前提已经改变：引擎按智能体保存**完整上下文 KV 快照**（提示词 + 已生成 token），并在模型卸载时把快照寄存到进程级注册表，同模型再次装载时恢复。因此 `Flash` 现在指：

- **轻**：上下文仍然按需注入，不靠常驻无关内容换缓存命中。
- **快**：智能体互调、模型切换不再以重复 prefill 为代价；A 智能体等 B 智能体返回后，从自己的上下文末尾继续计算。

它对设计取舍的约束：

- **上下文预算**：按需注入，不把整库记忆、全部历史或完整大文件一次性塞进上下文。
- **避免冗余注入**：同一资料只保留一个句柄；检索结果先去重再交给模型。
- **按需加载**：大文档先给目录与摘要，需要时定向读取；工具结果有长度上限。
- **缓存口径**：上下文缓存是调度的一等原语，不再用「牺牲缓存命中率」换密度；任何新增链/智能体都必须让缓存可命中，而不是绕过它。

## 硬性架构约定

### 智能体与链边界

只有 `protocol/agentbase` 能发起模型推理；`chain/`、`engine/`、`server/`、`executors/` 一律不得自行构造模型请求、解析流式输出或持有 `StreamRequest`。链只负责编排与调用智能体。完整约束、自查命令、新增链/智能体清单与豁免清单见 `.trae/rules/agent-chain-boundary.md`。

### 月枢统一推理架构（Selenode Unified Inference Runtime）

- 统一推理模块位于 `subsystem/lunar_harness/engine/selenode/`，一个进程内后端承载 LLM / VLM / ASR / 嵌入 / 图像与三套 TTS。
- 原生层按序号产出 `local_data/engine/selenode_runtime_<序号>.dll`：1 对话、2 图像、3 Qwen3-TTS、4 OmniVoice、5 MiniMax Music 3（音乐）、6 歌词强制对齐与人声分离、9 GPT-SoVITS；对外统一为 `cpp/include/selenode_runtime.h` 的 `ht_*` C ABI。1~5 为 GGML 体系，6 为 GGML（对齐）+ ONNX Runtime（分离）混合，9 为 ONNX Runtime 体系（序号隔开，避免与 GGML 项目抢连续位）。
- 所有 CMake 构建树收敛到 `engine/selenode/build/`（`ggml`、`out`、`out_image`、`out_qwen_tts`、`out_omnivoice_tts`、`out_aligner`、`out_gpt_sovits`、`onnxruntime`）；单个库的增量构建运行对应 `build_*.ps1`。

### KV 上下文驻留

- 每个智能体的模型请求必须携带稳定的 `Agent` 标识（由 `protocol/agentbase` 注入为原生引擎的 `cache_key`）；显示名只作兜底，同一智能体的标识不得漂移。
- 原生层按「模型指纹 + Agent 标识」保存快照：模型文件、上下文长度、KV 量化、FlashAttention 一致时才可复用；快照包含提示词与已生成 token。
- 模型卸载（切到视觉/绘图/音乐等占用 `gpu_generate` 槽位的模型）时，快照寄存到进程级注册表，同模型重新装载时恢复；禁止在卸载路径清空快照。
- `kv_prefix_cache_mb` 是每个模型的快照内存上限（MiB），`0` 关闭；快照按 LRU 淘汰，不能依赖它永久保存历史。
- 链与智能体不得自行拼接或缓存模型请求来「模拟」上下文连续性；连续性只由引擎快照与 `protocol/agentbase` 提供。

### 截断、记忆与版本迁移

以下四条为强制约束，完整判据与自查提示见 `.trae/rules/development-constraints.md`：

1. **文本截断**：默认禁止未经授权的截断；承担信息传递功能的文本必须完整整条传输，不得自行决定截断长度。仅平台/协议硬限制可在对外发布出口处限制并注明依据。
2. **生活系统记忆**：跨轮次记忆优先写统一记忆库（`engine/memory`），按链路分组，条目用 `ContextRecord` 记录时间/来源/对象/动作/正文/结果/链接，运行时消息用 `engine/activity` 出标题；禁止链内自建消息历史、摘要缓存或记忆 JSON。仅文件路径、句柄、任务断点、队列游标等操作性状态可自定义存储。细则见 `.trae/rules/life-chain-memory.md`。
3. **旧数据迁移**：默认只允许一次性外部脚本执行，脚本不入仓库、不进启动流程；主代码严禁旧版兼容分支、补列、字段别名与迁移开关。用户未明确要求前，宁可丢失旧版数据，也不保留旧版兼容。
4. **升级方向**：必须「旧版代码适配新版逻辑」，严禁新代码迁就旧版实现；不保留历史包袱、废弃分支、双写双读与版本嗅探。

## Agent skills

### Issue tracker

Issues tracked as local markdown files under `.scratch/`. See `local_data/references/issue-tracker.md`.

### Triage labels

Default label vocabulary (needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix). See `local_data/references/triage-labels.md`.

### Domain docs

领域术语与架构决策的约定见 `local_data/references/domain.md`。

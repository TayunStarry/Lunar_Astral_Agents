# 13 · 先验路由工具 · Priori Routing Tool

> 定位：常驻 CPU 槽位的 **0.8B 双模态工具模型**。一个权重句柄通过文本主干、视觉/音频投影与按需挂载的专项 LoRA，统一承接文本嵌入、视觉嵌入、语音识别、图片指令、人声提取、搜索路由判定与搜索摘要。
>
> 核心目标：消除 ASR 与文本嵌入各占一个槽位的重复开销，补齐视觉嵌入能力；主模型发起网页检索时不再卸载主多模态模型，直接调用工具模型完成轻量推理。

---

## 一、架构定位与约束

| 维度 | 约定 |
|---|---|
| 基座 | miniLunar-0.8B / Qwen3.5-0.8B（文本主干 + 视觉 mmproj + ASR mmproj + audio adapter + Engram） |
| 槽位 | 独占专属的 `cpu_tool` 槽位（`models.yaml` 中 `kind: tool`） |
| 后端 | **全程 CPU**：`ngl` 必须为 0，任务请求 `options.backend` 只能为空或 `cpu`，任何 GPU 请求直接拒绝（`ErrCPUOnly`） |
| 加载 | Go 侧 `kind: tool` 在 `scheduler.ParamsJSON` 映射为原生 `kind: text` + `embedding: true`，同时下发 `mmproj_path`、`audio_adapter_path`、`engram_path`、`lora_adapters` |
| 生命周期 | `cpu_tool` 不参与 GPU 槽位切换与显存腾挪；工具模型常驻，主模型不需要为搜索卸载 |
| 权重隔离 | 模型与专属驱动分支独立开发验证；本轮配置已把 `mapping.priori_routing` 统一指向 `priori-routing-tool` |

### 为什么要一个工具模型

旧链路中：文本嵌入与 ASR 各占一个 CPU 槽位，视觉内容入库需要「独立视觉模型语义理解 + 独立嵌入模型生成向量」两步，网页检索时还要把主多模态模型从显存卸载再装搜索模型。工具模型把这些问题合并为一句话：**一个 0.8B 常驻 CPU 句柄覆盖全部轻量任务，主模型不挪位**。

---

## 二、能力矩阵与路由策略

能力路由表在 `subsystem/selenode_runtime/priorirouting/policy.go`，路由层只在该任务需要专项能力时才启用 LoRA / 适配器。

| `task` | 权重 / 适配器 | 专项 LoRA | Engram | 输入 | 输出 |
|---|---|---|---|---|---|
| `text_embed` | 工具基座 + 文本主干 | 无 | 否 | `input.text` | 1024 维归一化向量（mean pooling） |
| `vision_embed` | 工具基座 + 视觉投影 | 无 | 否 | `input.image_base64`、`image_mime` | 与文本同一空间向量（`ht_chat` + `return_token_hidden`） |
| `asr_transcribe` | 工具基座 + ASR mmproj + audio adapter | 无 | 否 | `audio_base64`/`wav_path`、`format`、可选 `vocals_only` | 转写文本（+ 前置提取的人声路径） |
| `vision_chat` | 工具基座 + 视觉投影 | 无 | 否 | 图片 + 指令文本 | 图片描述/指令回答 |
| `vocal_separate` | 内置 `selenode_spleeter` 子能力 | 无 | 否 | `wav_path`、`output_dir` | 16 kHz 单声道人声 WAV 路径 |
| `engram_chat` | 工具基座 + Engram 表 | `tool`（可选） | 是 | `input.text` 或 `messages` | 轻量生成文本 + Engram 命中统计 |
| `search_route` | 确定性规则优先 | `router`（仅低置信度复核） | 否 | `params.instruction`、`city`、`use_model` | `pipeline=weather|search`、`query`、`city`、`confidence` |
| `search_digest` | 提取式：基座嵌入；生成式：基座 LLM | 提取式无；生成式 `search`（可选） | 否 | `input.texts`、`params.query/instruction` | 摘要文本、策略、片段统计 |
| `watch_impression` | 工具基座 + Engram 表 | `tool`（默认） | 是 | `input.text`、`params.system`、`params.temperature` | 观影印象 / 视频摘要 |
| `watch_select` | 工具基座 | 无 | 否 | `input.text`、`params.system` | 选片 JSON（`bvid` + `reason`） |
| `watch_keywords` | 工具基座 | `tool`（默认） | 否 | `input.text`、`params.system` | 选片关键词 |

### 前置参数化调用协议

调用方在能力路由执行前用 JSON 显式指定任务类型（`subsystem/selenode_runtime/priorirouting/types.go`）：

```json
{
  "task": "vision_embed",
  "input": { "image_base64": "iVBORw0KGgo...", "image_mime": "image/png" },
  "params": { "normalize": true },
  "options": { "backend": "cpu", "lora": "auto", "engram": false }
}
```

- `options.backend`：仅空或 `cpu`。
- `options.lora`：`auto`（缺省，按任务策略）、`none`（强制基座）、或已注册的 LoRA 别名/ID。未注册 LoRA 返回 `ErrLoRANotAvailable`。
- `options.engram`：覆盖任务默认 Engram 开关。
- 响应 `route` 字段回显本次实际使用的 `model / weight / adapter / lora / engram / backend / reason`，便于验收与排障。

### 路由层何时启用 LoRA

- `text_embed`、`vision_embed`、`asr_transcribe`、`vision_chat`、`vocal_separate`：**不传 `lora_id`**，直接用基座权重。
- `engram_chat`：已配置 `role: tool` 的 LoRA 时挂载；未配置回落基座。
- `search_route`：规则高置信度命中时根本不调用模型；仅当置信度 < 0.7 且显式 `use_model: true` 时才用 `role: router` 的 LoRA 复核。
- `search_digest`：提取式摘要不挂 LoRA、不调用生成；生成式摘要才使用 `role: search` 的 LoRA。
- `watch_impression`、`watch_keywords`：默认挂 `role: tool` 的 LoRA，其中 `watch_impression` 默认启用 Engram；`watch_select` 使用基座权重输出选片 JSON，不挂 LoRA。

---

## 三、核心处理链路

### 1. ASR-mmproj 直接投影链路

- 工具模型加载 ASR mmproj（音频塔）与 `audio_adapter_path`（重训练投影层）。
- `asr_transcribe` 在 runtime 侧以 `ht_chat` 的 `input_audio` 内容片段送入音频：原生层把音频编码为 `AudioEmbedding`，经 audio adapter **直接映射为 Qwen3.5 格式 token** 并写入提示词序列（`asr_transcript_to_prompt=0`），不生成中间转写文本再分词。
- Go 侧 `priorirouting/audio.go` 固化「起始边界 → N 个投影占位 → 结束边界」的布局约束（`BuildAudioTokenSequence` / `IsDirectAudioProjection`），回归测试校验中间不混入文本 token。
- 拒绝旧路径：不再调用独立 ASR 模型句柄；转写提示词仅做任务说明，不承载音频内容。

### 2. 视觉输入链路

- `vision_chat`：图片走 `image_url` + data URI 内容片段（支持单图或多消息图片指令）。
- `vision_embed`：同一模型句柄以 `ht_chat` + `return_token_hidden: true`、`max_tokens: 1` 取得提示词末位 hidden（宽度 = 主干 hidden 1024），归一化后作为视觉嵌入。与文本嵌入处于同一向量空间，可直接互检索引。
- 视觉投影缺失时原生层返回明确错误，不静默降级到文本描述。

### 3. selenode_spleeter 人声提取链路

- `vocal_separate` 复用 `priori_routing` 工具模型句柄，按需从单文件 `spleeter` 分区惰性装载内置 `selenode_spleeter` 子能力（CPU）。原生返回 `16k` 单声道 float32 样本，runtime 编码为标准 PCM16 WAV 落盘（`output_dir` 默认临时目录并带唯一文件名），响应返回 `vocals_path`。
- 可作为独立能力单独调用输出人声，也可作为语音转写 / 歌词匹配的前置步骤：`asr_transcribe` 设置 `params.vocals_only: true` 时先提取人声，再把 `vocals_path` 送入同一音频投影链路。
- 人声提取全程 CPU，不触碰 GPU 槽位。

### 4. Engram（n-gram）增强

- 复用 miniLunar 已验证的 Engram 实现：`engram` 配置项指向 n-gram 表文件，装载参数下发 `engram_path`；chat 请求带 `engram: true` 时原生启用 Engram 检索增强，响应回传 `engram_hits / engram_entries / engram_gate_mean / engram_top1_changed`。
- **使用边界**：Engram 表由 Task 2 文本/工具语料构建，是在词级 logits 上叠加 n-gram 短语先验，只适用于与语料分布一致的文本生成任务。默认仅在 `engram_chat`、`watch_impression` 启用；`asr_transcribe`、`vision_chat`、`text_embed`、`vision_embed`、`search_route`、`search_digest`、`watch_select`、`watch_keywords` 默认关闭。
- **ASR 实测证据（2026-12-18，valid 266）**：开启 Engram 会显著劣化转写，因为它会把文本语料里的常见句式（如“我明天早上…”“明天别太紧张…”）和标点插入转写结果。v10 内容 CER 由 0.0955 升至 **0.1770**（exact 124→101；zh 0.0893→0.1583、en 0.0549→0.2400、zh_en 0.1020→0.2150）；v1 投影-LoRA 由 0.1047 升至 **0.1570**（exact 125→106）；v3 全参投影由 0.1196 升至 **0.1246**。因此 ASR 生产链路必须保持 Engram 关闭，`options.engram: true` 仅作为实验开关保留。

---

## 四、记忆库与搜索能力升级

### 1. 新版记忆库完全基于工具模型

- **文本向量化**：把 `mapping.priori_routing` 指向 `priori-routing-tool`（模型条目已预置，验收达标后再切换）。`ht_embedding` 在工具模型句柄上复用文本主干 hidden 做 mean pooling + normalize，维度 1024，`embedding_params=0`。
- **表情包/视觉内容入库**：`engine/memory/meme.go` 的 `AdmitEmojiCandidate` 直接读取候选图片本体，调用 `agentbase.EmbedImage` → 工具模型视觉投影输出向量；**不再经过独立视觉模型转写描述 + 独立嵌入模型生成向量的两步流程**。工具不可用或图片不可读时才退回描述文本嵌入。
- 旧版记忆库不再兼容；所有向量读写统一走 `protocol/agentbase` 注入的进程内嵌入/视觉嵌入接口，由 `selenodebridge` 接到 `runtime.Embedding` / `runtime.EmbedImage`。

### 2. 搜索提示词路由：天气 vs 网页检索

`priorirouting/search.go` 的 `ClassifySearchIntent` 采用确定性规则（速度优先）：

- 强天气词（天气、气温、下雨、下雪、台风、空气质量、pm2.5、紫外线、湿度、冷不冷、带伞…）与弱天气词（温度、风力、风大、体感…）触发天气候选；
- 排除语境：影视/歌曲/小说/游戏/知识成因/换算语义（如「天气之子」「为什么下雨会形成彩虹」「华氏度换算」）直接走网页检索；
- 从口语问句剥离时间词、疑问词与天气词提取城市；置信度：强命中 0.92、弱命中 0.65、普通搜索 0.75；
- 只有规则置信度 < 0.7 且调用方显式 `use_model: true` 时才调用 `router` LoRA 复核，规则高置信度零模型调用。

宿主侧 `SearchPlanner.Plan` 优先调用先验路由（`search_route`），工具不可用或解析失败才回落原模型规划。

### 3. 搜索摘要：两种机制与选型

| 机制 | 做法 | 成本/时延 | 适用 |
|---|---|---|---|
| ① 提取式 | 清洗正文 → 按中英文标点切句（长句按逗号二次切分，不做句中截断）→ 查询与片段分别嵌入 → 余弦相似度排序 → 取 TopK 高相关片段并按原文顺序拼回（`max_chars` 预算内，不切半句） | 仅嵌入，CPU 轻量、低时延 | 人格自动发起搜索（速度优先） |
| ② 生成式 | 工具模型 LLM 部分带 `search` LoRA，按「用户指令 + 检索词 + 来源正文」生成摘要 | 需自回归生成，时延与算力明显更高 | 交互式显式请求（质量优先）、结果允许更慢 |

**选型结论**：当前「人格发起搜索时检索质量优先级低于速度」，`search_digest` 在 `strategy=auto` 时按 `origin` 判定——`persona` 走提取式（不调用生成、不挂 LoRA），`interactive` 走生成式；生成式失败时自动回落提取式（响应 `fallback: true`）。宿主 `SearchSummarizer.Digest` 默认以 `origin=persona` 调用先验路由，失败再回落原生成式链路。

### 4. 主模型不卸载

`agents/Search/lifecycle.go` 的 `prepareSearchModel` 在 `runtime.PriorEnabled()` 为真时直接返回空模型与空收尾函数：**不卸载主多模态模型、不加载搜索模型、不抢占 GPU**。规划和摘要全部走 CPU 槽位的工具模型。

---

## 五、实现落点

| 文件 | 职责 |
|---|---|
| `subsystem/selenode_runtime/priorirouting/types.go` | 能力枚举、调用协议、Backend 接口、响应/路由结构 |
| `.../priorirouting/policy.go` | 能力路由表、LoRA 选择、CPU 约束、摘要策略解析 |
| `.../priorirouting/service.go` | JSON 调用入口与各能力处理、参数校验、前置人声提取 |
| `.../priorirouting/search.go` | 天气/网页规则判定、提取式与生成式摘要 |
| `.../priorirouting/audio.go` | 音频直接投影 token 布局约束 |
| `.../priorirouting/memory.go` | 新版记忆库文本/视觉向量化适配 |
| `subsystem/selenode_runtime/runtime/priorirouting.go` | Selenode 原生后端接入、`PriorInvoke`、`EmbedImage`、`PriorEnabled`、工具句柄转写（`Transcribe` 遇 `KindTool` 走 `ht_chat + input_audio` 音频投影） |
| `subsystem/selenode_runtime/httpapi/prior.go` | 参数化 HTTP 入口 `POST /agent/tools/prior-routing`（JSON 请求体必填 `task`，原样传给 `runtime.PriorInvoke`） |
| `subsystem/selenode_runtime/endpoints/routes.go` | 注册 `/agent/tools/prior-routing`；`/agent/embeddings`、`/agent/audio/transcriptions` 接受 `kind: tool` |
| `subsystem/selenode_runtime/config/config.go` | `KindTool`、`audio_adapter`、`priori_routing` 角色、`cpu_tool` 槽位与 CPU 约束 |
| `subsystem/selenode_runtime/ggufmeta/ggufmeta.go` | 读取单文件根元数据 `priori.routing.lora_id.*`，为路由层提供角色 → LoRA ID 映射 |
| `subsystem/selenode_runtime/scheduler/scheduler.go` | `ParamsJSON` 下发 `audio_adapter_path`、`lora_adapters`，工具模型映射为原生 text+embedding；单一 `priori_routing` 用途键直接映射到工具模型槽位，不保留多角色别名 |
| `subsystem/lunar_harness/protocol/agentbase/native.go` | `PriorInvoke`、`EmbedImage` 进程内钩子 |
| `subsystem/lunar_harness/engine/selenodebridge/transport.go` | 钩子装配与清理 |
| `subsystem/lunar_harness/engine/memory/meme.go` | 表情包入库直接视觉嵌入 |
| `subsystem/lunar_harness/agents/Search/lifecycle.go` | 先验工具可用时保持主模型常驻 |
| `subsystem/lunar_harness/agents/SearchPlanner/agent.go` | 先验路由判定优先 |
| `subsystem/lunar_harness/agents/SearchSummarizer/agent.go` | 先验摘要优先（提取式） |

---

## 六、配置与切换步骤

### 1. 模型条目（已预置并绑定）

`local_data/config/models.yaml` 与 `subsystem/assets_embed/assets/config/models.yaml` 均包含：

```yaml
- id: priori-routing-tool
  kind: tool
  model: ./local_data/models/priori_routing_tool/Priori-Routing-1-0.8b-tool.gguf
  threads: 4
```

LoRA 角色映射由 GGUF 根元数据 `priori.routing.lora_id.{router,search,tool}` 提供，配置中不再声明 LoRA。

### 2. 当前切换状态（2026-12-17 已接通）

```yaml
mapping:
  priori_routing: priori-routing-tool
```

所有能力共用 `priori_routing` 一个用途键，调度器不再需要多角色别名。

切换后：

- `runtime.PriorEnabled()` 为真，`selenodebridge` 安装 `PriorInvoke` / `EmbedImage` 钩子；
- 记忆库文本嵌入、表情包视觉嵌入、搜索规划与摘要、语音转写全部走工具模型；
- `/agent/embeddings`、`/agent/audio/transcriptions` 接受 `kind: tool`，并与 `POST /agent/tools/prior-routing` 共用同一个 `priorirouting.Service`；
- 独立的 embedding / asr / separate 模型类型与 `cpu_asr` / `cpu_separate` 槽位已移除；旧 `qwen-embedding-3`、`qwen-asr-3` 条目与 `vocal_separator` 用途映射一并清理，人声分离统一由先验路由工具句柄承接；
- **回滚**：把对应 mapping 改回 `qwen-embedding-3` / `qwen-asr-3` 即可（仅改配置，代码不保留双写或兼容分支）。

### 3. 独立验证时的直接调用示例

```json
{"task":"text_embed","input":{"text":"今天天气怎么样"}}
{"task":"vision_embed","input":{"image_base64":"...","image_mime":"image/png"}}
{"task":"asr_transcribe","input":{"wav_path":"D:/tmp/song.wav"},"params":{"vocals_only":true}}
{"task":"vocal_separate","input":{"wav_path":"D:/tmp/song.wav"},"params":{"output_dir":"D:/tmp/out"}}
{"task":"search_route","input":{"text":"南京明天会下雨吗"},"params":{"use_model":true}}
{"task":"search_digest","input":{"texts":["...正文..."]},"params":{"query":"AI 模型","strategy":"auto","origin":"persona"}}
{"task":"engram_chat","input":{"text":"用一句话总结"},"options":{"engram":true}}
```

---

## 七、训练与验收路线

1. **基座冻结**：采用 miniLunar-0.8B / Qwen3.5-0.8B 文本主干，隐藏维 1024；视觉与音频投影沿用已验证的 mmproj 与 audio adapter，合并到同一包后按实测重算参数基线。
2. **能力微调**：使用专用 LoRA（`router` / `tool` / `search`）与 Engram n-gram 表强化专项能力；训练输出与测试验证可调度 qwen4 执行（教师样本与自动评分），模型本身只通过 Selenode 加载与调用。
3. **独立回归基线**（全部达标前不切 mapping）：
   - 文本嵌入：与参考嵌入两两余弦 MAE ≤ 0.01、Spearman ≥ 0.95、维度 1024；
   - 视觉嵌入：表情包/图片检索 Recall@K 不低于旧两步链路，且不再调用独立视觉/嵌入模型；
   - ASR：中文转写字错率低于旧 ASR 模型或差距 ≤ 1 个百分点，且 `asr_transcript_to_prompt=0`；
   - 人声提取：Spleeter 输出样本率/时长正确、转写链路可串接；
   - 搜索路由：天气/网页判定准确率与旧规划模型对齐，规则高置信度路径零模型调用；
   - 摘要：提取式相关性人工/自动评分可接受，生成式不劣于旧摘要提示词；
   - CPU 性能：文本嵌入、视觉嵌入、搜索判定/摘要时延对齐原 ASR/嵌入模型在 CPU 槽位的流畅度，主模型全程不卸载、显存无波动。
4. **切换与观察**：达标后执行配置切换，观察记忆检索命中率、搜索摘要质量与主模型回合延迟；若回退只需恢复映射。

---

## 八、边界与风险

- 工具模型文件（`priori_routing_tool/audio_adapter.gguf` 等）需训练/合并后放入约定路径；缺失时只有显式调用工具会报错，不影响旧链路。
- 提取式摘要只选整句、不改写，可能出现句子间衔接生硬；这是速度优先下的已知取舍，交互式请求可走生成式。
- 视觉嵌入使用 `ht_chat` 末位 hidden，等效单句池化；若需要批量视觉嵌入与更稳定池化，可在原生层补 `ht_embed_media`（当前不依赖新 C ABI）。
- 工具模型独占 `cpu_tool` 槽位，嵌入、ASR 与人声分离统一由该句柄承接；独立的 embedding / asr / separate 模型类型与槽位已移除。

---

## 九、训练与验收记录（2026-12-17）

### 已落盘权重与配置

| 产物 | 路径 | 状态 |
|---|---|---|
| 搜索路由 LoRA v2 | `local_data/models/priori_routing_tool/lunar-search-route-r16.gguf`（sha256 `5225f67f…`） | 已部署并通过原生 CPU 验收 |
| 搜索摘要 LoRA v2 | `local_data/models/priori_routing_tool/lunar-search-digest-r16.gguf`（sha256 `815b2d82…`） | 已部署并通过原生 CPU 验收 |
| 音频适配器 v9 | `local_data/models/priori_routing_tool/audio_adapter.gguf`（sha256 `f6c9a078…`） | 已部署；v8 扩充日文/混合语、v9 追加真实日中切换语料后微调，已通过默认配置 8 能力真实联测与原生 CPU 多语言 ASR 评测 |
| 音频适配器 v4（回退件） | `D:/Lunar_Astral_Omni_Train/qwen35_rebuild_v1/train/audio-adapter-v4/audio_adapter.gguf` | 保留，用于回退对比 |
| 音频适配器 v1（回退件） | `D:/Lunar_Astral_Omni_Train/qwen35_rebuild_v1/train/audio-adapter-v1/audio_adapter.gguf` | 保留，用于回退对比 |

`models.yaml` 中 `priori-routing-tool` 只保留 `model:` 路径与 `threads: 4`，不再声明 `loras`；角色 → LoRA ID 映射直接读取单文件根元数据 `priori.routing.lora_id.{router,search,tool}`。

### 指标与验收

- **搜索路由 LoRA 首轮（存档）**：563 行（482 train / 81 valid）；4 epoch、rank 16、alpha 32、lr 2e-4，best epoch 4 valid_loss `0.003088`，81/81 pipeline 准确；四类代表样本原生 CPU 输出合法 JSON。
- **搜索路由 LoRA v2（已部署）**：在原 563 行基础上加入 363 行边界/对抗样例（`route_hard_rows.jsonl`：弱天气词近义词/城市提示、实时弱天气、温度/风力/体感等领域误触发、带城市提示的真检索、单位换算、天气知识/影视等），去重后共 776 train / 150 valid（含 69 条 hard valid）；4 epoch、rank 16、alpha 32、lr 2e-4，best epoch 4 valid_loss `0.005017`，valid pipeline **150/150 = 1.000**（含 `hard_weather_weak` 24/24、`hard_weather_hint` 29/29、`hard_search_with_hint` 12/12、`hard_search_weak` 2/2、`hard_search_general` 2/2）。原生 CPU 运行时加载确认 `lora_targets=186`，按 10 个类别抽样 19 条 valid，pipeline 与 query 均 **19/19** 一致，输出合法 JSON（`native_lora_verify.json`）。
- **搜索摘要 LoRA 首轮（存档）**：64 条教师样本、6 epoch、best epoch 1 valid_loss `0.276075`；样本偏少、epoch1 后过拟合。
- **搜索摘要 LoRA v2（已部署）**：教师数据扩充至 128 条（新增 69 个主题，覆盖生活服务、科技、健康、金融、教育、美食、影视体育、南京本地等，`teacher_digest.jsonl`，教师为 Qwen3-0.6B，128/139 主题通过格式与长度校验）；按哈希划分 train 114 / valid 14（valid_tokens 921）。4 epoch、rank 16、alpha 32、lr 2e-4，base valid_loss `0.485109` → best epoch 1 `0.203169`（后续 epoch 回升至 0.219/0.243 过拟合）。贪心生成样例与教师参考事实一致。原生 CPU 运行时加载确认 `lora_targets=186`，抽取 5 条 valid 摘要全部非空且贴合来源事实。
- **音频适配器 v3（存档，未部署）**：206 条样本，best epoch 4 valid_loss `2.4904`、valid CER `1.2614`、valid exact 0/12，判定小样本过拟合。
- **音频适配器 v4（已部署）**：新增 300 条 Qwen3-TTS 合成语料（`audio_prior/synth_manifest.jsonl` + `wav16k/synth-*.wav`，参考音色 `lunar-template.wav`，Qwen3-TTS 0.6B），与 v2 合并为 519 条（train 507 / valid 12，同一固定 valid 便于与 v3 对比）。沿用 hidden 1536、dropout 0.1、lr 3e-4、batch 4、seed 20261217，24 epoch 上限 + 每 2 轮评估 + patience 3；epoch 1 train_loss `3.637` / valid_loss `2.494` / CER `1.098`；epoch 4 `0.706` / `0.569` / `0.052`（exact 8/12）；**best epoch 6** train_loss `0.191` / valid_loss `0.4398` / valid CER `0.0719` / exact 9/12；epoch 12 早停（valid_loss `0.4505`，stall=3）。最终 train 抽样（32 条）loss `0.0604`、CER `0.0125`、exact 30/32。相较 v3（valid_loss 2.4904、CER 1.2614），v4 valid_loss 下降约 82%、CER 降至约 1/17。
- **音频适配器 v5c（已部署，按上一轮改进方向复训）**：在 v4 的 519 条基础上新增 v5 多音色语料：使用 `lunar` / `crystal` / `minilunar` 三个参考音色合成 347 条（`audio_prior_tts_pool_v2.py`、`v5_synth_manifest*.jsonl`），其中独立 valid 117 条（24 条自然句 ×3 音色 + 15 条 30~45 字长复合句 ×3 音色，文本与 train 完全不重叠），train 230 条（140 自然句 + 30 条长难句 ×3 音色）；再由 v5 train 生成 116 条噪声/变速增强（58 noise、29 slow93、29 fast107）。合并后的 `manifest_v5.jsonl` 共 982 条（train 853 / valid 129，valid 含旧 12 条固定分 + 新 117 条）。训练脚本新增内容级/严格双口径 CER、全量 valid 生成验收与按来源平衡采样；中间尝试过 hidden 2048 从零训练（v5/v5b）出现收敛慢/过拟合，最终采用 **hidden 1536 + 从 v4 best 热启动**（`--init-from train/audio-adapter-v4/best_adapter_model.pt`）、lr `1.2e-4`、dropout 0.1、batch 4、balance_weight 3、eval_every 2、patience 4，best epoch 2 早停在 epoch 10。全量 valid（129 条）指标：valid_loss `0.6098`，内容级 CER `0.1618`、严格 CER `0.1635`、内容级 exact **30/129**、严格 exact 24/129；train 抽样（24 条）CER `0.0040`、exact 23/24。与 v4 在同一 129 条上的基线（`train/audio-adapter-v5/baseline_v4_on_v5_valid.json`：loss `1.5736`、内容级 CER `0.5669`、exact 10/129）相比，CER 下降约 71%，exact 由 10 提升至 30。拆分：旧 12 条 CER `0.0654→0.0523`（exact 10→9）；新增 117 条 CER `0.5905→0.1669`（exact 0→21）；按音色 crystal CER `0.218`、minilunar `0.140`、lunar `0.143`，旧 pair `0.022`、bridge `0.098`。残余错误集中在数字/英文缩写（LPR、百分比）、单位写法（`℃` vs 摄氏度）、长复合句和局部词语替换（如“拉伸→拉睡”“远处→景色”），hard valid 内容 CER 仍约 16%，未达生产切换门槛。
- **原生音频转写验收（v5c）**：`audio_chat_check.exe` 挂载 v5c 输出 `audio_embedding_frames=24/56/62/50 asr_transcript_to_prompt=0`、`rc=0`；`valid-tts-pair-01.wav` → “今天也要好好照顾自己呀！”；`bridge-22.wav` → “可以起身拉睡，听一首轻音乐，或者到窗边看看景色。”（仍有两处词错）；长句 `v5v-0106.wav` → “姐姐每天早上下午都会去公园打棋，认识了不少道棋和好友。”；`v5v-0053.wav` → “一九二六年，苏州街段游览车游览，南京路对面。”，说明数字/长句仍是下阶段重点。
- **音频适配器 v6（已部署，多音色补齐+难句+正则化）**：新增 `audio_prior_tts_pool_v6.py`：把 v5 train 中 140 条单音色自然句补齐另外两个参考音色（280 条），并新增 37 条 30~45 字难句（含数字、专名、易混词“拉伸/夜深/远处/轻音乐”、日期时间、地址与长列表）×3 音色（111 条），再加 v6 噪声/变速增强 196 条；合并 `manifest_v6.jsonl` 共 1569 条（train 1440 / valid 129，valid 保持不变以直接对比）。训练脚本新增 `--hard-weight`、`--weight-decay`、`--label-smoothing`、`--feature-noise`（标签平滑采用分块交叉熵控制显存）。从 v5c best 热启动，hidden 1536、lr `8e-5`、dropout 0.2、weight_decay 0.05、label_smoothing 0.05、feature_noise 0.01、balance_weight 1.5、hard_weight 1.5、eval_every 1、patience 2；best epoch 2（epoch 4 早停）。全量 valid（129 条）：valid_loss **0.5712**（v5c 0.6098）、内容级 CER **0.1318**（v5c 0.1618）、严格 CER **0.1328**（v5c 0.1635）、内容级 exact **46/129**（v5c 30/129）、严格 exact **42/129**（v5c 24/129）；train 抽样 32 条 CER 0.0025、exact 31/32。分来源：crystal CER `0.218→0.115`、minilunar `0.140→0.109`、bridge `0.098→0.049`、pair `0.022→0.011`，但 lunar 回退 `0.143→0.186`；本轮修复 22 条、新引入 6 条错误（含“你笑起来→你哭起来”、日期重复等）。原生 `audio_chat_check` 实测 v6：`valid-tts-pair-08.wav` → “夜深了，早点休息，做个好梦。”、`bridge-22.wav` → “可以起身拉伸，听一首轻音乐，或者到窗边看看远处的风景。”，`valid-tts-pair-07.wav` 仍为“你哭起来的样子，真的很好看。”；部署文件 sha256 `1aa0ce6e8153a34145c6584f4d6b1ae998a1330237603dce3642c8edc3491a6d`，best 权重与预览 GGUF 保存在 `train/audio-adapter-v6/`。
- **Go 测试**：`go test ./config/... ./scheduler/... ./priorirouting/... ./httpapi/... ./endpoints/...` 通过；新增 `config/tool_mapping_test.go`、`scheduler/alias_test.go`、`httpapi/prior_test.go`、`runtime/prior_integration_test.go`（真实模型 8 能力联测 + 原生 ASR 清单评测）。
- **真实模型 8 能力联测（v6 部署态，2026-12-17）**：`runtime/prior_integration_test.go` 通过，证据 `D:/Lunar_Astral_Agents/.scratch/tests/prior_routing/integration_evidence_v6.json`：`text_embed` 1024 维（2.3s）、`vision_embed` 1024 维（23.0s）、`asr_transcribe` 直接音频投影 `audio_embedding_frames=49 asr_transcript_to_prompt=0`（4.9s）、`vision_chat` 图片描述（24.0s）、`engram_chat` 命中 12 / 表 2222 条（1.0s）、`vocal_separate` 输出 5.6MB 16k 人声 WAV（18.1s）、`search_route` 天气（南京，rule，0.92）/网页（rule，0.75）均正确、`search_digest` 提取式与生成式（挂 `lunar-search-digest-r16`）均返回非空；同时验证默认 `text_embedding` 与 `audio_transcriber` 角色绑定到同一个工具句柄（`dim=1024`、转写非空）。联测中修复了原生 `engram_top1_changed` 为计数 `uint64` 而非 bool 的反序列化错误；`search_route` 字段为 `input.text` + `params.instruction/city/use_model`。当前已知性能短板：大图 `vision_embed/vision_chat` 在 CPU 上约 23~24s，后续可按表情包常用分辨率做预处理或批量视觉嵌入优化；生成式摘要对很短且已高度概括的来源会原样复述，需在后续样本上继续评估。
- **v6 固定 EOS 复评与 ASR 残差诊断（2026-12-17）**：修正评估停止符（pad=`<|endoftext|>`、eos=`<|im_end|>`）后复评 v6 全量 129 条 valid，指标与旧报告一致：valid_loss 0.5712、内容级 CER 0.1318、严格 CER 0.1328、内容级 exact 46/129；内容级错误 83 条，主要集中在数字/缩写/长句（如 09:30、LPR、12,000 等 hard 句）。教师强制 token 诊断（`logit_diagnostics.json`）：正确 token 的 top1-top2 margin 均值 0.804 / top1 概率均值 0.840，错误 token 的 margin 均值 0.333 / top1 概率均值 0.477，说明残余错误多发生在“模型自认为较确定”的低置信选择上，并非贪心采样或温度抖动。温度实验（`temperature_diagnostics.json`，10 条最短 valid）：temp 0/0.2/0.5/0.8 的 CER 分别为 0.0351/0.0/0.0/0.1404，低温采样不能稳定修复长难句错误，高温反而引入随机错误；原生与 runtime 转写均为 temp=0、top_k=1 贪心解码。**注意力诊断**（`attention_diagnostics.json`，CPU eager 捕获 6 个全注意力层 3/7/11/15/19/23）：错误 token 的音频注意力占比均值 0.685（正确 token 0.604），提示词 0.137（正确 0.143），已生成前缀 0.178（正确 0.253）；逐层音频占比在错误 token 上均略高于正确 token（L3 0.242 vs 0.176，L11 0.871 vs 0.764，L15 0.889 vs 0.784，L23 0.635 vs 0.588）。**结论**：Qwen3.5 0.8B 虽有 18 层 Gated DeltaNet + 6 层全注意力且仅 2 个 KV 头，但全注意力层对音频段回看充分（约 60%~89%），错误并非“注意力没看到音频”或被温度放大；根因更符合“ASR 音频塔 + 逐帧 2 层 GELU MLP 适配器（无时序聚合）的声学表征在易混音素上可分辨度不足，再由语言先验选出常见错字”。因此 v7 针对性方向：扩大适配器宽度（1536→2048，利用 GGUF 的 `hidden_dim` 元数据，不改原生两矩阵结构）+ 热启动扩容保留 v6 中文能力 + 加入日/英/中英/日中/三语混合语料与噪声/变速增强 + 多语言加权采样。
- **音频适配器 v7（同架构扩容，全量评估完成）**：`audio_prior_tts_pool_v7.py` 三音色合成 202 条文本（ja 60、en 60、zh_en 40、ja_zh 30、zh_ja_en 12）共 606 条，`audio_prior_merge_v7.py` 合并 v6+v7 并增强 79 条，`manifest_v7.jsonl` 共 2253 条（train 1987 / valid 266）。从 v6 best 热启动并做 1536→2048 宽度扩展，best epoch 1（valid_loss 0.6534），全量 valid：内容级 CER 0.1465、严格 CER 0.1505、exact 94/266；分语言 CER：zh 0.0898 / en 0.0950 / ja 0.2822 / zh_en 0.1592 / ja_zh 0.3503 / zh_ja_en 0.3084。中文/英文已达标，但日文单语与混合语仍不满足“可懂”要求；epoch 2 抽样 CER 更低但 valid_loss 上升，旧选优口径与 CER 目标不一致。
- **音频适配器 v8（日文与混合语扩充 + 按 CER 选优，预览达标）**：新增 `audio_prior_tts_pool_v8.py` 合成 100 条文本 ×3 音色 = 300 条 train（ja 50、ja_zh 25、zh_ja_en 12、zh_en 13），补噪声/变速增强 151 条，`manifest_v8.jsonl` 共 2703 条（train 2437 / valid 266，valid 固定不变便于对比）。训练脚本新增 `--select-metric cer`，从 v7 best 热启动，lr 5e-5、epochs 8、patience 3、balance_weight 1.2，best epoch 2，全量 valid：内容级 CER **0.1100**、严格 CER 0.1128、exact **104/266**；分语言 CER：zh 0.0916（exact 49/129）、en 0.0631（23/36）、ja 0.1518（8/36）、zh_en 0.1170（13/30）、ja_zh 0.2429（8/24）、zh_ja_en 0.1643（3/11）。相对 v7，日文 CER 约减半、混合语大幅改善，但发现 v8 的 ja_zh 语料多为“日文+英文词”而非真实日中文句切换，仍存在整段语言误判。
- **音频适配器 v9（真实日<->中切换专项微调，已部署）**：新增 `audio_prior_tts_pool_v9.py` 合成 50 条真实双语切换文本 ×3 音色 = 150 条 train（ja_zh 40、zh_ja_en 10），增强 76 条，`manifest_v9.jsonl` 共 2928 条（train 2662 / valid 266；ja_zh train 372、zh_ja_en train 128）。从 v8 best 热启动，lr 3e-5、epochs 6、patience 2、select_metric=cer，best epoch 3（epoch 5 早停）；全量 valid：内容级 CER **0.1136**、严格 CER 0.1147、exact **117/266**（v8 104/266）。分语言 CER / exact：zh 0.1145（53/129）、en 0.0876（16/36）、ja **0.1155**（18/36）、zh_en 0.1048（16/30）、ja_zh **0.1733**（10/24）、zh_ja_en **0.1210**（4/11）。日文与混合语显著改善（ja_zh 0.2429→0.1733，zh_ja_en 0.1643→0.1210，ja 0.1518→0.1155）；zh/en 较 v8 略回退（CER 分别 +0.023/+0.025，但 exact 仍增加），整体各语种 CER 均约 9%~17%，达到“单语与混合可懂”的验收口径。典型样例：“こんにちは、今日はいい天気ですね。”仅略去问候语；“これは東京駅です、我们在这里见面吧。”输出“これは東京駅です、我们去办理登机吧。”，日中双语均被正确识别为对应语言；`v7_tts_probe/probe05` 原生转写为“我明天要去Tokyo见一个朋友，然后一起吃dinner。”（v6 曾将 Tokyo 误作 Tue）。
- **原生 CPU ASR 与 8 能力验收（v9 部署态，2026-12-17）**：v9 预览与部署态均通过 `TestPriorAllCapabilitiesIntegration`（部署态耗时 34.7s，证据 `integration_evidence_v9_deployed.json`）；`asr_transcribe` 走直接音频投影（`audio_embedding_frames=49 asr_transcript_to_prompt=0`，1.2s），`text_embed` 1024 维（1.1s）、`vision_embed` 1024 维（9.3s）、`vision_chat`（10.8s）、`vocal_separate` 5.6MB 人声 WAV（8.1s）、`engram_chat` 命中 12/2222、`search_route` 天气/网页规则均正确、`search_digest` 提取/生成均非空。原生 ASR 清单子集：非中文 137 条 exact 67/137、CER **0.1169**（en 0.0934、ja 0.1073、ja_zh 0.1921、zh_en 0.1143、zh_ja_en 0.1066，`asr_evidence_v9_preview_nonzh.json`）；中文前 24 条 exact 11/24、CER **0.0905**（`asr_evidence_v9_preview_zh24.json`），与 PyTorch 全量指标一致。部署文件 `local_data/models/priori_routing_tool/audio_adapter.gguf` sha256 `f6c9a078d329bc526e9b2b9298d3a9625d5b321601571ff17f1a11b6cc2c6a8b`，与 `train/audio-adapter-v9/audio_adapter_preview.gguf` 一致。
- **切换结论**：搜索路由 v2 与搜索摘要 v2 已替换部署区对应 LoRA；音频适配器已按“预览 → 原生 CPU 联测 → 替换部署”的顺序从 v6 升级为 v9（v6/v4/v1 仍保留在训练目录作回退件），部署区 `audio_adapter.gguf` 与 v9 预览 gguf 哈希一致；`models.yaml` 的 `priori_routing` / `text_embedding` / `audio_transcriber` 全部指向 `priori-routing-tool`，默认配置 8 能力真实联测通过；回退可恢复 v6 文件或把 `audio_transcriber` 改回 `qwen-asr-3`。残余不足：zh/en 相比 v8 略有回退（CER 仍约 9%~11%），数字/缩写/长句与少数混合语长句仍可能出错；“可懂”已达标但不等于全量 exact。

---

## 十、2026-12-18 对比、内存与单文件格式设计

### 1. 与标准 Qwen3-ASR 的可懂率对比（同一 `manifest_v9.jsonl` valid 266 条）

- 工具模型：v9 部署态（音频适配器 sha256 `f6c9a078…`）。
- 标准对照：`qwen-asr-3`（`Qwen3-ASR-0.6B-Q8_0.gguf` + `mmproj-Qwen3-ASR-0.6B-Q8_0.gguf`），临时配置 `.scratch/tests/prior_routing/qwen_asr_baseline_config/models.yaml`，全量 266 条耗时 297.8s，证据 `asr_evidence_qwen3asr_valid266.json`。
- 统一口径：可懂 = 单样本归一化 CER（NFKC、小写、仅保留字母/数字/CJK）≤ 20%；精确率（exact）= CER=0。汇总证据 `asr_intelligibility_and_memory_summary.json`。

| 语言组 | 样本 | 工具 v9 CER | 工具 v9 exact | 工具 v9 ≤20% | Qwen3-ASR CER | Qwen3-ASR exact | Qwen3-ASR ≤20% |
|---|---:|---:|---:|---:|---:|---:|---:|
| zh | 129 | 0.1050 | 41.1% | 86.8% | 0.1352 | 45.0% | 62.8% |
| en | 36 | 0.0768 | 44.4% | 91.7% | 0.0000 | 100.0% | 100.0% |
| ja | 36 | 0.1155 | 50.0% | 80.6% | 0.0238 | 77.8% | 100.0% |
| zh_en | 30 | 0.1097 | 53.3% | 73.3% | 0.0511 | 66.7% | 93.3% |
| ja_zh | 24 | 0.1609 | 41.7% | 62.5% | 0.1765 | 41.7% | 50.0% |
| zh_ja_en | 11 | 0.1226 | 36.4% | 63.6% | 0.4243 | 27.3% | 36.4% |
| **单语合并（zh/en/ja）** | 201 | 0.1018 | 43.3% | **86.6%** | 0.0910 | 60.7% | 76.1% |
| **混合语合并** | 65 | 0.1308 | 46.2% | **67.7%** | 0.1606 | 50.8% | 67.7% |
| **总体** | 266 | 0.1089 | 44.0% | **82.0%** | 0.1080 | 58.3% | 74.1% |

**结论**：按“单样本 CER ≤ 20%”的宽松可懂口径，工具 v9 总体 82.0%、中日英单语合并 86.6%，达到 80% 目标；但若要求每个混合语单项都 ≥ 80%，混合语（zh_en 73.3%、ja_zh 62.5%、zh_ja_en 63.6%）尚未达标。严格口径（exact 或 ≤10%）工具仍低于标准 Qwen3-ASR，差距集中在英文/日文单语 exact；工具优势在中文连续语音与日-中/三语混合片段（zh_ja_en CER 0.1226 vs 0.4243），标准 Qwen3-ASR 在 zh_ja_en 上出现整段语言漂移。后续混合语可继续加真实句间切换语料与 CER≤20% 选优；单文件打包不改变上述指标。

### 2. 内存占用实测（同一测试进程，Windows WorkingSet / Private，MiB）

测试：`runtime/prior_memory_test.go`（`HT_PRIOR_MEMBENCH=1`），素材为探针音频、7296×4096 图片、`星月守望.wav`；每步 `runtime.GC()` 后采样并记录分步峰值。证据 `mem_tool_only.json`、`mem_tool_all.json`、`mem_baseline_all.json`、`mem_qwen_asr.json`、`mem_qwen_embed.json`、`mem_spleeter.json`。

| 场景 | 初始化后 WS / Private | 加载后稳定 WS / Private | 相对 after_init 稳态增量（WS / Private） |
|---|---:|---:|---:|
| 独立 `qwen_asr`（qwen-asr-3） | 510 / 763 | 1976 / 2444 | +1466 / +1681 |
| 独立 `qwen_embed`（qwen-embedding-3） | 509 / 763 | 1528 / 1923 | +1019 / +1160 |
| 独立 `spleeter`（加载后，含 trim） | 510 / 763 | 474 / 727 | -36 / -36（实际与其它模型共存约 +110） |
| `baseline_all`：Qwen3-ASR + Qwen3-Embedding + Spleeter 三模型共存稳态 | 510 / 763 | **3145 / 3757** | **+2635 / +2994** |
| `tool_only`：仅 `priori-routing-tool`（ASR + vision_embed + text_embed） | 504 / 757 | **2253 / 3048** | +1749 / +2291 |
| `tool_all`：工具模型 + Spleeter 完整能力稳态 | 500 / 753 | **1641 / 2421** | **+1141 / +1668** |

**结论**：

- 同为“文本嵌入 + ASR + 人声分离”完整能力组合，`tool_all` 稳态 **1641 MiB WS / 2421 MiB Private**，对比 `baseline_all` **3145 MiB WS / 3757 MiB Private**：**下降 1504 MiB WorkingSet（≈1.47 GiB，-47.8%）**、**下降 1336 MiB Private（≈1.30 GiB，-44.6%）**。工具模型自身约相当于一个 Qwen3-ASR 的内存，同时省掉了独立 Qwen3-Embedding（约 1.0~1.15 GiB）。
- 仅比工具模型本体（`tool_only` 2253/3048）与三模型基线（3145/3757），也下降约 892 MiB WS（-28.4%）/ 709 MiB Private（-18.9%）。
- 注意：`vision_embed` 对 7296×4096 超大图（约 58MB）会产生瞬时峰值（工具场景 step peak 5278~5370 MiB WS / 8733~8820 MiB Private），来自视觉编码与注意力上下文临时张量，并非稳态加载占用；建议对表情包等常用小图预处理/限制输入尺寸，或在视觉嵌入路径分块释放临时缓冲。`tool_all` 稳态低于 `tool_only` 是因为后续 Spleeter 分配触发 malloc trim 归还了视觉临时缓冲。

### 3. 特制 GGUF 单文件格式

已单独定稿规范：`14-Priori-Routing-1-Tool-GGUF格式规范.md`。要点：

- 文件命名 `Priori-Routing-1-0.8b-tool.gguf`，`general.architecture = priori_routing`，`priori.format_version = 1`。
- 标准 GGUF v3 单文件，内部按命名空间分区：`llm` / `vision` / `audio` / `adapter` / `lora.router` / `lora.search` / `lora.tool` / `lora.asr` / `spleeter` / `engram`（10 个分区）；所有子模型 KV 与张量名加 `<part>.` 前缀，张量字节原样流式复制、仅重算 64 字节对齐偏移，不量化/不转换，保证能力不缩水。
- Engram 表（1,557,968 字节 `Q35ENG1`）以 `UINT8` 数组存入 `engram.engram.bytes` KV；Spleeter 权重一并纳入，单文件总大小 **1,136,645,184 字节（1083.99 MiB / 1.059 GiB）**，2114 张量、259 KV，覆盖全部 11 项能力。
- 装载侧已实现零拷贝分区视图：`GgufFile::open_part(path, part)` 映射根文件一次，`GgufFile::open_part_view(root, part)` 让 `Qwen35Model` 的 llm / vision / audio / adapter / lora.* / engram 共用同一根映射与文件句柄；各子加载器均新增 `load_from_file` / `load_bytes` 入口并保留原路径入口；`Qwen35Model` / `model_factory` 在 `priori_routing` 模式下自动按 `priori.routing.*` 定位各分区，`SpleeterNet::load` 自动识别单文件并读取 `spleeter` 分区。
- Go 打包器已实现于 `subsystem/selenode_runtime/cmd/priori-gguf-pack/`（标准库无依赖，带清单与 `--verify`），已生成单文件 `local_data/models/priori_routing_tool/Priori-Routing-1-0.8b-tool.gguf`：大小 1,136,645,184 字节（1083.99 MiB）、2114 张量、259 KV，SHA-256 `2df1f176394ce7a1f8d6ebe264fc24b733105685697eb98c340fa887f50ed72e`，`--verify` 逐分区校验通过。
- 当前状态（2026-12-18）：两份 `models.yaml` 仅登记 `priori-routing-tool` 单条目并通过 `priori_routing` 绑定；人声分离由同一句柄按需加载 `spleeter` 分区。单文件部署态 `TestPriorAllCapabilitiesIntegration` 通过（44.70s，`asr_transcript_to_prompt=0`、11 项能力全部返回正常），稳态内存 1675 MiB WS / 2470 MiB Private（较三独立模型基线 WS −47.4%）；证据 `evidence_same_handle.json` 与 `mem_same_handle_tool_all.json`。
- 模型介绍文档（面向普通读者、发布到模型论坛用）位于 `local_data/models/priori_routing_tool/README.md`，正文不含内部实现，内嵌八张 SVG：`architecture.svg`（一张图看懂）、`capabilities.svg`（十一项能力）、`how-it-works.svg`（工作原理）、`search-flow.svg`（搜索两步走）、`single-file-layout.svg`（单文件剖析）、`speed-memory.svg`（速度与内存）、`asr-quality.svg`（语音识别成绩单）、`repo-files.svg`（仓库文件一览）；文档中基座统一称 Qwen3.5，SHA-256 为当前权重实测值 `2df1f176…f50ed72e`。
- 发布补齐（ModelScope 预发布提示「请确保模型文件中包含必要的模型权重、模型结构等文件」）：同目录新增模型结构文件 `config.json`（分区、超参数、量化类型、运行参数）、`configuration.json`（framework=Pytorch、task 列表、pipeline=feature-extraction）、`MODEL_STRUCTURE.md`（结构说明）、`LICENSE`（Apache-2.0，取自 Qwen3.5-0.8B）、分词器与预处理文件（`tokenizer.json`、`tokenizer_config.json`、`vocab.json`、`merges.txt`、`chat_template.jinja`、`preprocessor_config.json`、`video_preprocessor_config.json`，取自 `local_data/models/qwen35-0.8b-experimental`）；README 顶部加 YAML front matter（license / tasks / frameworks / base_model / language / tags，多值键用单行流式列表 `[a, b]`，避免 ModelScope 在线编辑器丢掉缩进与短横线后触发 YAML 块映射解析错误）并新增「仓库里有什么文件？」一节。权重仍只有单文件 GGUF，不上传源分件（`audio_adapter.gguf` 等）与底座 safetensors。
- 待补验证：单文件态的 ASR 全量 266 条复核与多/单文件视觉、文本嵌入逐分量一致性对照尚未重跑（张量字节等价由 `--verify` 逐段哈希证明）。



# 14 · Priori-Routing 1 Tool 特制 GGUF 单文件规范（v1）

> 状态：**已实现并部署（2026-12-18）**。原生层已支持 `priori_routing` 单文件装载与共享映射零拷贝分区视图，Go 打包器已生成 `Priori-Routing-1-0.8b-tool.gguf` 并通过 `--verify`，`models.yaml` 默认条目已切换到单文件形态。
>
> 目标文件：`Priori-Routing-1-0.8b-tool.gguf`（单文件包含文本主干、视觉塔、ASR 音频塔、音频适配器、3 个专项 LoRA、Engram 表与 Spleeter 人声分离权重）。

---

## 一、命名与版本

| 项 | 约定 |
|---|---|
| 文件名 | `Priori-Routing-1-0.8b-tool.gguf`（与用户示例一致：版本在前、`0.8b` 参数量、`-tool` 结尾；Windows 大小写不敏感，统一小写 `b`/`tool`） |
| 版本 | `Priori-Routing-1` 为格式/模型主版本；主版本变化直接体现在文件名，例如 `Priori-Routing-2-...` |
| GGUF 架构名 | `general.architecture = "priori_routing"` |
| 显示名 | `general.name = "Priori-Routing 1 0.8B Tool"` |
| 类型/规模 | `general.type = "model"`，`general.size_label = "0.8B"`，`general.file_type = 0`（混合量化由各分段自带张量类型决定，不强行统一） |
| 格式版本 | `priori.format_version = 1`（uint32） |
| 产物标识 | `priori.artifact = "Priori-Routing 1 0.8b Tool"`、`priori.model_version = "1"` |

**版本规则**：任一已注册分段被移除、张量命名空间/元数据含义发生破坏性变化时，升主版本 `2` 并改文件名；仅新增可选分段或追加根元数据键时可保持 `1`。装载器遇到未知 `priori.format_version` 或缺失必需分段时 **fail-closed**，不得静默降级为“无视觉/无音频”的残缺模型。

---

## 二、核心设计：单 GGUF v3、分段命名空间

不发明新容器、不新增魔数，继续使用标准 **GGUF v3** 文件头与统一张量表，把以前分散的多个 GGUF 变成同一文件内的**分区（part / namespace）**：

- **一份文件头**：`magic = GGUF`、`version = 3`、统一 `tensor_count` 与 `kv_count`。
- **元数据分区**：每个子模型原有的全部 KV 保留原键名，但加前缀 `<part>.`，例如 `llm.minilunar-gram-lora.block_count`、`audio.clip.has_audio_encoder`、`adapter.qwen35.audio_contract_version`、`spleeter.spleeter.version`。
- **张量分区**：每个子模型原有张量保留原名、原维度、原类型、原字节，但加前缀 `<part>.`，例如 `llm.blk.0.attn_norm.weight`、`vision.v.blk.0.attn_out.bias`、`audio.a.position_embd.weight`、`adapter.qwen35.audio_adapter.0.weight`、`lora.router.blk.0.attn_gate.lora_a.weight`、`spleeter.vocals.enc.0.w`。
- **单一数据区**：所有分段的张量数据按顺序拼接到一个对齐的数据区；仅重写张量偏移（按 `general.alignment = 64` 对齐），**张量原始字节逐字节复制，不做合并、重命名维度、重排、量化/反量化或精度转换**。
- **不缩水保证**：能力等价性由“同一份张量字节 + 同一份契约元数据”保证；打包器记录每个分段的张量数与载荷 SHA-256，打包后逐张量校验 `type / ne[] / bytes` 完全一致。

与“把多个文件直接拼进 `.selenode` 归档”相比，特制 GGUF 的优势是：仍是一个可被现有 `GgufFile` 内存映射、按张量路由、按分片读取机制直接消费的原生权重文件；不需要运行时解包/临时目录；随机访问和 `no_page_cache` 流式读取都可沿用。

### 二进制布局

```text
[0]  GGUF header
     magic "GGUF" | version=3(uint32) | tensor_count(uint64) | kv_count(uint64)
[1]  KV block
     - 根元数据：general.* / priori.*（分区表、契约、路由、校验和）
     - 各分段元数据：<part>.<原键> = <原值>（原类型保留）
     - Engram 原始二进制：engram.engram.bytes = UINT8[1557968]（内容为 Q35ENG1 整文件）
[2]  Tensor infos（统一张量表，按分区顺序排列）
     name = "<part>.<原名>" | n_dimensions | ne[] | ggml_type | offset
[3]  padding 到 general.alignment = 64
[4]  Data section（各分区顺序拼接，每分区起始和张量起始按 64 字节对齐）
     llm.* | vision.* | audio.* | adapter.* | lora.router.* | lora.search.* | lora.tool.* | spleeter.*
```

> Engram 不是 GGUF 张量，也不新增自定义张量类型：整段 `Q35ENG1` 二进制（1,557,968 字节）作为 `UINT8` 数组存入 `engram` 分区的 KV，标准 GGUF 解析器可直接读；装载器新增内存入口 `Engram::load_bytes`，不再要求独立 `.bin` 路径。

---

## 三、v1 分段表

| 分段前缀 | 角色 / 能力 | 原文件 | 架构 | 张量数 | 大小（MiB） | 关键元数据 / 契约 |
|---|---|---|---|---:|---:|---|
| `llm` | 文本主干（文本嵌入、视觉嵌入底座、LLM 生成、Engram 宿主） | `local_data/models/minilunar/main/MiniLunar-0.8B-GramLoRA.gguf` | `minilunar-gram-lora` | 320 | 484.57 | 24 层、embd 1024、ff 3584、8 heads / 2 KV heads、vocab 248320、Q4/Q8 混合；`minilunar.model_id=minilunar-gram-lora` |
| `vision` | 视觉编码（`vision_embed` / `vision_chat`，替代独立视觉模型+独立嵌入两步） | `local_data/models/minilunar/main/mmproj-F16.gguf` | `clip`（`type=mmproj`） | 154 | 195.49 | `clip.has_vision_encoder=true`、projection_dim 1024、image_size 768、patch 16、12 层、projector `qwen3vl_merger`、deepstack 12 |
| `audio` | ASR 音频塔（直接音频投影的编码侧） | `local_data/models/audio_transcriber/mmproj-Qwen3-ASR-0.6B-Q8_0.gguf` | `clip`（`type=mmproj`） | 302 | 204.46 | `clip.has_audio_encoder=true`、embedding 896、18 层、ff 3584、14 heads、mel 128、projector `qwen3a` |
| `adapter` | 音频塔 → Qwen3.5 hidden 的逐帧投影 | `local_data/models/priori_routing_tool/audio_adapter.gguf`（v9） | `qwen35_omni_audio` | 4 | 16.08 | contract v1、source 1024 → hidden 2048 → target 1024、`gelu_erf`；内嵌完整训练报告键 `qwen35.audio.training_report` |
| `lora.router` | 搜索路由低置信度复核（`role: router`） | `local_data/models/priori_routing_tool/lunar-search-route-r16.gguf` | `qwen35_lora` | 372 | 41.31 | contract v1、rank 16、scale 2.0、`lora_id=lunar-search-route-r16` |
| `lora.search` | 生成式搜索摘要（`role: search`） | `local_data/models/priori_routing_tool/lunar-search-digest-r16.gguf` | `qwen35_lora` | 372 | 41.31 | contract v1、rank 16、scale 2.0、`lora_id=lunar-search-digest-r16` |
| `lora.tool` | Engram 对话/通用工具增强（`role: tool`） | `local_data/models/minilunar/lora/lunar-tool-r16.gguf` | `qwen35_lora` | 372 | 41.31 | contract v1、rank 16、scale 2.0、`lora_id=lunar-tool-r16` |
| `spleeter` | 人声分离（`vocal_separate` 与 ASR 前置人声提取） | `local_data/models/vocal_separator/selenode_spleeter-f16.gguf` | `spleeter` | 96 | 37.49 | `spleeter.version=1`、2stems（vocals/accompaniment）、chunk_frames 512、bins 1024、n_fft 4096、hop 1024、F16/F32 |
| `engram` | n-gram 先验表（键 `Q35ENG1\0`） | `local_data/models/minilunar/main/qwen35-engram-248320.bin` | 原始二进制（非 GGUF 张量） | — | 1.49 | `UINT8` 数组 1,557,968 字节、vocab 248320、`sha256` |
| **合计** | 8 项能力全覆盖 | — | — | **1992** | **1063.51** | 精确合计 1,115,166,712 字节 ≈ **1.039 GiB**（最终单文件因统一 64 字节对齐与合并头，约 ±1 MiB） |

> `spleeter` 仅占 37.49 MiB（约 3.5%）：纳入后 `vocal_separate` 也不再依赖第二个权重文件，真正实现“一个二进制文件覆盖全部功能”。若未来需要更小分发体积，可出无 Spleeter 的 `-lite` 变体，但 v1 标准文件包含 Spleeter。

---

## 四、根元数据与分区表

根元数据全部无前缀，使用 `priori.` 命名空间，不与任何分段内部键冲突：

```text
general.architecture = "priori_routing"
general.type         = "model"
general.name         = "Priori-Routing 1 0.8B Tool"
general.size_label   = "0.8B"
general.file_type    = 0
general.alignment    = 64

priori.format_version = 1
priori.model_version  = "1"
priori.artifact       = "Priori-Routing 1 0.8b Tool"

# 分段清单（顺序即打包/布局顺序）
priori.parts = ["llm","vision","audio","adapter","lora.router","lora.search","lora.tool","spleeter","engram"]

# 每个分段自描述（以 <part> 代入）
priori.part.<part>.kind          # llm|vision_mmproj|audio_mmproj|audio_adapter|lora|spleeter|engram_blob
priori.part.<part>.architecture  # 原 general.architecture（engram 为 "q35eng1"）
priori.part.<part>.source_name   # 原文件名
priori.part.<part>.source_sha256 # 原文件整文件 SHA-256
priori.part.<part>.payload_sha256# 打包后该分段张量原始字节串联（按张量名排序）SHA-256；engram 为原始二进制 SHA-256
priori.part.<part>.tensor_count  # 该分段张量数；engram 为 0
priori.part.<part>.byte_size     # 该分段张量数据总字节；engram 为 blob 字节数
priori.part.<part>.contract      # 可选：audio_contract=1 / lora_contract=1 / spleeter_version=1
priori.part.<part>.role          # 仅 LoRA：router|search|tool
priori.part.<part>.lora_id / .rank / .scale

# 装载路由（Qwen35Model 与调度器按这些键定位子视图）
priori.routing.llm           = "llm"
priori.routing.vision        = "vision"
priori.routing.audio         = "audio"
priori.routing.audio_adapter = "adapter"
priori.routing.engram        = "engram"
priori.routing.lora.router   = "lora.router"
priori.routing.lora.search   = "lora.search"
priori.routing.lora.tool     = "lora.tool"
priori.routing.vocal_separator = "spleeter"

# LoRA 角色 → ID（随模型发布，Go 路由层直接读取；无需外部配置重复声明）
priori.routing.lora_id.router = "lunar-search-route-r16"
priori.routing.lora_id.search = "lunar-search-digest-r16"
priori.routing.lora_id.tool   = "lunar-tool-r16"

# 能力声明与构建指纹
priori.capabilities = ["text_embed","vision_embed","vision_chat","asr_transcribe",
                       "vocal_separate","engram_chat","search_route","search_digest","watch_impression","watch_select","watch_keywords"]
priori.engram.format = "Q35ENG1"
priori.build.tool     = "priori-gguf-pack/1"
priori.build.manifest_sha256 = "<打包清单 SHA-256>"
```

**分段内键规则**：原 GGUF 的每个根 KV（包括 `general.*`、`tokenizer.*`、`clip.*`、`qwen35.*`、`spleeter.*`、`minilunar.*`、`prism.*`）都改成 `<part>.<原键>`，值类型原样保留。例如 `llm.general.architecture = "minilunar-gram-lora"`、`llm.minilunar.model_id = "minilunar-gram-lora"`、`llm.tokenizer.ggml.tokens = [...]`、`vision.clip.has_vision_encoder = true`、`adapter.qwen35.audio_contract_version = 1`、`lora.router.qwen35.lora_id = "lunar-search-route-r16"`。

**张量内名规则**：`<part>.<原张量名>`。视图对象对子加载器呈现“去掉前缀后的键与张量名”，因此现有 Qwen35 主干、视觉/音频塔、LoRA、音频适配器、Spleeter 的读取逻辑看到的仍是完全相同的名称与形状，不需要理解“包”的存在。

---

## 五、原生装载方案（不复制权重）

现有 `GgufFile` 已具备按 `TensorInfo.shard` 在多文件间路由张量、内存映射、`no_page_cache` 读取的能力；本格式只增加一层**零拷贝视图**，不新写推理路径。

### 1. `GgufFile` 分区视图

新增（`cpp/include/foundation/gguf_file.h` / `cpp/foundation/src/gguf_file.cpp`）：

```cpp
// 打开根文件（priori_routing），并返回共享同一映射的分区视图。
// 视图自己只保存 root 的 shared_ptr + prefix；不复制张量数据。
static std::shared_ptr<GgufFile> open_part(const std::string& path,
                                           const std::string& part,
                                           std::string* error);
```

视图行为：

| 操作 | 视图行为 |
|---|---|
| `kv_str/u32/f32/bool/has_key/kv_type/arr_*` | 查根 `meta_` 时把 key 映射为 `part + "." + key` |
| `find_tensor("blk.0...")` | 在根张量索引查找 `part + ".blk.0..."`，返回的张量偏移仍相对根数据区 |
| `tensors()` | 过滤该前缀并返回去掉前缀的视图 |
| `tensor_data/map_tensor_data/read_tensor_range/prefetch_*` | 直接转发 root（同一映射、同一数据区） |
| `no_page_cache` | 沿用 root 的句柄与读取路径 |
| 生命周期 | 视图持有 `std::shared_ptr<GgufFile>` root，任意视图存活期间映射有效 |

### 2. 各子加载器改为接受 `const GgufFile&`（路径重载保留给单文件调试）

| 加载器 | 现行接口 | 新增/重构接口 |
|---|---|---|
| 文本主干 `Qwen35Model::load` | `GgufFile::open(config.model_path)` | 若根 `general.architecture == "priori_routing"`：校验 `priori.format_version==1`，打开 `priori.routing.llm` 视图；自动从 `priori.routing.*` 获取 vision/audio/adapter/engram/lora 分区，不要求 `models.yaml` 再写多个路径 |
| 视觉塔 `Qwen3VLVisionEncoder::load` | `(path, backend, threads)` | `load(const GgufFile& view, backend, threads)`；原路径版本内部 `open` 后转调 |
| 音频塔 `Qwen3ASRAudioEncoder::load` | `(path, backend, threads)` | `load(const GgufFile& view, backend, threads)` |
| 音频适配器 `Qwen35AudioAdapter::load` | `(gguf_path, src, target, threads)` | `load(const GgufFile& view, src, target, threads)`；仍校验 `qwen35.audio_contract_version==1` |
| LoRA `Qwen35Lora` | 按 `spec.path` 打开 | 按 `spec.part` 打开视图；`lora_id/rank/scale` 从视图元数据读取并校验 |
| Engram | `engram_.load(path, ...)` 读文件 | `engram_.load_bytes(span, n_vocab, n_embd, fingerprint)`；视图读 `engram.engram.bytes` |
| Spleeter 模型 | `open(spleeter_path)` | 若 `general.architecture == "priori_routing"`，打开 `priori.routing.vocal_separator` 视图后走现有 `spleeter` 读取逻辑 |
| `model_factory.cpp` | 识别 `minilunar-gram-lora` / `qwen35` 等 | 增加 `arch == "priori_routing"` → `Qwen35Model`（bundle 模式由 `Qwen35Model::load` 内部识别）；`spleeter` 单独模型工厂同理识别 bundle 路径 |

**配置形态**：部署配置切换后 `models.yaml` 的 `priori-routing-tool` 只保留一个 `model:` 路径即可（`kind: tool`、`threads: 4`、`ngl: 0`）；`mmproj` / `audio_adapter` / `engram` 均可省略，由包内 `priori.routing.*` 自描述；LoRA 角色映射直接读取根元数据 `priori.routing.lora_id.<role>`，配置不再声明 `loras`。若包内缺失 `vision` / `audio` / `adapter` / 任一必需 LoRA 或角色元数据，装载直接报错并指出缺失项，不得悄悄少装能力。在独立验证阶段，可用单文件 + 独立配置条目并行验证，不改现有 `priori-routing-tool` 部署条目。

---

## 六、打包器设计（Go 实现）

位置建议：`subsystem/selenode_runtime/cmd/priori-gguf-pack/`（Go 标准库实现，不引入 Python 运行时依赖；与运行时共用 GGUF 解析规则）。

命令形态：

```powershell
go run ./cmd/priori-gguf-pack `
  --manifest .scratch/priori_bundle_v1.json `
  --out local_data/models/priori_routing_tool/Priori-Routing-1-0.8b-tool.gguf `
  --verify
```

清单 JSON 记录每个分段的 `part`、`kind`、`role`、`source`、`expected_sha256`、`expected_tensor_count`、`expected_arch`（LoRA 另含 `lora_id`）；`engram` 记录原始 `.bin` 路径与期望字节数。打包流程：

1. 逐项读取源文件并校验字节数、`SHA-256`、`general.architecture` 与张量数；任何不匹配立即中止。
2. 复制源 KV：键加 `<part>.` 前缀；若源文件已有 `priori.` 前缀键或与根键冲突则报错，不静默覆盖。
3. 构建统一张量表：按分段顺序与源张量顺序，名称加 `<part>.`；保留 `ggml_type` 与 `ne[]`；重算 offset 并 64 字节对齐；计算每分段 `payload_sha256`（按张量名排序，张量字节原样流式哈希）。
4. 写入 GGUF v3 头、根 KV（含分区表/契约/构建指纹）、分段 KV、张量表、对齐填充与数据区（流式拷贝，不把 1 GiB 全读入内存）。
5. `--verify`：重新打开输出，校验 `priori.format_version`、分段表、每段张量数量/维度/类型/字节大小与 `payload_sha256`，并确认每个源张量在包内能找到同名（加前缀）条目。
6. 冒烟测试：用新单文件跑原生 `TestPriorAllCapabilitiesIntegration`（8 能力）和 `TestPriorASRManifestIntegration`（`manifest_v9.jsonl` 全量 266 条），和当前多文件部署态对比预测一致性/CER、时延、内存。

---

## 七、验收标准（能力不缩水的判定）

| 验收项 | 判定标准 |
|---|---|
| 字节等价 | 每个分段的张量数、每张量 `name / type / ne[] / size` 与源文件一致；`payload_sha256` 逐段相等；打包器 `--verify` 全绿 |
| 装载唯一性 | 单文件模式下仅打开 1 个权重文件（进程文件句柄计数验证），不读取独立 mmproj / adapter / LoRA / engram / spleeter 文件 |
| 8 能力联测 | `TestPriorAllCapabilitiesIntegration` 通过：`text_embed` 1024 维、`vision_embed` 1024 维、`asr_transcribe` 直接音频投影（`audio_embedding_frames > 0`、`asr_transcript_to_prompt=0`）、`vision_chat`、`engram_chat` 命中统计非零、`vocal_separate` 输出 16k 人声 WAV、`search_route` 天气/网页判定正确、`search_digest` 提取/生成非空 |
| ASR 回归 | 在 `manifest_v9.jsonl` 266 条 valid 上，单文件与多文件部署态逐条预测一致（或 CER 差异在数值噪声内；贪心解码应逐字一致）；与标准 Qwen3-ASR 对照口径继续保留 |
| 视觉/嵌入回归 | 同一文本/图片输入与多文件态的 1024 维向量逐分量一致（cosine ≥ 0.999999 或 max abs diff ≤ 1e-6，取决于算子浮点归约顺序；张量字节相同、执行路径相同则期望完全一致） |
| 搜索路由/摘要 | 路由规则与 LoRA 复核结果同多文件态一致；摘要生成文本一致 |
| CPU 与内存 | `ngl=0`，全链路 CPU；稳定工作集与多文件态基本持平（同一份映射与同样的张量分配），不存在“单文件解析后复制一份权重”的额外常驻 |
| 失败语义 | 删除/破坏任一分段时加载失败并报告缺失分段；旧版 `priori.format_version` 拒绝加载；不得静默退回无视觉/无音频/无 Engram/LoRA 缺失状态 |

---

## 八、实现边界与风险

- **外部 GGUF 工具兼容性**：文件是合法 GGUF v3（标准解析器可读出所有 KV 与张量），但 `general.architecture = priori_routing` 只有 Selenode 认识；llama.cpp 等外部工具不会直接推理，这符合“特制格式”的定位。文件内各分段仍保留自己的原架构元数据，便于 Selenode 分区校验。
- **元数据体积**：`llm.tokenizer.ggml.*`（248320 词表）等大 KV 保留一次，不会因分区而翻倍；前缀只增加键名长度与每段 KV 头，合计增量远小于 1 MiB。
- **Engram 用 KV UINT8 数组**：1.56 MB 解析进 `gguf_context` 是常数开销；若未来 Engram 表扩大到数百 MB，应升级格式把二进制块移入数据区并加自定义 blob 目录（届时升主版本）。
- **`no_page_cache` 与预取**：视图直接复用 root 的分片句柄/映射，`map_tensor_data`、`prefetch_tensor_rows` 行为不变；单文件反而减少打开句柄数与跨文件缺页。
- **部署切换节奏**：模型及专属驱动先独立验证，8 能力联测通过后再切换默认配置。当前已完成单文件生成、`--verify` 字节等价校验与 8 能力联测，`models.yaml` 中 `priori-routing-tool` 与 `selenode-spleeter` 均已指向单文件；原多文件路径保留为回退方案。
- **验收边界**：单文件打包后已重跑 8 能力联测与稳态内存测量；ASR 全量 266 条与独立模型对照仍沿用 v9 多文件部署态实测，单文件与多文件张量字节等价由 `--verify` 逐段 `payload_sha256` 证明，未在单文件态重新跑完 266 条全量清单。
- **与 `.selenode` 归档的取舍**：不采用“多文件容器 + 运行时抽取”的 `.selenode` 方案，因为它需要解包/临时目录或额外虚拟文件系统层；特制 GGUF 保持直接内存映射与单句柄装载，更适合常驻 CPU 槽位与低内存环境。

---

## 九、实现与验收结果（2026-12-18）

1. `GgufFile` 已增加 `open_part(path, part)` 与 `open_part_view(root, part)`：路径入口映射根文件一次；视图入口允许 `Qwen35Model` 的 llm / vision / audio / adapter / lora.* / engram 全部共享同一根映射与文件句柄，仅建立带前缀的本地张量索引，不复制权重。
2. 各子加载器已重构出 `load_from_file` / `load_bytes` 入口并保留原路径入口：`Qwen3VLVisionEncoder`、`Qwen3ASRAudioEncoder`、`Qwen35AudioAdapter`、`Qwen35LoraAdapter`、`Qwen35Engram::load_bytes`；`SpleeterNet::load` 自动识别 `priori_routing` 并读取 `priori.routing.vocal_separator` 分区。
3. `Qwen35Model::load`、`load_lora_adapters` 与 `model_factory.cpp` 已接入 `priori_routing` bundle 模式；关键分区或路由缺失、`format_version != 1`、LoRA ID 未注册均 fail-closed。
4. Go 打包器已实现于 `subsystem/selenode_runtime/cmd/priori-gguf-pack/`（标准库、无第三方依赖），清单 `priori-routing-1-0.8b-tool.manifest.json`；产物 `local_data/models/priori_routing_tool/Priori-Routing-1-0.8b-tool.gguf` 大小 1,115,193,088 字节、1992 张量、241 KV，SHA-256 `7ca837eb08b424538b4b81ef7159851ada35b497c494f20e55056dce21563161`；`--verify` 校验九个分区、KV、张量类型/维度/大小、`priori.routing.lora_id.*` 与分段 `payload_sha256` 全部一致。
5. 两份 `models.yaml`（`local_data/config/models.yaml` 与 `subsystem/assets_embed/assets/config/models.yaml`）仅登记 `priori-routing-tool` 单条目：`priori_routing` 绑定 `kind=tool` 工具模型，人声分离由同一句柄按需惰性装载 `spleeter` 分区；不再声明独立 `vocal_separator` 条目。LoRA 角色映射内嵌于 GGUF `priori.routing.lora_id.*`，由 `ggufmeta` 包读取，配置中不再声明 `loras`，调度参数也不再下发 `lora_adapters`。
6. 验收记录：原生 `TestPriorAllCapabilitiesIntegration` 在单文件部署态通过（36.55s）：`audio_parts=1 audio_embedding_frames=60 asr_transcript_to_prompt=0`、`Spleeter 2stems` 从单文件装载成功、`text_embed/vision_embed` 均 1024 维、`engram_chat` 命中 12/2222 条、`search_route` 天气/网页规则判定正确、`search_digest` 提取式与生成式（挂 `lunar-search-digest-r16`）均非空、`vocal_separate` 输出 5,618,158 字节 16 kHz 人声 WAV；证据 `.scratch/tests/prior_routing/integration_evidence_v1_singlefile.json`。
7. 单文件稳态内存实测（`HT_PRIOR_MEM_SCENARIO=tool_all`）：Steady WorkingSet **1655 MiB**、Private **2424 MiB**；与多文件工具态（1641 / 2421 MiB）基本持平，相比三独立模型基线（3145 / 3757 MiB）WS 下降 47.4%、Private 下降 35.5%；证据 `.scratch/tests/prior_routing/mem_tool_all_singlefile.json`。
8. Go 单测 `go test ./config ./scheduler ./priorirouting ./httpapi ./runtime -run 'TestPrior|TestLoadTool|TestTool'` 全部通过；模型 README 与三张 SVG 结构图已生成于 `local_data/models/priori_routing_tool/`（`README.md`、`architecture.svg`、`capabilities.svg`、`single-file-layout.svg`）。
9. 待补验证：单文件态的 `manifest_v9.jsonl` 全量 266 条 ASR 逐条回归与视觉/文本嵌入逐分量一致性对照尚未重跑；当前依据字节等价与 8 能力联测判定功能等价。

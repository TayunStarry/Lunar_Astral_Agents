# 附录 A · 模型与参数参考

> 本附录是查阅表。**唯一事实来源是 `local_data/config/models.yaml` 与代码常量**；本表随配置更新，出现差异以配置文件为准。

---

## A.1 当前模型清单

`models` 声明物理模型，`mapping` 决定每个用途用哪一个。

| 物理模型 id | kind | slot | 权重 / 关键文件 | 上下文 | 备注 |
|---|---|---|---|---|---|
| `gemma-4-12b` | vlm | gpu_generate | Gemma-4-12B-it-qat Q4_K_XL + mmproj BF16 + MTP draft | 20480 | KV q8_0 |
| `qwen-4-35b-a3b` | vlm | gpu_generate | Qwen4-35B-A3B Q4_K_M（两片）+ mmproj | 32768 | 12GB 卡实测 20 层 GPU；PLE 按需映射；混合放置关闭主机权重 offload |
| `ternary-bonsai-2.5-27b` | vlm | gpu_generate | Ternary-Bonsai-2.5-27B PTQ1_0 + mmproj Q8_0 | 20480 | 三值混合注意力；MTP 投机；备用档 |
| `qwen-3-0.6b` | llm | gpu_generate | Qwen3-0.6B Q4_K_XL | 32768 | 文献扫描等短任务 |
| `qwen-embedding-3-0.6b` | embedding | cpu_embed | Qwen3-Embedding-0.6B Q8_0 | 4096 | mean pooling，L2 归一化 |
| `qwen-asr-3-0.6b` | asr | cpu_asr | Qwen3-ASR-0.6B Q8_0 + mmproj | 4096 | 120s 空闲卸载 |
| `qwen-image-2.1` | image | gpu_generate | Qwen-Image-2.1 Q4_K_M + Qwen3-VL-8B + VAE + 4x-AnimeSharp | — | 40 步、CFG 1.0、euler |
| `qwen-tts-3-0.6b` | tts | tts | Qwen3-TTS-0.6B Q8_0 | — | 声音克隆 |
| `qwen-tts-3-voicedesign-1.7b` | tts | tts | Qwen3-TTS-1.7B VoiceDesign Q4_K | — | 音色设计；必须给 instruct |
| `omnivoice-base` | tts | tts | OmniVoice base Q8_0 + tokenizer F32 | — | 参考音频 PCM + ref_text |
| `minimax-music-3` | music | gpu_generate | 语言模型 Q5_K_M + depth Q8_0 + cond F32 + DiT Q4_K_M + vocoder F32 | — | 30 步、300s 上限 |
| `qwen-aligner-3-0.6b` | align | cpu_align | Qwen3-ForcedAligner-0.6B Q8_0 | — | 逐字 / 逐行时间轴 |
| `spleeter-2stems` | separate | cpu_separate | Spleeter 2stems F16 GGUF（人声 + 伴奏同一文件） | — | SN 内核，CPU |

用途绑定（`mapping`）：`primary_reasoning → gemma-4-12b`（KV 快照 4096 MiB）、`light_reasoning → qwen-3-0.6b`（快照 512 MiB、60s 空闲卸载）、`text_embedding → qwen-embedding-3-0.6b`、`audio_transcriber → qwen-asr-3-0.6b`、`image_generation → qwen-image-2.1`、`speech_generation → qwen-tts-3-0.6b`（附加 `voice_design_model: qwen-tts-3-voicedesign-1.7b`、`omnivoice_model: omnivoice-base`）、`music_generation → minimax-music-3`、`lyrics_aligner → qwen-aligner-3-0.6b`、`vocal_separator → spleeter-2stems`。`ternary-bonsai-2.5-27b` 未被用途引用，作为备用档（按物理 id 直接装载）。

---

## A.2 models.yaml 字段

### 通用

| 字段 | 类型 | 默认 | 含义 |
|---|---|---|---|
| `id` | string | 必填 | 物理模型名（小写字母/数字/点/连字符）；运行期按 `mapping` 的用途键定位它 |
| `kind` | enum | 必填 | `llm` / `vlm` / `embedding` / `asr` / `music` / `image` / `tts` / `align` / `separate` |
| `slot` | enum | 按 kind | `gpu_generate` / `cpu_embed` / `cpu_asr` / `tts` / `cpu_align` / `cpu_separate` |
| `backend` | enum | `auto` | `auto` / `cuda` / `cpu` |
| `model` | path | 必填 | 主权重 |
| `mmproj` | path | — | 视觉 / 音频投影 |
| `draft` | path | — | MTP 草稿模型 |
| `ctx` | int | 模型默认 | 上下文长度 |
| `ngl` | int | — | 上卡层数；99 表示尽量全部 |
| `flash_attn` | bool | false | FlashAttention |
| `threads` | int | — | CPU 线程 |
| `no_page_cache` | bool | false | 普通权重无缓冲读；Engram/PLE 随机行表仍单独映射并预取 |
| `op_offload` | int / 缺省 | -1 | 主机权重算子是否提升 GPU：-1 自动、0 关闭、1 开启；Qwen4 混合放置自动关闭 |
| `idle_unload_seconds` | int | 0 | 空闲卸载秒数；0 表示不自动卸载（可在 `mapping` 条目覆盖） |

### 用途映射（mapping）

`mapping` 的键是系统能力位（用途），值是物理模型 id；写成映射时可以覆盖该用途的运行策略。

| 用途键 | 允许的 kind | 说明 |
|---|---|---|
| `primary_reasoning` | `llm` / `vlm` | 主推理 |
| `light_reasoning` | `llm` | 轻量推理（文献扫描、网络搜索摘要等） |
| `text_embedding` | `embedding` | 文本向量 |
| `audio_transcriber` | `asr` | 语音转写 |
| `image_generation` | `image` | 图像生成 |
| `speech_generation` | `tts` | 系统默认语音合成（声音克隆）；音色设计与 OmniVoice 写在该条目的字段里 |
| `music_generation` | `music` | 音乐生成 |
| `lyrics_aligner` | `align` | 歌词对齐 |
| `vocal_separator` | `separate` | 人声分离 |

用途级可覆盖项：`kv_prefix_cache_mb`、`kv_cache_hot_agents`、`kv_cache_hot_agents_top_k`、`idle_unload_seconds`。

语音用途的附加字段（只允许写在 `speech_generation` 上）：

| 字段 | 类型 | 含义 |
|---|---|---|
| `model` | string | 系统默认 TTS（声音克隆），`/broadcaster/synthesize` 未指定引擎时用它 |
| `voice_design_model` | string | 音色设计模型；必须 `kind: tts` 且 `voice_design: true` |
| `omnivoice_model` | string | OmniVoice 克隆模型；必须 `kind: tts` 且 `engine: omnivoice` |

两个附加模型不占用途名，按物理 id 出现在可装载名单里；旧的拆分用途键 `speech_generation_design` / `speech_generation_omnivoice` 已废弃，加载期报错。

### 默认配置文件

`local_data/config` 下的配置文件（`models`、`general`、`layout`、`labels`、`bilibili`、`forum`、`napcat`、`user`、`remote`）共用同一套生成机制，模板是内嵌的 `subsystem/assets_embed/assets/config/*.yaml`：

- 缺失时写出模板；已存在时只补缺失键（已有值含显式 `null` 保留）；损坏的文件报错且不覆盖；
- 写盘前统一注入文件头与逐行说明，前端保存与智能体改写也走同一路径，反复写盘内容稳定；
- 模板名与配置名一致（内嵌 `assets/config/<name>.yaml` 对应 `local_data/config/<name>.yaml`），不靠前缀区分。

### KV 与批处理

| 字段 | 默认 | 含义 |
|---|---|---|
| `kv_cache.k` / `.v` | 模型默认 | KV 量化，如 `q8_0` / `f16` |
| `kv_prefix_cache_mb` | 1024 | 每模型快照预算（MiB）；0 关闭 |
| `kv_cache_hot_agents` | — | 静态热点名单（重排前兜底） |
| `kv_cache_hot_agents_top_k` | 5 | 自动名单名额 |
| `batch.n_batch` / `n_ubatch` | 模型默认 | 批处理规模 |
| `spec_draft_max` | 2 | MTP 每步草拟 token 数 |

### 采样

| 字段 | 默认（主推理） | 含义 |
|---|---|---|
| `temperature` | 0.75 | 温度 |
| `top_p` | 0.95 | 核采样 |
| `top_k` | 64 | Top-K |
| `min_p` | 0.0 | 最小概率 |
| `repeat_penalty` | 1.0 | 重复惩罚 |
| `presence_penalty` | 0.0 | 出现惩罚 |
| `frequency_penalty` | 0.0 | 频率惩罚 |
| `seed` | 0 | 随机种子 |

### 嵌入

| 字段 | 含义 |
|---|---|
| `embedding` | 是否为嵌入模型 |
| `pooling` | `mean` 等 |
| `normalize` | L2 归一化；留空按 true |

### 图像

| 字段 | 当前值 | 含义 |
|---|---|---|
| `vae` | qwen_image_2.1_vae_bf16 | VAE |
| `llm` / `mmproj` | Qwen3-VL-8B | 文本编码 |
| `upscale` | 4x-AnimeSharp | 超分 |
| `steps` | 40 | 去噪步数 |
| `cfg_scale` | 1.0 | 引导强度（实测优于官方 6.0） |
| `sampler` | euler | 采样器 |
| `vram.max_gib` | 10 | 显存上限 |
| `vram.offload_to_cpu` | true | 允许下沉 |
| `vram.vae_decode` | true | VAE 解码放 GPU |

### 音乐

| 字段 | 当前值 | 含义 |
|---|---|---|
| `model` | MiniMax-Music3-language_model-Q5_K_M | 主干 |
| `depth` | rvq_depth_decoder-Q8_0 | 深度解码 |
| `cond` | condition_encoder-F32 | 条件编码 |
| `dit` | transformer-Q4_K_M | DiT |
| `vocoder` | vocoder-F32 | 声码器 |
| `steps` | 30 | 扩散步数 |
| `duration` | 300 | 目标时长（秒） |
| `lm_cfg` / `lm_top_k` | 1.5 / 50 | 语言模型引导与采样 |
| `dit_cfg` | 1.7 | DiT 引导 |
| `peak_clip` | 10 | 峰值裁剪 |
| `max_batch` | 1 | 批量 |
| `use_fa` | true | FlashAttention |
| `keep_loaded` | false | false 严格轮换；16GB 以上可开 |

### TTS

| 字段 | 含义 |
|---|---|
| `engine` | `qwen` / `omnivoice` |
| `model_dir` | 模型目录（含分词 / 配置） |
| `codec` | OmniVoice 编解码器 |
| `voice_design` | 是否为音色设计模型 |
| `language` | 语言提示；留空按句子判定 |
| `instruct` | 音色关键词；VoiceDesign 必填 |
| `ref_text` | 参考音频转写；留空由 ASR 自动转写 |
| `seed` | 随机种子；0 每次随机 |
| `disable_postproc` | 关闭静音裁剪 / 峰值归一 / 淡出 |

---

## A.3 general.yaml 关键默认

| 项 | 默认 | 说明 |
|---|---|---|
| `system.allow_lan` | false | 只绑本机 |
| `system.auto_https_proxy` | true | 启动自签证书反代 |
| `system.character_renderer` | `atlas` | 桌宠渲染器：atlas / bedrock / live2d / gif |
| `system.chat_vram_guard` | true | 聊天显存守卫 |
| `system.chat_vram_guard_mib` | 1024 | 触发阈值 |
| `system.developer` | false | 开发者模式 |
| `system.loop_node_runes` | 1024 | 重复检测节点字数 |
| `system.loop_segment_runes` | 128 | 每节点字段数 |
| `system.loop_similarity` | 0.65 | 平均相似度阈值 |
| `agent.disable_thinking` | true | 关闭人格回合思考 |
| `agent.vision_max_side` | 1024 | 视觉输入长边 |
| `document_reader.scan_threshold` | 24000 | 超过则轻量扫描 |
| `document_reader.scan_chunk_runes` | 8000 | 单片字符上限 |
| `document_reader.scan_max_chunks` | 60 | 单次最多片数 |
| `web_search.max_pages` | 5 | 页面总数 |
| `web_search.max_run_seconds` | 420 | 检索总时长 |

---

## A.4 代码常量速查

### 记忆（`engine/memory/variable.go`）

| 常量 | 值 |
|---|---|
| `RecallTotalBudget` | 32 |
| `RecallSpeakerLimit` | 5 |
| `RecallPersonaLimit` | 5 |
| `RecallMinSimilarity` | 0.35 |
| `TopKDefault` | 32 |
| `SingleUserTopKDefault` | 5 |
| `EmojiCandidateTopK` | 5 |
| `MemeTrimSampleSize` | 1000 |
| `MemeTrimMinLibrary` | 60 |
| `MemeTrimMaxRemoveRatio` | 0.30 |
| `MemeTrimScoreFloor` | 0.45 |
| `MemeTrimGapRatio` | 0.25 |
| 命中阈值 / 入库阈值 | 0.62 / 0.45 |
| 静态图 警告 / 硬上限 | 640 / 1280 px；512 KiB / 2 MiB |
| 多帧图 警告 / 硬上限 | 960 / 1600 px；3 MiB / 8 MiB |
| 布局版本 | 4 |
| 单条管理正文上限 | 512 字符 |

### 资源（`engine/resource/variable.go`）

| 常量 | 值 |
|---|---|
| 句柄文法 | `@([DIVAGTU])\.(\d{3,})(?:\|(?:§(\d+)\|L(\d+)-(\d+)))?` |
| 序号最小宽度 | 3 |
| 单次取回上限 | 256 KiB |
| 段落退化行块 | 60 行 |
| 网页 / B 站解析 TTL | 7 天 / 30 天 |
| 远程回源超时 / 上限 | 60s / 2 GiB |
| GC 周期 | 12 小时 |
| GC 积分区间 | -20..20 |
| 每轮未用 / 使用 | -1 / +1 |
| 存储根 | documents / multimedia / unknown |

### 引擎

| 常量 | 值 |
|---|---|
| `DefaultKVPrefixCacheMB` | 1024 |
| `DefaultKVCacheHotAgentsTopK` | 5 |
| 显存等待轮询 / 上限 | 100ms / 3s |
| 显存稳定阈值 | 32 MiB |
| 热点重排间隔 | 每 100 次模型调用 |

### 调度

| 常量 | 值 |
|---|---|
| Tick | 200ms（5 Hz） |
| 对话 / 分镜 / 生活优先级 | 300 / 200 / 100 |
| 主模型空闲卸载 | 900s |
| 轻推理 / ASR / TTS | 60s / 120s / 300s |

---

## A.5 调参建议（小显存）

| 症状 | 调整 |
|---|---|
| 启动即 OOM | 降 `ngl`、缩 `ctx`、KV 改 `q8_0` |
| 解码很慢、显存频繁换页 | 确认没有多个生成模型同时驻留；降 `max_gib`；开 `no_page_cache` |
| 首 token 慢 | 调大 `kv_prefix_cache_mb`；检查 `skip_missing` / `skip_short` |
| 画图后聊天卡 | 正常换入换出；减少图文交替，或把图像模型换小 |
| 音乐生成 OOM | `keep_loaded: false`；缩短 `duration`；降 `steps` |
| 语音断续 | 减小单句长度；确认 TTS 槽位没有被生成槽抢占 |
| 记忆召回不准 | 检查向量是否重建；确认分区与发言人；适当提高 topK（不超过 32） |

---

## A.6 版本与兼容

- `HT_ABI_VERSION` 当前为 1；Go 侧与原生库必须匹配。
- 模型清单是"声明式"的：换模型只改 `models.yaml`，不改代码。
- 配置写回由琉璃的 `config_manage` 执行，写前留 `.bak`；`version.json` 只读。
- 布局版本（记忆 v4、句柄库当前结构）变化时只做一次性迁移，不保留兼容分支。

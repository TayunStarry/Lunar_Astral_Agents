# 附录 A · 模型与参数参考

> 一句话：这份表是查阅用的——谁绑在哪个用途上、字段怎么落、默认值是多少。
> 唯一事实来源是 `local_data/config/models.yaml`、`general.yaml` 与代码常量；本表随配置更新，出现差异以配置为准。

用户向的精简版在 [../附录-配置参考.md](../附录-配置参考.md)。本附录保留完整字段、槽位推导与代码常量。

---

## A.1 先看映射，再看清单

模型配置分两层：`models` 声明物理模型（权重在哪、怎么装），`mapping` 决定每个能力位用哪个物理模型。读配置时先看 `mapping`，它才是"运行时真正被用到的那一份"。

![用途到模型的映射](../assets/model-map.svg)

三个要点：

1. **用途是能力位，不是模型名**：`default_reasoning` 收 `llm` / `vlm`，`default_render` 只收 `image`，`default_tool` 只收 `tool`，`default_perform` 只收 `music`，`default_aligner` 只收 `align`，`default_voice` 只收 `tts`。
2. **用途可以覆盖运行策略**：`idle_unload_seconds` 写在 `mapping` 条目里，只影响该用途。
3. **没绑定的模型不是死配置**：`gemma-4-12b`、`gemma-4-26b-a4b`、`qwen-3.5-9b`、`qwen-3.6`、`z-image-turbo`、`z-image-abliterated`、`ternary-bonsai-2.5` 未被任何用途引用，按物理 id 直接装载，用于换档试跑。

---

## A.2 当前模型清单

| id | kind | 权重与附属 | 关键参数 | 绑定用途 |
|---|---|---|---|---|
| `qwen-4` | vlm | Qwen4-35B-A3B UD-Q4_K_M（两片）+ PLE 分片 + mmproj BF16 + STRP 专家热度表 | `ctx 32768`、`threads 8`、`spec_window 12` | `default_reasoning` |
| `gemma-4-12b` | vlm | Gemma-4-12B-it-qat Q4_K_XL + mmproj BF16 + MTP 草稿 | `ctx 20480`、`ngl 99`、`flash_attn`、KV `q8_0`、`spec_draft_max 2` | —（备选） |
| `gemma-4-26b-a4b` | vlm | Gemma-4-26B-A4B-it UD-Q4_K_M + mmproj BF16 + MTP 草稿 Q8_0 | `ctx 20480`、`ngl 99`、`flash_attn`、KV `q8_0`、`spec_draft_max 2` | —（备选） |
| `qwen-3.5-9b` | vlm | Qwen3.5-9B UD-Q4_K_XL + mmproj BF16 | `ctx 32768`、`ngl 99`、`threads 8`、`flash_attn`、KV `q8_0` | —（备选） |
| `qwen-3.6-35b-a3b` | vlm | Qwen3.6-35B-A3B UD-Q4_K_M + mmproj F16 | `ctx 32768`、`ngl 16`、`flash_attn`、`spec_sampled` | —（备选） |
| `gemma-4-e4b` / `gemma-4-e2b` | vlm | Gemma-4-E4B / E2B it-qat Q4_K_XL + mmproj BF16 + MTP 草稿 | `ctx 20480`、`ngl 99`、`spec_draft_max 2` | —（备选） |
| `ternary-bonsai-2.5` | vlm | Ternary-Bonsai-2.5-27B PTQ1_0 + mmproj Q8_0 | `ctx 20480`、`ngl 99`、`spec_draft_max 0` | —（备选） |
| `qwen-image-2.1` | image | Qwen-Image-2.1 Q4_K_M + Qwen3-VL-8B 文本编码 + VAE bf16 + 4x-AnimeSharp | `steps 40`、`cfg_scale 1.0`、`sampler euler`、`vram.max_gib 10` | `default_render` |
| `z-image-turbo` | image | Z-Image-Turbo Q4_K + Qwen3-4B-Instruct 文本编码 + VAE + 4x-AnimeSharp | `steps 8`、`cfg_scale 1.0`、`sampler euler`、`vram.max_gib 10` | —（备选） |
| `z-image-abliterated` | image | Z-Image-Turbo UD-Q4_K_M + Z-Image-AbliteratedV1 文本编码 + VAE + 4x-AnimeSharp | `steps 8`、`cfg_scale 1.0`、`sampler euler`、`vram.max_gib 10` | —（备选） |
| `qwen-tts-3` | tts | Qwen3-TTS 0.6B Q8_0，`engine: qwen` | `threads 8`、`language zh` | `default_voice` |
| `qwen-tts-voicedesign-3` | tts | Qwen3-TTS 1.7B VoiceDesign Q4_K | `voice_design: true`、`threads 8` | —（按形态匹配） |
| `omnivoice-base` | tts | OmniVoice base Q8_0 + tokenizer F32，`engine: omnivoice` | `seed 0`、`ref_text: null`（走 ASR 转写） | —（按引擎匹配） |
| `minimax-music-3` | music | 语言模型 Q5_K_M + depth Q8_0 + cond F32 + DiT Q4_K_M + vocoder F32 | `steps 30`、`duration 300`、`lm_cfg 1.5`、`dit_cfg 1.7`、`keep_loaded false` | `default_perform` |
| `qwen-aligner-3-0.6b` | align | Qwen3-ForcedAligner 0.6B Q8_0 | — | `default_aligner` |
| `priori-routing-tool` | tool | Priori-Routing-2-0.8b-tool（十分区单文件，含 spleeter 分区） | `threads 4`，全程 CPU | `default_tool` |

几点容易踩的：

- `priori-routing-tool` 单句柄统一承接全部能力；人声分离在同一 `kind=tool` 句柄内按需惰性装载 `spleeter` 分区，不再声明独立 `separate` 条目或 `vocal_separator` 映射。
- `qwen-4` 的第二片不是独立模型，是 PLE 专家分片；`expert_profile` 为空时按顺序排名。
- `omnivoice-base` 的 `codec` 必须与 `model` 同目录解析，权重与编解码器版本不能混。

---

## A.3 槽位、后端与显存

![槽位与模型清单](../assets/model-inventory.svg)

槽位由 `kind` 推导，**不是配置项**（写 `slot:` 不会生效）：

| kind | slot | 后端 | 说明 |
|---|---|---|---|
| `llm` / `vlm` / `image` / `music` | `gpu_generate` | CUDA | 生成槽，互斥；同一时刻只装一个 |
| `tts` | `tts` | CUDA | 语音槽，单载；可被生成槽抢占 |
| `tool` | `cpu_tool` | CPU | 先验路由工具常驻，承接嵌入 / ASR / 人声分离 / 路由 |
| `align` | `cpu_align` | CPU | 常驻约 1GB 内存 |

未显式配置 `idle_unload_seconds` 时的默认卸载时间：

| 情形 | 默认 |
|---|---|
| 生成槽（`gpu_generate`） | 900 秒 |
| `tts` | 300 秒 |
| `align` | 900 秒 |
| 其他（`cpu_tool`、`tool`） | 0，不自动卸载 |

KV 快照的预算只有全局一处（`kvcache` 策略的 `ram_mib` / `ssd_mib`），**不在 `models.yaml` 里配**。默认内存 4096 MiB、SSD 8192 MiB；写 `0` 即关闭快照。跨轮快照只针对人格智能体保留；非人格请求使用 `cache_priority=0` 并携带 `ckpt=0`，不驻留会话缓存、不写 SSD。

---

## A.4 models.yaml 字段

### 通用

| 字段 | 类型 | 默认 | 含义 |
|---|---|---|---|
| `id` | string | 必填 | 物理模型名（小写字母 / 数字 / 点 / 连字符） |
| `kind` | enum | 必填 | `llm` / `vlm` / `music` / `image` / `tts` / `align` / `tool`；槽位与后端由它推导 |
| `model` | path | 必填 | 主权重 |
| `mmproj` | path | — | 视觉投影 |
| `audio_mmproj` | path | — | 先验路由工具的 ASR 音频塔 |
| `audio_adapter` | path | — | 把音频塔输出直接映射为主干 hidden 的适配权重 |
| `draft` | path | — | MTP 草稿模型 |
| `ple` | path | — | PLE 专家分片（第二片权重） |
| `engram` / `experts` / `mtp` | path | — | 拆分文件，张量装载时并入同一张量表 |
| `expert_profile` | path | — | STRP v1 外部热度排名；为空按顺序排名 |
| `expert_vram_mb` | int | — | 专家权重显存预留 |
| `ctx` | int | 模型默认 | 上下文长度 |
| `ngl` | int | — | 上卡层数；99 表示尽量全部 |
| `n_cpu_moe` | int | — | 只把前 N 层 MoE 专家留在 CPU，稠密权重仍按 `ngl` 上卡 |
| `flash_attn` | bool | false | FlashAttention |
| `threads` | int | — | CPU 线程 |
| `idle_unload_seconds` | int | 见 A.3 | 空闲卸载秒数 |
| `spec_draft_max` | int | 引擎默认 | 每步最多草拟 token；Gemma4 用负值关闭，Qwen 系列用 0 |
| `spec_sampled` | bool | false | 采样请求也走 MTP 投机（更快，但非忠实采样） |
| `spec_window` | int | — | 投机窗口（Qwen4 MoE 路径使用） |

### KV 与批处理

| 字段 | 默认 | 含义 |
|---|---|---|
| `kv_cache.k` / `.v` | 模型默认 | KV 量化，如 `q8_0` / `f16` |
| `batch.n_batch` / `n_ubatch` | 模型默认 | 批处理规模 |

> KV 内存预算、SSD 目录与淘汰策略都属于仓库（`cpp/kvstore`），不从这里下发。

### 采样（`sampling`）

| 字段 | 主推理默认 | 含义 |
|---|---|---|
| `temperature` | 0.75（`qwen-3.6` 为 0.7） | 温度 |
| `top_p` | 0.95 | 核采样 |
| `top_k` | 64（`qwen-3.6` 为 20） | Top-K |
| `min_p` | 0.0 | 最小概率 |
| `repeat_penalty` | 1.0 | 重复惩罚 |
| `presence_penalty` / `frequency_penalty` | 0.0 | 出现 / 频率惩罚 |
| `seed` | 0 | 随机种子 |

### 图像

| 字段 | 当前值 | 含义 |
|---|---|---|
| `llm` + `mmproj` | Qwen3-VL-8B | 文本编码 |
| `vae` | qwen_image_2.1_vae_bf16 | VAE |
| `upscale` | 4x-AnimeSharp | 超分 |
| `steps` | 40 | 去噪步数 |
| `cfg_scale` | 1.0 | 引导强度（这套权重用 1.0，不套 6.0） |
| `sampler` | euler | 采样器 |
| `vram.max_gib` | 10 | 显存上限 |
| `vram.offload_to_cpu` | true | 允许下沉到内存 |
| `vram.vae_decode` | true | VAE 解码放 GPU |

### 音乐

| 字段 | 当前值 | 含义 |
|---|---|---|
| `engine` | `minimax_music3` | 引擎选择 |
| `depth` / `cond` / `dit` / `vocoder` | Q8_0 / F32 / Q4_K_M / F32 | 四个子模块 |
| `steps` | 30 | 扩散步数 |
| `duration` | 300 | 目标时长（秒） |
| `lm_cfg` / `lm_top_k` | 1.5 / 50 | 语言模型引导与采样 |
| `dit_cfg` | 1.7 | DiT 引导 |
| `peak_clip` | 10 | 峰值裁剪 |
| `max_batch` | 1 | 批量 |
| `use_fa` | true | FlashAttention |
| `keep_loaded` | false | false 严格轮换；16GB 以上才建议开 |

### TTS

| 字段 | 含义 |
|---|---|
| `engine` | `qwen` / `omnivoice` |
| `model` | 主干权重完整路径；分词 / 声码器从它所在目录解析 |
| `codec` | OmniVoice 编解码器，与 `model` 同目录 |
| `voice_design` | 是否为音色设计模型 |
| `language` | 语言提示；留空按句子判定 |
| `instruct` | 音色关键词；VoiceDesign 必填 |
| `ref_text` | 参考音频转写；留空由 ASR 自动转写 |
| `seed` | 随机种子；0 每次随机 |
| `disable_postproc` | 关闭静音裁剪 / 峰值归一 / 淡出 |

长文本合成策略在 `models.yaml` 顶层的 `tts` 节：`split_threshold_runes` 200、`max_chunk_runes` 200、`chunk_timeout_seconds` 180（按 Unicode 字符计，改完下一次合成生效）。

### 工具（`kind: tool`）

| 字段 | 说明 |
|---|---|
| `model` | 单文件权重：llm / vision / audio / adapter / lora.* / spleeter / engram 九个分区 |
| `audio_mmproj` + `audio_adapter` | 音频直接投影链路，不经过"token 转文本再转 token" |
| `threads` | 缺省动态：逻辑线程数一半（上限总核心数−1，最低 1 核）；显式配置优先；全程 CPU，不占显存 |

---

## A.5 mapping 与用途级覆盖

| 用途键 | 允许 kind | 特殊校验 | 允许的覆盖项 |
|---|---|---|---|
| `default_reasoning` | `llm` / `vlm` | — | `idle_unload_seconds` |
| `default_tool` | `tool` | — | 同上 |
| `default_render` | `image` | — | 同上 |
| `default_voice` | `tts` | 不能是音色设计模型 | 同上 |
| `default_perform` | `music` | — | 同上 |
| `default_aligner` | `align` | — | 同上 |

用途绑定非法（kind 不匹配、语音形态写错）会在**加载时直接报错**，不会静默退回。`/broadcaster/synthesize` 未指定引擎时取 `default_voice`；`QwenDesign` 匹配 `voice_design: true` 模型；`OmniVoice` 匹配 `engine: omnivoice` 模型。

---

## A.6 配置从模板到运行

![配置从模板到运行](../assets/config-pipeline.svg)

`local_data/config` 下的配置（`models`、`general`、`layout`、`napcat`、`user`、`remote` 等）共用同一套生成机制，模板是内嵌的 `subsystem/assets_embed/assets/config/*.yaml`：

- 缺失时写出模板；已存在时只补缺失键（已有值含显式 `null` 保留）；损坏的文件报错且不覆盖；
- 写盘前统一注入文件头与逐行说明；前端保存与智能体改写走同一路径，反复写盘内容稳定；
- 模板名与配置名一致（内嵌 `assets/config/<name>.yaml` ↔ `local_data/config/<name>.yaml`），不靠前缀区分。

---

## A.7 general.yaml 关键默认

| 项 | 默认 | 说明 |
|---|---|---|
| `system.allow_lan` | false | 只绑 `127.0.0.1` |
| `system.auto_https_proxy` | false | 显式开启后启动自签证书反代，供手机接入（重启生效） |
| `system.developer` | false | 开发诊断模式（告警调试快照 / WebView 开发者工具 / 跳过自动弹前端；不控制日志输出） |
| `system.loop_node_runes` | 1024 | 重复检测节点字数 |
| `system.loop_segment_runes` | 128 | 每节点字段数 |
| `system.loop_similarity` | 0.65 | 平均相似度阈值 |
| `agent.disable_thinking` | false | 关闭人格回合思考 |
| `document_reader.section_threshold` | 24000 | 超过则强制按段落号读取 |
| `web_search.max_pages` | 5 | 页面总数（首页恒占 1 条） |
| `web_search.max_results` | 15 | 结果页解析条数 |
| `web_search.max_run_seconds` | 420 | 单次检索总时长 |
| `web_search.scroll_max_steps` / `scroll_settle_ms` | 12 / 280 | 单页滚动步数与等待 |
| `web_search.cache_enabled` / `cache_ttl_days` | true / 7 | 近期访问标记 |

正文处理预算不占用配置项：`SearchSummarizer` 以 `default_reasoning` 的实际上下文窗口为基准动态推导（短内容单次、长内容自动分段整合或标点截断），搜索摘要统一调度该模型完成。

---

## A.8 代码常量速查

### 记忆（`engine/memory/variable.go`）

| 常量 | 值 |
|---|---|
| `MinSimilarity` | 0.35 |
| `TopKDefault` | 32 |
| `SingleUserTopKDefault` | 5 |
| `EmojiCandidateTopK` | 5 |
| `MaxManagedContentRunes` | 512（单条管理正文上限，超长拒绝而非截断） |
| `layoutVersion` | 5（扁平二进制分区） |
| 静态图 警告 / 硬上限 | 640 / 1280 px；512 KiB / 2 MiB |
| 动图 体积 警告 / 硬上限 | 3 MiB / 12 MiB |

### 资源（`engine/resource`）

| 常量 | 值 |
|---|---|
| 句柄文法 | `@([DIVAGTU])\.(\d{3,})(?:\|(?:§(\d+)\|L(\d+)-(\d+)))?` |
| 序号最小宽度 | 3（不足补零，永不复用） |
| 单次取回上限 | 256 KiB |
| 网页 / 搜索结果 TTL | 7 天 |
| B 站视频切片描述 TTL | 30 天 |
| GC 周期 | 12 小时 |
| GC 积分区间 | -20..20（每轮未用 -1 / 使用 +1） |
| 存储根 | documents / multimedia / unknown |

### 引擎与调度

| 常量 | 值 |
|---|---|
| `kvcache.DefaultPolicy().RAMMiB` | 4096 |
| `kvcache.DefaultPolicy().SSDMiB` | 8192 |
| Tick | 200 ms（5 Hz） |
| 对话 / 分镜 / 生活优先级 | 300 / 200 / 100 |
| `HT_ABI_VERSION` | 1 |

---

## A.9 调参建议（小显存）

| 症状 | 调整 |
|---|---|
| 启动即 OOM | 降 `ngl`、缩 `ctx`、KV 改 `q8_0`，或把 `default_reasoning` 换成 `gemma-4-12b` |
| 解码慢、显存频繁换页 | 确认只有一个生成模型驻留；降 `vram.max_gib`；缩短上下文 |
| 首 token 慢 | 调大 kvstore 策略的 `ram_mib`；减少同时活跃的智能体 |
| 画图后聊天卡 | 正常换入换出；减少图文交替，或换更小的图像模型 |
| 音乐 OOM | `keep_loaded: false`；缩 `duration`；降 `steps` |
| 语音断续 | 减小单句长度；确认 TTS 槽位没被生成槽抢占 |
| 记忆检索不准 | 检查向量是否重建、分区与发言人是否正确；适当提高 topK（不超过 32） |
| 35B 装不下 | 用 `n_cpu_moe` 把前若干层专家留在 CPU，稠密权重仍上卡；或换 12B |

---

## A.10 版本与兼容

- `HT_ABI_VERSION` 当前为 1；Go 侧与原生库必须匹配，不匹配时 `ht_init` 直接失败。
- 模型清单是声明式的：换模型只改 `models.yaml`，不改代码。
- 配置写回由琉璃的 `config_manage` 执行，写前留 `.bak`；`version.json` 只读。
- 布局版本（记忆 v5、句柄库当前结构）变化时只做一次性迁移，不保留兼容分支与双读双写。
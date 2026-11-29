# 附录 A Selenode 模型参数参考

> [🏠 阅读入口](README.md) ｜ [◀ 上一篇：运行配置与安全](10-运行配置与安全.md) ｜ [下一附录 ▶](附录B-图像生成参数调优.md)

本附录只列**本系统实际读入并生效**的月枢（Selenode）模型配置字段，全部来自 `local_data/config/models.yaml`，结构与默认值以 `engine/selenode/config/config.go` 为准。

月枢是进程内的统一推理后端，所有模型共用 `models.yaml` 这一份清单，不再为不同上游分别维护参数文档。`llama.cpp` 与 `stable-diffusion.cpp` 只是 1 号、2 号原生库内部的上游实现，它们的命令行参数不进入本系统的对外配置面；对外可调的只有月枢自己的字段。

---

## 一、清单结构

```yaml
default_tts: tts_qwen_clone
models:
- id: primary_reasoning
  kind: vlm
  slot: gpu_generate
  backend: cuda
  model: ./local_data/models/primary_reasoning/....gguf
  ...
```

顶层只有两项：

| 字段 | 含义 |
|------|------|
| `default_tts` | 默认语音合成模型 id；留空时取第一条 `kind: tts` |
| `models` | 模型条目数组；`id` 必填且唯一 |

清单缺失时启动会写入随二进制内嵌的标准清单；清单存在但损坏或校验不通过时直接报错，不会静默替换。

---

## 二、类型与槽位

`kind` 决定这条模型被哪套原生能力装载，`slot` 决定同一时间允许多少个同类模型驻留。

| `kind` | 含义 | 默认 `slot` | 原生库 |
|--------|------|-------------|--------|
| `llm` | 轻量文本推理 | `gpu_generate` | `selenode_runtime_1.dll` |
| `vlm` | 主推理与视觉理解 | `gpu_generate` | `selenode_runtime_1.dll` |
| `embedding` | 文本向量化 | `cpu_embed` | `selenode_runtime_1.dll` |
| `asr` | 语音转写 | `cpu_asr` | `selenode_runtime_1.dll` |
| `image` | 图像生成 | `gpu_generate` | `selenode_runtime_2.dll` |
| `tts` | 语音合成 | `tts` | 3 / 4 / 9 号按 `engine` 选择 |
| `music` | 整曲生成 | `gpu_generate` | `selenode_runtime_5.dll` |
| `align` | 歌词强制对齐 | `cpu_align` | `selenode_runtime_6.dll` |
| `separate` | 人声分离 | `cpu_separate` | `selenode_runtime_6.dll` |

| `slot` | 并发约束 |
|--------|----------|
| `gpu_generate` | 同一时刻只驻留一个生成模型（LLM / VLM / 图像 / 音乐互斥） |
| `cpu_embed` | 嵌入模型常驻 CPU，不参与显存轮换 |
| `cpu_asr` | ASR 空闲即回收，纯 CPU 不占显存 |
| `tts` | 语音合成独立槽位，可与生成槽位并存 |
| `cpu_align` | 对齐器独占，避免对齐时把 ASR 挤掉 |
| `cpu_separate` | 人声分离独占 |

`backend` 取 `auto` / `cuda` / `vulkan` / `cpu`；CPU 槽位（`cpu_embed` / `cpu_asr` / `cpu_align` / `cpu_separate`）会强制 `ngl=0`，`backend: auto` 时自动改为 `cpu`。

原生层按序号产出 DLL：

| 序号 | 承载 | 体系 |
|------|------|------|
| 1 | 对话 / 轻推理 / 嵌入 / ASR | GGML |
| 2 | 图像生成 | GGML |
| 3 | Qwen3-TTS（克隆 / 音色设计） | GGML |
| 4 | OmniVoice TTS | GGML |
| 5 | MiniMax Music 3 | GGML |
| 6 | 歌词强制对齐 + 人声分离 | GGML + ONNX Runtime |
| 9 | GPT-SoVITS | ONNX Runtime |

---

## 三、通用字段

适用于所有 `kind`：

| 字段 | 含义 | 默认 |
|------|------|------|
| `id` | 模型标识；寄存器与端点按此引用 | 必填 |
| `kind` | 见上表 | 必填 |
| `slot` | 装载槽位 | 按 `kind` 推导 |
| `backend` | `auto` / `cuda` / `vulkan` / `cpu` | `auto` |
| `model` | 主权重路径（TTS 见第四节） | 非 TTS 必填 |
| `mmproj` | 多模态投影（VLM / ASR / 图像编码器使用） | 空 |
| `ctx` | 上下文长度 | 4096 |
| `ngl` | 卸载到 GPU 的层数；CPU 槽强制 0 | 非图像 / 非 TTS 为 99 |
| `flash_attn` | Flash Attention | false |
| `mmap` | 是否 mmap 权重；留空沿用原生默认（开启），显式 `false` 才关闭 | 空 |
| `threads` | 线程数 | 0（由原生决定；TTS / 对齐 / 分离有各自默认） |
| `idle_unload_seconds` | 空闲卸载秒数 | GPU 槽 900；TTS 300；对齐 / 分离 900；ASR 120 |

### 文本类（`llm` / `vlm` / `embedding` / `asr`）

| 字段 | 含义 | 默认 |
|------|------|------|
| `draft` | 推测解码草稿模型 | 空 |
| `spec_draft_max` | 每步最多草拟 token 数；0 沿用原生默认 2 | 0 |
| `kv_cache.k` / `kv_cache.v` | KV 量化类型 | `f16` |
| `kv_prefix_cache_mb` | 按智能体保存的完整上下文快照上限（MiB）；`0` 关闭 | 1024 |
| `kv_cache_hot_agents` | 跨调用保留 KV 快照的子智能体白名单（yaml 静态兜底） | 空 |
| `kv_cache_hot_agents_top_k` | 自动维护热点白名单时保留的名额上限 | 5 |
| `batch.n_batch` / `batch.n_ubatch` | 批处理规模 | 2048 / 512 |
| `sampling.temperature` / `top_p` / `top_k` / `min_p` / `repeat_penalty` / `presence_penalty` / `frequency_penalty` / `seed` | 采样参数 | 0.7 / 0.95 / 64 / 0 / 1.0 / 0 / 0 / 0 |
| `embedding` | 是否按嵌入模型加载 | false |
| `pooling` | 池化方式 | `mean` |
| `normalize` | 是否 L2 归一化 | 空视为 `true` |

---

## 四、图像、音乐与语音字段

### 图像（`kind: image`）

```yaml
- id: image_generation
  kind: image
  slot: gpu_generate
  backend: cuda
  model: ./local_data/models/image_generation/qwen-image-2.1-Q4_K_M.gguf
  llm: ./local_data/models/image_generation/Qwen3-VL-8B-Instruct-Q4_K_M.gguf
  mmproj: ./local_data/models/image_generation/mmproj-Qwen3VL-8B-Instruct-F16.gguf
  vae: ./local_data/models/image_generation/qwen_image_2.1_vae_bf16.safetensors
  upscale: ./local_data/models/image_generation/4x-AnimeSharp.pth
  steps: 40
  cfg_scale: 1.0
  sampler: euler
  vram:
    max_gib: 10
    offload_to_cpu: true
    vae_decode: true
```

| 字段 | 含义 | 默认 |
|------|------|------|
| `model` | 扩散主权重 | 必填 |
| `llm` | 提示词编码器（文本侧权重） | 空 |
| `mmproj` | 多模态投影（编码器需要时） | 空 |
| `vae` | VAE 权重 | 空 |
| `clip_l` / `t5xxl` | 兼容其它扩散结构的文本编码器 | 空 |
| `upscale` | 超分模型（如 4x-AnimeSharp） | 空 |
| `steps` | 采样步数 | 0（由请求侧决定，见 [附录 B](附录B-图像生成参数调优.md)） |
| `cfg_scale` | 引导强度 | 0 |
| `sampler` | 采样器名 | 空 |
| `vram.max_gib` | 显存预算（GiB） | 0 |
| `vram.offload_to_cpu` | 权重卸载到内存 | false |
| `vram.vae_decode` | 使用 VAE 解码路径 | false |

图像模型的 `ngl` 默认不自动填 99；`ctx` 按通用默认 4096 处理，但图像生成不依赖对话上下文。

### 音乐（`kind: music` + `engine: minimax_music3`）

| 字段 | 含义 | 默认 |
|------|------|------|
| `model_dir` | 五件权重的共同目录 | 必填 |
| `model` | 8B 主干（language model） | 必填 |
| `depth` / `cond` / `dit` / `vocoder` | RVQ 深度解码 / 条件编码 / flow DiT / 声码器 | 必填 |
| `steps` | 采样步数 | 30（范围 1–200） |
| `duration` | 目标时长（秒） | 60（清单未填时；出厂清单为 300，范围 1–360） |
| `lm_cfg` / `lm_top_k` | 语言模型 CFG 与 top-k | 1.5 / 50 |
| `dit_cfg` | DiT CFG | 1.7 |
| `peak_clip` | 峰值裁剪 | 10 |
| `max_batch` | 最大批 | 1 |
| `use_fa` | 使用 Flash Attention | false |
| `keep_loaded` | `false` 严格轮换 AR 组与合成组；`true` 两组常驻，需 16GB 以上显存 | false |

### 语音（`kind: tts`）

| 字段 | 含义 |
|------|------|
| `engine` | `qwen`（3 号）/ `omnivoice`（4 号）/ `gpt_sovits`（9 号） |
| `model_dir` | 模型目录，必填 |
| `model` | 权重路径；GPT-SoVITS 为 `config.json` |
| `codec` | OmniVoice 必需的解码器 |
| `resources` | GPT-SoVITS 的 `res/` 资源目录 |
| `voice_design` | 是否启用音色设计（Qwen 1.7B） |
| `use_fa` / `clamp_fp16` | Flash Attention / FP16 截断 |
| `language` / `instruct` | 语言与默认风格指令 |
| `threads` | 线程数，TTS 默认 8 |

### 对齐与分离（`kind: align` / `kind: separate`）

| 字段 | 含义 | 默认 |
|------|------|------|
| `model` | 对齐权重；分离时为人声模型 | 必填 |
| `accompaniment` | 分离的伴奏模型 | `separate` 必填 |
| `threads` | 线程数 | 4 |

---

## 五、装载、切换与校验

- **单生成槽位**：图像、音乐、LLM、VLM 共用 `gpu_generate`，同一时间只允许一个在位；装载新模型前等待旧模型显存归还。
- **KV 快照寄存**：切到图像 / 音乐等模型时，主对话模型的完整上下文 KV 快照寄存到进程级注册表；切回主模型时恢复，不触发整段 prefill。
- **空闲卸载**：各模型按 `idle_unload_seconds` 回收；嵌入常驻 CPU，ASR 空闲 120 秒回收，对齐 / 分离空闲 900 秒回收。
- **显式控制**：可用 `/agent/models/load` 与 `/agent/models/unload` 指定模型 id。
- **校验**：`id` 重复、`kind` / `slot` / `backend` 非法、缺权重、`kv_prefix_cache_mb` 为负、音乐五件权重不全、`steps` / `duration` / `max_batch` 越界都会在启动时报错，不会带着半套参数运行。

修改 `models.yaml` 后需重启主程序。缺某个模型只影响对应能力，不阻断启动。

---

## 六、当前清单

| id | kind | slot | 作用 |
|----|------|------|------|
| `primary_reasoning` | vlm | gpu_generate | 主对话、复杂推理与视觉理解（Q4_K_XL，20K 上下文，MTP 草稿） |
| `light_reasoning` | llm | gpu_generate | 轻量判断、分类、快速应答（0.6B） |
| `text_embedding` | embedding | cpu_embed | 记忆与检索向量化（0.6B） |
| `audio_transcriber` | asr | cpu_asr | 语音转写（0.6B） |
| `image_generation` | image | gpu_generate | Qwen Image 2.1 + Qwen3-VL 文本编码器 + VAE + 4x-AnimeSharp 超分 |
| `tts_qwen_clone` | tts | tts | Qwen3-TTS 0.6B 音色克隆 |
| `tts_qwen_design` | tts | tts | Qwen3-TTS 1.7B 音色设计 |
| `tts_omnivoice` | tts | tts | OmniVoice |
| `minimax_music3` | music | gpu_generate | MiniMax Music 3 五件套（语言模型 / 深度解码 / 条件编码 / DiT / 声码器） |
| `lyrics_aligner` | align | cpu_align | Qwen3 强制对齐 0.6B |
| `vocal_separator` | separate | cpu_separate | Spleeter 2stems 人声分离 |
| `tts_gpt_sovits` | tts | tts | GPT-SoVITS |

---

## 七、调参速查

| 你想解决 | 调什么 | 方向 |
|----------|--------|------|
| 显存不足 | `ngl`、`kv_cache.k/v`、`ctx`、`kv_prefix_cache_mb`、`vram.max_gib` | 降层数、KV 改 `q8_0`、缩上下文或快照上限、设显存预算 |
| 加载慢 | `mmap` | 保持默认开启；机械盘可考虑关闭以顺序读 |
| 上下文不够 | `ctx` | 按显存上调；同时评估 `kv_cache` 量化 |
| 速度慢 | `batch.n_batch` / `n_ubatch`、`flash_attn`、`draft` | 提高批大小、开启 FA、配草稿模型 |
| 回答太随机 / 太死板 | `sampling.temperature` / `top_p` / `top_k` | 降温提稳，升温发散 |
| 智能体互调反复 prefill | `kv_prefix_cache_mb`、`kv_cache_hot_agents` | 调大快照上限，保证同一智能体标识稳定 |
| 出图慢 / 爆显存 / 细节不足 | `steps`、`vram.*`、`upscale` | 见 [附录 B 图像生成参数调优](附录B-图像生成参数调优.md) |
| 音乐显存不够 | `keep_loaded`、`steps`、`duration` | 保持严格轮换、降步数或缩短时长 |

---

## 继续阅读

[附录 B 图像生成参数调优](附录B-图像生成参数调优.md) → 在清晰度、速度与显存之间做取舍。

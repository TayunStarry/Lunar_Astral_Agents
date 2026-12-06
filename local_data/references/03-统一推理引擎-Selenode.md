# 03 · 统一推理引擎 Selenode

![全模态矩阵](assets/modality-matrix.svg)
![引擎槽位与显存](assets/engine-slots.svg)

> **Selenode Unified Inference Runtime（月枢统一推理架构）**
> 一个进程内后端，承载 LLM / VLM / 嵌入 / ASR / 图像 / 音乐 / TTS / 歌词对齐 / 人声分离。

---

## 一、为什么是一个引擎而不是一堆服务

家用机只有一块显卡。如果把文本、图像、语音做成三个独立服务，它们会各自持有 CUDA 上下文、各自缓存权重、各自抢显存，最后谁都跑不快。

Selenode 的做法是**把所有模态收进一个原生库**：

- 一个 CUDA 上下文；
- 一套显存预算；
- 一组槽位（slot）决定"谁现在能用 GPU"；
- 一份模型清单（`models.yaml`）决定"每个能力用哪个权重、什么参数"；
- 一个 C ABI 暴露给 Go。

结果：Go 侧只看见"模型 ID + 请求 JSON + 回调"，不需要知道下面是 llama.cpp 风格的主干、扩散管线、还是音乐自回归 + DiT。

---

## 二、二进制构成

| 文件 | 角色 |
|---|---|
| `selenode_runtime.dll` | 主库。LLM / VLM / 嵌入 / ASR / 图像 / 音乐 / 三套 TTS / 歌词对齐 / 媒体转码 |
| `selenode_kernel.dll` + `_cuda` / `_cpu` / `_base` | 内核：张量、图、后端、量化、GGUF 读取 |
| `selenode_runtime_ort.dll` | 可选侧车。只承载 ONNX Runtime 体系的人声分离（Spleeter 2stems） |
| `onnxruntime.dll`、CUDA 运行库、`ffmpeg` | 运行依赖，随 `local_data/engine/` 分发 |

主库是唯一入口，除人声分离外的一切都走它。这样"卸载模型"只需要对一个库发指令，显存回收路径只有一条。

---

## 三、C++ 分层

源码在 `subsystem/selenode_runtime/cpp/`，对外头文件统一收在 `cpp/include/selenode/`。

| 层 | 目录 | 职责 |
|---|---|---|
| 内核 | `kernel/` | 张量、计算图、后端（CPU / CUDA）、量化、GGUF 读写；项目自有实现 |
| 基础 | `foundation/` | 内核之上的上下文、图、后端封装 |
| 算子 | `operator/` | 常用算子封装 |
| 通道 | `channel/` | ABI 与模型之间的文本通道（聊天模板、媒体嵌入） |
| 图像 | `image/` | 扩散、VAE、文本编码器、超分 |
| 模型 | `model/` | qwen3 / qwen35 / gemma4 / qwen3vl 与分词、模板、KV 快照、采样 |
| ABI | `abi/` | 核心库 C ABI 实现 |
| 媒体 | `media/` | 图像 / 视频 / 音频解码与叠印 |

分层约束：上层可以调下层，下层不知道上层。`model` 不知道 HTTP，`abi` 不知道 Go，`image` 不知道人格。

---

## 四、C ABI

头文件：`cpp/include/selenode_runtime.h`。约定：

- 所有跨边界文本为 UTF-8，JSON 以 0 结尾字符串传入；
- 输出 JSON 由 `ht_free_string` 释放；
- 句柄由原生侧持有模型与上下文，Go 侧只保存不透明指针；
- 同一句柄上的回调串行触发，函数返回后不再触发；
- 返回码 `HT_OK` / `HT_ERR_ARG` / `HT_ERR_BUSY` / `HT_ERR_CANCELED` / `HT_ERR_BACKEND` 等，详细错误用 `ht_last_error`。

| 能力 | 函数 |
|---|---|
| 生命周期 | `ht_abi_version`、`ht_init`、`ht_shutdown`、`ht_set_log_callback` |
| 后端探测 | `ht_backend_info` |
| 模型 | `ht_load_model`、`ht_unload_model`、`ht_cancel`、`ht_status` |
| 热点名单 | `ht_set_kv_hot_agents` |
| 文本推理 | `ht_chat`（流式回调）、`ht_tokenize`、`ht_token_completion` |
| 向量 | `ht_embedding` |
| 语音 | `ht_transcribe`、`ht_speech_synthesize`、`ht_speech_languages`、`ht_speech_version` |
| 图像 | `ht_image_generate`、`ht_image_upscale` |
| 音乐 | 音乐生成族（MiniMax Music 3） |
| 对齐 / 分离 | 强制对齐、人声分离 |
| 媒体 | `ht_media_probe`、`ht_media_audio_wav`、`ht_media_audio_window` |

流式回调的 `kind` 区分：token、思考、进度、音频、日志、完成。返回非 0 即请求取消——这是"用户打断"能立刻停下生成的原因。

---

## 五、模型清单

`local_data/config/models.yaml` 是唯一模型清单。每条至少声明 `id`、`kind`、`slot`、权重路径。

### 能力类型（kind）

| kind | 用途 | 槽位 | 典型模型 |
|---|---|---|---|
| `vlm` | 文本 + 图像理解与生成文本 | `gpu_generate` | Gemma 4 12B、Qwen4 35B-A3B、Ternary-Bonsai 27B |
| `llm` | 纯文本推理 | `gpu_generate` | Qwen3-0.6B |
| `embedding` | 文本向量 | `cpu_embed` | Qwen3-Embedding-0.6B |
| `asr` | 语音转写 | `cpu_asr` | Qwen3-ASR-0.6B |
| `image` | 扩散出图与超分 | `gpu_generate` | Qwen-Image 2.1 + Qwen3-VL 文本编码 + VAE + 4x-AnimeSharp |
| `music` | 整曲生成 | `gpu_generate` | MiniMax Music 3（主干 + depth + cond + DiT + vocoder） |
| `tts` | 语音合成 | `tts` | Qwen3-TTS（克隆 / 音色设计）、OmniVoice |
| `align` | 歌词强制对齐 | `cpu_align` | Qwen3-ForcedAligner-0.6B |
| `separate` | 人声分离 | `cpu_separate` | Spleeter 2stems（ONNX） |

完整字段与默认值见 [附录 A](附录A-模型与参数参考.md)。

### 参数继承

条目支持 `overrides: <另一个 id>`：解析期把来源条目的参数并进当前条目，只保留来源 id 供日志排查。适合"同一份权重、不同上下文/采样"的试跑。

---

## 六、槽位与调度

### 六个槽位

| 槽位 | 互斥范围 | 说明 |
|---|---|---|
| `gpu_generate` | LLM / VLM / 图像 / 音乐只允许一个 | 生成槽是显存大头 |
| `tts` | 三种 TTS 引擎只允许一个 | 可被生成槽抢占 |
| `cpu_embed` | 嵌入模型常驻 | 不抢显存，服务记忆 |
| `cpu_asr` | ASR 单载 | 空闲按 `idle_unload_seconds` 回收 |
| `cpu_align` | 对齐单载 | 与 ASR 分开，避免对齐时把转写模型挤掉 |
| `cpu_separate` | 分离单载 | 走 ORT 侧车 |

### 装载与切换

`Scheduler.Acquire(modelID)` 是唯一入口，返回 `(handle, release, error)`：

1. 取模型所属槽位的锁（同槽位天然串行）；
2. 若槽内不是目标模型：先卸载在位模型；
3. 若目标是 GPU 生成槽：顺手卸载 TTS 槽（它不随生成槽切换自动释放），再等显存真正归还；
4. 组装 `ParamsJSON`，调 `ht_load_model`；
5. 记录装载时间与最近使用时间，释放锁。

`release` 只更新最近使用时间并解锁，不卸载——卸载由空闲协程按 `idle_unload_seconds` 决定。

### 显存等待

卸载是同步的，但驱动回收与 DLL 收尾可能滞后。`waitVRAMRelease` 每 100ms 采样一次空闲显存：

- 连续两次采样增长不超过 32 MiB → 认为释放完成；
- 最多等 3 秒；
- 查询不可用（CPU 后端）→ 不等待。

为什么要等：显存没还回来就装载，放不下的层会被 WDDM 搬到共享内存，解码速度从 0.15s/token 掉到几秒——比多等这一会儿贵得多。

### 空闲卸载

每个模型自带 `idle_unload_seconds`：

- 主推理 900s：聊天有停顿是常态，不宜频繁重载；
- 轻推理 60s：只在文献扫描等短任务里用；
- ASR 120s、TTS 300s、对齐 / 分离 900s。

状态查询走 `Peek`，不会把闲置模型重新拉回显存——否则状态轮询会让空闲卸载形同虚设。

### 热点名单

`ht_set_kv_hot_agents` 接收一个 JSON 数组，声明哪些子智能体的 KV 快照允许跨调用保留。名单与每个句柄参数里的 `kv_cache_hot_agents` 取并集，运行时推送立即生效。详见 [04-KV缓存快照.md](04-KV缓存快照.md)。

---

## 七、各模态的推理管线

### 1. 文本与视觉（LLM / VLM）

```
messages + tools + 采样参数
  → 聊天模板（channel）
  → 图像编码（mmproj）与媒体嵌入
  → prefill（命中快照则只算新增部分）
  → 逐 token 采样（温度 / top_p / top_k / min_p / 重复惩罚）
  → 流式回调 token / 思考
  → 解析 tool_calls
```

支持 MTP 投机解码：`spec_draft_max` 控制每步草拟 token 数（默认 2）。草拟越长单步开销越大，需要和接受率一起权衡。

### 2. 嵌入

`ht_embedding` 输出定长向量；`pooling` 支持 mean，`normalize` 默认 L2 归一化。记忆库用它做召回，索引重建时批量请求（每批 32 条）。

### 3. 语音转写

音频先由 `ht_media_audio_wav` 统一转成 16kHz 单声道 WAV，再进 ASR。转写结果只返回文本；原始音频仍以句柄保存，之后可复听或重新转写。

### 4. 图像

```
提示词（+ 负向提示词）
  → Qwen3-VL 文本编码
  → DiT 去噪（steps / cfg_scale / sampler）
  → VAE 解码
  → 可选 4x-AnimeSharp 超分
  → 落盘 + 登记句柄
```

`vram` 控制显存策略：`max_gib` 上限、`offload_to_cpu` 允许下沉、`vae_decode` 是否把 VAE 解码也放 GPU。小卡上"少放几层 + 解码下沉"通常比"全部上卡然后换页"快。

### 5. 语音合成

两种引擎、三种形态：

| 形态 | 引擎 | 关键参数 |
|---|---|---|
| 声音克隆 | Qwen TTS | 参考音频（路径 / 内联 base64）、参考文本（Qwen 忽略） |
| 音色设计 | Qwen VoiceDesign | `instruct` 音色关键词；缺省时按 `mood` 映射 |
| 通用克隆 | OmniVoice | 参考音频 PCM、`ref_text`、`instruct`、`seed`、后处理开关 |

统一请求形态收敛到 `/broadcaster/synthesize`。相同文本 + 相同音色参数命中合成缓存；并发同文只合成一次（单飞）。

### 6. 音乐

MiniMax Music 3 是"语言模型 + 深度解码 + 条件编码 + DiT + 声码器"的组合：

```
caption（英文描述）+ lyrics（带结构标签）
  → 语言模型生成语义 token
  → depth decoder 细化
  → condition encoder + DiT 生成声学特征
  → vocoder 出 44.1kHz WAV
```

`song` 与 `instrumental` 的差别在歌词是否为空；MV 则在此之上加分镜绘制与页面拼装。人声分离与强制对齐用于"已知歌词、要逐行时间轴"的场景：先分离人声，再对齐，得到真实起唱点，而不是按字数估算。

### 7. 媒体

`ht_media_probe` 只读文件头与容器信息，返回 kind / mime / 宽高 / 时长 / 帧数 / 内容哈希；`ht_media_audio_window` 可从视频容器里只取 `[start_ms, end_ms)` 的音频。视频理解不必先落一份完整音频。

---

## 八、性能旋钮

| 旋钮 | 作用 | 小显存建议 |
|---|---|---|
| `ngl` | 上卡层数 | 先保证不超售，再逐步加 |
| `ctx` | 上下文长度 | 16K~20K；更大上下文会挤压 KV 预算 |
| `kv_cache.k/v` | KV 量化 | `q8_0` 省显存，质量损失可接受；`f16` 更准 |
| `flash_attn` | FlashAttention | 支持就开 |
| `batch.n_batch/n_ubatch` | 批处理 | 影响 prefill 速度与峰值显存 |
| `threads` | CPU 线程 | 与物理核数匹配，不要超过 |
| `no_page_cache` | 权重无缓冲读 | 常驻内存只剩权重本身，适合小内存机器 |
| `keep_loaded` | 音乐两组常驻 | 16GB 以上再开，否则严格轮换 |
| `idle_unload_seconds` | 空闲卸载 | 越短越省显存，越频繁重载 |
| `kv_prefix_cache_mb` | 快照预算 | 主推理 4096，其余 512~1024 |

---

## 九、生命周期

```
ht_init(cfg)
  ├─ 探测后端（CUDA → CPU），进程内固定
  ├─ 建立内核与媒体子系统
  └─ 读模型清单（Go 侧传入）

首次请求 → Acquire → ht_load_model → 推理 → release
空闲超时 → ht_unload_model → KV 快照寄存到进程级注册表
再次请求 → 同模型重载 → 从注册表取回快照
ht_shutdown → 清空快照表与热点名单 → 下次冷启动
```

`ht_shutdown` 必须清空进程级快照，否则下一次 `Init` 会带着上一轮的 KV 进新实例，状态不干净。

---

## 十、对外 API

`selenode_runtime/httpapi` 把引擎能力暴露成 HTTP，`server` 只登记路由：

| 端点 | 能力 |
|---|---|
| `POST /agent/chat/completions` | 多模态推理（非流式，直驱） |
| `POST /agent/embeddings` | 文本嵌入 |
| `POST /agent/images/generations` | 图像生成（OpenAI images 兼容 + 扩展参数） |
| `POST /agent/music/generations` | 整曲生成 |
| `POST /agent/audio/transcriptions` | 语音转写 |
| `POST /agent/audio/alignments` | 歌词强制对齐 |
| `POST /agent/audio/separations` | 人声分离 |
| `GET /agent/models` | 模型清单与槽位状态 |
| `POST /agent/models/load|unload` | 显式装卸 |
| `GET /agent/status` | 引擎运行状态 |
| `POST /broadcaster/synthesize` | 语音合成统一入口 |
| `GET /broadcaster/capabilities|status` | 能力矩阵与槽位观测 |

`/agent/chat/completions` 的模型名固定 `primary_reasoning`，嵌入固定 `text_embedding`。外部调用方不需要理解槽位，引擎自己排队与换入换出。

---

## 十一、边界

- **单 GPU**：后端在 `ht_init` 时探测一次，CUDA → CPU，进程内固定；不支持运行中换后端或多卡拆分。
- **生成槽互斥**：聊天时画图会换出主模型，这是设计而非缺陷；换回时靠 KV 快照减少损失。
- **TTS 单载**：不能同时用两个音色引擎合成；切换有固定序列。
- **人声分离依赖侧车**：`selenode_runtime_ort.dll` 缺失时，分离能力关闭，对齐直接放弃人声区间定位，退回整段对齐。
- **模型文件缺失不阻断启动**：按需装载，缺哪个哪个报错；首次启动会拉起下载引导。

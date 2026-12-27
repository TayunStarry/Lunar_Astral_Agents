# 03 · 统一推理引擎 Selenode

![全模态矩阵](../assets/modality-matrix.svg)
![引擎槽位与显存](../assets/engine-slots.svg)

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
| `selenode_runtime.dll` | 主库。LLM / VLM / 嵌入 / ASR / 图像 / 音乐 / 三套 TTS / 歌词对齐 / 人声分离 / 媒体转码 |
| `selenode_kernel.dll` + `_cuda` / `_cpu` / `_base` | 内核：张量、图、后端、量化、GGUF 读取 |
| CUDA 运行库 | 运行依赖，随 `local_data/engine/` 分发 |
| `ffmpeg/`（`ffmpeg.exe`、`ffprobe.exe`） | 媒体后端工具，随 `local_data/engine/ffmpeg/` 分发；媒体层通过独立子进程调用，不链接进主库 |
| `7zip/`（`7z.exe`、`7z.dll`） | 归档工具模块，部署在 `local_data/engine/7zip/`；版本管理器通过静默子进程调用，用于分卷校验、解压与打包；由 ModelScope 模型仓库分发 |

主库是唯一入口，所有能力都走它，没有第二个运行时侧车。这样"卸载模型"只需要对一个库发指令，显存回收路径只有一条。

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
| KV 快照观测 | `ht_kv_stats`、`ht_kv_inventory`、`ht_kv_policy_get/set`（`ht_set_kv_hot_agents` 为底层兼容能力，宿主不再调用） |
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

`local_data/config/models.yaml` 是唯一模型清单，分两段：

- `models`：物理模型，每条至少声明 `id`（模型自己的名字，如 `gemma-4-12b`）、`kind`、权重路径与装载参数。槽位由 `kind` 推导，执行后端由槽位推导：CPU 槽固定 CPU，其余由引擎按 `ht_init` 的探测结果决定（有 CUDA 用 CUDA，否则回落 CPU）。
- `mapping`：用途 → 模型，决定"什么场景用哪个模型"。用途是系统的能力位（`default_reasoning`、`default_tool`、`default_render`、`default_voice`、`default_perform`、`default_aligner`）。

换模型只改 `mapping` 的一行，不需要动其它条目，也没有条目级参数覆写。用途级运行策略（如 `idle_unload_seconds`）可写在 `mapping` 条目里，写成标量则只指定模型、策略沿用模型自身配置：

```yaml
mapping:
  default_tool: priori-routing-tool
  default_reasoning:
    model: qwen-4
    idle_unload_seconds: 900
```

语音只占 `default_voice` 一个用途键（默认克隆引擎）：

```yaml
  default_voice: qwen-tts-3
```

音色设计（`voice_design: true`）与备用引擎（`engine: omnivoice`）按模型形态在 `tts` 条目中匹配，写错形态在加载期报错；`/broadcaster/synthesize` 未指定引擎时取 `default_voice`，传入 `QwenDesign` / `OmniVoice` 时分别匹配对应形态模型。


### 能力类型（kind）

| kind | 用途 | 槽位 | 典型模型 |
|---|---|---|---|
| `vlm` | 文本 + 图像理解与生成文本 | `gpu_generate` | Gemma 4 12B、Qwen4 35B-A3B、Ternary-Bonsai 27B |
| `llm` | 纯文本推理 | `gpu_generate` | Qwen3-0.6B |
| `tool` | 先验路由工具：嵌入 / ASR / 人声分离 / 路由 | `cpu_tool` | Priori-Routing-1-0.8b-tool |
| `image` | 扩散出图与超分 | `gpu_generate` | Qwen-Image 2.1 + Qwen3-VL 文本编码 + VAE + 4x-AnimeSharp |
| `music` | 整曲生成 | `gpu_generate` | MiniMax Music 3（主干 + depth + cond + DiT + vocoder） |
| `tts` | 语音合成 | `tts` | Qwen3-TTS（克隆 / 音色设计）、OmniVoice |
| `align` | 歌词强制对齐 | `cpu_align` | Qwen3-ForcedAligner-0.6B |

完整字段与默认值见 [附录 A](附录A-模型与参数参考.md)。

### 校验规则

- 物理模型 `id` 只用小写字母、数字、点与连字符（与 `mapping` 的写法一致），重复或不合规在加载期报错。
- `mapping` 指向的模型必须存在，用途与模型类型必须匹配（如 `default_render` 只能绑 `kind: image`）。
- 语音用途必须绑 `kind: tts` 且形态匹配：`default_voice` 不能是音色设计模型；音色设计与备用引擎按 `voice_design: true` 与 `engine: omnivoice` 形态匹配。
- 已被用途引用的物理模型不会再以物理 id 单独出现在可装载名单里，同一份权重不会装两遍；没有被任何用途引用的模型作为备用档保留，可按物理 id 直接装载。

### 配置文件与默认模板

`local_data/config` 下的全部配置文件走同一套生成机制，实现只有一份（在 `subsystem/assets_embed`）：

1. **模板随二进制发布**：模板是 `assets/config/*.yaml`，与前端、图标、提示词一起内嵌；模板名与配置名一致（`assets/config/models.yaml` ↔ `local_data/config/models.yaml`）。
2. **缺失写出**：文件不存在时写入模板，并注入文件头与逐行说明。
3. **已存在补键**：只补缺失的键，已有值（包括显式 `null`）原样保留；损坏的文件直接报错，绝不静默替换。
4. **注释注入**：写入前按「配置名 + 点分键路径」补齐注释，前端保存、智能体改写、启动补齐都走同一条路径，反复写盘内容稳定。

为什么放在资源模块：运行时不能反向依赖 harness，而模型清单与其它配置必须共用同一机制，共同下层只能是资源模块。harness 的 `engine/config` 只保留"哪些配置对前端可写"的清单与 JSON 边界，补齐与注释全部委托过去。


---

## 六、槽位与调度

### 四个槽位

| 槽位 | 互斥范围 | 说明 |
|---|---|---|
| `gpu_generate` | LLM / VLM / 图像 / 音乐只允许一个 | 生成槽是显存大头 |
| `tts` | 三种 TTS 引擎只允许一个 | 可被生成槽抢占 |
| `cpu_tool` | 先验路由工具常驻 | 不抢显存，集中承接嵌入、ASR、人声分离与路由 |
| `cpu_align` | 对齐单载 | 空闲按 `idle_unload_seconds` 回收 |

### 装载与切换

`Scheduler.Acquire(modelID)` 是推理侧唯一入口，返回 `(handle, release, error)`：

1. 取模型所属槽位的**执行令牌**（`slot.gate`，容量 1）：同槽位天然串行，不同槽位之间没有共享锁；
2. 若槽内不是目标模型：先卸载在位模型；
3. 若目标是 GPU 生成槽：顺手卸载 TTS 槽（它不随生成槽切换自动释放），再等显存真正归还；
4. 组装 `ParamsJSON`，调 `ht_load_model`；
5. 把「谁在位、句柄、装载/最近使用时间」写进状态快照。

`release` 只更新最近使用时间并归还执行令牌，不卸载——卸载由空闲协程按 `idle_unload_seconds` 决定。

### 观测与控制面（并发契约）

槽位内部有两类互不相干的同步原语，职责必须严格分开：

| 原语 | 保护对象 | 持有时长 |
|---|---|---|
| `gate`（执行令牌） | 一次推理的全程独占、装载 / 卸载 / 换出 | 可能几分钟（=整次生成） |
| `stateMu`（快照锁） | 谁在位、句柄、时间戳 | 几条赋值 |

观测（`Status` / `Peek` / `Snapshot`）**只碰 `stateMu`，绝不等 `gate`**。它们被控制台每帧渲染与 HTTP 状态端点调用；一旦等推理结束，整个控制台与接口面都会在一次生成期间失去响应——这正是「推理中动一下 TUI 就卡死」的根因。

控制指令分两种语义：

- `Acquire` / `Unload` / `UnloadSlot`：阻塞到拿到令牌，供链内必须完成的流程使用；
- `TryAcquire` / `TryUnload` / `TryUnloadSlot`：限时等待，超时返回 `ErrSlotBusy`，供 HTTP / TUI 这类必须立刻给出回执的控制面使用。

对应的三条调用约定：

- HTTP `/agent/status`、`/agent/models` 读 `runtime.SlotSnapshot()`（后台 200ms 刷新的快照）；
- HTTP `/agent/models/{load,unload}` 用 `TryAcquire` / `TryUnload`，2 秒内拿不到执行权回 409 并说明「槽位正在推理」；已装载的模型再次 `load` 是幂等的；
- 控制台「推理实况」帧读宿主缓存（250ms 刷新），渲染路径不跨进运行时、也不解析后端 JSON。

### 显存等待

这是一条安全措施：显存没还回来就装载，放不下的层会被 WDDM 搬到共享内存，解码速度从 0.15s/token 掉到几秒。`waitVRAMRelease` 每 100ms 采样一次空闲显存：

- 按模型 `vram.max_gib` 判定：空闲显存够装载就直接放行；
- 没有显存需求时按「增长停滞」判定：连续两次采样增长不超过 32 MiB → 认为释放完成（空闲停在 0 不算释放完成）；
- 最多等 30 秒（`vramWaitMax`），超时且空间不够则返回「显存不足」让本次装载失败，进程仍可用；
- **拿不到实测数字就不做任何判定**：不猜、不等待、不打日志。

数字来自 `ht_backend_info` 的 `cuda.devices[].memory_free_mib` / `memory_total_mib`（`cudaMemGetInfo` 的当场值，字节 / 1048576）。两个约束：

- **必须实时读**：`runtime.BackendInfo()` 每次都向原生库要一次，不回放 `Init` 时的快照——空闲显存随装载 / 卸载变化，缓存启动值会让状态端点和界面永远显示同一个数字，测量就成了摆设。`runtime.BackendSummary()` 只给界面展示选定后端（进程内固定），不含显存。
- **卸载即归还**：`lib.UnloadModel` 是同步的。RTX 4070 / 12281 MiB 上实测 0.6B 模型占用 3992 MiB，卸载后 0ms 空闲显存即回到基线 11107 MiB，没有滞后。所以这一支基本在一次采样内放行。

语义边界：判定看的是「上一位模型是否把显存交还」，不是「目标模型需要多少」。文本模型没声明 `vram.max_gib` 时永远走停滞判定（不会因为预算不足被拒装）；只有声明了预算的模型（当前是 `qwen-image-2.1`，10 GiB）会在 30 秒内等不到足够空间时明确失败。回归用例：`runtime/vram_release_test.go`（`HT_INTEGRATION=1`）。

### 空闲卸载

每个模型自带 `idle_unload_seconds`：

- 主推理 900s：聊天有停顿是常态，不宜频繁重载；
- 轻推理 60s：只在文献扫描等短任务里用；
- ASR 120s、TTS 300s、对齐 / 分离 900s。

状态查询走 `Peek`，不会把闲置模型重新拉回显存——否则状态轮询会让空闲卸载形同虚设。

### 跨轮 KV 保留范围

宿主只让人格智能体（`lunar` / `crystal`，`cache_priority=2`）保留跨轮 KV 快照。非人格智能体与一次性请求使用 `cache_priority=0`，qwen4exp 通道在生成参数里追加 `ckpt=0`，不切尾部检查点、不驻留会话缓存、不写 SSD 仓库。宿主不再维护热点名单，也不再读取 `kv_cache_hot_agents` / `kv_cache_hot_agents_top_k`。详见 [04-KV缓存快照.md](04-KV缓存快照.md)。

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

`song`（演唱）与 `mv`（音乐 MV）都带歌词与人声；MV 在演唱基础上增加分镜绘制与页面拼装。人声分离与强制对齐用于"已知歌词、要逐行时间轴"的场景：先分离人声，再对齐，得到真实起唱点，而不是按字数估算。

### 7. 媒体

`ht_media_probe` 只读文件头与容器信息，返回 kind / mime / 宽高 / 时长 / 帧数 / 内容哈希；`ht_media_audio_window` 可从视频容器里只取 `[start_ms, end_ms)` 的音频。视频理解不必先落一份完整音频。

### 8. 人声分离

Spleeter 2stems 是纯卷积 U-Net，两个 stem 装在同一份 F16 GGUF 里，图由 `cpp/model/separate/spleeter.cpp` 固定实现（不走任何 ONNX 运行时）：

```
44.1kHz 立体声 → STFT(4096/1024, 周期 Hann)
  → 每 512 帧 × 1024 频点 × 2 声道 一块，送模型
  → 编码器 5×5/2 ×6（2→16→32→64→128→256→512）
  → 解码器 ConvTranspose 5×5/2 ×6 + 跳连拼接
  → 4×4 dilation 2 输出层 → sigmoid → 乘回幅度谱
```

要点：

- **BN 不折叠**：解码器跳连取的是编码器「BN 之前」的卷积输出，所以编码器权重按原样导出，BN 以 `scale/shift` 两个向量随图计算。
- **SAME 语义**：编码器按 TF 惯例左 1 右 2 补零；转置卷积输出 2W+3，裁左 1 右 2 回到 2W。
- **固定 chunk**：图按 512 帧建一次，整曲按块流式计算并按帧偏移重叠相加，内存占用与时长无关。
- **掩码与输出**：`|v|² / (|v|² + |a|²)` 乘回复频谱 → iSTFT → 重采样到 16kHz 单声道；当前 ABI 只回人声轨。

权重由 `tools/convert_spleeter` 从 ONNX 导出转换（自带最小 protobuf 读取与 GGUF 直写），数值回归用 `spleeter_check` 对固定 golden 比对。

---

## 八、性能旋钮

| 旋钮 | 作用 | 小显存建议 |
|---|---|---|
| `ngl` | 上卡层数 | 先保证不超售，再逐步加 |
| `ctx` | 上下文长度 | 16K~20K；更大上下文会挤压 KV 预算 |
| `kv_cache.k/v` | KV 量化 | `q8_0` 省显存，质量损失可接受；`f16` 更准 |
| `flash_attn` | FlashAttention | 支持就开 |
| `batch.n_batch/n_ubatch` | 批处理 | 影响 prefill 速度与峰值显存 |
| `threads` | CPU 线程 | 缺省动态（逻辑线程数一半，上限总核心数−1，最低 1 核）；显式配置优先，不要超过物理核数 |
| `keep_loaded` | 音乐两组常驻 | 16GB 以上再开，否则严格轮换 |
| `idle_unload_seconds` | 空闲卸载 | 越短越省显存，越频繁重载 |

---

## 九、生命周期

```
ht_init(cfg)
  ├─ 探测后端（CUDA → CPU），进程内固定
  ├─ 建立内核与媒体子系统
  └─ 读模型清单（Go 侧传入）

ht_init(cfg) 末尾 → store().initialize() 打开 SSD 层、按 manifest 重建索引
首次请求 → Acquire → ht_load_model → 推理 → release
空闲超时 → ht_unload_model → 只释放显存；kvstore 里的条目原地不动
再次请求 → 同模型重载 → 按同一组键直接命中 → 校验前缀与媒体指纹 → 恢复
ht_shutdown → 清空仓库内存索引 → 下次冷启动（manifest 仍在盘上，重启后可命中）
```

`ht_shutdown` 必须清空进程内仓库，否则下一次 `Init` 会带着上一轮的 KV 进新实例，状态不干净；盘上的 manifest 不受影响，靠 `initialize()` 重新装载。

---

## 十、对外 API

`selenode_runtime/httpapi` 把引擎能力暴露成 HTTP，端点清单与处理器都在
`selenode_runtime/endpoints`（`Routes`）：宿主只把它拼进自己的统一路由表，
独立编译时引擎自己装载同一份清单。两侧的推理面因此不可能分叉。

| 端点 | 能力 |
|---|---|
| `POST /agent/chat/completions` | 多模态推理（SSE 流式 / 非流式直驱；默认输出思考） |
| `POST /agent/embeddings` | 文本嵌入 |
| `POST /agent/images/generations` | 图像生成（OpenAI images 兼容 + 扩展参数） |
| `POST /agent/music/generations` | 整曲生成 |
| `POST /agent/audio/transcriptions` | 语音转写 |
| `POST /agent/audio/alignments` | 歌词强制对齐 |
| `POST /agent/audio/separations` | 人声分离 |
| `GET /agent/models` | 模型清单与槽位状态 |
| `POST /agent/models/load|unload` | 显式装卸 |
| `GET /agent/status` | 引擎运行状态 |
| `GET|POST /agent/kv/caches` | HTTP 面 KV 缓存凭据（观测 / 释放） |
| `POST /broadcaster/synthesize` | 语音合成统一入口 |
| `GET /broadcaster/capabilities|status` | 能力矩阵与槽位观测 |
| `GET /agent/models`、`GET /agent/models/{id}` | 模型清单与单个检索 |
| `POST /agent/models/load|unload` | 显式装卸 |
| `GET /agent/status` | 引擎运行状态 |
| `GET|POST /agent/kv/caches` | HTTP 面 KV 缓存凭据（观测 / 释放） |
| `POST /broadcaster/synthesize` | 语音合成统一入口 |
| `GET /broadcaster/capabilities|status` | 能力矩阵与槽位观测 |

`/agent/chat/completions` 的模型名固定 `default_reasoning`，嵌入固定 `default_tool`。外部调用方不需要理解槽位，引擎自己排队与换入换出。

### OpenAI v1 兼容面

对外只有 `/agent/*` 一套地址，**不再提供 `/v1` 前缀**：同一条能力挂两份路径，等于两份
行为要一起维护，而客户端真正需要的只是「协议形状按 OpenAI 给」。第三方 SDK 把
`base_url` 设成 `http://host:port/agent` 即可接入（SDK 自己拼 `/chat/completions`），
不需要改任何字段。除标准字段外还接受 `kv_cache`、`thinking`、`reasoning_content`。

`/agent/` 兜底回 JSON 404（`code: unknown_url`），未知路径不会落到前端静态页。

**finish_reason 值域**：只出现 `stop` / `length` / `tool_calls` / `content_filter` /
`function_call`。引擎词表里的 `eos`、`cancel` 与空值统一折成 `stop`；有工具调用时报
`tool_calls`（被 `length` 截断的半截调用除外）。

**终止语义**（与 OpenAI 服务端一致）：

| 情形 | 写出顺序 |
|---|---|
| 正常结束 | 增量帧 → `finish_reason` 帧 → `usage` 帧（`include_usage` 时）→ `kv_cache` 帧（扩展）→ `data: [DONE]` |
| 客户端断开 | 立即停生成，不补任何收尾帧 |
| 推理失败 | 一帧 `{"error":{message,type,code}}` 后关闭；不发 finish 帧、不发 `[DONE]` |
| 空闲超限（10 分钟没有任何增量） | 按 `finish_reason: "length"` 收尾 + `[DONE]`（内容确实被截断，不能报 stop） |

流式路径**没有总时长上限**：长输出只要还在吐字就会一直流下去，只有「连续无输出」才会被
空闲看门狗截断。等待期间每 15 秒发一帧 SSE 注释 `: keep-alive`，避免冷 prefill 触发客户端
读超时；注释帧永远在 `[DONE]` 之前停发。非流式拿不到增量判活，仍保留 10 分钟总上限，
超时回 `504` + `code: "timeout"`（提示改用 `stream=true`），不会返回半截正文。

**不静默降级**：标准里存在但引擎做不到的字段一律 400 并指明 `param`——`n>1`、
`logprobs:true`、`top_logprobs>0`、`response_format.type` 非 `text`。`max_completion_tokens`
会补一份 `max_tokens`；`tool_choice:"none"` 会把 `tools` 声明摘掉（模板没有这个开关，
不摘掉模型仍会发起调用）。未知 `/agent/*` 路径回 JSON 404（`code: unknown_url`），
不会落到前端静态页。`messages[].role` 只接受 `system` / `developer` / `user` /
`assistant` / `tool` / `function`，其它角色回 400 `messages[i].role`——聊天模板会把
未知角色的消息整条丢掉，静默丢内容比报错难查。

**错误状态码**：原生返回码随 `native.NativeError` 一起传上来，HTTP 层按码分类，
不靠文案猜。

| 原生返回码 | 对外 | `code` |
|---|---|---|
| `HT_ERR_ARG`（1） | 400 | 上下文超限 `context_length_exceeded`，其它 `invalid_value` |
| `HT_ERR_UNSUPPORTED`（7） | 400 | `unsupported_input`（如模型没有 mmproj 却传了图片） |
| `HT_ERR_BACKEND` / `FATAL` / `IO` / `INTERNAL` | 502 | `server_error` |
| 超时（未出增量） | 504 | `timeout` |

这条分界线必须守住：SDK 的重试策略只看状态码，把「请求写错了」回成 5xx，客户端就会
对着一个必然失败的请求无休止重试。流内错误帧同理——SSE 已开流改不了状态码，错误对象
里仍按 `type`（`invalid_request_error` / `server_error`）与 `code` 区分。

### 文本补全（/agent/completions）

本引擎只有对话补全，没有「原始文本续写」通道：`prompt` 作为一条 `user` 消息走聊天模板，
`choices[].text` 就是模型正文。这与 llama.cpp / vLLM 对聊天模型提供 completions 的做法一致，
不是假装——模板执行结果就是模型真正看到的东西。

- 帧形态：`object: "text_completion"`，首帧 `text: ""`，增量走 `choices[].text`，
  终止语义与 `/agent/chat/completions` 共用同一套判据（`finish_reason` → 可选 `usage` → `[DONE]`，
  断连静默、空闲按 `length`、失败写 `error` 帧）。
- `thinking` 缺省关闭（文本补全没有思考通道），显式 `true` 回 400。
- 明确 400 的字段：`prompt` 数组 / token 数组（需要多条生成与反分词）、`echo`（回显会让
  token 计量失真）、`suffix`（插入式补全）、`best_of>1`、`logprobs>0`、`n>1`。

### 流式输出（SSE）

带 `"stream": true` 时按 SSE 输出，帧形态与 OpenAI v1 一致：首帧
`delta:{"role":"assistant","content":""}`，之后每个增量一帧（`delta.content` /
`delta.reasoning_content` / `delta.tool_calls`），每帧带 `logprobs: null`；
末帧 `data: [DONE]`。思考走 `delta.reasoning_content`（DeepSeek 风格扩展），
正文走 `delta.content`。

```http
POST /agent/chat/completions
{"messages":[{"role":"user","content":"你好"}],"stream":true}
```

工具调用在生成结束后按 OpenAI 形态补帧：每条调用一帧
`delta.tool_calls:[{index,id,type:"function",function:{name,arguments}}]`，参数是完整
JSON 字符串（为空时补 `{}`），随后才是 `finish_reason: "tool_calls"`。

思考默认开启（`"thinking": true`），显式传 `false` 才关；非流式响应把思考放在
`choices[0].message.reasoning_content`，老调用方按原字段读取不受影响（新字段可忽略）。
客户端断开或写失败时增量回调返回 false，原生层立刻停止生成，不留空转。

### 多模态内容

`messages[].content` 用 OpenAI 的数组形态，但媒体项由信封协议承载：`/agent` 入口先把第三方
的常见发图形态折算成 `image_static`（来源记 `client_upload`，MIME 取声明），再走「声明校验 →
落盘 → 字节校验 → 清洗」，模型拿到的是原始资源引用 + 句柄。入站认这四种形态：

| 入站形态 | 来源 |
| --- | --- |
| `{"type":"image_url","image_url":{"url":"…"}}` | OpenAI Chat Completions |
| `{"type":"image_url","image_url":"…"}` | 简化写法 |
| `{"type":"input_image","image_url":"…"}` | OpenAI Responses |
| `{"type":"image","source":{"type":"base64"\|"url",…}}` | Anthropic Messages |

`detail` 被忽略；`image/source.type` 只认 `base64` 与 `url`（`file` 指向 Anthropic 自家文件库，
本端点读不到）。声明的动图（`image/gif`、`image/apng`）直接 400：信封里动图只以 G 句柄形态
存在，而这条通道没有视觉工具，句柄没有意义。

```json
{"role":"user","content":[
  {"type":"text","text":"这张图里是什么？"},
  {"type":"image_url","image_url":{"url":"data:image/png;base64,..."}}
]}
```

类型只能由发送侧声明：`video_url` / `audio_url` / `input_audio` 仍是无效形态。`/agent` 对
任何「没能接收的媒体」直接返回 400 `invalid_request_error`（消息带被丢弃的原因），不再
静默降级——外部程序看不到控制台日志，静默丢图只会让模型对着看不见的画面作答。认不出的
内容项类型同样 400（消息指出第几条消息第几项），不认识的文字类型请改用 `text`。浏览器与
QQ 渠道保持宽松策略：丢弃并在消息里留占位文本。

纯服务器模式与完整主程序共用同一条入站链路，并挂载 `/file/read/`：信封落盘后
模型拿到的是本机视觉引用 `http://host:port/file/read/<仓库路径>`，这条地址必须真实可读，
否则引擎取不到原图。

### KV 缓存凭据

引擎的 KV 前缀缓存活在引擎进程里（按 `cache_key` + 最长公共前缀复用），HTTP 客户端
携带的是「这段上下文已经算过」的凭据：

```json
"kv_cache": {"id": "net_3f2a…", "mode": "append", "covered_tokens": 812, "digest": "sha256:…"}
```

- `mode=append`：只带新的一轮，服务端用 `id` 找回基座并拼接，引擎在同一 `cache_key`
  上命中前缀缓存；`digest` / `covered_tokens` 是可选断言，对不上回 409 `kv_cache_mismatch`，
  客户端据此重放全量；
- `mode=full`：把完整对话带回来，服务端按对话根（系统消息 + 第一条用户消息）推导稳定的
  `cache_key`，同一段对话重放多少次都落到同一条缓存上；
- 请求里的 `"include_kv_cache": true` 表示「这次也给我凭据」（响应带 `kv_cache`）。

`usage.prompt_tokens_details.cached_tokens` 是引擎实测的命中量，可以直接核对复用效果。
网络请求的 `cache_priority` 恒为 0：句柄只复用连续调用之间的现场上下文，
**不写进程级 KV 仓库**。

### 纯服务器模式与 Astral Deck 控制台

同一个可执行文件 `Lunar_Harness.exe` 始终完成全量装配，由 `engine/runmode` 门控区分完整模式与纯服务器模式：
纯服务器模式不再另起轻量进程，而是在完整宿主上暂停人格思维 Tick、生活/空闲回合、人格消息入口
（`/write/message` 返回 503）、前端/桌宠窗口与出站推送、QQ 桥接与人物状态更新，仅保留模型推理、
任务与资源库等非人格核心能力；关闭后完整恢复。主开关位于 Astral Deck 总览「运行模式」条
（点击、`m`、`server.mode.toggle` 或配置页 `general.system.pure_server_mode` 热项），状态持久化到
`general.yaml`；`-ai-server` 仅作为本次进程启动时的一次性覆盖入口。监听地址沿用配置的 `basic_port`
并与主程序共用同一次独占绑定。没有终端时 Astral Deck 降级为无界面服务并等待中断信号，
不再需要额外的轻量服务程序或旧 TUI。

两种运行模式共用同一套端点与处理器，也共用「推理实况」：HTTP 请求不携带智能体 ID，
运行时统一以 `网络请求` 登记一条实况轮次（思考与正文分通道），与智能体调用同屏显示；
它不参与人格侧模型计量与跨轮 KV 快照，也不会改写 KV 快照统计的归属。控制台统一为
Astral Deck 的八页观测台，不再保留旧 `engine/console` 实况屏。

---

## 十一、边界

- **单 GPU**：后端在 `ht_init` 时探测一次，CUDA → CPU，进程内固定；不支持运行中换后端或多卡拆分。
- **生成槽互斥**：聊天时画图会换出主模型，这是设计而非缺陷；换回时靠 KV 快照减少损失。
- **TTS 单载**：不能同时用两个音色引擎合成；切换有固定序列。
- **人声分离依赖权重文件**：`spleeter-2stems-f16.gguf` 缺失时，分离能力关闭，对齐直接放弃人声区间定位，退回整段对齐。
- **人声分离走 CPU**：Spleeter 分区由先验路由工具在 `cpu_tool` 槽内按需懒加载，固定 CPU 后端；不参与显存竞争，也不随生成槽切换被换出。
- **模型文件缺失不阻断启动**：按需装载，缺哪个哪个报错；首次启动会拉起下载引导。


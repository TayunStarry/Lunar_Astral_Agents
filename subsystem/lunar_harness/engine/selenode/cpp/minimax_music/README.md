# selenode_runtime_5（MiniMax Music 3 / minimaxmusic.cpp）

`selenode_runtime_5.dll` 是月枢的音乐原生库：文本 caption + 带结构标签的歌词进，
整首 44.1kHz 立体声 WAV 出。上游是 [ServeurpersoCom/minimaxmusic.cpp](https://github.com/ServeurpersoCom/minimaxmusic.cpp)
（GGML/GGUF 实现），本目录只有适配层，不含上游逻辑。

## 结构

```
cpp/third_party/minimaxmusic.cpp/src/   上游流水线（AR: LM + RVQ depth；合成: cond + DiT + flow VAE）
cpp/third_party/minimaxmusic.cpp/vendor/yyjson（请求 JSON 解析）
cpp/minimax_music/src/music_api.cpp     ht_* 适配层：装载、整曲生成、取消、WAV 落盘
cpp/minimax_music/src/music.def        导出表（11 个 ht_* 符号）
build_minimax_music.ps1                Windows 构建（VS 18 + Ninja + 共享 ggml）
```

与 1/2 号库共用 `build_ggml.ps1` 产出的 `build/ggml/dist`（CUDA + Vulkan 后端，
运行期由 1 号库的后端探测选定其一），进程内只有一套 ggml 后端注册表与缓冲池；
不再编入上游自带的 ggml 子模块。

## 槽位

`gpu_generate`，与主推理、图像模型互斥。模型装载是惰性的：`ht_load_model` 只建
`ModelStore` 与流水线配置，权重在首个 `ht_music_generate` 的 stage 边界才读入，
因此空闲时不占显存；`EVICT_STRICT`（`keep_loaded: false`，默认）保证 AR 组
（LM + depth + KV）与合成组（cond + DiT + VAE）不会同时驻留。`keep_loaded: true`
改用 `EVICT_NEVER`，两组常驻、同一进程内不再重读权重。

显存账（12GB 卡实测，Q5_K_M / Q8_0 / F32 / Q4_K_M / F32）：

| 阶段 | 驻留内容 | 实测占用 |
| --- | --- | --- |
| AR | LM 5981MB + depth 655MB + KV（2 组 × 10240 × 36 层 F16）2880MB | ≈ 9.5GB |
| 合成 | cond 48MB + DiT 1323MB + VAE 103MB | ≈ 1.5GB |

合成阶段“只占 1.5G”不是显存闲置，而是 STRICT 已经把 AR 组整体换出：AR 的
权重与 KV 合计 9.5GB，12GB 卡必须靠轮换才能同时跑完 AR 与合成；VAE 权重本身
只有 103MB，解码窗口再大也吃不满显存。`keep_loaded` 让两组常驻（约 11GB），
只有两组之和加合成激活仍放得下时才该打开（16GB 以上）。

## 模型（五件 GGUF，同目录）

| 组件 | 文件 | 说明 |
| --- | --- | --- |
| 主干 | `MiniMax-Music3-language_model-*.gguf` | 8B Qwen3 系 LM，出 RVQ codes |
| RVQ 深度解码 | `MiniMax-Music3-rvq_depth_decoder-*.gguf` | 逐层补全 32 码本 |
| 条件编码 | `MiniMax-Music3-condition_encoder-*.gguf` | caption / 歌词 → 条件向量 |
| flow DiT | `MiniMax-Music3-transformer-*.gguf` | flow matching 主干 |
| flow VAE | `MiniMax-Music3-vocoder-*.gguf` | latent → 44.1kHz 立体声 |

权重来自 `Serveurperso/MiniMax-Music3-GGUF`。12GB 卡按 `Q5_K_M / Q8_0 / F32 / Q4_K_M / F32`
配（AR 峰值约 6.5GB、合成峰值约 1.7GB）。

## ABI

`cpp/include/selenode_runtime.h` 的 `ht_music_generate`：

- 请求：`caption`、`lyrics`（必填，`[verse]`/`[chorus]` 等标签保留）、`duration`、`steps`、
  `seed`/`lm_seed`、`lm_cfg`、`lm_top_k`、`dit_cfg`、`peak_clip`、`lm_batch_size`、
  `audio_codes`（给了就跳过 AR 直接复现）、`out_dir`/`out_base`、`return_pcm`。
- 结果：`tracks[]`（每首一个 WAV 路径 + 帧数）、`codes[]`（可复现的 RVQ 码流）。

## 已知边界

- 上游在致命路径（后端初始化失败、GGUF 结构不符、OOM）直接 `exit(1)`；本适配层在
  装载前校验五个文件是否存在，但无法把上游的进程级退出改成错误码。若模型文件损坏，
  宿主进程会被带走——换模型时先核对文件大小。
- 进度事件：`stage` 为 `start` / `track`，以及生成中的 `ar`（每 25 帧一报）、
  `dit`（每个窗口一报）、`vae`（每个解码窗口一报），都带 `index` / `total`。
- `lm_batch_size` 不得超过装载参数里的 `max_batch`（KV 组数在装载期固定）。

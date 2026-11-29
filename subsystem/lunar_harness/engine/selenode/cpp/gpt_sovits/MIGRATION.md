# GPT-SoVITS-cpp 迁入月枢（Selenode，selenode_runtime_9）

## 定位

`selenode_runtime_9.dll` 是 GPT-SoVITS 的语音原生库，对外仍是 `include/selenode_runtime.h`
的 `ht_*` C ABI（`ht_init / ht_load_model / ht_speech_*`），与其它语音库同构。
内部换成 ONNX Runtime 版 GPT-SoVITS，不链接 ggml。

- 1 号：Selenode 对话核心（llama.cpp / ggml；对话、轻推理、嵌入、ASR）
- 2 号：Selenode 图像（stable-diffusion.cpp / ggml）
- 3 号：Qwen3-TTS / ggml
- 4 号：OmniVoice / ggml
- 5 号：minimaxmusic.cpp / ggml（MiniMax Music 3 整曲生成）
- 6 号：歌词强制对齐（ggml）+ 人声分离（ONNX Runtime）
- 9 号：GPT-SoVITS（ONNX Runtime，参考音频 + 参考文本零样本克隆）

连续号（1~5）保留给 GGML 体系的项目；6 号是 GGML 与 ONNX Runtime 混合；
GPT-SoVITS 全程走 ONNX Runtime，序号退到 9 号位，与共享 ggml 的编号段隔开。

## 目录

```
cpp/third_party/gpt-sovits-cpp/   上游源码（Apache-2.0，已去 .git）
cpp/gpt_sovits/CMakeLists.txt     构建目标 selenode_runtime_9
cpp/gpt_sovits/src/speech_api.cpp ht_speech_* 包装层
build_gpt_sovits.ps1              Windows 构建脚本（VS + Ninja + ORT）
```

上游保留 `src/include/example/res` 与 `cmake/`、`third_party/*`。日语所需的
`res/g2p/ja/open_jtalk_dic/sys.dic`（Open JTalk UTF-8 1.11，约 98MB）与
`res/g2p/ja/ja_userdic/user.dict`（由上游 `userdict.csv` 编译，约 21MB）已补齐；
中文/英文所需的 `res/` 资源完整。

## 构建前置

1. ONNX Runtime Windows 开发包（**必须**）：
   - 目录里要有 `include/onnxruntime_cxx_api.h`、`lib/onnxruntime.lib`、`bin/onnxruntime.dll`；
   - 默认放 `build/onnxruntime`，也可用 `build_gpt_sovits.ps1 -OnnxRuntimePath` 指定；
   - CPU 版先跑通；GPU 版需与 CUDA/cuDNN 版本匹配（本机 CUDA 13 运行库与 ORT 常见的
     CUDA 12 构建不通用，别混装）。
   - 本机落地方式（已验证）：`Microsoft.ML.OnnxRuntime 1.20.1` 的 nupkg 从华为 NuGet 镜像
     `repo.huaweicloud.com` 拉取，解包 `build/native/include` → `include/`、
     `runtimes/win-x64/native/*` → `lib/`、DLL 再复制到 `bin/`。
2. 17 个上游子模块（`cmake/` 与 `third_party/*`）必须齐全，见上游 `.gitmodules`。
   注意 `third_party/json` 在本地要改名为 `third_party/nlohmannjson`——上游 cmake-scripts
   按这个目录名查找（`.gitmodules` 写的是 `json`，两边不一致）。
3. **Rust 工具链**：`tokenizers-cpp` 的 `tokenizers_c` 是 cargo 构建，配置阶段就需要
   `cargo`。本机用 rustup（`RUSTUP_DIST_SERVER=https://rsproxy.cn`）装了
   `stable-x86_64-pc-windows-msvc`，并把 crates 源替换成 `sparse+https://rsproxy.cn/index/`。
4. ONNX 模型：`local_data/models/gpt_sovits` 下需要
   `bert.onnx / ssl.onnx / vq_encoder.onnx / spectrogram.onnx / sv_embedding.onnx /
   gpt_encoder.onnx / gpt_step.onnx / sovits.onnx` 与 `config.json`（由导出脚本一并生成）；
   模型目录结构与上游 `example` / README 的导出结果一致。
5. VS 18 Insiders + Ninja + CMake，`cl.exe`、`rc.exe` 可用（Windows SDK 必须在 PATH 里）。

## 构建

```powershell
pwsh -File subsystem/lunar_harness/engine/selenode/build_gpt_sovits.ps1
# GPU 版：-Cuda -OnnxRuntimePath C:\ort-gpu
```

产物：`local_data/engine/selenode_runtime_9.dll` + 同目录 `onnxruntime*.dll`；
`res/` 复制到 `local_data/models/gpt_sovits/res`。

已实测（2026-11-25，CPU / ORT 1.20.1）：DLL 17.7MB，`ht_abi_version=1`、
`ht_init`、`ht_speech_version`、`ht_load_model`、`ht_unload_model` 全部返回 0。
验证脚本：`cpp/gpt_sovits/smoke_test.py <engine_dir> <model_dir>`。
DLL 构建目录 `build/out_gpt_sovits`（增量构建复用，不要删）。

## 验证与当前限制

- ABI 已验证；Go 侧 `native.LoadSecondary` + `LoadModel` 也已跑通。
- **模型权重已就绪（v2ProPlus）**：`local_data/models/gpt_sovits` 下已放入
  `bert/ssl/vq_encoder/spectrogram/sv_embedding/gpt_encoder/gpt_step/sovits.onnx`
  与 `config.json`（采样率 32000、`max_len` 2000）。实测 `ht_load_model` 预加载 8 个
  模型成功，zh / ja / en 三语合成均返回非空 PCM（32kHz）。
  导出方式（一次性外部流程，不入库）：
  - 底模：ModelScope `XXXXRT/GPT-SoVITS-Pretrained` 的 `s1v3.ckpt`、
    `v2Pro/s2Gv2ProPlus.pth`、`chinese-hubert-base`、`chinese-roberta-wwm-ext-large`、
    `sv/pretrained_eres2netv2w24s4ep4.ckpt`；
  - 脚本：上游 `GPT-SoVITS_minimal_inference` 的 `export_onnx.py`（`--max_len 2000`）。
- **日语词典**：`sys.dic` 与 `user.dict` 已补齐。`user.dict` 缺失时上游
  `Mecab_load_with_userdic` 会初始化失败，表现为 `warm up lang:ja failed: vector too long`；
  需要时用 `pyopenjtalk.mecab_dict_index(userdict.csv, user.dict)` 重新编译。
  两者体积较大，不入库，换机后需从上游 `res/g2p/ja` 重新放入。

## 运行约定

`models.yaml` 的 `tts_gpt_sovits` 条目：

```yaml
- id: tts_gpt_sovits
  kind: tts
  engine: gpt_sovits
  model_dir: ./local_data/models/gpt_sovits
  model: ./local_data/models/gpt_sovits/config.json
  resources: ./local_data/models/gpt_sovits/res
```

装载时 `ht_load_model` 收到 `model_dir/model/resources/threads/backend`；
`tts` 请求带 `ref_wav_b64 / ref_text / ref_lang / noise_scale / speed`。
包装层用「参考音频哈希 → 稳定 speaker id」把音色包缓存到
`%TEMP%\selenode_runtime_9\speakers`，重复请求直接复用，不再每次重建音色。

采样率以模型 `config.json` 为准（GPT-SoVITS 常见 32000），不要拿 3/4 号库的 24000 硬套。

## 与旧路径的差异

- 无 ggml/CUDA 自编译内核，全部算子走 ORT；
- 必须整段参考音频 + 参考文本，纯「文字描述音色」不支持（VoiceDesign 不适用）；
- 语言支持 zh/en/ja；日语缺大词典时只保证 zh/en。

## 对上游的本地补丁

1. `third_party/json` → `third_party/nlohmannjson`（见上）。
2. `include/GPTSoVITS/model/backend/backend_config.h`：`kTensorRT` 改为始终定义。
   上游 `InferencePipeline.cpp` / `ModelPool.cpp` 在 ONNX-only 构建里也会写
   `BackendType::kTensorRT`，原枚举被 `#ifdef WITH_TENSORRT` 包住就编译不过；
   TRT 分支本身在无 TRT 时有空实现桩，所以补一个枚举值即可，不影响 ONNX 行为。
   升级上游时应检查这两处是否已被官方修好。

# 本地语音引擎规范（LOCAL_TTS_ENGINE_SPEC）

> 目标：像 llama.cpp 一样“装好、把模型放进文件夹就能用”。任何引擎只要提供 `engine.yaml` 和健康探针，YaraFlow 扫描 `models/TTS/engines/` 后即可调用，不需要改代码。
>
> 状态：现状。核对日期 2026-11-05；`engine.yaml` 实际解析字段见 [engine.go](../internal/tts/engine.go#L42-L65)。

## 1. 目录约定

```text
models/
  TTS/
    engines/
      <engine-id>/
        engine.yaml        # 引擎描述（必需）
        start.ps1          # 启动脚本（示例；也可直接放二进制）
    voices/
      <language>/          # zh / ja / en / ...
        <voice-name>/
          voice.yaml       # 音色描述（参考音频 + prompt_text）
          ref.wav          # 参考音频；voice.yaml 不写路径时默认用它
```

与 llama.cpp 模型目录同级；语音资产统一放在仓库的 `models/` 下，不再依赖外部目录。

## 2. engine.yaml 字段

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | string | 是 | 引擎唯一标识，小写短横线 |
| `display_name` | string | 否 | 展示名 |
| `type` | string | 是 | `sidecar` / `python` / `exe` |
| `command` | string | 是 | 可执行文件或解释器 |
| `args` | []string | 否 | 启动参数 |
| `cwd` | string | 否 | 工作目录 |
| `venv` | string | 否 | Python venv 根目录（存在则用其 `Scripts/python.exe`） |
| `python_path` | string | 否 | 显式指定 Python 解释器（优先于 `venv`） |
| `port` | int | 是 | 服务端口（或端口段起点） |
| `health.path` | string | 是 | 就绪探针路径，例如 `/openapi.json` |
| `health.timeout` | int | 否 | 启动等待上限秒，默认 60 |
| `health.interval` | int | 否 | 探针间隔秒，默认 3 |
| `models_dir` | string | 否 | 模型目录 |
| `voices_dir` | string | 否 | 音色目录；填了表示引擎可用的音色资产位置 |
| `default_voice` | string | 否 | 默认音色（`<language>/<voice-name>`） |
| `capabilities` | []string | 否 | `clone` / `emotion` / `stream` / `multi_lang` |
| `languages` | []string | 否 | `zh` / `ja` / `en` 等 |
| `resource_hint.vram_mb` | int | 否 | 常驻显存估算 |
| `resource_hint.rss_mb` | int | 否 | 常驻内存估算 |
| `resource_hint.load_sec` | int | 否 | 冷启动估算 |
| `idle_timeout_sec` | int | 否 | 空闲卸载秒数，0=不卸载，默认 300 |
| `unload_mode` | string | 否 | `process`=空闲杀进程（0 占用、冷启 21s）；`weights`=保留空壳只卸权重（VRAM≈0，重载 2.3s/含预热 3.9s） |
| `prewarm.enabled` | bool | 否 | 就绪/接管后是否预热 |
| `prewarm.text` | string | 否 | 预热短句 |
| `prewarm.language` | string | 否 | 预热语言 |
| `priority` | int | 否 | 显存不足时先卸低优先级，数值越小越先卸 |

未知字段忽略；`engine.yaml` 缺失、解析失败或健康探针失败只告警，不阻塞启动。启动前若探针已通，会直接接管外部实例，不重复启动进程；只回收本程序启动的进程树。

`unload_mode: weights` 要求引擎提供 `GET /control/weights?command=status|unload|load`，返回 JSON 含 `weights_loaded`。没有该接口的引擎请使用 `process`。`weights` 空壳进程仍常驻 Python/torch 依赖（实测 RSS 1.4–4.2 GiB），但显存基本归零。

## 3. 新增一个引擎（三步）

1. 在 `models/TTS/engines/<id>/` 放启动脚本或二进制，并写 `engine.yaml`（至少 `id/type/command/port/health.path`）。
2. 需要音色时在 `models/TTS/voices/<语言>/<音色>/` 放 `ref.wav` 和 `voice.yaml`（参考音频、逐字一致的 `prompt_text`）。
3. 在 `config.yaml` 的 `tts.voice_map` 里把语言绑定到音色并 `enabled: true`；启动 YaraFlow 后扫描器自动注册引擎，`send_voice` 的 `language` 枚举随之出现该语言。

## 4. 新增一种语言（三步）

1. 新建 `models/TTS/voices/<语言>/<音色>/`，放 `ref.wav` 与 `voice.yaml`（`language` 写成该语言代码）。
2. 在「语音配置」页或 `config.yaml` 的 `tts.voice_map` 增加该语言，选择音色并启用。
3. 保存后立即生效；`send_voice` 的 enum 与描述会自动带上该语言，无需重启。

## 5. 本机实例

当前 GPT-SoVITS lean 引擎见 [models/TTS/engines/gpt-sovits/engine.yaml](../models/TTS/engines/gpt-sovits/engine.yaml)：
- 启动脚本：`models/TTS/engines/gpt-sovits/start.ps1`（设置 `GSV_LEAN_SKIP_BERT=0`，调用同目录 `runtime/api_v2_lean.py`；`GSV_ROOT` 指向 GPT-SoVITS 权重仓库，可用环境变量或同目录 `local_paths.ps1` 覆盖，仓库里不写死本机路径）
- 健康：`GET /openapi.json`
- 显存：约 700 MiB（lean + 后处理常驻）；中文文本需 `GSV_LEAN_SKIP_BERT=0`。
- 日语示例音色：[models/TTS/voices/ja/ja_neutral](../models/TTS/voices/ja/ja_neutral/voice.yaml)

## 6. 模型可见性

`send_voice` 只有一个 `language` 参数，enum 由 `tts.voice_map` 中 `enabled=true` 且已绑定音色的语言动态生成；一种都没启用时不暴露该工具。音色名、参考音频、`prompt_text` 与引擎细节不会出现在工具 schema 或描述里。

默认中文：`voice_map.zh` 是首选语言；没有绑定中文音色时不会自动改用日语，而是明确提示“未配置中文音色，语音不可用”。

## 7. 专用翻译资产（models/translate）

翻译不再使用模型池里的通用模型。专用模型按资产发现：

```
models/translate/<name>/
├── translate.yaml
└── model.gguf
```

`translate.yaml` 示例：

```yaml
name: hy-mt2-q4km
display_name: Hy-MT2 Q4_K_M
model_path: model.gguf            # 相对资产目录；也可写绝对路径
# engine_path: ../../llama.cpp/llama-server.exe   # 可选，默认取 tts.translate_engine_path
port: 8090
languages:
  - {source: "*", target: zh}     # * = 源语言自动检测
  - {source: "*", target: ja}
  - {source: "*", target: en}
prompt_template: |
  Detect the source language automatically and translate the following text into {target_name}.
  Output only the translation.
  {text}
sampling:
  temperature: 0.1
  top_p: 0.9
  max_tokens: 512
  repeat_penalty: 1.05
load:
  context_size: 4096
  n_gpu_layers: 99
  threads: 4
idle_timeout_sec: 300
priority: 20
resource_hint:
  vram_mb: 3000                   # 可省略，按 gguf 文件大小估算
```

行为说明：

- 启动时扫描 `models/translate`，为每个资产生成 llama-server `EngineSpec`，复用 `EngineManager`：用时 `Ensure` 加载、空闲 `idle_timeout_sec` 后杀进程。
- 源语言先按 Unicode 字符集粗判；**粗判可靠且与目标音色语言不同就翻译，相同则不翻译**。不再要求 `translate.yaml` 写死语言对。
- 检测失败/不确定时默认**不翻译、按原文合成**，日志写 `translate_unavailable` + `language_unknown`；不猜源语言。
- 翻译是低优先级（priority 数值大）：显存不足时直接降级为不翻译，不挤掉正在使用的 TTS 引擎，日志写 `translate_unavailable` + `insufficient_vram`。
- 没有任何资产或引擎冷却时，同样不翻译、按原文语言合成，日志写 `translate_unavailable`；**不会**偷偷回退到模型池里的 Gemma 等通用模型。
- `tts.translate_dir` 默认 `models/translate`；`tts.translate_engine_path` 默认 `models/llama.cpp/llama-server.exe`。

### Hy-MT2 2-bit 不可用

Hy-MT2 的 2-bit 量化（如 `Hy-MT2-2bit.gguf`）依赖 llama.cpp 分支里的专用量化类型，**llama.cpp 主线不支持**，加载会失败。请使用主线支持的量化：

- 示例资产：Hy-MT2 **Q4_K_M**，约 **2.6 GB**，按需加载（空闲卸载后 0 常驻）。
- 没有专用翻译 gguf 时保持目录为空即可：语音仍可用，只是跨语言时不翻译。

## 8. 已接入的链路（代码位置）

| 链路 | 现状 | 代码 |
| --- | --- | --- |
| 引擎与音色加载 | `tts.engine_dir` / `voices_dir` / `translate_dir` 按配置解析，语音输出初始化时装载 | [voice_output.go](../internal/processor/voice_output.go#L45-L127) |
| 语言选择 | 默认 `local_chat.voice_language`（zh/ja/en，无 auto）；按需异步拉起对应引擎 | [voice_output.go](../internal/processor/voice_output.go#L156-L203) |
| 模型工具 | `send_voice` 仅在 `tts.enabled` 且有启用语言时暴露，`language` enum 由 `voice_map` 动态生成 | [builtin_voice.go](../internal/processor/tool/builtin_voice.go#L28-L31) |
| 群聊语音条 | 合成音频经适配器发送 QQ 语音，适配器回传 `voice_result` 确认 | [lunar_server.go](../internal/platform/lunar_server.go#L506)、[lunar_server.go](../internal/platform/lunar_server.go#L385-L392) |
| 翻译 | 专用资产生成 llama-server EngineSpec，用时加载、空闲卸载 | [voice_output.go](../internal/processor/voice_output.go#L113-L127) |

引擎未就绪时语音请求会等待超时并降级为纯文本回复，不影响消息主链路。

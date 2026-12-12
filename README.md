<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/logo-lockup-dark.svg">
    <img src="assets/brand/logo-lockup-light.svg" alt="星月智能 Lunar Astral Agents" width="560">
  </picture>
</p>

<h1 align="center">星月智能 · Lunar Astral Agents</h1>

> 面向**家用小显存 Windows 台式机**的全模态桌面人格模拟智能体。
> 推理、服务、调度、界面全部由 **Go + CGO + C++** 构建，不依赖 Python。

星月智能不是"一个会聊天的窗口"，而是住在桌面上的两个人：

- **月华**：聊天、绘画、写歌、演绎故事、看片、逛论坛、主动推送。
- **琉璃**：读写文件、整理资料、改配置、写故事、操作桌面、调用扩展应用。

两个人格共用同一套视觉理解、远期记忆与资源句柄，但各自持有一份独立的连续上下文（KV 快照），所以既能记住"刚才说到哪"，也能记住"你以前说过什么"。

---

## 能做什么

| 模态 | 输入 | 输出 |
|---|---|---|
| 文本 | 聊天、文件、网页、工具结果 | 对话、文档、代码、结构化结果 |
| 图像 | 截图、上传图片、视频抽帧 | 生成图、超分图、表情包、分镜、海报 |
| 音频 | 录音、语音消息、参考音色 | 语音播报（Qwen 克隆 / VoiceDesign / OmniVoice） |
| 音乐 | 主题、歌词、曲式要求 | 整曲 WAV、MV 页面、逐行歌词时间轴 |
| 视频 | B 站链接、本地视频 | 观感描述、抽帧、短视频 |
| 文件 | 文档、压缩包、代码 | 解析、归档、编辑、整理、导出 |

除此之外，它还能写日记、管理愿望、在空闲时主动安排生活，并通过资源句柄把文件、图片、音频、视频、动图、网页统一编址——模型在上下文里只搬句柄，不搬正文。

---

## 架构一眼

![分层架构](local_data/references/assets/architecture-layers.svg)

- **Lunar Harness · Flash**：单进程主程序。只有 `chain/persona` 一条链、一个 200ms Tick，驱动对话 / 分镜 / 生活三套体系；一批消息只交给一个人格回合。
- **Selenode Unified Inference Runtime**：一个进程内原生后端，同时承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐 / 三套 TTS / 歌词对齐 / 人声分离，通过 C ABI 暴露给 Go。
- **资源句柄 Resource Handle**：`@D.003`、`@I.021` 这类稳定引用，统一文件、图片、音频、视频、动图与网页。
- **KV 缓存快照**：按"模型指纹 + 智能体标识"保存完整上下文，跨轮复用；模型卸载时寄存，同模型重载后恢复。
- **智能体阵列 Agent Matrix**：一个能力一个工具，工具背后一族专职智能体，统一"四输入三输出"契约。
- **远期记忆 Prospective Memory**：跨会话语义记忆，分区、向量召回、三段注入，双人格共享。

完整机制、参数与边界见下方文档入口。

---

## 目录结构

```
Lunar_Astral_Agents/
├── subsystem/
│   ├── lunar_harness/      主程序：调度、服务、智能体、引擎适配、前端
│   │   ├── agents/         专职智能体
│   │   ├── chain/          persona / life
│   │   ├── engine/         Selenode 适配层与 C++ 原生实现
│   │   ├── protocol/       基座、派发契约、工具注册、LTPX
│   │   └── server/         HTTP / WebSocket 与静态资源
│   ├── lunar_launcher/     启动器
│   ├── lunar_updater/      更新器
│   ├── lunar_publisher/    发布器
│   └── lunar_android/      安卓端
├── tools/
│   └── lunar_bridging/     远程连接的端到端加密中转服务
├── scripts/                仓库维护脚本
├── local_data/
│   ├── config/             models.yaml、general.yaml、提示词
│   ├── models/             模型权重
│   ├── engine/             selenode_runtime.dll、kernel、ffmpeg
│   ├── database/           SQLite：会话、记忆、句柄、统计
│   ├── documents/          文本内容仓库（@D）
│   ├── multimedia/         媒体内容仓库（@I/@V/@A/@G）
│   ├── unknown/            不可读二进制
│   ├── cache/              缩略图、抽帧、视觉缓存
│   └── references/         完整文档体系
├── build.ps1               统一构建入口
└── AGENTS.md               工程约束与架构硬约定
```

---

## 快速开始

### 运行前提

| 项 | 要求 |
|---|---|
| 系统 | Windows 10/11 x64 |
| 显卡 | NVIDIA，建议 8GB 以上；12GB 可留出桌面余量；无卡可 CPU 运行但很慢 |
| 内存 | 16GB 起，32GB 更稳 |
| 磁盘 | 按所选模型预留 30–80GB |
| 运行时 | 不需要 Python；需要 VC++ 运行库（随 `local_data/engine` 分发） |

### 直接运行

仓库根构建后的主程序是 `Lunar_Harness.exe`（当前工作区已有预编译产物）。需要按顺序拉起一组程序时使用 `Lunar_Launcher.exe`（配置与 `-dry-run` 见构建文档）。

模型权重按 `local_data/config/models.yaml` 的路径放置；缺失时对应能力不可用，不阻断启动。

### 从源码构建

```powershell
.\build.ps1                 # 全量编译（含安卓），产物到仓库根
.\build.ps1 -SkipAndroid    # 跳过安卓
.\build.ps1 -Mode test      # 全部子项目单元测试
```

构建需要 Go、GCC（CGO）、CMake 与 `rsrc`（图标资源）；C++ / Android 构建入口统一位于 `subsystem/lunar_build/`，原生库由 `runtime-kernel.ps1` 与 `runtime-native.ps1` 产出，构建输出集中在 `subsystem/lunar_build/out/`。

---

## 文档入口

完整文档在 [`local_data/references/`](local_data/references/README.md)，共 13 篇，含 8 张手写 SVG 图示。

| 想了解 | 先读 |
|---|---|
| 系统定位、能力矩阵、硬边界 | [01-系统全景](local_data/references/01-系统全景.md) |
| 进程怎么起来、一条消息怎么走完 | [02-核心主程序](local_data/references/02-核心主程序-LunarHarness-Flash.md) |
| 模型怎么装载、槽位怎么调度、C ABI 有哪些 | [03-统一推理引擎](local_data/references/03-统一推理引擎-Selenode.md) |
| KV 快照怎么命中、寄存与恢复 | [04-KV缓存快照](local_data/references/04-KV缓存快照.md) |
| 句柄文法、句柄库、GC | [05-资源句柄](local_data/references/05-资源句柄.md) |
| 智能体阵列与四进三出 | [06-智能体阵列](local_data/references/06-智能体阵列.md) |
| 检索、观影、论坛、LTPX、桌面 | [07-外部工具与扩展包](local_data/references/07-外部工具与扩展包.md) |
| 远期记忆与三段召回 | [08-远期记忆](local_data/references/08-远期记忆.md) |
| Tick、回合、模型租约、分层 | [09-调度与智能体分层](local_data/references/09-调度与智能体分层.md) |
| 绘画、音乐、MV、演绎、日记 | [10-创作与演绎](local_data/references/10-创作与演绎.md) |
| 配置、构建、部署、排障 | [11-运行配置与构建部署](local_data/references/11-运行配置与构建部署.md) |
| 模型字段与调参速查 | [附录 A-模型与参数参考](local_data/references/附录A-模型与参数参考.md) |

文档只描述**当前实现**；参数与默认值以代码常量和 `local_data/config/*.yaml` 为准。

品牌主标、深浅色字标与使用规则见 [`assets/brand/README.md`](assets/brand/README.md)。

---

## 设计边界

- **单实例、单进程**：没有独立推理服务进程，引擎是进程内 DLL。
- **面向小显存**：生成类模型共享一个 `gpu_generate` 槽位，按需换入换出；不是"所有模型常驻"。
- **本地优先**：默认只绑本机；需要手机访问时再开局域网与自签 HTTPS。
- **不用 Python**：构建链只需要 Go、GCC、CMake；推理在 `selenode_runtime.dll` 内完成。
- **无兼容分支**：代码只适配当前实现，数据升级走一次性迁移，不保留双写双读。

---

## 参与与许可

- 贡献流程见 [CONTRIBUTING.md](CONTRIBUTING.md)，行为准则见 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)，安全问题见 [SECURITY.md](SECURITY.md)。
- 工程硬约束见 [AGENTS.md](AGENTS.md) 与 `.trae/rules/`。
- 本项目使用 **Lunar Astral Agents Non-Commercial License 1.1**，详见 [LICENSE](LICENSE)。

# docs 索引

> 更新时间 2026-11-05。**当前状态、遗留项、决策项、人工验证只看 [internal/项目全模块审查-20261104.md](internal/项目全模块审查-20261104.md)**（仅本地保留，不推送远端）。
> 本目录分两层：根目录是**可公开跟踪**的规范文档；`internal/` 与 `archive/` 是**只在本地保留**的内部资料，已在 `.gitignore` 中忽略。

## 目录结构

```text
docs/
├── README.md                               本索引
├── ARCHITECTURE.md                         架构与模块职责
├── PRD.md                                  产品需求基线
├── USAGE_GUIDE.md                          编译、NapCat 对接、启动
├── glossary.md                             术语表
├── OFFICE_MODE.md                          办公模式机制
├── LOCAL_CHAT_PRIVATE_KERNEL_DESIGN.md     私聊内核设计 v2
├── LOCAL_TTS_ENGINE_SPEC.md                本地语音引擎规范
├── COMPUTER_USE_DESIGN.md                  Computer Use 扩展设计
├── PLUGIN_SYSTEM.md / PLUGIN_DEV_GUIDE.md / PLUGIN_AI_BOUNDARIES.md
├── frontend-development-guide.md
├── avatar.png                              README 头像（非文档）
├── adr/                                    架构决策记录（13 篇，本地保留）
├── agents/                                 仓库协作约定（3 篇，本地保留）
├── extension-modules/music-dlc-design.md   音乐 DLC 设计（本地保留）
├── internal/                               内部规划/研究/审计/实测（不推送）
└── archive/                               历史留档（不推送；2026-11-05 已清空）
```

`adr/`、`agents/`、`extension-modules/` 沿用了原有的忽略规则（`YaraFlow/.gitignore`），也属于本地保留。

## 一、当前口径（先看这些）

| 文件 | 一句话用途 | 状态 |
|---|---|---|
| [项目全模块审查-20261104.md](internal/项目全模块审查-20261104.md) | 八个模块的现状、已修复证据、待决策、人工验证、上线注意 | 现状（内部权威） |
| [ARCHITECTURE.md](ARCHITECTURE.md) | 模块划分、模型角色（replyer/planner/tool_use/omni/office 等） | 现状 |
| [PRD.md](PRD.md) | 产品需求基线（不是进度表） | 现状 |
| [USAGE_GUIDE.md](USAGE_GUIDE.md) | 编译、NapCat 对接、启动目录与端口 | 现状 |
| [glossary.md](glossary.md) | 心灵、办公、私聊等术语定义 | 现状 |

## 二、设计与机制（跟踪，可推送）

| 文件 | 一句话用途 | 状态 |
|---|---|---|
| [OFFICE_MODE.md](OFFICE_MODE.md) | 办公任务生命周期、上下文、沙箱、回传 | 现状 |
| [LOCAL_CHAT_PRIVATE_KERNEL_DESIGN.md](LOCAL_CHAT_PRIVATE_KERNEL_DESIGN.md) | 私聊内核 v2：状态机、steer、wait、记忆、配置 | 规划（未跟踪；含本机路径，是否公开待确认） |
| [LOCAL_TTS_ENGINE_SPEC.md](LOCAL_TTS_ENGINE_SPEC.md) | 本地引擎目录、`engine.yaml` 字段、加语言/引擎步骤、已接入链路 | 现状 |
| [COMPUTER_USE_DESIGN.md](COMPUTER_USE_DESIGN.md) | Computer Use 扩展设计与工具池 | 现状（设计） |
| [PLUGIN_SYSTEM.md](PLUGIN_SYSTEM.md) | 插件系统架构、权限、生命周期 | 现状 |
| [PLUGIN_DEV_GUIDE.md](PLUGIN_DEV_GUIDE.md) | 插件开发完整 API 参考 | 现状 |
| [PLUGIN_AI_BOUNDARIES.md](PLUGIN_AI_BOUNDARIES.md) | 插件 AI 安全边界 | 现状 |
| [frontend-development-guide.md](frontend-development-guide.md) | 前端开发技能指南 | 现状（通用规范） |

## 三、内部资料（`internal/`，仅本地）

| 文件 | 一句话用途 | 状态 |
|---|---|---|
| [项目全模块审查-20261104.md](internal/项目全模块审查-20261104.md) | 当前权威口径 | 现状 |
| [日语语音与翻译路线实测-统合-20261104.md](internal/日语语音与翻译路线实测-统合-20261104.md) | 日语语音路线结论 + 三份原始实测附录 | 现状（实测） |
| [TTS_DEPLOYMENT_AND_INTEGRATION_PLAN_20261103.md](internal/TTS_DEPLOYMENT_AND_INTEGRATION_PLAN_20261103.md) | TTS 部署与接入规划稿 | 规划 |
| [PSYCHE_PLAN.md](internal/PSYCHE_PLAN.md) | 心灵改造总方案 | 规划 |
| [PSYCHE_TASK_LAYER_DESIGN.md](internal/PSYCHE_TASK_LAYER_DESIGN.md) | 心灵派单给办公的契约与实施进度 | 现状（台账） |
| [OFFICE_AGENT_IMPROVEMENT_PLAN.md](internal/OFFICE_AGENT_IMPROVEMENT_PLAN.md) | “心灵→办公”改造路线图 | 规划 |
| [FORUM_INTEGRATION_RESEARCH_20261103.md](internal/FORUM_INTEGRATION_RESEARCH_20261103.md) | 论坛接入调研（功能默认关闭） | 规划 |
| [OMNI_LOCAL_MODEL_PLAN.md](internal/OMNI_LOCAL_MODEL_PLAN.md) | 全模态模型池 + 本地按需加载方案 | 规划 |
| [Qwen工具调用选型与本地部署实测_20261104.md](internal/Qwen工具调用选型与本地部署实测_20261104.md) | 8GB 卡上的 Qwen 工具调用选型依据 | 现状（一次性实测） |
| [LTP9_AUTHOR_DISCUSSION.md](internal/LTP9_AUTHOR_DISCUSSION.md) | LTP9 对接结论 + 适配回交说明（已合并原 ADAPTATION_SUMMARY） | 现状（交接记录） |

## 四、历史留档（`archive/`，仅本地）

2026-11-05 已清空：14 份一次性过程记录（4 份交接、本地聊天真机调试、ISSUES tracker、DSH/B 站行为解析、办公循环研究）在核对确认结论已由审查文档覆盖后删除；3 份翻译实测与版本对账/心灵审计/工作区体检已分别并入《日语语音与翻译路线实测-统合》附录 A/B/C 与《项目全模块审查》§九/§十/§十一。删除前均为未跟踪文件，git 无历史，磁盘不再保留。

## 五、本地保留的原因与找回方式

- **原因**：`internal/` 与 `archive/` 含本机绝对路径、备份位置、`api_key_hash`、内网地址、真机实测数据或未定稿的规划；这些不适合出现在远端仓库。
- **磁盘上仍在**：忽略只影响 git 索引，不会删除文件；目录照常可读。
- **查历史版本**：曾跟踪过的文件用 `git log -- <旧路径>` / `git show <commit>:<旧路径>` 取回；从未跟踪过的文件（例如 11-03 之后新增的未提交文档）git 里没有历史，只有磁盘副本。
- **确认忽略来源**：`git check-ignore -v <路径>` 会打印命中的 `.gitignore` 行。
- **不要把 `internal/` 加回索引**：需要公开时先脱敏，再复制到根目录的公开文档，而不是取消忽略。

## 六、口径约定

- **单一权威**：状态/剩余事项只认《项目全模块审查-20261104.md》；其他文档如与它冲突，以它为准。
- **历史不改写**：公开文档不回改历史结论；内部过程记录在核对后直接清理（见 §四），需要追溯时以权威文档中的引用为准。
- **行为引用**：写具体行为时给文件与行号；查不到就写“待确认”，不补想象。
- **月华文档不在此目录**：`月华论坛-API统合与适配说明.md`、`给月华开发者的变更通知.md` 在另一个仓库 `F:\Web\docs\`，本仓库不收录。

## 七、本轮核对与补缺（2026-11-05）

- **已移除 `proto/` 与 gRPC**：`proto/`、`build_proto.ps1` 已删除；`go.mod` 不再含 `google.golang.org/grpc`，`go list -deps ./cmd/agent` 无 grpc 依赖。README 目录树与通信技术栈已同步。
- **启动目录**：运行时路径统一为 `./YaraFlow/...`（[config.go](../internal/config/config.go#L416)、[auth.go](../internal/webui/auth.go#L27)），必须在 exe 所在目录（YaraFlow 的上一级）启动；在 YaraFlow 目录内启动会生成嵌套 `YaraFlow/YaraFlow/`（已被 `.gitignore` 拦截）。
- **TTS/语音链路**：实际能力、语言选择、群语音条与翻译入口已补进 [LOCAL_TTS_ENGINE_SPEC.md](LOCAL_TTS_ENGINE_SPEC.md) §8。
- **内部资料机制**：`internal/` 与 `archive/` 仍为本地保留，规则见 §五；本轮未改变机制，只精简内容。

## 已知问题

- `adr/` 有两组重号：`001-emotional-memory` 与 `001-memory-time-precision`、`006-weather-plugin` 与 `006-extension-module-system`。未改名，避免破坏已有引用；按文件名检索即可。

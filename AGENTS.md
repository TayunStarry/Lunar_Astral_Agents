# 星月智能 · 开发入口

> 面向维护者的规范入口：框架定位、系统地图、目录边界与硬边界。细则在 `.trae/rules/` 与 `local_data/references/dev/`；文档只描述当前实现，参数与默认值以代码常量和 `local_data/config/*.yaml` 为准。

## 框架定位：Lunar Harness Flash

`Lunar Harness` 是本项目的组织框架名；`Flash` 是设计取向——轻量上下文密度 + 快速上下文交接。

月枢统一推理架构（Selenode Unified Inference Runtime，自编译 `Selenode`）在进程内承载 LLM / VLM / 嵌入 / ASR / 图像 / 音乐与三套 TTS。引擎按智能体保存**完整上下文 KV 快照**（提示词 + 已生成 token），快照统一放在 `cpp/kvstore` 仓库（内存层 + 可选 SSD 块层）；模型卸载只释放显存、条目原地保留，同模型再次装载直接命中。因此 `Flash` 指：

- **轻**：上下文按需注入，不靠常驻无关内容换缓存命中。
- **快**：智能体互调、模型切换从已有上下文末尾继续，不重复 prefill；A 智能体等 B 智能体返回后直接续算。

对设计取舍的约束：

- **上下文预算**：按需注入，不把整库记忆、全部历史或完整大文件一次性塞进上下文。
- **避免冗余注入**：同一资料只保留一个句柄；检索结果先去重再交给模型。
- **按需加载**：大文档先给目录与摘要，需要时定向读取；工具结果返回结构化字段与句柄，不整篇回灌。
- **缓存口径**：上下文缓存是调度的一等原语；新增链/智能体必须让上下文可命中，不得以降低命中率换取密度。

## 系统地图

| 模块 | 位置 | 职责 |
|---|---|---|
| 主程序 | `subsystem/lunar_harness/`（`module LunarSubsystem/LunarHarness`） | 唯一宿主：调度、人格回合、HTTP/WS 服务、资源库、控制台、工具与前端承载 |
| 推理运行时 | `subsystem/selenode_runtime/`（`module LunarSubsystem/SelenodeRuntime`） | 独立 Go 模块：统一推理后端、模型调度、推理端点、缓存观测与宿主端口 |
| 原生内核 | `subsystem/selenode_runtime/cpp/` | C++ 源码：`kernel`、`foundation`、`operator`、`channel`、`image`、`model`、`kvstore`、`abi`、`media`；公开头集中在 `cpp/include/`；第三方代码与许可证登记在 `subsystem/assets_embed/assets/licenses/PROVENANCE.md` |
| 前端与资源 | `subsystem/assets_embed/assets/` | 页面（`clients/`）、共享前端库与设计令牌（`frontend/`）、提示词（`prompts/`）、配置、图标与许可证 |
| 构建 | `subsystem/lunar_build/` | `runtime-go.ps1`、`runtime-kernel.ps1`、`runtime-native.ps1`、`runtime-ffmpeg.ps1`、`android.ps1`；构建产物集中在 `out/`（`kernel`、`next`、`ffmpeg`、`android`、`android-app`、`gradle-cache`、`logs`） |
| 产品源码 | `subsystem/` | 产品发布核心源码目录；禁止任何 Python 内容；任何编译产物不得版本追踪 |
| 用户数据 | `local_data/` | 用户数据与运行时数据专属目录：`engine/`、`models/`、`package/`、数据库、媒体、`config/`、`references/`；禁止 Python；用户资源文件不追踪 |
| 脚本开发目录 | `environment/test/` | 项目所有非正式流程、非 Python 脚本的统一存放目录：测试探针、调试与批处理脚本、临时开发脚本、测试程序、缓存与 issue 规格；整体不追踪 |
| 训练环境 | `environment/training/` | 模型训练与数据集统一目录，唯一允许 Python 的目录；`projects/priori_routing/` 承载 Priori-Routing 1 开发训练，`docs/priori_routing/` 承载其项目文档与迭代关系；整体不追踪 |
| 版本管理器数据 | `.update/` | 版本管理器唯一专属数据目录：状态、缓存、锁、下载、备份、`packages/` 与 `ledger.json` 全部集中于此 |

## 硬边界

### 推理边界

只有 `protocol/agentbase` 能发起模型推理；`agents/<Name>/` 是唯一承载模型调用的单元；`chain/`、`engine/`、`server/`、`executors/` 不得构造模型请求、解析流式输出或持有 `StreamRequest`。链只负责编排与调用智能体；引擎需要模型能力时声明函数钩子，由装配层注入。完整条款、豁免清单、自查命令与新增智能体清单见 [agent-chain-boundary.md](.trae/rules/agent-chain-boundary.md)。

### 月枢统一推理架构

- 统一推理运行时是**独立 Go 模块**：`subsystem/selenode_runtime/`，一个进程内后端承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐与三套 TTS。
- **宿主与单向依赖**：`lunar_harness` 是唯一宿主，引用并链接 `selenode_runtime`，共享 `selenode_runtime.dll`、`selenode_kernel*.dll` 与模型算子基建。运行时**不得** import `LunarSubsystem/LunarHarness/...` 或任何宿主产品包；运行期需要的通用宿主能力收敛在 `selenode_runtime/host` 端口层（日志、数据根目录、服务地址、任务进度、媒体句柄登记、直驱入口、推理实况），由宿主装配层注入。路由、工具副作用、人格、会话协议属于宿主，不写入通用 `ht_chat` 的产品条件分支。自查：在运行时模块内执行 `go list -deps ./... | Select-String LunarHarness` 应无输出。
- **端点归属**：推理端点登记在 `selenode_runtime/endpoints/routes.go`，处理器在 `selenode_runtime/httpapi`、`broadcaster` 等运行时包；宿主 `server` 只登记路由，不自行拼模型请求。协议⇄引擎适配层（`StreamRequest` → 引擎请求、引擎输出 → `Reply`、思考分流、图像地址补全）属于宿主 `engine/selenodebridge`。其他模块只允许调用这些包，不得在 `server/`、`engine/` 其他地方另写模型调用机制。
- **主库与内核**：主库为 `local_data/engine/selenode_runtime.dll`，承载 LLM / VLM / ASR / 嵌入 / 图像 / 音乐 / 三套 TTS / 歌词对齐 / 人声分离与媒体转码；对外统一为 `cpp/include/selenode_runtime.h` 的 `ht_*` C ABI，运行依赖为 `selenode_kernel*.dll` 系列。GPU 后端在 `ht_init` 时探测一次（CUDA → CPU），结果进程内固定；内核只构建 CUDA 与 CPU 两套后端。
- **引擎运行工具**：`local_data/engine/ffmpeg/` 存放 FFmpeg/FFprobe（媒体层以子进程调用）；`local_data/engine/7zip/` 存放 `7z.exe` / `7z.dll` 及许可证与说明（版本管理器静默调用，用于分卷校验、解压与打包；7-Zip 运行文件由 ModelScope 模型仓库分发）。
- **模型清单**：由 `local_data/config/models.yaml` 声明，`selenode_runtime/config` 解析（`id` / `kind` / 模型与权重路径 / 上下文与采样参数）。
- **构建部署**：内核由 `runtime-kernel.ps1` 构建并部署，主库由 `runtime-native.ps1` 构建并部署；`lunar_harness/build.ps1` 按需调用原生入口并把产物部署到 `local_data/engine`。

### KV 上下文驻留

- 每个智能体的模型请求必须携带稳定的 `Agent` 标识（由 `protocol/agentbase` 注入为原生引擎的 `cache_key`）；显示名只作兜底，同一智能体的标识不得漂移。
- 原生层按「模型指纹 + Agent 标识」保存快照：模型文件、上下文长度、KV 量化、FlashAttention 一致时才可复用；快照包含提示词与已生成 token。前缀复用按**最长公共前缀**进行；带图请求额外按媒体嵌入指纹比对（同一帧序列才可复用）。
- 快照只有一份仓库：`subsystem/selenode_runtime/cpp/kvstore`。`cache_priority` 为 `0` 时只在同一标识的连续调用内复用现场上下文，`>=1` 才进全局仓库、可跨模型切换恢复。模型卸载只释放显存，条目留在仓库；`ht_shutdown` 清空仓库与热点名单，随后的 `Init` 从冷状态开始。
- KV 内存预算只有一处：kvstore 策略的 `ram_mib`（默认 4096 MiB），由 `kvcache` 在引擎启动时统一下发；`models.yaml` 不包含按模型的 KV 预算。仓库按「优先级 → LRU」在全库范围选择受害者，`0` 关闭快照。
- 持久化同样由仓库统一管理：`ssd_dir` + `ssd_mib`（默认 `local_data/database/kv` / 8192 MiB）；字节以内容寻址块存放（`blocks/<sha前两位>/<sha>`），每份快照一份 manifest（`entries/<owner>-<key>.man`），用「临时文件 + rename」原子提交；启动 sweep 回收孤儿块；目录本身就是索引，无需旁挂元数据文件。
- 通道不得自行按目录或文件数做预算；`policy.min_capture_tokens` 是唯一准入门槛。只支持整段写文件的通道也必须走「临时文件 → 切块入 CAS → 删除临时文件」。
- 引擎会话缓存（kernel 的 `ConversationCache` / `ConversationSpill`）复用同一仓库：kernel 只认 `kernel/core/spill_store.hpp` 的 `SpillStore` 端口（`put/take/list/drop/temp_path/owner`），实现类为 `selenode::kvstore::SpillStorage`（`cpp/include/kvstore/kv_spill_store.h`）；SSD 层、LRU 与清理器只有仓库一份，端口不得在 kernel 内二次自建目录或预算。会话条目在 manifest 的 `meta` 中带 `SPM3` 桩（cvec / loop_key / 字节 / 检查点），仓库只存不解释。
- 唯一例外：`ConversationCache` 的 RAM 驻留预算（`--conversation-cache-mib`，未给出时按空闲内存自动计算）属于它自己，因为那是活的分片设备张量而非可搬运副本；它挤出的会话经 `set_evict_sink` 交给上面的 SSD 通路，不另开 kvstore 预算。
- KV 写入必须是**索引式**（`set_rows` + 每步只换索引内容、不换张量形状与地址），读取用 `flash_attn_ext`；`kv_len` 按 256 对齐到真实长度，工作区在模型句柄内复用（`Context::reset`）。图节点属性逐 token 稳定，CUDA graph 才能捕获整步。
- 链与智能体不得自行拼接或缓存模型请求来模拟上下文连续性；连续性只由引擎快照与 `protocol/agentbase` 提供。
- 存删决策统一在 `cpp/kvstore`（仓库 + 策略），观测面独立：原生侧 `ht_kv_stats` / `ht_kv_inventory` / `ht_kv_policy_*`，`ht_chat` 响应回传 `kv_cache`；Go 侧 `selenode_runtime/kvcache` 负责策略下发、200ms 观测轮询与 `local_data/database/db/kv_catalog.db` 目录对账。目录不可用只丢可观测性，不阻止推理。

### 文本、记忆与迁移

以下约束全局生效，完整判据见 [development-constraints.md](.trae/rules/development-constraints.md)：

1. **文本截断与分段读取**：默认禁止未经授权的截断与静默截断；承担信息传递功能的文本完整传输；仅平台/协议硬限制可在对外发布出口限制并注明依据。模型上下文可用预算不足且任务需要理解长文时，允许采用分段/分页读取：存储保留完整原文，片段必须带句柄、本次区间、总量与续读锚点，模型按段读取并记录要点后再汇总，不得用省略号丢弃中间内容。记忆轮转与人格窗口治理的有损压缩属于已授权例外，只能作用于记忆库或模型窗口，不得改写用户可见原文与持久化缓存，且必须写日志。
2. **记忆**：跨轮语义记忆统一写入 `engine/memory`，不建第二套存储；记忆是「印象」而非数据库，允许模糊、有损、丢弃；轮转入库单条硬上限 256 字，由存储层拒绝、不静默截断。窗口治理、轮转管线与运行时消息细则见 [life-chain-memory.md](.trae/rules/life-chain-memory.md)。
3. **迁移与兼容**：升级方向唯一——代码适配当前实现，不保留旧格式兼容分支、字段别名、双写双读、版本嗅探与历史包袱注释。数据迁移用一次性外部脚本，脚本不入仓库、不进启动流程；记忆库磁盘布局由 `engine/memory/migrate.go` 校验并一次性迁移。
4. **语言与依赖**：产品交付代码使用 Go / TypeScript / JavaScript / HTML / CSS / C++ / Java（Android），构建脚本使用 PowerShell / CMake / Gradle；Python 仅允许用于产品开发与模型训练，且只能存在于 `environment/training/`，`subsystem/`、`local_data/`、`environment/test/` 与发布环节禁止 Python；前端依赖只用仓库内本地资源，禁止外部 CDN。

### 目录与版本边界

- **`subsystem/`**：产品发布核心源码目录，禁止 Python；编译产物不得版本追踪。
- **`local_data/`**：用户数据与运行时数据专属目录，禁止 Python；用户资源文件不追踪（`config/` 与 `references/` 保留追踪）。
- **`environment/test/`**：项目所有非正式流程、非 Python 的各类脚本（测试探针、调试与批处理脚本、临时开发脚本、测试程序、缓存与 issue 规格）的统一存放目录，只允许非 Python 内容，整体不追踪。
- **`environment/training/`**：训练环境与数据集统一目录，承载 Python 引擎、虚拟环境、基座与训练权重、数据集及项目文档，按功能结构化分类；全项目 Python 内容只能存在于本目录，整体不追踪。
- **`.update/`**：版本管理器唯一专属数据目录，版本更新与打包发布的全部数据统一放在这里。
- 完整判据见 [development-constraints.md](.trae/rules/development-constraints.md)。

## 规范索引

| 文件 | 适用范围 |
|---|---|
| [development-constraints.md](.trae/rules/development-constraints.md) | 截断、记忆存储、版本迁移、语言与依赖（全局） |
| [agent-chain-boundary.md](.trae/rules/agent-chain-boundary.md) | 智能体、链、模型调用与推理端点边界 |
| [life-chain-memory.md](.trae/rules/life-chain-memory.md) | 记忆写入、窗口轮转、运行时消息 |
| [life-events.md](.trae/rules/life-events.md) | 生活事件触发、概率、话题延续、饭点槽位与内容边界 |
| [backend-development-guide.md](.trae/rules/backend-development-guide.md) | `subsystem/lunar_harness/**/*.go` 文件组织、端点、日志与测试 |
| [frontend-development-guide.md](.trae/rules/frontend-development-guide.md) | `assets_embed/assets/clients` 与 `assets_embed/assets/frontend` 页面开发 |
| [prompt-authoring.md](.trae/rules/prompt-authoring.md) | 提示词文件、占位符与内容边界 |
| [git-commit-message.md](.trae/rules/git-commit-message.md) | 提交信息风格、分组提交与推送边界 |

## 项目流程约定

- **Issue tracker**：问题与主题以本地 markdown 维护在 `environment/test/specs/` 下，见 [issue-tracker.md](local_data/references/issue-tracker.md)。
- **Triage labels**：默认标签词表为 `needs-triage` / `needs-info` / `ready-for-agent` / `ready-for-human` / `wontfix`，见 [triage-labels.md](local_data/references/triage-labels.md)。
- **领域文档**：领域术语、阅读路径与架构决策约定见 [domain.md](local_data/references/domain.md)；系统机制细节见 [开发文档](local_data/references/dev/README.md)。

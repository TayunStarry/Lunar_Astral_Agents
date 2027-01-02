# 星月艺术工坊（Lunar Art Studio）

与 `Lunar_Harness` 平行的独立节点式艺术创作桌面应用：Go 后端（仅额外引入 `gopkg.in/yaml.v3` 解析项目统一模型配置）+ 内嵌原生 ES Modules 前端，不引用 `LunarHarness` 的任何 Go 包，不依赖前端构建链或外部 CDN。视觉与交互参考 ComfyUI 的节点范式：每个节点只承担一项业务，能力通过通用节点自由拼接。

最新一轮完成**统一产出目录规范、历史资源迁移与视频首帧封面**（2027-01-02）：`local_data/multimedia/generated/` 统一为五类产出目录——`images/`（图像：月华直出图像、超分、框选修改/比例调整/长图拼接结果）、`music/`（音乐与配音：单曲与 TTS WAV）、`videos/`（视频成片：视频生成与故事成片）、`mv/<作品名>/`（音乐 MV 作品夹）、`performances/<作品名>/`（演出作品夹）；宿主 `engine/multimodal`（默认写入 `images/`，`OutputSubdir` 支持 `mv/<作品名>` 多层作品目录）、`agents/Musician` / `selenode_runtime/musicgen`（单曲写 `music/`、MV 写 `mv/<作品名>/`）与 Art Studio（`mv.go` / `performance.go` / `tts.go`）全部对齐。历史 635 个产出文件与 16 个作品夹已一次性迁入规范目录，句柄库 URL / blob_path、缓存与项目库路径同步改写（迁移清单保存在 `environment/test/multimedia-migrate/last-migration-manifest.json`，脚本不入产品仓库）；旧版人声分离派生目录 `multimedia/separated` 经核查并非作品产出目录、无资源库读取方，9 个遗留歌曲子夹（29 MB）已清理，运行时 `/agent/audio/separations` 改写入派生缓存 `local_data/cache/separated`，不再混入资源库画廊。前端视频资源首帧封面：新增 `GET /api/library/thumb/<rel>` 用 ffmpeg 抽取首帧并缓存到 `local_data/cache/art-studio-thumb`，`LibraryEntry.poster` 下发封面地址；创作画廊视频卡片、视频播放弹窗、项目文件视频预览与 `video.preview` 节点均展示真实首帧，不再显示黑色占位/黑屏。验收脚本 `test-ui-media-layout.mjs` 12 项通过（真实 exe + 真实视频 + 真实 ffmpeg 抽帧）。

上一轮新增**框选修改（局部指令修改）能力**（2027-01-02）：新增单一职责节点 `image.region_edit`（分类图像，输入 `model, image, prompt?`，输出 `IMAGE / NUMBER(宽) / NUMBER(高) / RATIO`）与模板「局部框选修改」`region-edit`（4 节点 3 连线：模型加载器 + 图像素材 → 框选修改 → 图像预览）。节点内置「框选编辑器」模态框：在缩进面板内的原图上真实拖拽新建选区、移动选区、拖 8 个手柄缩放，实时显示像素坐标、占比、裁切/输入/羽化规划；填写针对选区的修改意见（或由上游 `prompt` 文本端口提供）并可调「上下文范围」（选区外参考画面占比 0–100%，默认 40%）。执行链路为纯前端 Canvas 编排的「裁切 → 指令编辑 → 只贴回选区并羽化」：`region-edit.js` 把归一化选区换成像素矩形，按上下文外扩出裁切框、不足 384px 向四周补足且始终覆盖选区，再在 1024px 上限内枚举 **128 对齐**候选（对齐 Qwen Image 2.1 的 2×64 潜空间与 Z-Image 的 16 对齐，宿主不再改写请求尺寸）选宽高比失真最小且贴近基准缩放的工作尺寸；裁切图以 `ephemeral:true` 提交 `/api/run/image`（不落盘、返回 `b64_json`），指令编辑模型用「请按要求修改这张图片：…。只改动需要修改的部分，其余内容、构图、角色与画风保持原样。」措辞（普通图生图模型改用另一套措辞），支持指令编辑的模型（`capabilities.instructionEdit` 或 `strength:false`）不发送 `strength`；返回的局部结果缩回裁切框后只取选区矩形像素，选区边界权重为 0、向内按选区短边 5%（4–24px）做 smoothstep 羽化混合回原图，选区外像素逐字节保持原图，最终整图 PNG 经 `/api/library/save-image` 存入资源库并输出（元数据记录 `selection / crop / modelInput / feather / modelId`）。同时 `node-fields` 的 `range` 字段支持 `data-range-digits` 与 `data-range-suffix`（上下文范围显示 `40%` 整数百分比），模态框 `.region-edit-card` 新增配套样式（选区框遮罩、8 向手柄、坐标标签、实时规划信息）；节点自身不再内嵌结果图片（图片展示统一交给下游「图像预览」节点）。同轮整理**工作流模板弹层布局**：模板菜单由单列长列表改为**分组两列卡片弹层**（`templates.js` 导出 `TEMPLATE_GROUPS`：图像创作 4 / 音乐与配音 5 / MV 与演出 3 / 视频生成 3，未分组模板自动归入「其他」；`story-fl2va` 带「推荐」徽标，卡片含图标、名称、两行简介与悬停完整说明），头部固定显示标题与模板总数，分组标题滚动吸附；列表区限制在视口高度内并支持纵向滚动（细滚动条 + `overscroll-behavior: contain`），点击外部或按 Esc 关闭；≤700px 窄屏改为单列并固定铺满视口宽度（左右各留 10px），15 个模板全部可达。当前共 **15 个模板、42 个节点**。

上一轮修复**独立应用窗口启动竞态（127.0.0.1 拒绝连接）**（2027-01-02）：窗口生命周期从「msedge.exe 直接子进程（启动器）退出」重构为「本应用 profile 的 Chromium 主进程存亡」。新增 `window_lifecycle.go`（纯逻辑状态机 + 观测器：启动宽限 3s、关闭宽限 3s、启动器存活最长等待 30s）、`window_profile.go`（`--user-data-dir` / `--type=` 命令行解析）、`window_process_windows.go`（Toolhelp32 + `NtQueryInformationProcess` 读取进程命令行，枚举与清理 profile 主进程）及 `window_lifecycle_test.go` / `window_profile_test.go`；`window_windows.go` 改为启动器退出后继续按 profile 主进程集合判定，Edge compat relaunch（`--edge-skip-compat-layer-relaunch`）或向已有同 profile 实例交接导致启动器先退出时不再误关后端；用户关闭最后一个窗口后经关闭宽限（约 3s）优雅退出；后端成功占有端口后会先清理同 profile 的残留旧窗口进程（上次异常退出 / 强制结束留下的错误页窗口）再拉起全新窗口；浏览器主进程始终未出现时回退系统默认浏览器并保持后端常驻。

本轮之前最新一轮新增**分镜故事视频默认叙事工作流（FL2VA 首尾帧 + TTS 配音 + BGM）**（2027-01-02）：新增 5 个单一职责节点 `story.plan`（剧本 → AI 自动拆分镜或本地解析 `关键帧N/台词N/动作N`）、`story.keyframes`（AI 图像模型逐张生成 N+1 个关键帧，或手动连接成品帧1…5）、`story.fl2va`（按镜头逐段调用默认 FL2VA 首尾帧生成静音视频）、`story.voice`（按分镜台词逐句 TTS 配音并携带镜头序号）、`video.compose`（多段视频硬切拼接 + 配音按镜头起点对齐 + BGM 循环淡入淡出混音导出 H.264/AAC MP4）；后端新增 `/api/video/compose` 与 `video_compose.go`；新增第 12 个模板「分镜故事视频（FL2VA + TTS + BGM）」`story-fl2va`（12 节点 13 连线，默认推荐叙事工作流）。（接入框选修改模板后共 15 个模板、42 个节点。）

上一轮接入**本地视频生成工作流（MiniMax-H3）**（2027-01-02）：新增 `/api/run/video` 后端与「视频生成」「视频预览」节点，支持 FL2VA 图生视频（首帧 / 尾帧）与 Ref2VA 角色参考图 / 参考音频对白视频、两段式 Hires 精修、最多两组参考图与参考音频输入，Selenode 返回的 MJPEG AVI 自动转码为 H.264/AAC MP4 并保留原件；新增「本地视频生成（图生视频）」与「角色参考视频（Ref2VA 对白）」两个模板（接入分镜故事模板后共 14 个模板、41 个节点）。模型目录与下载由 `Lunar_VersionManager` 的 `minimax-h3` / `minimax-h3-ref2va` 条目提供（视频生成槽位，各 5 个文件：FL2VA / Ref2VA 主模型、共用 Qwen3-VL-32B Q4_K_M 文本编码器、视频 VAE、音频 VAE、3D 潜空间放大器），`local_data/config/models.yaml` 已补 `video_upscaler` 与 `studio.capabilities.video` 参数。

上一轮完成**首条产品全景视频 BGM 重混与工作流教学视频成片**（2026-12-29）：《Lunar 产品全景：从本地内核到艺术创作》按反馈把背景音量从 `0.22` 降至 `0.12` 重新导出，成片归档于 `local_data/multimedia/generated/performances/Lunar 产品全景：从本地内核到艺术创作-2/`（24 句 · 5 幕 · 4 次转场 · 4:34 · 1280×720 30fps，旧 0.22 版保留在无后缀作品夹）；同时按标准演出流程产出第二支完整教学视频《从零开始，搭建一条属于你的创作工作流》（26 句 · 4 幕 · 3 次转场 · 16 张讲解配图 + 3 张转场 CG · 4:43 · 1280×720 60fps · BGM《星图之下》`volume = 0.10`），讲解如何从空白画布用真实节点跑通「文本输入 → AI 作词 → 歌曲生成 → 音频预览」最小闭环，再接歌词对齐、MV 分镜规划、MV 分镜画面、人设库与音乐 MV 生成升级成 MV，并覆盖 11 个模板、导出 / 导入工作流 JSON 与作品自动归档，见 `local_data/multimedia/generated/performances/从零开始，搭建一条属于你的创作工作流/`（HTML + MP4 + 独立 `cover.png` + `策划论证与内容剧本.md`）。

上一轮完成**星月谢幕海报片尾与演出视觉布局升级**（2026-12-29）：片尾改为与整体视觉统一的深紫星轨谢幕海报（品牌胶囊、正式标题、副标题、收束金句、道别语、下期预告、CAST 出演名单与角色定位，右侧三人全身比心无圆框无裁切，底栏品牌落款、`END · 本期完` 与再看一遍按钮），HTML 播放器与 Canvas 录制双端一致；讲解配图 visualZone 在讲解室 / 圆桌 / 访谈三个场景统一扩为 `x=0.525 / y=0.062 / w=0.462 / h=0.655`（右延至 98.7%、位于主持之下），配图改为浅色底 `contain` 完整展示并附底部居中说明胶囊；主持站位安全边距 `4.2%` 并按 Q 弹最大过冲 `1.30×` 预留边界，最左侧月华不再贴边或出画，主持渲染层级始终高于配图。

上一轮完成**演出资源 HTTP API 引用、独立主题封面与字幕/转场视觉升级**（2026-12-28）：演出静态资源统一以 `subsystem/assets_embed/assets/performance/` 为唯一来源（18 张 `.webp` 背景、3×24 张 `.webp` 主持动作帧 `lunar-frames / crystal-frames / yutong-frames`、13 首安全文件名 `.ogg` BGM），`go:embed` 后 `Lunar_ArtStudio.exe` 由 340.11 MiB 降至约 41.8 MiB；作品构建不再向作品夹复制内嵌背景 / 动作帧 / 预生成 BGM，`show.json` 与 `performance.html` 全部以 `/api/performance/background|asset|bgm/...` 引用（仅逐句 TTS、生成配图、转场 CG、自定义背景、本地 BGM、录制视频与封面写入作品夹）；每次产出额外生成独立 1280×720 主题封面 `cover.png`（前端画布按首幕背景 + 出演主持比心帧 + 正式标题合成，后端在未提供时按主题资源兜底）并在预览节点展示；转场画面移除「TRANSITION · 转场」kicker 与「转场 N」兜底标题；对话框与字幕不再显示角色定位标签（如「元气甜心主播」），正文改为按句长自适应语速的打字机逐字出现（HTML 播放器与 Canvas 录制一致，句中带输入光标、句尾完整显示并消失）。同时 `assets/performance/music` 中 7 个不规范文件名已重命名为 ASCII 安全名并同步 `manifest.json`，`backgrounds/manifest.json` 的 `assets.pattern` 修正为 `.webp`，`hosts/manifest.json` 补充 `frame_dirs` 与 WebP 帧格式。最新正式红月亮作品《月亮为什么有时候是红色的？》见 `local_data/multimedia/generated/performances/月亮为什么有时候是红色的？-2/`（HTML + MP4 + 独立 `cover.png`；全流程 e2e 31 项通过）。

上一轮能力延续保留：**演出图层置顶强调、背景预留位落位与片尾大比心**：主持强调采用「图层置顶 + 透明度」——所有主持保持等大 `scale=1`，仅当前发言者图层置顶（`z-index:4`，不透明）并触发一次独立 Q 弹，其余主持保持 `opacity:.68` 且不置顶，切句/说完立即恢复原图层顺序；`/api/performance/catalog` 在 16:9 背景布局中提供 `overlay_zones / protected_zones / visualZone / visualZoneKind / visualZoneLabel`，`show.json` 每幕带 `backgroundSource`（`embedded` / `custom`），讲解配图优先精确落入背景预留展示面（讲解室核心大屏 `display_screen`、圆桌白板 `whiteboard`、访谈留白墙 `info_wall`），无展示面或自定义生成背景回退右上浮动卡；`perf.visuals` 支持「场景背景来源」下拉（默认 `embedded` 使用内嵌背景包并跳过场景背景生成，可选 `generated` 调用图像模型生成覆盖背景）；片尾谢幕卡不套圆形头像框，直接放大展示透明全身比心动作帧 `c13_heart`（HTML 与 Canvas 录制一致）。

能力延续保留：**演出资源全链嵌入与 Q 弹动效升级**：主持动作帧（72 张 WebP）、16:9 背景包（6 场景 × 3 风格共 18 张 WebP + 站位清单 `manifest.json`，保留全比例布局数据）、预生成 BGM（13 首 OGG，内嵌 ASCII 安全文件名 + `manifest.json` 保留可读展示名）与语瞳参考音色统一位于 `subsystem/assets_embed/assets/performance/` 与 `assets/voice/`，经 `go:embed` 随 `Lunar_ArtStudio.exe` 打包，运行期不再读取 `environment/resource`，可执行文件复制到无源码、无资源目录的干净 Windows 目录可直接启动；`/api/performance/catalog` 下发背景清单与 16:9 单/双/三/多人站位布局，前后端按同一套关键词/轮转规则自动匹配场景背景与主持站位（显式视觉背景仍优先），HTML 播放器与 Canvas 录制共用该布局；动作帧切换由持续平滑脉动改为每次进入新台词/新动作触发一次的阻尼弹性回弹缩放（0.56s、明显过冲与回弹），口型帧交替只换帧不重复触发。该体系以 `subsystem/assets_embed/assets/performance/` 内嵌的星月科普局三人（月华 / 琉璃 / 语瞳）透明动作帧、音色与完整人设设定为基底，新增「演出」分类 9 个单一职责节点（`perf.hosts / perf.brief / perf.search / perf.script / perf.voice / perf.visuals / perf.bgm / perf.generate / perf.preview`）与第 11 个模板「演出视频自动生成」（12 节点 16 连线），覆盖 话题素材 + 可选指定图片 → 主持团 / 联网检索 → 三人姐妹式演出剧本（明确剧情推进、冲突互怼、转场数量与最后 2–3 句谢幕收束）→ 逐句角色专属 TTS 配音 → 场景背景 / 讲解配图 / 转场 CG → 预生成 / 动态合成 / 现成 BGM → 动态对话框或字幕呈现 + 固定 `3.6s`「本期完」片尾谢幕卡（收束金句、主持团比心头像、道别互动、BGM 淡出）的 HTML 演出视频或浏览器实时录制视频；作品统一归档到 `local_data/multimedia/generated/performances/<作品名>/`。补全语瞳（元气甜心主持，音色 `subsystem/assets_embed/assets/voice/yara-flow-template.wav`）的完整人设。同时新增宿主联网检索接口（`/web-search/` → Art Studio `/api/web-search`）、`/api/run/tts` 的 `ephemeral:true` 临时逐句配音与统一演出作品归档接口 `/api/performance/build`。

上一轮完成能力延续保留：**MV 分镜资源去重**（`mv.shots` 调用图像接口时携带 `ephemeral:true`，宿主以 `b64_json` 返回临时图像、不写入 `generated/images`；分镜统一由 `mv.generate → /api/mv/build` 在作品文件夹中保存唯一一份 `shot-XX`，同时在作品/歌词/时间轴/`mv.html` 不变的前提下消除资源库两份相同分镜图）、**独立「人设库」节点与工作流驱动选角**（`persona.library` 作为纯提供者输出宿主 `engine/persona` 统一人设库全量数据与可选人设需求，内置 月华 / 琉璃 / 语瞳、通用基础 通用-女 / 通用-男、自定义角色均可按文本与格式自动调用，`image.generate` / `mv.storyboard` / `mv.shots` 根据画面描述、歌词或需求文本自动判断角色与全尺寸/Q版/合照格式，不再让用户手动勾选指定角色）、**TUI 总览排版重排（Astral Deck）**（将「创作进度」子区整合进「当前活动」面板内部，优化宽/窄窗口及 KPI 列数自适应）。

上一轮完成能力延续保留：**歌曲 MV 全流程模板**（新增第 10 个模板「歌曲 MV 全流程」`full-mv`，现已接入独立人设库节点为 14 节点 21 连线，覆盖 人设 → 需求 → AI 作词 → 歌曲生成 → 歌词对齐 → 分镜规划 → 分镜配图 → MV 生成（HTML / 视频）→ MV 预览 的完整链路）、**仅依赖宿主进程存活**（移除自动拉起 `Lunar_Harness` 的逻辑与 `/api/upstream/start`，改为只探测宿主存活并提供 `GET /api/upstream/probe`；宿主未运行时明确提示先手动启动，不再主动拉起）、**音乐 MV 系列节点与统一作品存储**（分镜规划 / 分镜画面 / 音乐 MV 生成 / MV 预览，以及音乐、歌词、时间轴、`mv.html` 与分镜配图收在同一作品文件夹）。

此前改动延续保留：**AI 作词节点精简**、**音频预览自定义全宽播放器**、**左侧导航扁平化**（「创作画廊 / 项目文件 / 变更记录」直接放到左侧导航栏）、**模型加载器方案选择器移到上部左侧槽位**、**画布布局与视觉升级**、**TTS 语音合成**、**应用图标**、**统一读取 `local_data/config/models.yaml`**、**缓存迁入 `local_data/cache`**、**图像素材内嵌大预览**、**单列添加节点菜单**、**项目全资源库与仿 Git**。

## 启动

```powershell
# 窗口模式（默认）：用 Edge/Chromium --app 打开独立应用窗口
.\Lunar_ArtStudio.exe

# 单独构建 / 单元测试（仓库根 build.ps1 也会把艺术工坊纳入统一构建与版本管理器可执行层）
# 编译前会自动关闭运行中的服务（先 Lunar_ArtStudio.exe -shutdown 优雅退出，失败再强制结束）
.\subsystem\art_studio\build.ps1 -Mode build -Version 26.1227.0015
.\subsystem\art_studio\build.ps1 -Mode test

# 无窗口 / 自定义端口
.\Lunar_ArtStudio.exe -no-window -port 37890 -harness-port 36789 -root D:\Lunar_Astral_Agents
```

- 默认监听 `http://127.0.0.1:37890/`；同端口已有实例时直接复用，不再启动第二个窗口。
- Windows 目标以 `-H windowsgui` GUI 子系统编译，启动不再弹出控制台终端窗口；运行日志写入 `local_data/logs/art-studio-YYYYMMDD.log`。
- 关闭由本应用打开的 Edge/Chromium 独立应用窗口（最后一个窗口）后约 3 秒内后端进程优雅退出并释放 37890 端口：生命周期跟踪本应用 profile（`local_data/cache/art_studio/browser-profile`）的 Chromium 主进程集合，不再把启动器子进程退出当作窗口关闭（Edge compat relaunch 或向已有同 profile 实例交接时启动器会先退出，后端保持运行）；通过再次启动 `Lunar_ArtStudio.exe` 复用的同进程窗口全部关闭后才退出。`-no-window` 模式不绑定窗口生命周期，保持常驻直到被外部终止。回退系统默认浏览器（无 Chromium 内核，或浏览器主进程始终没有出现）时无法跟踪页面关闭，后端仍常驻。
- 后端成功占用端口、拉起独立窗口前会先结束仍占用同一 profile 的残留浏览器进程（例如上次异常退出或构建脚本强制结束后停留在「127.0.0.1 拒绝连接」错误页的旧窗口），再打开一个全新窗口。
- 模型配置固定读取 `<root>/local_data/config/models.yaml`，不再有 `-models-config` 参数或第二份模型配置文件。
- 若 `Lunar_Harness` 未运行，应用不会主动拉起宿主，只在状态胶囊与接口返回中提示「Lunar_Harness 未运行：请先启动 Lunar_Harness 进程后重试」；请先手动启动 `Lunar_Harness.exe`（默认 `127.0.0.1:36789`；需要仅保留宿主推理与任务能力时，可在配置中将 `system.developer` 设为 `true` 开启开发者模式，运行期热切换无需重启）。点击状态胶囊或调用 `GET /api/upstream/probe` 可重新探测。
- 浏览器 profile（纯缓存）存放在 `<root>/local_data/cache/art_studio/browser-profile`。

## 目录

| 文件 | 职责 |
|---|---|
| `main.go` | 启动参数、HTTP 路由、静态资源（`assets.ArtStudioWebFS()`，内嵌资源统一收纳在 `subsystem/assets_embed/assets/clients/art_studio/`）与窗口拉起 |
| `window_lifecycle.go` | 独立应用窗口生命周期状态机与观测器（`windowLifecycle` / `watchAppWindow`）：只按本应用 profile 的 Chromium 主进程集合判存亡，带启动宽限 / 关闭宽限，不把启动器子进程退出当窗口关闭 |
| `window_profile.go` | 浏览器进程命令行解析：`--user-data-dir` 精确匹配本应用 profile、排除 `--type=` 子进程 |
| `window_process_windows.go` | Windows 侧进程枚举（Toolhelp32 + `NtQueryInformationProcess(ProcessCommandLineInformation)`）：`listProfileBrowserPIDs` 与 `closeStaleProfileBrowsers` |
| `models.go` | 每次读取项目统一 `local_data/config/models.yaml`，按 `models` / `mapping` 动态推导模型方案并计算 revision；模型装载/卸载状态精确匹配槽位 |
| `upstream.go` | 只探测已运行的 `Lunar_Harness` 存活（`Ensure`/`QuickStatus`/`Snapshot`），不主动拉起宿主进程 |
| `jobs.go` | 向宿主 `/art/api/tasks` 查询引擎真实阶段与百分比，供前端队列显示 |
| `run.go` | `/api/run/image\|upscale\|music\|align\|chat` 运行入口，全部经宿主模型 HTTP API，参数按 models.yaml 推导出的 `capabilities` 门控；`/api/run/image` 支持 `ephemeral:true`：请求宿主 `response_format:"b64_json"`，解析真实宽高后以 data URL 返回临时分镜且不落盘资源库 |
| `personas.go` | 统一人设库代理 `GET /api/personas`：直接转发宿主 Lunar_Harness `GET /personas`，返回统一人设库的全量数据（内置人设 月华 / 琉璃 / 语瞳、通用基础人设 通用-女 / 通用-男、用户自定义人设），含每个格式的渲染结果（`look` / `chibi` / `group` / `group-chibi` 等）与 `formats` 全量映射；不解析、不缓存第二份副本，宿主不可用时返回 502 明确错误 |
| `tts.go` | `/api/run/tts` 语音合成入口：校验语音模型能力与 WAV 参考音频，转发宿主 `/broadcaster/synthesize`，解码 WAV 真实落盘到 `local_data/multimedia/generated/music`，并轮询 broadcaster 槽位输出真实合成进度；支持 `ephemeral:true` 时不写资源库，直接返回临时 WAV data URL（逐句演出配音使用） |
| `mv.go` | `/api/mv/build` 音乐 MV 统一作品目录：创建 `local_data/multimedia/generated/mv/<作品名>/`，写入音乐、分镜配图、`lyrics.txt`、`timeline.json`、可直接运行的 `mv.html`（内联样式/脚本、同目录相对资源引用、无外部 CDN），可选解码保存 `mv.webm/mv.mp4`；路径仅允许 `local_data/multimedia` 下真实文件或 data URL |
| `video.go` | `/api/run/video` 本地视频生成入口：校验 17k+5 帧网格与模型能力，整形首尾帧 / 参考图 base64，参考音频经 ffmpeg 截 8 秒转 32kHz 立体声 PCM16 WAV 后发送；转发宿主 `POST /agent/videos/generations`（超时 120 分钟），把返回 AVI 以 libx264 crf16 + AAC 192k 转码为 MP4，转码失败保留 AVI 并返回 `meta.warning` |
| `video_compose.go` | `/api/video/compose` 分镜故事成片合成：解析片段时长/音轨、配音与 BGM 音频，按镜头序号计算配音起点；ffmpeg 统一画幅/帧率并硬切拼接、静音或保留原声、逐条延迟混入配音、BGM 循环铺满并淡入淡出，输出 `local_data/multimedia/generated/videos/<名称>.mp4`（同名校验追加 `-2…`；路径仅允许资源库相对路径 / `/api/library/file/` / `local_data/`，拒绝路径穿越） |
| `performance.go` | 演出主持团与能力目录：`GET /api/performance/catalog`（星月科普局三人人设、24 个动作帧、音色就绪状态、13 首预生成 BGM 曲库、18 张内嵌背景与 6 套 16:9 布局，`source:"assets_embed:performance"`）、`GET /api/performance/voice/{host}`（参考音色 WAV）、`GET /api/performance/asset/{host}/{action}.webp`（透明动作帧 WebP）、`GET /api/performance/background/{scene}/{style}`（16:9 舞台背景 WebP）、`GET /api/performance/bgm/{name}`（`.ogg` 曲库，支持 Range）、`POST /api/web-search`（代理宿主 `/web-search/` 联网检索）；语瞳等三人完整人设定义在 `perfHostSeeds`（含外观、性格、视角、说话风格、口头禅、互动关系与 TTS 音色） |
| `performance_build.go` | `POST /api/performance/build` 演出统一作品夹归档：只把本作品产出（逐句 WAV、显式自定义背景、讲解配图、转场 CG、资源库/动态合成 BGM、独立封面 `cover.*`、HTML、可选录制视频）写入 `local_data/multimedia/generated/performances/<作品名>/`；内嵌背景、动作帧与预生成 BGM 通过 `show.json` / `performance.html` 中的 `/api/performance/...` HTTP API 引用，不落本地副本；按真实 WAV 时长与转场停顿编排时间轴，写出 `show.json`、`script.json`、`timeline.json` 与内嵌数据、可直接运行的 `performance.html`，可选解码保存 `performance.webm/.mp4` |
| `library_project.go` | 项目资源库同源代理：转发宿主 `/library/api/*`（tree/edits/history/changes/meta/archive/rename/move/delete）与文件流（含 Content-Type、Range） |
| `library.go` | 直接扫描 `local_data/multimedia` 磁盘文件（无本地台账）；上传、文本、保存图片、删除均落真实文件；视频条目附带 `poster` 首帧封面地址，`GET /api/library/thumb/<rel>` 用 ffmpeg 抽帧并缓存于 `local_data/cache/art-studio-thumb` |
| `window_windows.go` / `window_other.go` | 独立应用窗口（Edge/Chromium `--app`）：查找内核、清理残留旧窗口进程、拉起窗口并交由 `watchAppWindow` 跟踪；无 Chromium 内核或主进程未出现时回退系统默认浏览器 |
| 前端（`../assets_embed/assets/clients/art_studio/`） | 无构建的原生前端，已迁入统一资源模块 `subsystem/assets_embed/assets/clients/art_studio/`（由 `assets_embed.ArtStudioWebFS()` 与 `ReadArtStudioPerformancePlayerHTML()` 提供），见下表 |
| `../../local_data/config/models.yaml` | 唯一模型配置源（项目统一文件，增删即生效；ArtStudio 直接读取，不另设模型配置文件） |

前端模块（源码位于 `subsystem/assets_embed/assets/clients/art_studio/`，下表路径相对该目录）：

| 文件 | 职责 |
|---|---|
| `js/node-defs.js` | 42 个单一职责节点定义与执行；含模型 / 人设 / 文本 / 图像 / 音频 / 视频 / 演出七类；模型加载器方案选择器位于 `MODEL` 输出端口左侧槽位；AI 作词只保留端口（无字段时 `.node-fields` 自动隐藏）；音频/时间轴预览共用 `audioPlayerHtml()` 自定义全宽播放器；TTS 与 MV 分镜画面节点按所选模型能力动态渲染字段；独立 `persona.library` 人设库节点为紧凑型纯提供者（数量摘要 + 刷新按钮，输出 `PERSONAS`）；`image.generate` / `mv.storyboard` / `mv.shots` 提供 `personas` 输入端口自动按文本取用统一人设库；`image.region_edit` 框选修改节点提供「框选编辑器」入口、修改意见、上下文范围与能力驱动参数（strength / steps / seed），执行「裁切 → 指令编辑 → 只贴回选区并羽化」；`mv.shots` 以 ephemeral 方式生成临时分镜，由 `mv.generate` 统一落盘；`perf.*` 演出系列节点覆盖主持团、素材、联网检索、演出剧本、逐句配音、演出视觉、演出配乐、演出合成与演出预览；`video.generate` / `video.preview` 覆盖本地 MiniMax-H3 视频生成（FL2VA / Ref2VA / Hires）与浏览器视频预览下载；`story.plan` / `story.keyframes` / `story.fl2va` / `story.voice` / `video.compose` 覆盖默认叙事工作流（剧本拆分镜 → 关键帧 → FL2VA 分镜视频 → TTS 配音 → BGM 成片） |
| `js/story.js` | 分镜故事纯逻辑（无 DOM，可 Node 单测）：剧本 `关键帧N/台词N/动作N` 本地解析、文本模型 JSON 分镜响应归一化与代码块剥离、分镜表文本输出、关键帧提示词统一风格拼接、FL2VA 视频动作提示词拼接、配音 cue 列表 |
| `js/mv.js` | 音乐 MV 纯逻辑与录制：段落解析 `parseLyricSections`（`[verse]/[chorus]/[outro]` 等标记分段）、分镜规划 `planMvScenes`（按段落首句起唱点切镜并覆盖整曲时长）、配图归一化与 `renderMvVideo`（Canvas + Web Audio + MediaRecorder 同步录制，优先 MP4 否则 WebM） |
| `js/performance.js` | 演出视频纯逻辑与录制：主持团目录加载与回落、演出剧本提示词与结构归一化、`buildPerfShow` 时间轴/帧数据（内嵌资源写 `/api/performance/...` 地址）、`perfTypedText` 打字机逐字计算、`renderPerformanceCover` 1280×720 独立主题封面画布合成、Canvas 片尾绘制与 BGM 淡出、`renderPerformanceVideo` 实时录制（等大主持按发言者置顶 + Q 弹、按 `layout.visualZone` 落位配图、无角色标签的动态对话框/打字机字幕、无「转场」字样的转场 CG、无圆框放大比心片尾） |
| `performance_player.html` | 演出 HTML 播放器模板（构建时注入 `__PERFORMANCE_SHOW__`）：所有图片/音频经 `assetUrl()` 解析内嵌 API（`file://` 时回退 `show.apiBase`）、16:9 星月舞台、背景交叉淡入、发言者图层置顶 + 非发言 `opacity:.68`、Q 弹与口型交替、配图落入 `visualZone`、转场层只显示主题标题与字幕（无 kicker / 「转场」字样）、对话框不显示角色定位标签、对话框与字幕共用打字机逐字显示与输入光标、逐句音频与 BGM 调度、无圆框放大比心片尾、进度拖动/全屏/键盘控制 |
| `js/graph.js` | 节点画布与 SVG 连线；默认视图自适应放大（最高 135%，与右上队列相交时为队列预留空间重算）；每条连线为渐变描边 + 柔光层；输入/输出左右并排、图像素材内嵌大预览；添加节点菜单为单列分组列表，文字省略不溢出 |
| `js/runner.js` | 拓扑执行；运行队列作为唯一进度展示 |
| `js/image-ops.js` | 比例预设、几何缩放、长图切分/校验/拼接、图片探测 |
| `js/region-edit.js` | 框选修改（局部指令修改）纯逻辑与 Canvas 合成：`normalizeRegion` 归一化选区、`planRegionEdit` 上下文外扩 + 最小/最大工作边长 + 128 对齐候选搜索（宽高比失真最小）+ 羽化宽度规划、`buildRegionEditPrompt` 指令编辑/图生图两套提示词包装、`blendSelectionPixels` 选区边界为 0 向内 smoothstep 羽化混合、`cropRegionForModel` 局部裁切 PNG dataURL、`compositeRegionEdit` 只取模型输出的选区矩形贴回原图并导出整图 PNG（纯函数无 DOM，可 Node 单测） |
| `js/library.js` | 资源库视图壳层：按左侧导航当前模式渲染创作画廊 / 项目文件 / 变更记录；创作画廊含 8 个分类页签（全部 / 生成图片 / 素材图片 / 生成音频 / 音频素材 / 生成视频 / MV 页面 / 文本素材） |
| `js/project.js` | 项目全资源库：目录树、搜索、文件预览、压缩包浏览、重命名/移动/删除、HTML/JS 沙箱、仿 Git 变更与历史 |
| `js/resource-meta.js` | 共享资源元数据面板：将宿主 `/library/api/meta` 的真实字段渲染为「资源元数据」（入库时间 / 句柄 ID / 保留积分 / 描述状态）与「回收状态」（回收预期）两块；被项目文件预览、图片/音频灯箱与文本预览共用 |
| `js/templates.js` | 15 个模板：`text2image`、`song`、`tts`、`lyrics`、`lyric-format`、`image2image`、`region-edit`（局部框选修改，4 节点 3 连线）、`align`、`mv`、`long`、`full-mv`（歌曲 MV 全流程）、`performance`（演出视频自动生成，12 节点 16 连线）、`video-fl2va`（本地视频生成·图生视频，5 节点 4 连线）、`story-fl2va`（分镜故事视频·FL2VA + TTS + BGM，默认叙事工作流，12 节点 13 连线，带 `badge: '推荐'`）、`video-ref2va`（角色参考视频·Ref2VA 对白，6 节点 5 连线）；另导出模板菜单分组 `TEMPLATE_GROUPS`（图像创作 / 音乐与配音 / MV 与演出 / 视频生成） |
| `js/api.js` | 本应用 `/api/*`（含 `runTts`、`composeVideo`）与 `/api/library/project/*` 封装 |
| `js/main.js` | 模态框/灯箱/选择器/裁剪/框选修改（`openRegionEditModal`：拖拽新建、移动、8 向手柄缩放、实时规划、修改意见与上下文范围、写回节点）等交互接线 |
| `index.html` / `styles.css` / `icon.*` | 页面壳层、品牌图标与 favicon 引用、深色画布/节点/端口/渐变连线样式；`icon.ico` 同时经 `lunar_icon.ps1` 生成 `icon.syso` 嵌入 Windows 可执行文件 |

## 节点体系（42 个单一职责节点 / 15 模板）

按内容类型分为 **模型 / 人设 / 文本 / 图像 / 音频 / 视频 / 演出** 七类，无「歌词」分类，也没有承担整条文生图、整首歌曲或整条 MV 流程的复合大节点。

| 分类 | 节点 | 输入 → 输出 | 单一职责 |
|---|---|---|---|
| 模型 | `model.loader` 模型加载器 | → `MODEL` | 只负责从外部配置选择并装载/卸载模型方案 |
| 人设 | `persona.library` 人设库 | `人设需求? → PERSONAS` | 纯提供者节点：输出宿主统一人设库全量数据与可选人设需求文本；节点内只显示内置 / 通用 / 自定义数量摘要与刷新按钮，不列出只读名单；下游按工作流文本自动取用角色与格式 |
| 文本 | `text.input` 文本输入 | → `TEXT` | 提供提示词 / 需求 / 歌词文本 |
| 文本 | `text.merge` 文本拼接 | `TEXT × 2` → `TEXT` | 把两段文本按分隔符合并 |
| 文本 | `text.lyrics` AI 作词 / 歌词排版 | `requirement, lyrics, style, model` → `STYLE, LYRICS, LYRIC_SPEC` | 职责单一：节点内不再放模式/文本域/歌词按钮；有模型=AI 写词，无模型且接入歌词=本地排版；风格由上游 `style` 端口提供 |
| 文本 | `text.preview` 文本预览 | `TEXT` | 只读展示文本 |
| 图像 | `image.source` 图像素材 | → `IMAGE, NUMBER(宽), NUMBER(高), RATIO` | 从资源库选择或上传一张图片；画面直接显示在端口区左侧大预览内，无单独缩略图行，并输出实际宽高与宽高比 |
| 图像 | `image.generate` 图像生成 | `model, prompt, personas?, image?, width?, height?` → `IMAGE, NUMBER(宽), NUMBER(高), RATIO` | 无参考图=文生图；有参考图=图生图/指令编辑；连接人设表时按提示词点名自动注入人设（未点名多选作为群像全部入画） |
| 图像 | `image.region_edit` 框选修改 | `model, image, prompt?` → `IMAGE, NUMBER(宽), NUMBER(高), RATIO` | 在原图上框选局部并填写修改意见（或由 `prompt` 端口提供）：局部裁切 → 图像模型指令编辑 → 只把选区矩形按边界羽化贴回原图，选区外像素保持原图不变，结果存入资源库 |
| 图像 | `size.preset` 画面比例预设 | → `RATIO, NUMBER(宽), NUMBER(高)` | 按常用比例与长边计算对齐到 8 的宽高 |
| 图像 | `image.resize` 按比例调整尺寸 | `image, ratio?, width?, height?` → `IMAGE, NUMBER(宽), NUMBER(高), RATIO` | 按目标比例与长边/指定宽高重采样图片（cover / contain） |
| 图像 | `image.upscale` 超分放大 | `model, image` → `IMAGE, NUMBER(宽), NUMBER(高), RATIO` | 调宿主真实超分接口放大图片（当前固定 ×4） |
| 图像 | `image.long_split` 长图裁剪 | `image` → `IMAGE_LIST, LONG_LAYOUT` | 自动或手动把长图拆分为满足单图上限的分块 |
| 图像 | `image.tile_process` 分块生成 | `model, tiles, prompt` → `IMAGE_LIST` | 依次对每个分块调用图像生成模型并输出新分块列表 |
| 图像 | `image.long_stitch` 长图拼接 | `tiles, layout` → `IMAGE, NUMBER(宽), NUMBER(高), RATIO` | 按裁剪布局把处理后的分块拼接还原为完整长图 |
| 图像 | `image.preview` 图像预览 | `IMAGE` | 独立预览节点，支持节点内滚轮缩放与点击查看大图 |
| 音频 | `audio.source` 音频素材 | → `AUDIO` | 从资源库选择或上传 WAV |
| 音频 | `tts.generate` 语音合成 | `model, text, refAudio?` → `AUDIO` | 只负责文本转语音：按所选语音模型能力开放声音克隆参考音频、音色描述、语言、参考文本、随机种子与采样温度，输出真实 WAV 音频 |
| 音频 | `music.generate` 歌曲生成 | `model, lyrics, style` → `AUDIO` | 只负责人声歌曲合成 |
| 音频 | `audio.align` 歌词对齐 | `model, audio, lyrics` → `TIMELINE` | 只负责把 WAV 与歌词对齐为时间轴 |
| 音频 | `audio.preview` 音频预览 | `AUDIO` | 独立试听节点；原生 audio 隐藏保留兼容，可见控件为播放/暂停 + 自适应全宽进度条 + 紧凑时间标签，支持平滑拖动与元数据就绪前拖动暂存 |
| 音频 | `timeline.preview` 时间轴预览 | `TIMELINE` | 展示逐行时间轴，复用同一自定义播放器，点击行或拖动进度均可定位音频 |
| 视频 | `mv.storyboard` MV 分镜规划 | `lyrics, timeline?, style?, personas?` → `MV_SCENES, TEXT` | 按歌词段落标记（`[verse]/[chorus]/[bridge]/[outro]/[intro]/[interlude]/[prechorus]/[hook]` 及中文别名）分段，结合时间轴为每个段落分配独立分镜；连接人设表时按点名匹配/幕序轮换为每幕写入 `personaIds` 并携带 `cast` |
| 视频 | `mv.shots` MV 分镜画面 | `model, scenes, style?, personas?` → `IMAGE_LIST, MV_SCENES` | 按分镜顺序调用图像模型生成 1280×720 分镜配图（ephemeral 临时图），逐幕上报队列进度；按本幕 `personaIds` 或点名/轮换自动注入对应人设（支持双人同框与自定义角色） |
| 视频 | `mv.generate` 音乐 MV 生成 | `audio, lyrics, timeline, images?, scenes?` → `MV` | 按音频/歌词/时间轴重新规划分镜并与上游分镜对齐，输出形式可选 HTML MV / 视频 / 两者；整理统一作品文件夹并写入音乐、配图、歌词、时间轴与 `mv.html` |
| 视频 | `mv.preview` MV 预览 | `MV` | 节点内嵌 HTML MV iframe 预览，或显示可播放 `<video>`；提供打开 HTML MV / 打开视频按钮 |
| 视频 | `video.generate` 视频生成 | `model, prompt, firstImage?, lastImage?, refImage?, refAudio?, refImage2?, refAudio2?` → `VIDEO, NUMBER(宽), NUMBER(高), NUMBER(帧数), NUMBER(帧率)` | 调用本地 MiniMax-H3：FL2VA 用首帧/尾帧图生视频；Ref2VA 用参考图与参考音频锁定角色形象和音色（支持第二组参考图/音频）；可选两段式 Hires 精修（低分 → 潜空间放大 → 少步重绘）；按模型能力显隐参数 |
| 视频 | `video.preview` 视频预览 | `VIDEO` | 独立预览节点：`<video>` 播放生成结果、展示分辨率/帧数/帧率/时长/音轨/大小规格与下载按钮；转码失败时提示仍为 AVI 源文件 |
| 视频 | `story.plan` 剧本分镜规划 | `model(chat)?, script` → `STORY_BOARD, TEXT` | 连接文本模型时用严格 JSON 提示词把剧本拆成 镜头数+1 关键帧 + 每镜动作/台词；未连接时按 `关键帧N/台词N/动作N` 分行本地解析；最多 4 镜（5 张关键帧） |
| 视频 | `story.keyframes` 分镜关键帧 | `model(image)?, board, frame1…frame5?` → `IMAGE_LIST` | 「AI 生成」按关键帧提示词逐张调用图像模型（支持负面词/宽高/步数/种子）；「手动提供」按顺序读取成品帧输入；输出列表可直接给 `story.fl2va` |
| 视频 | `story.fl2va` 分镜视频（FL2VA 首尾帧） | `model(FL2VA video), board, frames` → `VIDEO_LIST` | 每个镜头用 frames[i] 作首帧、frames[i+1] 作尾帧调用 `/api/run/video`；自动拒绝 Ref2VA 参考方案；逐段上报进度并汇总分镜片段列表 |
| 视频 | `story.voice` 分镜配音（TTS） | `model(tts), board, refAudio?` → `VOICE_LIST` | 逐句调用 TTS 生成每镜台词配音，记录 `shotIndex` 供成片对齐；支持音色描述、语言、种子、采样温度与 WAV 参考音色克隆 |
| 视频 | `video.compose` 视频配音成片 | `clips?, clip1…clip4?, voices?, voice1…voice4?, bgm?` → `VIDEO` | 调用 `/api/video/compose` 硬切拼接多段视频，静音或保留原声；配音按镜头序号对齐到片段起点+留白；BGM 循环铺满、音量压低并淡入淡出；输出 H.264/AAC MP4 |
| 演出 | `perf.hosts` 演出主持团 | → `PERF_CAST` | 勾选星月科普局出演主持（月华 / 琉璃 / 语瞳，默认全员，卡片展示 c01 动作帧缩略图、定位与参考音色就绪状态），出场方式可选全员或按话题动态调整 1–3 位；支持刷新主持团目录 |
| 演出 | `perf.brief` 演出素材 | `text?, image?, images?` → `PERF_BRIEF` | 输入任意话题原始素材、补充要求与可选的期望出现图片（连接「图像素材 / 图像列表」），作为整场演出的创作依据 |
| 演出 | `perf.search` 演出联网检索 | `brief?, query?` → `RESEARCH` | 可开关的联网搜索节点：提炼话题检索问题并调用宿主 `/web-search/` 获取事实、数据与背景资料，失败时提示可关闭后重试 |
| 演出 | `perf.script` 演出剧本 | `model(chat), cast?, brief?, research?, topic?, notes?` → `PERF_SCRIPT, TEXT` | AI 编写三人姐妹式对话演出剧本：剧情推进、观点冲突 / 互怼 / 补刀 / 反转、明确数量转场、逐句说话人 / 情绪 / 动作 / 场景 / 讲图提示 / 对应角色观点；支持目标时长与转场数量配置，归一化为可执行结构并输出可读剧本文本 |
| 演出 | `perf.voice` 演出配音 | `model(tts), script` → `PERF_AUDIO` | 按剧本逐句把主持人映射到专属参考音色（`/api/performance/voice/{id}`），调用 `ephemeral:true` TTS 合成临时 WAV 并记录真实时长；校验模型支持声音克隆 |
| 演出 | `perf.visuals` 演出视觉 | `model(image)?, script, brief?` → `PERF_VISUALS` | 场景背景来源可选 `embedded`（默认，直接使用内嵌星月背景包并跳过背景生成）或 `generated`（用图像模型生成 16:9 场景背景覆盖内嵌图）；无论哪种模式都会生成转场 CG、按上限分配的逐句讲解配图（ephemeral 临时图），并把「演出素材」的指定图片全部编排进台词配图；未连接图像模型时只用指定图片 + 内置星月舞台 |
| 演出 | `perf.bgm` 演出配乐 | `model(music)?, script?, audio?` → `BGM` | 背景音乐来源可切换：预生成 / 现成曲库（直接读取内嵌 `subsystem/assets_embed/assets/performance/music` 的 13 首 `.ogg`，经 `/api/performance/bgm/<safe-file>` 提供并支持 Range）、工作流动态合成（音乐模型 + 剧本 BGM 风格 / 歌词覆盖）、使用连接的现成音频、或不用；支持音量与循环 |
| 演出 | `perf.generate` 演出合成 | `script, voice, visuals?, bgm?` → `PERFORMANCE` | 呈现形式可选动态对话框 / 底部字幕，输出形式可选 HTML 演出视频 / 实时录制视频 / 两者；调用 `/api/performance/build` 归一到统一作品夹并生成独立主题封面，播放器内音画同步、分镜按台词与转场节奏切换 |
| 演出 | `perf.preview` 演出预览 | `PERFORMANCE` | 节点内嵌 `performance.html` iframe 或录制视频 `<video>`，展示时长 / 句数 / 转场数 / 出演阵容 / 作品夹与独立主题封面缩略图，提供打开演出页面、查看封面原图与放大播放视频按钮 |

端口类型：`MODEL / PERSONAS / TEXT / STYLE / LYRICS / LYRIC_SPEC / IMAGE / IMAGE_LIST / LONG_LAYOUT / RATIO / NUMBER / AUDIO / TIMELINE / MV / MV_SCENES / VIDEO / PERF_CAST / PERF_BRIEF / RESEARCH / PERF_SCRIPT / PERF_AUDIO / PERF_VISUALS / BGM / PERFORMANCE`。连线做类型校验，不兼容的端口组合会被拒绝并提示（`PERSONAS` 仅在独立人设库节点与绘制节点的人设端口之间互通，不与 `TEXT` 混用）。

### 画布布局与视觉风格

- **默认自适应放大视图**：模板载入后的 `fitView` 将全图适配结果的最大缩放从 `1.0` 提高到 `1.35`；先按整个画布视口适配，若节点包围盒会与右上角运行队列相交，则为队列预留空间后重算。1440×900 下文生图模板默认约 `114%`（实测 `scale=1.142857`），节点宽约 315–330px，与参考截图放大观感一致且全部节点留在视口内。
- **节点与端口质感**：深紫黑氛围画布叠加强化点阵与紫色环境光；节点圆角、描边与投影更清晰；端口直径增至 14px 并带外圈光晕；端口颜色仍按内容类型区分（模型琥珀、文本蓝、图像橙、音频青）。
- **渐变柔光连线**：每条连线同时生成一条 SVG 线性渐变描边（起点类型色 → 终点提亮同色系）和一条底层柔光路径，保留原有点击 × 删除与悬停反馈。
- **应用图标**：用户提供的 `icon.ico`（Q 版唱歌少女）已用于页面顶栏品牌图标、favicon / apple-touch-icon，并经 `.syso` 资源嵌入 `Lunar_ArtStudio.exe`（Windows 资源管理器/任务栏显示）。图标原文件保留在 `subsystem/art_studio/icon.ico`。

### 节点信息精简与并排端口

- **隐藏无价值提示**：不渲染 `.node-summary` 摘要、`.field-note` 说明、`.field-hint` 提示、`.preview-meta` 预览元信息；`node-defs.js` 中历史遗留的说明文本由 `graph.js` 的 `cleanFieldsHtml()` 在节点创建期剥离，`styles.css` 再以 `display:none` 兜底。节点的运行结果、摘要、耗时、文件名等数据仍保存在状态/结果对象与队列中，不影响执行与下游连线。
- **保留有意义信息**：端口标签、字段名称与控件、警告/错误（`.field-warn`）、模型加载器的能力标签（`.cap-tags`）和装载/卸载按钮、图片预览与灯箱本身保留。
- **输入输出并排**：`.node-io` 为两列网格，左列输入、右列输出（右对齐），同一节点两侧端口首行对齐；仅单侧端口时使用单列布局，不再把输入/输出分成上下两块。
- **图像素材预览内嵌**：`image.source` 的 `.node-io` 使用 `with-leading` 两列布局，左侧为 `124px` 高的 `.source-preview` 实时画面（支持节点内滚轮缩放、点击看大图、缩放百分比角标），右侧为四个输出端口；下方仅保留选择/上传/清除按钮，不再额外渲染缩略图与文件名行。
- **添加节点菜单**：宽度 `420px`（窄屏 `calc(100vw - 16px)`）、最大高度 `min(76vh, 620px)` 内部滚动；按模型/人设/文本/图像/音频/视频/演出七类分组为单列卡片列表，标题/描述均为块级单行省略且卡片 `overflow:hidden`，从布局上消除两列卡片文字溢出与互相覆盖。

## 外部模型配置（直接读取 `local_data/config/models.yaml`）

ArtStudio 不再维护独立模型配置文件。`models.go` 每次 `GET /api/models` 都重新读取 `<root>/local_data/config/models.yaml` 并计算 revision（文件 sha256 前 16 位）；修改文件后点击模型加载器「刷新配置」即可生效，无需重启或重新编译。

- **模型来源**：直接复用项目统一配置里的 `models` 列表与 `mapping`（用途 → 模型 id），不硬编码任何模型 id、名称或参数。
  - `kind: image` → 图像生成/编辑/超分方案；若声明 `studio.capabilities.video: true` 则映射为视频方案（`kind: "video"`，端点 `/agent/videos/generations`，能力含 `video/audio/firstFrame/lastFrame/negativePrompt/widthHeight/steps/seed/refImages/refAudios/hires`，默认 1024×576 / 124 帧 / 24fps，`hiresModel` 取 `video_upscaler`）
  - `kind: music` → 人声歌曲方案
  - `kind: align` → 歌词对齐方案
  - `kind: tts` → 语音合成方案（`engine` 决定能力面）
  - `kind: vlm` / `llm` → 文本生成方案
  - 其余 `kind`（如 `tool`）不进入 ArtStudio 节点下拉。
- **mapping 别名优先**：先为 `mapping` 中 ArtStudio 可用的用途（例如 `default_render`、`default_perform`、`default_aligner`、`default_reasoning`）生成方案，再补充未被任何 mapping 引用的物理模型；被 mapping 引用的物理模型不会重复出现。默认方案取每类首个 mapping（无 mapping 时取该 kind 首个物理模型），因此文生图模板默认使用 `mapping.default_render` 指向的模型。
- **名称与能力自动推导**：
  - 界面显示名默认由模型 id 自动美化（如 `z-image-turbo` → `Z-Image Turbo`），也可用可选 `studio.name` 覆盖。
  - `image` 默认：`textToImage`、`imageToImage`、`imageEdit`、`strength`、`negativePrompt`、`widthHeight`、`steps`、`seed` 为 `true`，`instructionEdit` 为 `false`；`upscale` 与 `upscaleFactor` 由 `upscale` 权重路径是否存在及文件名倍率（如 `4x-AnimeSharp.pth` → ×4）推导。
  - `music`：`vocal: true`；`align`：`wavOnly: true`；`chat`：`stream: true`。默认宽高 `1024×1024`、步数取模型 `steps`，均为通用回退值，不是模型 id 白名单。
  - `tts`：由 YAML 的 `engine` 与可选 `voice_design` 字段推导（`qwen` + `voice_design: true` → `QwenDesign`，`qwen` → `Qwen`，`omnivoice` → `OmniVoice`，可用 `studio.params.engine` 覆盖）；不硬编码模型 id。能力面：
    - `Qwen`（如 `default_voice` / `Qwen TTS 3 Base`）：`voiceClone`、`lang`、`sampling`、`longText`、`synthCache`；
    - `QwenDesign`（如 `qwen-tts-voicedesign-3`）：`lang`、`instruct`、`sampling`、`longText`、`synthCache`；
    - `OmniVoice`（如 `omnivoice-base`）：`voiceClone`、`refText`、`lang`、`instruct`、`seed`、`postproc`、`longText`、`synthCache`。
  - **TTS 加载态与装载**：`/agent/models` 中 TTS 的 `slots.tts.loaded` 恒为 false，ArtStudio 改用宿主 `GET /broadcaster/status` 的 broadcaster 槽位覆盖实时加载态与占用引擎；`/api/models/load|unload` 对 TTS 分别转发 `POST /broadcaster/activate {engine}` 与 `POST /broadcaster/release {}`。同一时刻只有一个语音引擎驻留在槽位中。
- **可选覆盖块 `studio`**（与模型定义同处一份 YAML，宿主解析会自动忽略未知字段）：

```yaml
- id: qwen-image-2.1
  kind: image
  model: ./local_data/models/image-generation/qwen-image-2.1-Q4_K_M.gguf
  upscale: ./local_data/models/image-generation/4x-AnimeSharp.pth
  steps: 40
  studio:                     # 可选
    name: Qwen Image 2.1      # 可选显示名
    capabilities:             # 可选能力覆盖，支持 snake_case / camelCase
      strength: false
      instruction_edit: true
    params:                   # 可选界面参数覆盖
      default_width: 1024
      default_height: 1024
      default_steps: 40
      upscale_factor: 4
      engine: Qwen            # 仅 tts 可覆盖推导出的语音引擎
```

当前 `local_data/config/models.yaml` 的 3 个语音模型均通过可选 `studio.name` 覆盖了界面显示名（`Qwen TTS 3 Base` / `Qwen TTS VoiceDesign 3` / `OmniVoice Base`），加上 `minimax-h3`（FL2VA，`default_video`）与 `minimax-h3-ref2va`（Ref2VA）两个视频方案，全部方案合计 19 个且 `valid=true`。

- **控件显隐完全由能力声明驱动**：`false` 的控件不渲染、也不发送该参数。`strength` 还需连接参考图才会出现，因此文生图不显示也不发送重绘强度；Qwen Image 系列在 `models.yaml` 中声明 `strength: false` 与 `instruction_edit: true`，加载器只显示能力标签「指令编辑」，不显示重绘强度或任何「不发送」说明。
- **热增删**：直接向 `models.yaml` 的 `models` 增加/删除条目（或调整 `mapping`），保存后点击「刷新配置」，下拉选项即时增删；`/api/models` 返回的 `config.path` 固定指向 `local_data/config/models.yaml`。

## 图像预览与长图流程

- **缩放**：节点内预览区鼠标滚轮 0.5×–4× 缩放图片且不缩放画布；点击打开大图灯箱后支持围绕鼠标滚轮的 0.1×–8× 缩放、拖拽平移、双击复位、「适应窗口 / 1:1」按钮与键盘操作。
- **长图自动裁剪**：`image.long_split` 设「自动」与单图最大边（默认 512），从顶部向下按上限均分/切分（如 384×896 → 384×512 + 384×384），输出缩略分块与布局。
- **长图手动裁剪**：切换「手动」后点击「打开手动裁剪」，在模态框中查看完整长图、拖拽切线 / 方向键微调 / 输入百分比、添加或删除切线、实时校验每块高度不得超过单图上限；应用后写回节点并用于后续生成。
- **分块生成与还原**：`image.tile_process` 按分块顺序调用真实图像模型（进度与阶段映射到底部运行队列：分块 1/2 · 扩散生成 x/y 步），`image.long_stitch` 按布局拼接还原完整长图并写入资源库。
- 新增 `long` 模板（7 节点 7 连线）开箱演示整条链路。

## 本地视频生成（MiniMax-H3）

- **模型与下载**：由 `Lunar_VersionManager` 的模型目录统一管理，槽位「视频生成」（`default_video`）。`minimax-h3`（推荐，FL2VA，图生视频）与 `minimax-h3-ref2va`（Ref2VA，角色参考图/参考音频对白）共用同一套 5 个文件：主模型 GGUF（Q4_K，约 11GB）、`qwen3vl_32b_minimax_h3-Q4_K_M.gguf` 文本编码器、`minimax_h3_video_vae_fp16.safetensors`、`minimax_h3_audio_vae_fp32.safetensors`、`minimax_h3_latent_upscaler_3d_conv_v1_bf16.safetensors`，均带大小与 SHA-256 校验；下载归类到 `local_data/models/video-generation/`。
- **三个模板**：
  - **「分镜故事视频（FL2VA + TTS + BGM）」`story-fl2va`（默认叙事工作流，12 节点 13 连线）**：`文本输入（剧本） + 文本模型（可选） → 剧本分镜规划（STORY_BOARD + 分镜文本） → 分镜关键帧（AI 图像模型生成 5 张，或切到「手动提供成品帧」连接图像素材） → 分镜视频（FL2VA 默认视频方案逐段首尾帧生成无声片段） → 分镜配音（TTS 逐句生成每镜台词） → 视频配音成片（多段硬切拼接 + 配音按镜头对齐 + 可选音频素材 BGM 循环淡入淡出） → 视频预览`；同时把分镜表连到 `story.fl2va` 与 `story.voice`，确保镜头顺序、台词与画面全程对齐。模型加载器分别按 `kindHint` 自动解析 `chat / image / video / tts` 默认方案（`default_video` 即 MiniMax-H3 FL2VA）。
  - 「本地视频生成（图生视频）」`video-fl2va`：`model.loader(kindHint:video) → text.input + image.source(首帧) → video.generate → video.preview`；默认走 `default_video`（`minimax-h3`），适合首帧锁定画面连续性的单段镜头。
  - 「角色参考视频（Ref2VA 对白）」`video-ref2va`：`model.loader(schemeId:minimax-h3-ref2va) → text.input + image.source(参考图) + audio.source(参考音频) → video.generate → video.preview`；用固定参考图锁定角色形象、参考音频锁定跨镜头音色，支持追加第二组参考图/参考音频组成多人参考。
- **分镜故事策略说明**：
  - **关键帧两种来源**：`story.keyframes` 的「关键帧来源」可切换 `AI 生成关键帧`（文本模型拆分镜产出 `keyframes` 提示词后逐张调用图像模型，写入 `multimedia/generated/images/`）或 `手动提供成品帧`（把已生成的图像素材依次连到 `成品帧1…成品帧5`，数量必须等于 镜头数+1）。相邻镜头共享同一关键帧：`关键帧[i]` 同时是第 i 镜首帧与第 i-1 镜尾帧。
  - **台词与配音**：`story.plan` 在连接文本模型时输出严格 JSON 分镜表（`title / style / bgmStyle / keyframes[N+1] / shots[N].{title, videoPrompt, dialogue}`）；未连接文本模型时按剧本模板分行 `关键帧1：… 台词1：… 动作1：…` 本地解析。`story.voice` 按 `dialogue` 逐句调用 TTS，并给每条配音带 `shotIndex`；`video.compose` 将第 i 条配音放到第 i 段视频开头（加 `voicePad` 秒留白）。
  - **声画关系**：默认 FL2VA 只负责无声画面（视频动作不写口型同步要求），台词由 TTS 以画外配音方式叠加，因此不是逐字口型同步；若需要角色对白口型与音色同步，请继续使用 Ref2VA 模板或单独使用 `video.generate` 的 Ref2VA 模式。多角色不同音色可改用多个 `tts.generate` 节点并连接 `video.compose` 的 `配音1…配音4`（每个输入对应一个镜头序号的配音）。
  - **成片合成**：`video.compose` 默认 `clipsAudio: mute`（静音 FL2VA 原声，避免与 TTS 冲突），可选 `keep` 保留原声叠混；BGM 默认 `bgmVolume=0.12`、`fadeOut=0.8` 秒、自动循环铺满全片并做淡入淡出；`voicePad` 默认 `0.15` 秒、`voiceGainDb` 可调；片段按 `视频列表` 顺序再接 `视频片段1…4` 顺序硬切拼接（不丢帧、不做转场）。BGM 槽位可直接连接 `audio.source` 选现成/上传音乐，也可自行添加 `music.generate`（音乐模型 + 歌词/风格）接到 `video.compose.bgm` 现场生成背景音乐。成片写入 `local_data/multimedia/generated/videos/` 并在 `video.preview` 播放与下载。
  - **限制**：当前 `story.plan` / `story.keyframes` / `story.fl2va` / `story.voice` 单次最多 4 镜（5 张关键帧）；每段 FL2VA 仍受 12GB 显存下的 15–25 分钟/段约束，4 镜全量 1024×576 / 124 帧 / 20 步约 1–1.5 小时；拼接为硬切，镜头间视觉衔接由共享关键帧保证。
- **关键参数**：`frames` 必须为 17k+5（73 / 90 / 107 / 124 / 141…），124 帧 @24fps 约 5.2 秒；默认 1024×576、20 步；Hires 开关按 `video_upscaler` 权重做低分辨率 → 潜空间放大 → 少步重绘（默认 1152×640、8 步、denoise 0.4）。
- **输出**：Selenode 输出 AVI 写入 `local_data/multimedia/generated/videos/`，ArtStudio 自动转码为同名 H.264/AAC MP4 作为主交付并保留 AVI 原件；视频预览节点直接播放并提供下载。`video.compose` 直接产出 H.264/AAC MP4（libx264 crf16 + AAC 192k、yuv420p、+faststart）。

## 音乐 MV 流程与统一作品存储

- **「歌曲 MV 全流程」模板（`full-mv`，14 节点 21 连线）**：`文本输入 → AI 作词（对话模型 + 歌词风格）→ 歌曲生成（音乐模型）→ 音频预览 / 歌词对齐（对齐模型）/ MV 分镜规划（配图模型）→ MV 分镜画面 → 音乐 MV 生成 → MV 预览`，并接入独立「人设库」节点（不预设角色，由需求 / 歌词文本驱动）连线到 `mv.storyboard` 与 `mv.shots`。一次编排覆盖「人设 → 需求 → AI 作词 → 歌曲生成 → 歌词对齐 → 分镜规划 → 分镜配图 → MV 生成（HTML / 视频）→ MV 预览」，默认输出 HTML MV，可直接切换为视频或两者。
- **「音乐 MV 创作」模板（`mv`，10 节点 15 连线）**：`独立人设库节点 → MV 分镜规划 / MV 分镜画面`、`图像模型加载器 → MV 分镜画面`、`音频素材 + 歌词文本 + 对齐模型加载器 → 歌词对齐`、`文本输入(歌词) + 时间轴 → MV 分镜规划`、`MV 分镜规划 + 分镜画面模型 → MV 分镜画面`、`歌曲/歌词/时间轴/分镜配图/分镜规划 → 音乐 MV 生成 → MV 预览`。
- **段落分镜规则**：`mv.storyboard` 严格以 `[verse]/[chorus]/[bridge]/[outro]/[intro]/[interlude]/[prechorus]/[hook]`（含 `[Chorus 1]`、`【主歌】`、大小写等变体与中文别名）为分隔，每个标记下的整段歌词识别为一个独立段落；结合时间轴按每段首句起唱点切镜，首幕从 0 秒开始、相邻分镜首尾相接不重叠、末幕覆盖到整曲结束；无时间轴时按字量估算并均分；无段落标记时按空行或每 4 行兜底循环主歌/副歌。
- **输出形式**：
  1. **HTML MV**（默认）：单个 `mv.html` 可直接双击运行；内联样式与播放逻辑，仅以同目录相对路径引用音乐与分镜配图（`./<作品名>.wav`、`./shot-XX.png`），无外部 CDN；按音频 `currentTime` 驱动背景淡入切换、分镜缓慢推拉、当前歌词句高亮与上下句弱化、句级/总进度条，支持点击画面或空格播放、←/→ 跳 5 秒、拖动进度、移动端适配。
  2. **视频文件**：由于宿主精简版 FFmpeg 未启用 libx264/aac 等视频编码器，视频输出由浏览器 Canvas + Web Audio 实时采集音频流并通过 `MediaRecorder` 同步录制（优先探测 MP4/AVC+AAC，不支持则回退 WebM/VP9+Opus），录制时按真实音频时间渲染画面与歌词切换，保证音画同步；不支持录制时明确报错，HTML MV 仍可独立生成。
  3. **两者**：同时保存 `mv.html` 与视频文件。
- **独立「人设库」节点与工作流驱动选角**：
  - **节点职责**：`persona.library`（分类「人设」，图标 `i-user`）是纯人设提供者：把宿主统一人设库全量输出为 `PERSONAS` 提供者对象，并接收可选的「人设需求」文本输入；节点上只保留「内置 / 通用 / 自定义」数量摘要与「刷新人设库」按钮，**不列完整名单、不提供任何手动勾选/指定角色的控件**，工作流需要用谁就由下游节点按文本需求自动取用。
  - **统一数据源**：直接代理宿主 `GET /personas`（宿主 `engine/persona` 统一人设库：内置 月华 / 琉璃 / 语瞳 + 通用基础 通用-女 / 通用-男 + 用户自定义角色），由宿主统一渲染设定类、全尺寸外观、Q版外观、合照、Q版合照等格式；节点内「刷新人设库」可即时重新读取，无需重启软件。
  - **工作流要啥就提供啥**：`image.generate` / `mv.storyboard` / `mv.shots` 连接人设库后，先看 画面描述 / 歌词 / 分镜文本 / 人设需求 里点名了哪些角色（支持正式名与别名，如「语瞳 / 瞳瞳」、自定义角色名），点名的角色优先；没有点名但文本明确需要人物时，按语义选通用基础人设（女孩/少女/她 → 通用-女；男孩/少年/他 → 通用-男；合照/我们/多人且无性别线索 → 通用-女 + 通用-男；泛称人物/立绘/主角 → 通用-女作为基础底板）；完全没有人物需求时不强行注入任何人设。格式按文本与同框人数自动判断：Q版 / 合照 / Q版合照 / 全尺寸外观，并注入对应格式的外观与服装描述。
  - **MV 分镜**：`mv.storyboard` 先按整首歌词 / 风格 / 标题 / 人设需求确定全片角色池（只取被点名角色或通用基础人设，不在全量库里随机抓人），逐幕优先使用本幕点名角色，本幕未点名时从全片角色池按幕序轮换；`mv.shots` 优先使用分镜写入的 `personaIds`，并保留 `cast/personaAll` 让仅连接分镜输出也能生效。分镜引用不存在角色时显式报错，结果摘要与元数据记录 `personaIds/personaNames`。
  - **模板**：`mv` 与 `full-mv` 模板均接入独立人设库节点（不预设任何 `personaIds`，完全由歌词与描述驱动）。
- **统一作品文件夹**：一次 MV 创作的全部资产统一落在 `local_data/multimedia/generated/mv/<作品名>/`（重名自动追加 `-2..-999`）：

  | 文件 | 说明 |
  |---|---|
  | `<作品名>.wav` | 整曲音乐（从上游资产拷贝，不移动原文件） |
  | `lyrics.txt` | 完整歌词（保留段落标记） |
  | `timeline.json` | 统一时间轴 schema：`{version:1, title, duration, totalMs, audio, lines:[{text,start,end}]}`，与宿主 Musician 同构 |
  | `mv.html` | 可直接运行的 HTML MV 页面 |
  | `shot-01.png…` | 按顺序命名的分镜配图（保留原扩展名）；由 `mv.shots` 临时结果经 `mv.build` 唯一一次写入，不再另存 `generated/images` 哈希副本 |
  | `mv.webm` / `mv.mp4` | 可选录制视频 |

  接口只接受 `local_data/multimedia` 下的真实文件或 data URL，写失败时自动清理本次新建目录；响应返回 `mv{title,folder,dir,kind,duration,audio,html,video,lyrics,timeline,images,scenes,poster,sceneCount}`，所有资源引用均走资源库统一文件流。
- **全项目统一**：宿主 `agents/Musician` 的 MV 产物也改为同一文件夹布局（`mv.html`、`lyrics.txt`、`timeline.json` 与音乐/分镜配图同级，HTML 改为同目录相对引用），与 Art Studio 共用同一套深空月色视觉语言与时间轴 schema。历史遗留 MV 已统一规整进 `multimedia/generated/mv/<作品名>/`：旧 `documents/lens/*.html` 与散落的 `multimedia/generated/sub-*` 配图目录已移除，缺失页面/配图/音频的残件整条清理；句柄库只保留新路径的统一作品资源。
- **资源库接入**：创作画廊新增「生成视频」「MV 页面」分类；`local_data/multimedia/generated/mv/<作品名>/` 下的 `mv.html` 与视频可直接在资源库预览、打开大图/视频模态并插入为「MV 预览」节点。

## 演出视频体系（Performance video）

> 完整任务体系定义（角色设定、输入契约、剧本 schema、资源匹配、时间轴常量与输出标准）见 [`PERFORMANCE_TASK_SYSTEM.md`](./PERFORMANCE_TASK_SYSTEM.md)。

- **素材与人设基底**：主持团清单与透明动作帧来自内嵌资源 `subsystem/assets_embed/assets/performance/hosts/manifest.json` 与 `hosts/<frameDir>/<action>.webp`（`yuehua → lunar-frames`、`liuli → crystal-frames`、`yutong → yutong-frames`，各 24 张；制作源保留在 `environment/resource/visual/image/bilibili_host_set`，运行期不再读取）；16:9 舞台背景与站位规则来自内嵌 `subsystem/assets_embed/assets/performance/backgrounds/manifest.json` 与 `backgrounds/16x9/*.webp`（6 场景 `chat_room / explainer_studio / formal_stage / interview_lounge / roundtable_room / starlit_observatory` × 3 风格 `clean / cozy / starry`，共 18 张；清单保留 16:9 / 4:3 / 9:16 全比例站位层数据，演出固定读取 `16x9`）。后端 `performance.go` 的 `perfHostSeeds` 定义三位星月科普局主持的完整人设、配色、口头禅与互动关系，以及默认动作与参考音色：
  - **月华**（`yuehua`）：犀利吐槽担当，音色 `subsystem/assets_embed/assets/voice/lunar-template.wav`；
  - **琉璃**（`liuli`）：温柔知识解说，音色 `subsystem/assets_embed/assets/voice/crystal-template.wav`；
  - **语瞳**（`yutong`）：新晋元气甜心主持、脑洞提问担当（月华与琉璃最小的妹妹，好奇心旺盛、直球爱吐槽、会在两位姐姐互怼时补刀或护姐），音色 `subsystem/assets_embed/assets/voice/yara-flow-template.wav`。
  - 共 24 个标准动作（`c01_speak_open` / `c02_speak_closed` / `c03_puffed` / `c04_shy` / `c05_angry` / `c06_laugh` / `c07_cry` / `c08_dizzy` / `c09_shock_oo` / `c10_sweat_speechless` / `c11_blank` / `c12_cross_no` / `c13_heart` / `c14_praise` / `c15_sit` / `c16_magnifier` / `c17_drink` / `c18_jump` / `c19_carry` / `c20_gt_lt_open` / `c21_wink_tongue` / `c22_gt_lt_closed` / `c23_uwu` / `c24_eq_eq`）；剧本逐句指定动作与情绪，播放器按动作帧做 Q 弹缩放与口型交替。
- **「演出视频自动生成」模板（`performance`，12 节点 16 连线）**：
  `演出主持团（默认全员；可切换按话题从勾选池动态调 1–3 人） + 演出素材（话题文本 / 补充要求 / 可选指定图片） → 演出联网检索 → 演出剧本（文本模型；明确剧情推进、观点冲突互怼、转场数量与逐句动作/讲图提示） → 演出配音（逐句专属音色 TTS）/ 演出视觉（图像模型可选：场景背景来源默认 `embedded` 直接使用内嵌背景包并只生成转场 CG 与逐句讲解配图，`generated` 时才生成场景背景覆盖；并编排全部指定图片）/ 演出配乐（预生成内嵌曲库 preset / 音乐模型动态合成 / 现成音频 library / 不使用） → 演出合成 → 演出预览`。模板自带 3 个默认模型加载器（文本 / 语音 / 图像，按 `models.yaml` 动态解析默认方案）；配乐默认调用预生成内嵌曲库，避免无意义的音乐模型装载，需动态合成时添加「模型加载器（音乐）」连到 `perf.bgm`。场景背景与 16:9 主持站位由 `perf.generate` 加载 `/api/performance/catalog` 后按剧本场景标题/用途/背景提示/配乐情绪自动选配，与后端 `/api/performance/build` 的规则一致。
- **联网检索**：`perf.search` 可开关，启用时调用 Art Studio `POST /api/web-search` → 宿主 `POST /web-search/`；返回的检索资料注入剧本提示词，仅在演出生产流程内使用。
- **剧本结构**：归一化为 `{title, subtitle, logline, tone, estimatedDuration, cast, scenes:[{id,title,purpose,backgroundPrompt,bgmMood}], transitions:[{index,afterLine,title,caption,cgPrompt}], lines:[{index,speaker,speakerName,text,mood,action,sceneId,visualPrompt,pauseAfter}], bgm:{title,style,lyrics,volume}}`；`transitions` 数量与模板字段严格一致、位置严格递增，`lines` 连续同一说话人最多 3 句自动轮换，非法动作按角色默认动作兜底。
- **播放器与输出**：
  1. **HTML 演出视频**（默认）：`performance.html` 经 Art Studio HTTP 服务打开即可直接运行（同源 `/api/performance/...` 引用内嵌资源；本地 `file://` 直接打开时回退到构建请求记录的 `apiBase`），无外部 CDN；按真实 WAV 时长与转场停顿逐句调度 WebAudio 与 BGM（循环/单次、音量），场景背景交叉淡入并按该场景内嵌 `16x9` 站位框定位主持（单/双/三/多人自适应，无 layout 时回退旧站位）；所有主持保持等大基线 `scale=1`，以「图层置顶 + 透明度」强调发言者：当前发言者 `z-index:4` 且不透明，进入新台词/新动作帧时触发一次独立阻尼弹性 Q 弹缩放（0.56s 内先过冲再回弹并收束至 1.0，`c01_speak_open` / `c02_speak_closed` 按 0.16s 交替口型且不重复触发 Q 弹），非发言者 `opacity:.68` 且保持原图层，说完/切句立即恢复；配图卡优先落入当前场景背景清单的 `layout.visualZone`（讲解室核心大屏、圆桌白板、访谈留白墙；自定义背景或无展示面场景回退右上浮动卡），转场 CG 覆盖并只显示主题标题与字幕（不出现「转场」字样或 kicker）；支持动态对话框与底部字幕两种呈现形式，对话框不显示角色定位标签、正文按句长自适应语速以打字机效果逐字出现（句中带输入光标、句尾完整显示并消失）；进入片尾时 BGM 平滑淡出并展示固定 `3.6s` 的「本期完」谢幕卡（标题、收束金句、不再套圆形头像框的放大全身比心动作帧 `c13_heart`、身份、道别互动与可选下期预告，播完保留谢幕画面与「再看一遍」）；播放/暂停/重播、带转场刻度的进度拖动、全屏与键盘控制。
  2. **视频文件**：前端 `renderPerformanceVideo` 用 Canvas 1280×720 30fps 逐帧绘制同一套演出视觉（同样使用场景 `layout.positions` 站位、按发言者图层置顶重排绘制、`layout.visualZone` 配图落位与 `perfElasticPop` 独立 Q 弹曲线）并把逐句 WAV 与 BGM 混入 `MediaStreamAudioDestinationNode`，经 `MediaRecorder` 实时录制（优先 MP4/AVC+AAC，否则 WebM），再由 `/api/performance/build` 解码保存为 `performance.webm/.mp4`。
  3. **两者**：同时输出 HTML 与录制视频。
- **统一作品文件夹**：一次演出创作的全部资产统一收进 `local_data/multimedia/generated/performances/<作品名>/`（重名追加 `-2..-999`）：

  | 路径 | 说明 |
  |---|---|
  | `performance.html` | 可直接运行的 HTML 演出视频（数据内嵌；内嵌背景 / 动作帧 / 预生成 BGM 走 `/api/performance/...` HTTP API，本作品产出用同目录相对路径） |
  | `cover.png` / `cover.webp` | 独立主题封面（1280×720；前端画布按首幕背景 + 出演主持比心帧 + 正式标题合成；未提供时后端按转场 CG → 配图 → 自定义背景 → 内嵌背景兜底） |
  | `show.json` / `script.json` / `timeline.json` | 播放器展示数据（含主持帧 API 地址、场景、转场、逐句时间与 BGM）、归一化剧本、统一时间轴 `{version,title,duration,totalMs,lines:[{...start,end,duration,audio}]}` |
  | `audio/lines/line-XX-<host>.wav` | 逐句角色专属 TTS 配音（真实 WAV） |
  | `audio/bgm.<ext>` | 本作使用的背景音乐（预生成曲库 / 动态合成 / 现成音频统一复制归档） |
  | ~~`assets/hosts/`~~ | 不再复制：主持动作帧通过 `/api/performance/asset/<host>/<action>.webp` 直接调用内嵌资源 |
  | ~~`assets/backgrounds/bg-XX.*`~~ | 内嵌背景不再复制（改走 `/api/performance/background/<scene>/<style>`）；只有显式提供的自定义背景写入作品夹 |
  | `assets/backgrounds/bg-XX.<ext>` | 场景背景（显式指定/生成图优先，否则从内嵌 16:9 背景包按场景选配复制；`show.json` 的 `scenes[]` 同步带 `sceneType / style / backgroundSource / layout`，其中 `layout` 含 `overlay_zones / protected_zones / visualZone` 供讲解配图精确落位） |
  | `assets/visuals/visual-<line>-<seq>.<ext>` | 逐句讲解配图与全部指定补充图片 |
  | `assets/transitions/cg-XX.<ext>` | 转场 CG |
  | `performance.webm` / `performance.mp4` | 可选录制视频 |

  接口只接受 `local_data/multimedia` 下真实文件、内嵌 `assets_embed:performance/...` 资源、`/api/performance/bgm/` 引用或 data URL，拒绝路径穿越与开发期 `environment/resource` 目录读取；内嵌背景 / 动作帧 / 预生成 BGM 不再复制到作品夹，仅逐句 TTS、自定义背景、配图、转场 CG、资源库/动态合成 BGM、独立封面、HTML 与录制视频落盘；失败自动清理本次新建目录。响应返回 `performance{title,folder,dir,kind:"performance",duration,lineCount,sceneCount,transitionCount,cast,castNames,html,cover,video,script,timeline,show,audioLines,bgm,poster}`，其中 `cover` 为独立主题封面资产引用、`poster` 指向 `cover.url`。
- **资源库接入**：`performance.html` 可在创作画廊 / 项目文件预览并打开；从资源库插入画布时识别为「演出预览」节点（`perf.preview`）而非 MV 预览。

## 资源库：创作画廊 + 项目全资源库 + 仿 Git 变更

资源库入口已扁平化为左侧导航栏中的三个并列项（位于「节点画布」下方：**创作画廊 / 项目文件 / 变更记录**），不再是资源库内部的嵌套模式页签；点击任一入口即切换视图并同步左侧高亮与内容区标题，切换耗时实测 33.9–95.9ms。创作画廊的素材总数徽标挂在「创作画廊」入口上，实时来自磁盘扫描：

1. **创作画廊**：8 个素材分类（全部 / 生成图片 / 素材图片 / 生成音频 / 音频素材 / 生成视频 / MV 页面 / 文本素材），直接实时扫描 `local_data/multimedia` 磁盘文件（无本地台账），支持搜索、上传、预览、插入画布、新建文本、删除。删除后磁盘与卡片同步消失。
2. **项目文件（全项目资源库）**：通过 `library_project.go` 同源代理调用 `Lunar_Harness` 资源库接口（`/library/api/*`），覆盖项目内全部根（`documents` / `multimedia` / `unknown`）：
   - **目录树与列表**：左侧可展开目录树（带条目计数、当前目录高亮），右侧面包屑、目录内容与跨目录搜索（仅文件，最多展示 300 条并提示）；不保留本地文件索引缓存，每次刷新/操作后重新请求项目树。
   - **文件预览**：代码/文本带行号与类型/大小/时间/状态摘要；图片支持点击打开大图灯箱；音频内嵌播放器；视频内嵌预览（`<video poster>` 使用 `/api/library/thumb/<path>` 首帧封面，不显示黑屏）；压缩包（zip/tar 等）只读目录浏览（进入子目录/面包屑）；其他类型显示占用信息占位。
   - **资源元数据与回收状态**：项目文件预览模态框、图片/音频灯箱与画廊文本预览统一显示两块面板——「资源元数据」（入库时间、句柄 ID、保留积分、描述状态）与「回收状态」（回收预期：`永不销毁` / `预计 N 小时后销毁`，剩余周期 ≤8 橙色提醒、≤3 红色提醒，文件本体已回收则显示 `文件本体已回收，句柄保留`）。字段全部实时来自宿主 `GET /library/api/meta`（经 `/api/library/project/meta` 同源代理），无本地记账；新上传但尚未入库索引的文件如实显示 `—` / `永不销毁`。
   - **文件操作**：重命名、移动（目标目录下拉并排除当前目录）、删除（二次确认）；均调用宿主真实落盘操作，成功后强制刷新项目树与状态并同步创作画廊。
   - **沙箱运行**：`.html/.htm` 以 `iframe sandbox="allow-scripts allow-forms allow-modals allow-popups"` 加载项目文件（不授予 `allow-same-origin`）；`.js/.mjs` 读取源码后包装控制台捕获并写入 `srcdoc` 执行，支持「重新运行」，源码上限 300000 字符。运行结果与捕获输出直接显示在沙箱中。
   - **有状态文件**：有编辑记录的路径显示状态徽标（`active` 黄色=进行中、`ok` 绿色=已通过、`error` 红色=出错），并显示宿主记录的最近操作。
3. **变更记录（仿 Git 视图）**：左侧为有状态文件列表（状态点、路径、最近操作、状态、时间，支持关键词筛选）；右侧为全局变更时间线（分页每次 30 条、路径筛选 260ms 防抖、刷新、加载更多）或单文件历史（每次 40 条、加载更早、返回全部变更）。
   - 每条记录显示序号、操作类型（创建/修改/重命名/移动/删除/append/insert/replace/overwrite/patch 等中文映射）、时间、路径与 diff；diff 超过 12 行默认折叠为 `<details>`，展开显示完整内容，不截断行内容。
   - 从文件预览的「变更记录」按钮可直接跳到该文件历史。
   - 这些变更/状态来自 `Lunar_Harness` 资源库自身维护的真实编辑记录；Art Studio 不另建台账，也不缓存已删除文件。

## 后端接口

- 状态与模型：`GET /api/status`、`GET /api/models`、`POST /api/models/load`、`POST /api/models/unload`、`GET /api/personas`（统一人设库：3 个预设外观人设 + 宿主 `character.db` 自定义角色；返回 `{ok,source,personas,presetCount,customCount,customSource,customError?}`）
- 上游：`GET /api/upstream/probe`（探测已运行的 `Lunar_Harness`：200 返回 `{ok:true,ready:true,upstream}`，不可用返回 503 与中文原因；不再提供 `/api/upstream/start`，不主动拉起宿主）
- 任务进度：`GET /api/tasks?keys=art:<taskID>`（服务端向上游 `/art/api/tasks` 查询真实阶段与百分比）
- 运行：`POST /api/run/image | upscale | music | align | chat | tts | video`；`/api/run/image` 请求体可选 `ephemeral:true`（MV 分镜画面专用：上游走 `b64_json`，响应返回 data URL 与 `meta.ephemeral:true`，不写入 `generated/images`；普通图像生成仍按 `response_format:"url"` 落盘资源库）。`/api/run/video` 请求体 `{taskId, modelId, prompt, negativePrompt, width, height, frames, fps, steps, seed, initImage?, endImage?, refImages?, refAudios?, hires?, hiresWidth?, hiresHeight?}`，返回 `{ok, video:{url,path,name,width,height,frames,fps,duration,hasAudio,mime,size,mtime,kind}, source?, meta:{modelId,modelName,endpoint,elapsedMs,engineMs,taskId,hasInit,hasEnd,hasRefImage,hasRefAudio,hires,transcode,width,height,frames,fps,hasAudioTrack,warning?}}`
- 分镜故事成片：`POST /api/video/compose`（`video_compose.go`）：请求体 `{taskId?, name?, title?, clips:[资源库视频路径/URL], voices:[{audio, shotIndex?, start?, gainDb?, text?}], bgm?, bgmVolume?, clipsAudio:"mute"|"keep", voicePad?, voiceGainDb?, fadeOut?, width?, height?, fps?, label?}`；至少 1 段视频、最多 8 段视频/8 条配音；片段按数组顺序硬切拼接，配音未给 `start` 时按 `shotIndex` 对应片段起点加 `voicePad`（单条配音从开头加 `voicePad`）；BGM 自动循环并淡入淡出。返回 `{ok, video:{url,path,name,width,height,frames,fps,duration,hasAudio,mime,size,mtime,kind:"video"}, meta:{clipCount,voiceCount,hasBGM,bgmVolume,clipsAudio,width,height,fps,frames,duration,clipDurations,clipStartTimes,voiceStartTimes,elapsedMs,taskId}}`
- TTS 说明：`POST /api/run/tts` 请求体含 `modelId`、`text`、可选 `refAudioData`（WAV base64/data URL）、`refText`、`instruct`、`lang`、`seed`、`temperature`、`disablePostproc`、`name`、`ephemeral`；响应返回 `audio{url,path,name,duration,sampleRate,voice,engine,cached,size}` 与 `meta{modelId,modelName,endpoint,engine,elapsedMs,...}`；生成的 WAV 写入 `local_data/multimedia/generated/music/`，未命名时自动 `语音-YYYYMMDD-HHMMSS`，重名追加 `-2..-999`。`ephemeral:true` 时不写入资源库，改为返回 `audio{dataUrl,data:"audio/wav;base64,...",duration,sampleRate,voice,engine,ephemeral:true}` 供演出逐句配音使用。非克隆语音模型收到参考音频会返回 HTTP 400 中文错误。
- 创作资源库：`GET /api/library/tree`、`GET /api/library/file/<path>`、`GET /api/library/thumb/<path>`（视频首帧 JPEG 封面）、`GET /api/library/text?path=...`、`POST /api/library/upload-image | upload-audio | save-image | delete`；扫描与文件流覆盖视频（mp4/webm/mov/mkv）与 HTML（html/htm）
- 音乐 MV：`POST /api/mv/build`（`mv.go`）：请求体 `{title, duration, audio:{path?,url?,name?,dataUrl?}, lyrics, timeline:{duration,totalMs,lines}, scenes:[{index,tag,tagLabel,text,lines,timedLines,start,end,shot,motion,prompt,imageIndex}], images:[{index,path?,url?,name?,dataUrl?}], videoDataUrl?}`；统一落盘到 `local_data/multimedia/generated/mv/<作品名>/` 并返回 `mv` 资产引用。
- 演出视频（Performance）：`GET /api/performance/catalog`（主持团人设 / 24 动作帧 / 音色就绪状态 / 13 首预生成 BGM 曲库 / 18 张 `.webp` 内嵌背景与 6 套场景站位布局 `backgroundLayouts` / 默认全员 ID，`source:"assets_embed:performance"`）、`GET /api/performance/voice/<hostId>`（内嵌主持参考音色 WAV）、`GET /api/performance/asset/<host>/<action>.webp`（内嵌透明动作帧 WebP）、`GET /api/performance/background/<scene>/<style>`（内嵌 16:9 背景 WebP；旧 `.png` 路径返回 404）、`GET /api/performance/bgm/<safe-file>.ogg`（内嵌 `.ogg` 曲库背景音乐流，支持 Range）、`POST /api/web-search`（代理宿主 `/web-search/`，请求 `{query}`，返回 `{ok,query,report,elapsedMs}`）；`POST /api/performance/build`（`performance_build.go`）：请求体 `{title, presentation:"dialogue|subtitle", script, voice:{modelId,lines:[{speaker,text,mood,action,sceneId,visualPrompt,pauseAfter,audio:{dataUrl?,path?,url?,name?,duration?}}]}, visuals:{backgrounds:[{sceneId,image}], visuals:[{lineIndex,image}], transitions:[{index,afterLine,image}]}, bgm:{source,presetId?,title?,audio:{...},volume,loop,lyrics?,style?}, videoDataUrl?, coverDataUrl?, apiBase?}`；`visuals.backgrounds` 缺省时自动从内嵌背景包按场景选配背景与 `16:9` 站位布局，show/HTML 中的内嵌背景、动作帧、BGM 均写为 `/api/performance/...` 地址而非本地副本；一次性写出统一作品夹并返回含 `cover` 的 `performance` 资产引用。
- 宿主侧（演出新增）：`POST /web-search/`（`subsystem/lunar_harness/server/web_search.go`，请求 `{query}`，返回 `{ok,query,report,elapsedMs}`；Art Studio 仅做同源代理，不暴露宿主地址给前端）。
- 项目资源库（同源代理宿主）：`GET /api/library/project/tree | edits | history | changes | meta | archive`、`POST /api/library/project/rename | move | delete`、`GET /api/library/project/file/<path>`（流式 + Range，保留 Content-Type）
- 宿主侧：`POST /agent/images/upscales`（`upscale.go`，真实 ESRGAN 超分并落盘返回 URL/宽高）、`POST /agent/videos/generations`（`httpapi/engine.go`，支持 `scheduler/hires/ref_images/ref_audios`，参考音频自动转临时文件并在任务结束后清理）；宿主进程运行期间提供 `/library/api/*` 与 `/art/api/tasks`。

## 构建与验收

```powershell
$env:Path = 'C:\Users\196530\sdk\go1.26.2\bin;D:\mingw64\bin;' + $env:Path
cd D:\Lunar_Astral_Agents\subsystem\art_studio
gofmt -w .; go vet ./...; go build -ldflags="-s -w -H windowsgui" -trimpath -o ..\..\Lunar_ArtStudio.exe .
```

修改前端 JS 后必须重新 `go build` 才会嵌入 exe 生效。验收脚本位于 `environment/test/art-studio-e2e/`：

- `node test-ui-library.mjs`：左侧导航扁平化（3 个资源库导航项、名称/顺序/高亮/标题同步、无嵌套模式页签、徽标与项目文件计数来自真实扫描）；资源库模式切换性能；项目目录树/搜索/预览（代码、图片、音频、压缩包）/资源元数据与回收状态（含积分回收跟踪文件的负保留积分与 `预计 N 小时后销毁` 高亮）/重命名/移动/删除真实落盘；HTML 与 JS 沙箱运行及控制台捕获；仿 Git 有状态列表/全局时间线/单文件历史/diff 折叠；5 个视口的项目与变更视图响应式与文件预览模态适配（含 390 单列堆叠）；夹具与数据库基线清理（55 项）。
- `node test-persona-node.mjs`：独立「人设库」节点与多角色逻辑回归（历史脚本，仍按旧分组多选契约断言，需按纯提供者模式更新）；当前验收以 Go 单测与下方紧凑节点/模板边校验为准。
- `node test-ui-persona.mjs`：真实浏览器 + 真实 `Lunar_ArtStudio.exe` + 隔离项目根 + 模拟宿主——`GET /api/personas` 合并 3 预设 + `character.db` 自定义星野、添加节点菜单人设分类、MV 模板独立人设库节点与连线、三幕按歌词点名与轮换注入并跑通 MV 生成、作品目录唯一一套分镜、两个含人设库的 MV 模板无节点重叠且全部位于可视画布内、零控制台错误（历史脚本，旧多选点击流程需按纯提供者节点更新）。
- `node test-ui-mv-dedup.mjs`：真实浏览器 + 真实 exe 连续两轮 MV 生成，验证 ephemeral `b64_json`、作品目录唯一一套 `shot-XX`、无 `generated/images` 副本、资源库 2×3 张分镜、两轮均通过模板人设库节点由歌词自动注入人设（默认示例歌词解析为通用基础人设）（18 项）。
- `node test-ui-graph.mjs`：画布 / 25 节点（含独立人设库节点，6 个分类）/ 模型方案选择器位于 `MODEL` 输出端口左侧槽位且与端口同行对齐 / 渐变柔光连线 / 连线 × / 10 模板（含音乐 MV 模板 10 节点 15 连线与「歌曲 MV 全流程」14 节点 21 连线）/ 默认自适应放大 / TTS 模板与语音模型分组 / 品牌图标 / 响应式 / 添加节点菜单（1440 与 390 窄屏无溢出、无重叠）/ 直接修改 `models.yaml` 热增删模型 / AI 作词精简端口与零多余控件 / 创作画廊 8 分类无台账与真删盘 / 素材预览内嵌与灯箱资源元数据面板（需真实 Harness 在线）。
- `node test-mv-core.mjs`：MV 纯逻辑——按 `[verse]/[chorus]/[outro]` 等段落标记拆分、中文/编号/大小写变体识别、带时间轴按段落首句起唱点切镜且首尾相接、无时间轴按字量估算兜底、无标记兜底分段、配图地址归一化（15 项）。
- `node test-mv-api.mjs`：真实后端 `POST /api/mv/build`——统一作品文件夹落盘音乐/歌词/时间轴/`mv.html`/分镜配图、同目录 `./` 相对引用且无外部 CDN、`timeline.json` 统一 schema、`mv.html` 可经资源库访问且被 8 分类扫描识别（11 项，临时产物自动清理）。
- `node test-performance-redmoon.mjs`：本轮真实端到端验收——正式标题《月亮为什么有时候是红色的？》完整工作流、内嵌资源全走 HTTP API（作品夹零副本）、独立 `cover.png`（1280×720）、转场无「转场」标注、对话框无角色标签、句中/句尾打字机字幕、两幕预留位落位、图层置顶强调、片尾无圆框比心与 HTML + MP4 产物（报告 `out/perf-redmoon-report.json`）。
- `node test-performance-embed.mjs`（旧版资源布局验收脚本，已由 `test-performance-redmoon.mjs` 与新 Go 单测覆盖）。
- `node test-perf-elastic-layout.mjs`：前端 Q 弹曲线/内嵌目录选配/buildPerfShow 数据纯逻辑测试（9 项）；`node test-perf-outro.mjs`：片尾谢幕卡回归（8 项）。
- `node test-ui-mv.mjs`：浏览器验证——AI 作词节点移除文本框/下拉/按钮且空字段区隐藏；MV 模板 10 节点 15 连线（含独立人设库节点）与四类 MV 节点端口/输出形式；音频预览与时间轴预览自定义全宽播放器宽度自适应、时间不截断、真实拖动定位并刷新时间标签；MV 预览 iframe 与作品信息；真实执行「音乐 MV 生成」节点（HTML 模式）调用后端产出统一作品夹并清理；浏览器 Canvas + MediaRecorder 真实录制短视频输出（MP4/WebM dataURL）；零控制台错误（需真实 Harness 在线）。
- `node test-ui-plus.mjs`：默认方案来自 `mapping.default_render`、模型标签与控件显隐、`models.yaml` 的 `studio.capabilities` 驱动隐藏、负面提示词多行、图像尺寸与比例输出、比例预设与调整、预览与灯箱缩放、真实超分、长图自动/手动裁剪、真实分块生成进度与拼接还原、清理基线（48 项）。
- `node test-ui-tts.mjs`：真实 TTS 全链路——17 个方案中 3 个语音模型能力推导、TTS 槽位加载态、语音合成模板 4 节点 3 连线、Qwen/QwenDesign/OmniVoice 动态字段与能力标签、真实 Qwen 合成 WAV + 多档队列进度 + 音频预览播放、参考音频克隆成功与 QwenDesign 明确拒绝、资源库「生成音频」展示与删除后磁盘 404、产物清理回基线、零控制台错误（25 项）。
- `node test-ui-real.mjs`：真实模型链路——文生图、图生图（z-image-turbo + 重绘强度 + 图像素材大预览）、指令编辑、AI 作词 + 人声歌曲、歌词对齐 + 时间轴定位；验证 `/api/models` 动态返回 17 个方案（含 3 个 TTS）与 `defaults.tts`（50 项，测试产物自动清理）。
- `node test-region-edit.mjs`：框选修改纯逻辑单测（Node 直接 import `region-edit.js`）——选区归一化与夹紧、常规/贴边角/大选区/整图 `3840×2160`/极小图的裁切与输入规划（外扩覆盖选区、最小 384、最大 1024、**128 对齐**、比例失真 < 3%–16%）、400 组随机不变量、指令编辑与普通图生图两套提示词包装、羽化混合（边界权重 0、向内单调 smoothstep、羽化 0 整块替换、越界保护）。
- `node test-ui-region-edit.mjs`：真实浏览器 + 真实 `Lunar_ArtStudio.exe` E2E（35 项）——模板菜单与 `region-edit` 模板（4 节点 3 连线）、节点按钮、`1200×900` 合成原图、模态框预览按比例缩进面板不溢出、真实鼠标拖拽框选 `240×180px` 与位置比例、实时规划与纯函数一致且 128 对齐、右/左手柄缩放与拖回、空修改意见拒绝应用、中文输入、上下文范围滑块联动、应用写回节点数据与摘要、四节点按序运行（伪造 `loadModel`/`runImage` 的微小延迟，其余真实）、`runImage` 载荷（`ui-image-` taskId、`label:'框选修改'`、`ephemeral:true`、不发送 `strength`、128 对齐宽高、修改意见包装提示词、PNG 裁切输入）、Canvas 贴回像素级断言（选区外/裁切范围内外均保持原图、选区内部采用模型输出、原「多余的脚」位置被覆盖、边界保持原图向内有羽化混合）、框选修改节点自身无图片预览且结果由下游图像预览节点展示、真实 `/api/library/save-image` 落盘、零控制台错误；产物自动清理。
- `node test-ui-template-menu.mjs`：真实浏览器模板弹层 UI 布局 E2E（18 项）——分组两列卡片（4 组 15 个模板、计数徽标、「推荐」徽标、名称省略与悬停完整说明）、1440×900 菜单完整落在视口内且无横向溢出、`overflow-y:auto`、点击外部与 Esc 关闭、1440×640 矮窗口触发内部滚动并可用真实鼠标滚轮滚到最后一个模板、点击经滚动可见的模板正常载入（Ref2VA 6 节点 5 连线）、390×844 窄屏固定左右各 10px 单列无溢出且可滚动看到末尾、零控制台错误。
- `node smoke-ui.mjs`：真实入口冒烟，确认加载无 JS/控制台/资源错误。

运行前需先手动启动 `Lunar_Harness.exe`（默认 `127.0.0.1:36789`，可将 `system.developer` 设为 `true` 开启开发者模式暂停人格调度与桌宠），再启动 `Lunar_ArtStudio.exe -no-window -port 37890`（或窗口模式）；详细结果见项目根目录《星月艺术工坊-可用性测试报告》。

## 已知边界

- 歌词对齐依赖人声清晰度与歌词匹配度；极短（约 25 秒）AI 生成的整曲直接喂给对齐模型可能返回 422「未识别到匹配人声」，属对齐模型侧能力边界，界面会原样提示上游错误。
- TTS 语音引擎由宿主 broadcaster 单槽位托管：切换不同语音引擎（Qwen / QwenDesign / OmniVoice）会释放并重新装载槽位，耗时取决于模型体量；首次真实合成约 10–25 秒，界面按真实合成阶段显示进度而不虚构百分比。
- TTS 参考音频仅接受合法 RIFF/WAVE 数据；不具备 `voiceClone` 能力的语音模型（如 QwenDesign）连接参考音频会被前端警告并由后端拒绝，不会静默忽略。语音合成节点只渲染当前模型能力允许的字段，未展示的参数不会发送。
- 模型加载/切换与生成耗时由 `Lunar_Harness` 与本地 GPU 决定，界面只负责真实展示阶段与进度，不虚构等待进度。
- 创作画廊没有本地「记账」：界面显示完全来自 `local_data/multimedia` 的实时扫描结果；根目录 `tts-*.wav` 由 `Lunar_Harness` 的资源库 GC 按引用关系回收，不属于本应用的台账。项目文件模式同样实时读取项目树，变更记录只读宿主资源库自身的编辑记录。
- 项目文件列表/预览依赖 `Lunar_Harness` 进程存活（离线时明确提示先手动启动，不自动拉起）；跨目录搜索最多展示 300 条；压缩包只读浏览不提供在线解压写盘；沙箱仅运行 `.html/.htm/.js/.mjs`，且刻意不授予 `allow-same-origin`。
- 超分倍率目前由宿主 ESRGAN 实现固定为 ×4；长图分块数量与体积过大时仍受宿主超时与浏览器 Canvas 内存限制，未做超大长图压力测试。
- MV 视频输出依赖浏览器 `MediaRecorder` 与 `AudioContext` 实时录制（录制耗时约等于整曲时长，期间页面不能休眠）；宿主精简版 FFmpeg 不启用视频编码器。HTML MV 输出不依赖录制能力，始终可用。
- 音乐 MV 的歌词段落识别以方括号/中文方头括号标记为准；完全没有段落标记的纯文本歌词会按空行或每 4 行兜底切分，建议原创歌词显式包含 `[verse]/[chorus]/[outro]` 等段落标记以获得稳定分镜。
- 演出背景当前仅将 `16x9` 比例的 18 张 `.webp` 背景（6 场景 × 3 风格）随 exe 内嵌，`manifest.json` 仍保留 4:3 / 9:16 的布局数据但未嵌入对应图片（演出输出固定 16:9）；内嵌 BGM 为 13 首 `.ogg`（7 个不规范文件名已重命名为 ASCII 安全名并由 `music/manifest.json` 映射可读展示名与标题），制作源 `environment/resource` 仍保留但不参与运行期读取。资源经 WebP/OGG 压缩后随 exe 内嵌，`Lunar_ArtStudio.exe` 体积约 41.8 MiB（43,805,696 字节）。
- 本地视频生成受 12GB 显存档位约束：已验证 1024×576 / 124 帧 / 20 步约 15–25 分钟，1344×768 会 OOM；Ref2VA 不能与首帧/尾帧（`init_image` / `end_image`）同时使用，参考图最多 4 张、参考音频最多 4 条（后端按 8 秒、32kHz 立体声 PCM16 WAV 准备）；浏览器无法直接播放 Selenode 输出的 MJPEG AVI，必须经带 libx264 的 ffmpeg 转码为 H.264/AAC MP4（优先 `LUNAR_FFMPEG` / PATH / 仓库系统 ffmpeg；精简内嵌 ffmpeg 不含 libx264，转码失败时保留 AVI 并在预览节点明确警告）。
- 分镜故事工作流定位为「关键帧首尾帧 + 画外配音」：FL2VA 画面本身不按 TTS 逐字口型同步，台词由 `story.voice` 生成后叠加；`video.compose` 依赖带 libx264/AAC 的 ffmpeg（同 `findFFmpeg`，另需 `ffprobe`），单次最多 4 镜 5 张关键帧、8 段视频与 8 条配音；镜头之间为硬切无转场；长配音超过片段时长时会在成片总时长处截断，建议每镜台词控制在 4–6 秒（≤24 个汉字）。
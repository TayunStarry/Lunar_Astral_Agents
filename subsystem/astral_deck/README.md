# Astral Deck · 现代化终端观测台

Astral Deck 是完全独立于旧 `Lunar_Harness` 控制台的一套全新 TUI 系统：独立 Go 模块、独立命令 `astral`、独立样式与交互体系，只通过版本化契约 `deck/v1` 接触运行时数据。它负责**运行状态监控、执行流程诊断、参数配置、日志查看与导出、HTTPS 共享接入、桌面操作授权**。

- 模块名：`LunarSubsystem/AstralDeck`
- 目录：`subsystem/astral_deck/`
- 入口：`cmd/astral`（TUI）、`cmd/astral-gateway`（deck/v1 HTTP 网关）
- 终端层：`github.com/gdamore/tcell/v2`（Windows Terminal / Linux 终端、鼠标、CJK 宽字符、颜色降级）
- 最低规格：**80×24 无横向滚动**；推荐 100×30 以上

---

## 1. 调研范式与落点

| 项目 | 吸收的成熟范式 | 本系统落点 |
|---|---|---|
| htop | 顶部固定摘要 + 实时列表；筛选/搜索；单键行内操作 | 全局状态条；总览 KPI；统一 `/` 筛选 |
| ncdu | 单一对象逐层下钻；Enter 进入、Esc 返回；路径即上下文 | 列表 → 详情 → 浮层；上下文栏面包屑 |
| lazygit | 多面板同一时刻只有一个焦点；数字键直达；切页保留状态；底部动态动作栏 | `Tab` 移焦点、`1–9` 直达；每页独立保存选择/焦点/筛选 |
| k9s | 资源视图；`:` 命令、`/` 过滤、`?` 帮助；快捷键随对象变化 | 命令面板、上下文帮助、右键/操作菜单随对象变化 |
| btop | 卡片化、响应式布局、键鼠同权 | 断点布局；鼠标事件复用同一 Action |
| lnav | 日志按时间与级别聚合；直方图；错误跳转；详情浮层 | 日志计数、24 桶直方图、重点/错误跳转、速览/全文双模式 |
| k9s / lazygit | 破坏性操作不设裸单键 | 所有写操作统一 `a` 菜单 + 影响确认 |

七条设计铁律：一页只回答一个主问题；统一导航语法；键盘完整、鼠标同权；通用键少、语境键短；先结论、后证据、最后原文；实时状态必须诚实；不靠死记硬背。完整设计文档见仓库会话计划《Astral Deck 全新 TUI 设计方案》（plan v1）。

---

## 2. 快速开始

环境需要 Go（本机路径示例：`C:\Users\196530\sdk\go1.26.2\bin\go.exe`，如未加入 PATH 请替换下面的 `go`）。

```powershell
cd subsystem\astral_deck

# 直接体验完整演示数据源（终端里运行）
go run ./cmd/astral --demo

# 网关 + 客户端（两个终端）
go run ./cmd/astral-gateway                 # 默认 127.0.0.1:18764，Demo 数据源
go run ./cmd/astral --gateway http://127.0.0.1:18764
go run ./cmd/astral-gateway --readonly      # 只读能力演示（操作与配置写入被禁用）

# 真实 Selenode 运行时上游（推理槽位 / 模型 / KV 观测与模型控制）
go run ./cmd/astral-gateway --addr 127.0.0.1:18764 --upstream http://127.0.0.1:<运行时端口>
go run ./cmd/astral --gateway http://127.0.0.1:18764

# 日志持久化（分段 JSONL + 保留清理；Demo 与上游模式均适用）
go run ./cmd/astral-gateway --log-dir local_data\logs --log-segment-mb 4 --log-retention-days 7 --log-max-mb 64

# 无颜色 / ASCII / 关闭鼠标 / 降低刷新频率
go run ./cmd/astral --demo --no-color --ascii
go run ./cmd/astral --demo --no-mouse
go run ./cmd/astral --demo --reduced-motion

# 真实宿主：直接启动 Lunar_Harness 主程序（默认主界面已是 Astral Deck）
cd subsystem\lunar_harness
go run .                         # 全屏 Astral Deck 控制台
go run . -developer              # 本次启动开启开发者模式（暂停人格 Tick 与桌宠、开放 WebView 开发者工具、不自动弹出前端）；运行期在配置页热切换 general.system.developer，无需重启
```

构建与测试：

```powershell
go build ./...
go vet ./...
go test ./...
go test -race ./...
```

`astral` 参数：`--demo`、`--gateway URL`、`--no-color`、`--ascii`、`--no-mouse`、`--reduced-motion`、`--export-dir DIR`、`--log-dir DIR`、`--log-segment-mb`、`--log-retention-days`、`--log-max-mb`（后四项仅嵌入演示后端使用；网关模式以服务端为准）。
`astral-gateway` 参数：`--addr`（默认 `127.0.0.1:18764`）、`--readonly`、`--export-dir`（默认 `local_data/exports`，可用环境变量 `ASTRAL_EXPORT_DIR` 覆盖）、`--upstream URL`（空则使用 Demo 后端；非空则启用真实 Selenode 运行时适配器）、`--log-dir`（留空仅内存）、`--log-segment-mb`（默认 4）、`--log-retention-days`（默认 7，`<=0` 关闭按天清理）、`--log-max-mb`（默认 64，`<0` 关闭总大小上限）。
Lunar_Harness 宿主参数：`-astral-no-color`、`-astral-ascii`、`-astral-no-mouse`、`-astral-reduced-motion`（刷新节拍 400ms → 1s）、`-astral-readonly`、`-astral-export-dir`（默认 `local_data\logs`）、`-astral-log-dir`（默认 `local_data\logs`）、`-astral-log-segment-mb`（默认 4）、`-astral-log-retention-days`（默认 7）、`-astral-log-max-mb`（默认 64，负值关闭上限）。

当前 `astral-gateway` 默认挂载**演示后端（Demo）**；传入 `--upstream` 时挂载真实运行时适配器 `hostdeck`（当前覆盖模型/槽位/KV 观测与模型/KV 控制，边界见第 9、11 节）。

---

## 3. 八页架构与信息边界

| 页码 | 页面 | 唯一主问题 | 首屏直接呈现（无需按键） | 不承载 |
|---|---|---|---|---|
| 1 | 总览 | 现在是否正常？先看什么？ | 服务在线与运行时长、活动/队列、近 15m 错误、P95、VRAM、KV 命中；**开发者模式（`general.system.developer`）**在配置页热切换，无需重启：开启后暂停人格 Tick 与桌宠、开放 WebView 内置开发者工具、不自动弹出前端，前端界面与其他业务机制照常运行；需要关注 Top3；**当前活动**（面板内部依次展示「创作进度」子区：进行中创作任务的作品、进度条、阶段与 `[8 查看全部]`，以及「运行任务」子区及当前步骤；创作进度不再单独占全宽横条，窄屏/低高度自动收敛显示行数）；推理与容量摘要（优先显示已装载的主推理模型，无则显示主推理模型未装载与 KV/RAM 容量，不显示 CPU 歌词对齐等辅助槽位）+ 吞吐 sparkline | 完整日志、原始配置、单步细节 |
| 2 | 执行 | 现在谁在思考、调用什么、输出什么？ | 模型轮次 KPI；左侧智能体轮次列表（角色、阶段、模型、耗时、工具数，一屏同时收拢思考/实况/智能体信息）；右侧同屏展示**思考过程**、**模型输出**、**工具调用**（名称/状态/参数/完整结果）；`Enter/Space` 打开完整可滚动全文且不省略内容；`a` 进入关联运行详情、步骤证据、取消/重试与日志范围 | 全局资源趋势、配置编辑 |
| 3 | 资源 | 模型在哪里跑？资源与 KV 是否健康？ | GPU/吞吐/首字/CPU/KV 命中/RAM 资源条；模型槽位表（槽位名完整显示、模型、状态、装载实测 VRAM、上下文、吞吐）；KV RAM/SSD 容量条、条目、命中、读写、主体分布；最近变更 | 单次运行逐步时间线 |
| 4 | 日志 | 发生了什么？完整原因是什么？ | 范围面包屑、全部/关注/错误计数、近 15 分钟直方图；速览表（字形+时间+级别+组件+消息，重复组折叠与 `↵N行` 徽标）；选中字段条 | 资源大盘、配置表单 |
| 5 | 配置 | 当前生效值是什么？改动后果是什么？ | 分类树 + 参数表（参数、来源、生效值、生效方式/需重启/下次请求）；6 行详情区：换行说明、来源、生效、校验、当前值/默认值/直接保存提示；顶部本次可撤销计数与需重启提醒；Enter 直接编辑或切换并立即保存 | 历史日志流、模型运行详情 |
| 6 | 网络 | 手机等终端如何通过 HTTPS 接入？ | 代理运行/连接数/端口 KPI；HTTPS 状态与 URL；后端端口、代理端口、绑定 IP（←/→ 切换本机地址）；启动/停止按钮；运行中显示**白底黑模块 + 静区**的可扫描二维码与地址 | 模型/日志正文 |
| 7 | 安全 | 桌面操作是否已授权？当前任务如何？ | 授权/任务/密钥/可见范围 KPI；完整密钥分组展示；解锁 / 锁定 / 中断按钮；桌面任务状态、指令、起止时间与结果/错误 | 完整日志流、模型信息 |
| 8 | 创作 | 正在进行哪些创作？各自到哪一步了？ | 进行中/最近完成/失败/进行中平均进度 KPI（全页唯一进度条位于平均进度卡）；任务列表（状态字形、类型列、完整作品标题单行展示、阶段、百分比；进行中优先，其次失败与完成）；详情区（状态与主百分比、当前阶段、耗时、更新时间、失败原因、任务标识，不重复作品标题）；窄屏上下堆叠、宽屏左右分栏 | 重复进度条、模型轮次全文、配置表单 |

### 3.1 外壳与自适应

所有页面共享同一外壳：深海蓝黑底色；顶栏（品牌徽标 + 八个紧凑编号页签 + 待关注角标 + 连接状态 + 时钟）、上下文栏（面包屑 + 芯片 + 更新时间）、主体、底部可点击动作栏、toast。KPI 与列表采用两层卡片（标签/主值）与左侧色条；面板使用圆角描边和独立内容底色；选中行使用高对比蓝色底。浮层覆盖但保留上下文，`Esc` 逐层关闭。

- **80×24**：单栏或压缩双栏，隐藏次要列；总览上下堆叠；配置隐藏来源列；底部最多 4–6 个关键动作。网络页在 64 列起即左右分栏展示代理面板与二维码。
- **100×30**：默认双栏主从；显示来源/级别/上下文等次要列。
- **160×44**：保留更多空白，显示更长消息与完整列，不堆砌额外指标。
- 全局最低可用尺寸 36×8，低于该尺寸会显示当前实际列×行与最低要求；网络页二维码块本身需要 29×15，建议终端至少 **66×22**（低高度时会省去二维码边框以保留完整码面）。
- 断连时保留最后一次快照并进入 `重连中`/`不可用` 状态，不清空页面。

### 3.2 非正常态

首次无数据、服务不可用、重连中、暂停、数据滞后（>5s）、只读权限均有独立标签与文案；颜色之外始终配合字形与文字。

---

## 4. 导航路径与作用域

四层位置模型：**页面 → 页内子视图 → 对象详情 → 浮层**。

- 页面由 `1–8` 直达，各页独立保存子视图、筛选、焦点与选择。
- 页内子视图由 `[` / `]` 或点击切换：执行（思考过程/模型输出/工具调用）、日志（全部/关注/错误）。
- 对象详情由 `Enter` 打开；`Esc` 返回原列表位置。
- 浮层：帮助、轮次全文、运行/步骤/模型详情、日志全文、操作菜单、确认框、导出单、导出任务。

主要跳转：

```
总览 ─┬─ Enter/点击 待处理事项 ─→ 对应对象（智能体/运行跳转执行页定位轮次；模型跳资源页；日志错误项直接进入日志范围）
      ├─ Enter/点击 活动运行 ───→ 执行 · 定位该运行关联的智能体轮次
      └─ 点击 队列/错误 KPI ───→ 执行或日志范围
执行 ─┬─ ↑↓ / f ───────────────→ 切换智能体轮次 / 定位最新轮次
      ├─ Tab / ←→ / [ ] ───────→ 切换 思考过程 / 模型输出 / 工具调用 焦点栏目
      ├─ Enter / Space ────────→ 完整可滚动全文（完整思考、输出、每次工具参数与结果）
      ├─ a ───────────────────→ 运行详情/步骤详情、取消/重试（按能力与状态提供）
      └─ l ───────────────────→ 日志 · 按选中轮次的智能体与运行筛选（Esc 返回执行页）
资源 ─┬─ Enter 模型 ──────────→ 模型详情
      ├─ l ───────────────────→ 日志 · model=qwen-4
      └─ a ───────────────────→ 装载 / 卸载 / 释放 KV（确认框）
日志 ─┬─ Space（或 Enter 非重复组）→ 全屏全文检查器（结构化 / 原始 JSON，[ ] / Tab 切换）
      ├─ Enter 重复组 ────────→ 展开/折叠（只影响显示，不影响计数与导出）
      ├─ n / N ───────────────→ 下/上一条重点或错误（速览与全文内均可用）
      └─ e ───────────────────→ 导出单（当前筛选全部匹配，或仅选中事件）
配置 ─┬─ Enter 编辑/切换 ─────→ bool 一键翻转、enum ←/→ 选择、其余底栏输入；Enter 立即校验保存
      ├─ u ───────────────────→ 撤销最近一次已保存的修改（写回旧值）
      └─ l ───────────────────→ 日志 · component=config（审计）
网络 ─┬─ Enter（字段行）──────→ 编辑后端/代理端口；IP 行或 ←/→ 切换绑定地址
      ├─ Enter（操作行）/ s ──→ 启动或停止 HTTPS 代理（停止需确认）
      └─ Tab / l / e ─────────→ 切换字段 / 查看代理日志 / 导出诊断日志
安全 ─┬─ Enter / u ───────────→ 输入桌面操作密钥并解锁（仅本机后端可见）
      ├─ s ───────────────────→ 锁定桌面操作（需确认）
      └─ x ───────────────────→ 中断运行中的桌面任务（需确认）
创作 ─┬─ Enter / Space ───────→ 完整进度详情（阶段、耗时、失败原因、任务标识）
      ├─ ↑↓ / j k / 滚轮 ─────→ 切换任务（进行中优先，其次失败、完成）
      ├─ / ───────────────────→ 按作品名、类型、阶段或状态筛选
      └─ l / e / a ───────────→ 全局日志（Esc 返回创作页）/ 导出 / 操作菜单
总览「当前活动」内的「创作进度」── 点击 [8 查看全部] 或按 `8` ─→ 创作页
```

**上下文跳转规则**：任意页面 `l` 都带上对象范围进入日志，面包屑显示 `日志 / run=#1282` 并附来源芯片；`Esc` 在日志页先清范围并返回来源页；若用户切页，返回链失效但范围保留直到手动移除（`Backspace` 或 `Esc`），范围始终可见。

---

## 5. 全局交互体系

### 5.1 键盘

| 范围 | 按键 | 动作 |
|---|---|---|
| 全局 | `↑/↓`、`j/k` | 移动选择 |
| 全局 | `PgUp/PgDn`、`Home/End`、`g/G` | 翻页 / 首尾 |
| 全局 | `Enter` | 打开 / 下钻 / 展开重复组 / 打开全文 |
| 全局 | `Esc` | 关闭浮层 → 清除输入 → 清除日志范围并返回来源；不丢原选择 |
| 全局 | `Tab` / `Shift+Tab` | 切换面板焦点 |
| 全局 | `1–8` | 直达页面：总览 / 执行 / 资源 / 日志 / 配置 / 网络 / 安全 / 创作 |
| 全局 | `[` / `]` | 切换页内子视图（日志页为 全部→关注→错误→全部） |
| 全局 | `/` | 筛选/搜索当前视图（输入即更新过滤；日志页全字段检索） |
| 全局 | `:` | 命令面板（支持 `日志 run=1282 important`、`:logs level>=warn`、`:导出`、`:资源`、`:帮助`、`:主题 ascii`、`:前端` / `:前端 记忆库` 等） |
| 全局 | `?` | 上下文帮助（全局导航 / 当前页 / 鼠标 / 连接态说明）；帮助内 `/` 搜索条目，`Enter` 保留筛选，`Esc` 先清除搜索再关闭 |
| 帮助内 | `/`、输入关键词 | 实时过滤帮助条目（多词 AND、忽略大小写）；无匹配时提示“没有匹配的帮助条目” |
| 全局 | `Space` | 日志页打开全文（速览 ↔ 全文主视图）；其他页按提示可用 |
| 全局 | `p` | 暂停/恢复实时显示（后台游标继续，显示缓存条数） |
| 全局 | `f` | 回到最新并恢复跟随 |
| 全局 | `r` | 刷新快照/重试连接 |
| 全局 | `w` | 重新打开前端群聊窗口（前端页面被关闭后重新唤起；已打开时由窗口层置前） |
| 全局 | `l` | 以选中对象为范围进入日志 |
| 日志页操作菜单 | `a` → `清空历史日志` | 删除全部已落盘历史分段并清空当前日志列表（需确认） |
| 全局 | `e` / `E` | 打开导出单（当前范围） / 查看导出任务列表 |
| 全局 | `a` | 操作菜单（所有写操作统一入口，危险项二次确认） |
| 全局 | `q` / `Ctrl+C` | 关闭浮层 / 退出；有运行中的导出任务或未结束的确认流程时先确认 |
| 日志 | `i` | 只看重点（再按回到全部） |
| 日志 | `n` / `N` | 跳到下/上一条重点或错误 |
| 日志 | `v` | 全文内切换自动换行 |
| 全文（结构化） | 自动加载 | 对带 `run_id` 的事件查询同一 Run 前后 ±30 秒的其他事件并按时间列出；原始 JSON 视图不混入该区块 |
| 日志 | `t` | 切换日志时间的绝对/相对显示（同时作用于资源页最近变更时间） |
| 日志 | `Backspace` | 清除当前日志范围与筛选 |
| 全文 | `[` / `]` / `Tab` | 结构化 ↔ 原始 JSON |
| 导出任务 | `c` | 取消选中任务；`e` 新建导出；`Esc` 关闭 |
| 执行页 | `↑↓` / `Tab` / `←→` / `[ ]` / `Enter` / `Space` / `a` / `f` / `/` | 切换轮次 / 切换思考-输出-工具栏目 / 同上 / 打开完整可滚动全文 / 同上 / 打开运行详情、取消或重试 / 定位最新一轮 / 按角色与内容筛选 |
| 网络页 | `Enter` / `Tab` / `←→` / `s` | 编辑当前字段或启动代理 / 切换字段 / 切换绑定 IP / 停止代理（确认） |
| 安全页 | `Enter` / `u` / `s` / `x` | 解锁（输入密钥）/ 输入密钥 / 锁定（确认）/ 中断桌面任务（确认） |
| 创作页 | `↑↓` / `j k` / `Enter` / `Space` / `/` / `a` | 切换任务 / 切换任务 / 完整详情 / 同上 / 按作品、类型、阶段或状态筛选 / 操作菜单 |
| 配置编辑 | bool：`Enter` 直接翻转并保存；enum：`←/→` 或 `↑/↓`/空格选择，`Enter` 保存；其余在底栏输入，`Enter` 保存、`Esc` 取消 | 预填当前值，输入即整段替换旧值、退格逐字修改；本地校验（整数、范围、枚举、JSON 数组、非空）后直接提交 `ApplyConfig`；失败时保留输入并在底栏右侧显示原因 |
| 配置撤销 | `u` | 撤销最近一次已保存的修改并写回旧值；密钥修改不可撤销；需重启项仅提示“重启后生效”，绝不自动重启 |

### 5.2 鼠标（与键盘同权，复用同一 Action）

| 鼠标动作 | 等价操作 |
|---|---|
| 单击页签 / 子视图 / 底部提示按钮 / 导出单字段 | 切换页面/视图、执行动作、切换字段或选项 |
| 单击行 / 面板 | 聚焦并选中该行（左键） |
| 双击行（450ms 内同一目标） | `Enter` 下钻 / 打开全文 / 展开 |
| 滚轮 | 移动当前列表/全文选择；日志手动上滚自动暂停跟随 |
| 浮层滚动条 | 右侧滚动条显示轨道与滑块；按住左键拖动可定位到任意位置（PgUp/PgDn/Home/End 等价） |
| 拖选复制 | 在无点击目标的正文区域按住左键拖选文本，松开后复制到系统剪贴板（Windows 直接调用 Win32 剪贴板 API 写入 UTF-16，中文不乱码；macOS `pbcopy` / Linux `wl-copy`/`xclip`/`xsel`，并写入终端剪贴板） |
| 右键 | 若在对象页则选中该行并打开当前上下文操作菜单（配置页不设菜单，仅提示直接编辑）；有浮层时关闭返回；同时取消拖选 |
| `Shift+左键` | 直接忽略，保留终端原生文本选择 |
| `--no-mouse` | 完全关闭鼠标捕获，全部功能仍可由键盘完成 |

### 5.3 确认与反馈

- 只读导航、筛选、视图切换立即生效。
- 导出先进入导出单，明确范围总条数、格式、是否含 payload、脱敏级别；选择“原始内容”时二次确认并在任务详情标记“原始内容（已记审计）”。
- 取消运行、重试、装载/卸载模型、释放 KV 等危险操作经 `a` + 确认框，展示影响对象与后果；配置修改随改随存（后端仍做校验、原子写入与回读，不生成备份），用 `u` 定向撤销而非二次确认，避免无价值的多余步骤。只读能力下写操作不显示或明确拒绝并说明原因。
- Toast 2–4 秒自动消失；错误 Toast 保留更久并提示查看日志。

---

## 6. 视觉与信息层级规范

- 深海蓝黑背景（`#0A1119`）、面板 `#101B27`、卡片/浮层表面 `#162637`；青蓝强调色 `#5CC8FF`，顶栏品牌与活动页签使用强调色底深色字；选中行 `#1D4666`。语义色：实时青 `#5AD7E6`、成功绿 `#63D29A`、警告琥珀 `#F0B75A`、错误珊瑚红 `#F07178`、信息蓝 `#79A8FF`、资源淡紫 `#C49BE8`、强文本 `#F1F8FF`、弱文本 `#8195AE`、边框 `#263A50` / 焦点边框 `#4FA8DB`。所有绘制样式自动继承所在画布背景，面板内部不出现默认底色破洞；`--no-color` 关闭全部显式配色，仅依靠字形、粗体与反显。
- 状态字形统一：`●` 运行/实时、`○` 排队/空闲、`◐` 加载/进行中、`✓` 完成、`!` 警告/重点、`×` 错误、`‖` 暂停、`·` 普通。ASCII 模式回退为 `* o ~ + ! x || .`；`--ascii` 同时切换圆角边框为 `+ - |`。
- 表格无竖线，数字右对齐，状态列宽固定；选中/焦点面板标题高亮并带完整圆角边框。
- 五层信息深度：L0 全局壳（连接/位置/告警/时间）→ L1 页摘要（≤6 判断指标）→ L2 工作区（列表/步骤/日志速览）→ L3 对象检查（详情浮层/来源链）→ L4 原始证据（全文/原始 JSON/导出）。

---

## 7. 统一日志框架与导出架构

### 7.1 事件模型（`internal/contract` + `internal/logcore`）

`LogEvent` 包含：`schema`、`id`、`seq`（单调游标）、`ts`、`level`（`TRACE/DEBUG/INFO/WARN/ERROR/FATAL`）、`kind`（`state/operation/result/error/audit`）、`code`、`component`、完整 `message`、关联字段 `run_id/step_id/agent_id/model_id/parent_id`、`duration_ms/outcome`、`attrs`、`important/important_reason`、`payload/payload_lines`、`redacted`。

- **重点与级别解耦**：`important` 独立字段并带原因，重点筛选 `i` 显示“关注 N”；不把普通 INFO 全部标重点。
- **查询语义**：`LogQuery` 支持全文多词（消息、事件码、组件、关联 ID、attrs、payload）、级别/最低级别、重点、时间窗、对象范围、事件 ID、游标（`after_seq`，仅返回 `seq > after_seq`）、分页（offset/limit/tail）。`Total`、`Counts`、24 桶 `Buckets` 始终对**全部匹配结果**统计；`Items` 只是当前页；重复组折叠只发生在显示层，不改变计数与导出。
- **并发安全**：`Store` 使用 `RWMutex`，`Append` 自动补齐 schema/seq/id/默认级别/payload 行数并克隆 attrs；读取返回副本。
- **脱敏**：`RedactEvent` 对 attrs 敏感键（authorization/cookie/token/secret/password/api_key 等）整体替换为 `••••`，对消息/payload/字符串字段中的 `Authorization/Cookie/token/password/Bearer` 等模式脱敏；`raw` 模式显式保留原文并标记。`RedactConfig` 对 secret 配置与 URL/文本中的密钥脱敏。

### 7.2 双模式日志展示

- **速览**：固定列“字形 + 时间 + 级别（宽屏显示）+ 组件 + 消息”。连续相同事件（Code/Component/Level/Kind/Run/Step/Agent/Model/Message 相同）折叠为 `[重复×N]`，`Enter` 展开/折叠并保留组内每条事件；包含 payload 的事件显示 `↵N行` 徽标。选中行下方常驻字段条（code/run/step/agent/model/duration/outcome），80 列不截断；被省略号收尾的视觉内容都能通过 `Space` 看到完整原文。
- **全文检查器（`Space`）**：全屏结构化视图，顺序为“元信息 → 完整消息 → 字段（attrs）→ payload 完整多行 → 同一 Run ±30 秒关联事件 → 原始 JSON”。`[`/`]` 或 `Tab` 切到原始 JSON 缩进视图；`v` 切换换行；`n/N` 在错误间跳转；完整日志超长可滚动并显示行号。
- **增量推送**：网关提供 `GET /deck/v1/stream?from=S+1`（SSE，事件 `log` 携带完整 `LogEvent`，`id` 为 `seq`，15 秒心跳注释，上游失败发送 `error` 事件）；网关模式客户端通过 `HTTP.Stream` 接收新日志并唤醒日志/任务刷新，同时保留 400ms 快照轮询负责状态对账与断线重连。
- **各页内日志**：总览只显示错误摘要；执行页把运行证据、步骤与智能体上下文收纳在操作菜单与详情浮层；资源页显示“最近变更”4 条；不存在多页内嵌完整日志流，统一通过 `l` 带范围进入日志页。

### 7.3 导出单与后台任务

日志页或任意对象页按 `e` 打开导出单：

1. **范围**：`筛选全部匹配（总 N 条，并非仅屏幕行）` 或 `仅选中事件`（带当前选中 ID；范围总数由后端查询确认）。
2. **格式**：`jsonl`（规范无损，机器消费）、`log`（人类可读纯文本）、`md`（级别统计 + 重点事件 + 全量时间线）、`zip`（诊断包）。
3. **包含 payload**：默认开启，完整保留多行大字段。
4. **脱敏**：默认“脱敏”；切到“原始内容”必须经过确认框，任务记录 `redaction=raw` 并在详情标注已记审计。
5. **目标与预计结果**：默认 `local_data/exports`（可用 `--export-dir` / `ASTRAL_EXPORT_DIR`），文件名 `YYYYMMDD-HHMMSS_<安全范围>_<短ID>.<ext>`，范围标识只保留安全字符。

后台任务（`logcore.ExportManager`）：

- `Start` 固定查询条件与全量匹配集合，后台 goroutine 流式写文件；TUI 关闭不影响网关侧已启动任务。
- 单文件格式写同目录 `.part` → `Flush` → `Sync` → 计算 SHA-256 与大小 → 写 `<file>.manifest.json.part` 并 rename → 主文件 rename → manifest rename。失败/取消删除 `.part`，绝不发布最终文件或半截 manifest。
- 每个已完成纯文本/JSONL/日志/Markdown 导出旁附 `<file>.manifest.json`（`astral-export/v1`）：范围、选择方式、格式、脱敏模式、包含 payload、查询条件、生成时间、记录数、文件 SHA-256、大小。
- `zip` 诊断包包含：`events.jsonl`（筛选后全量事件）、`snapshot.json`（只读快照，配置密钥脱敏）、`config.txt`（生效配置说明）、`metrics.csv`（指标摘要）、`README.txt`、`manifest.json`（含事件 SHA-256 与记录数）。`events.jsonl` 在 zip 内单独计算 EVENTS_SHA256，外层 job 记录 zip 文件 SHA-256。
- 任务列表显示：范围、格式、进度 `processed/total`、状态（排队/进行中/完成/失败/取消）、大小、SHA-256 前 16 位、完整路径、任务 ID；失败原因清晰可见；选中任务 `c` 可取消。

### 7.4 日志持久化、分段与保留

默认 `logcore.Store` 为进程内存储（不写盘）；传入 `--log-dir`（网关模式，Demo 与真实上游适配器均适用）或 `astral --demo --log-dir` 后启用磁盘层，接口与查询语义保持不变：

- **分段滚动**：事件以单行 JSON 追加到 `events-<unixnano:20>-<startSeq:12>.jsonl`；写入后立即 `Sync`；当前段达到 `--log-segment-mb` 即滚动新段。崩溃残留的半行/损坏行在回放时跳过并计数，不阻塞启动。
- **回放与单调序号**：启动时按文件名顺序回放保留段，保留原 `seq`、`id`、时间、attrs、payload；`seq` 继续单调递增（即使历史段已被清理也不会从 1 重排）。
- **保留清理**：启动时按 `--log-retention-days` 清理最后事件时间早于窗口的分段，再按 `--log-max-mb` 从最旧段开始删除直至总大小不超上限（单条记录大于上限时保留最新段）；运行期达到上限时同步淘汰最旧磁盘段（内存仍保留本次会话事件，导出仍含内存中的全部匹配）。
- **缺口与异常告知**：启动清理或运行期容量淘汰后写入 `CODE=LOG_GAP_DETECTED`（WARN / Important，含清理段数、事件数、最早可用 seq）持久化事件；损坏行产生 `LOG_CORRUPT_SKIPPED`；持久化目录初始化失败时降级为内存并写 `LOG_PERSIST_FAILED` ERROR。日志页速览标题显示“落盘 N 段/大小 · 已清理 N 段 · 损坏 N 行 · 落盘异常”，`Snapshot.log_storage` 暴露同一状态（`persistence: disk|memory`、目录、段数、字节、上限、保留天数、清理与损坏计数、最后错误）。
- **重启恢复 Demo**：若持久化 Store 已载入历史事件，Demo 不再重复灌入种子日志，后续动作从上次 `seq` 续写；上游适配器的启动/动作审计日志同样跨重启保留。

---

## 8. 配置与写操作安全

- **分类树**：运行与安全、网络与集成、智能体与人格、模型与槽位、高级；表内显示参数、来源（窄屏缩写为“文件/默认/运行时覆盖/本地修改”）、生效值、生效方式（热生效/下次请求/需重启）。
- **详情区**：换行说明、完整来源（如 `文件 · general.yaml`）、生效方式、范围校验、当前值与默认值，以及随类型变化的“Enter 切换/选择/编辑并立即保存”提示；顶部在有未撤销修改时显示“本次可撤销 N 项 · u 撤销最近一项”，有需重启项时提示稍后手动重启。
- **类型化直接编辑**：`Enter` 即操作——bool 一键翻转并保存；enum 用 `←/→`/`↑/↓`/空格选择候选，`Enter` 保存；int/float/string/list/secret 在底栏输入，预填当前值且首次输入整段替换、退格逐字修改、`Ctrl+U` 清空。本地校验整数、范围、枚举、JSON 数组与非空；list 必须是 JSON 数组；secret 不回显（已有密钥以 `••••` 表示），留空取消。后端拒绝时输入框保留用户输入，原因显示在底栏右侧并同时 toast；不写入也不记撤销。
- **直接保存与撤销**：配置页不再有草稿、差异确认浮层或 `a` 操作菜单；每次提交直接调用 `ApplyConfig`（提交前仍先本地校验），成功后刷新快照并记录一条撤销历史；`u` 把最近一次保存的旧值写回（密钥修改不可撤销；若该项已被外部改动则使撤销记录失效并告知）。
- **后端保存流程**：`ApplyConfig`：
  1. 后端重新校验并生成变更集；
  2. 候选配置写入同目录 `.part` 并 `Sync`；
  3. 原子 rename 为 `effective.json`，回读解析并逐项比对值与来源，不一致则用内存中的旧内容恢复；
  4. 成功后更新生效配置、追加 `CONFIG_APPLIED` 审计日志与最近变更；任一步失败返回明确原因，不更新内存配置、不追加审计。
  5. 含 `restart` 项只写盘并置 `NeedsRestart`，toast 提示“已写入，重启后生效”，绝不自动重启。
- **只读保护**：`ReadOnly` 时仅 `Observe=true`；`ApplyConfig` 与运行/模型/KV 操作被拒绝并说明“当前会话为只读能力”，UI 中隐藏后端写操作；导出仍可查看/取消。
- Demo 状态下配置文件位于 `<导出目录>/.astral-state/config/effective.json`，不生成备份文件。

---

## 9. 模块结构、契约与宿主接入

```
subsystem/astral_deck
├── cmd/astral               TUI 入口（--demo / --gateway / 主题 / 鼠标 / 导出目录 / reduced-motion）
├── cmd/astral-gateway       deck/v1 HTTP 网关入口（Demo 后端或 --upstream 真实运行时适配器）
├── embedded                 公开内嵌门面：向宿主导出 Backend/契约/logcore 类型与 Run(ctx, Backend, Options)
├── internal/contract        deck/v1 类型、LogQuery 过滤、Clone、StringValue、等级排序
├── internal/logcore         Store（并发安全追加/查询/计数/直方图）、Redact、ExportManager
├── internal/backend         Backend 接口 + Demo 状态机/操作/配置/导出
├── internal/hostdeck        独立网关模式下的真实 Selenode 运行时上游适配器
├── internal/httpdeck        deck/v1 HTTP 服务端（含 SSE）与客户端
└── internal/ui              tcell 外壳、主题、八页渲染、浮层、键鼠、命令、导出、配置/操作/网络/安全/执行流/创作进度状态机
```

宿主侧接入文件（`subsystem/lunar_harness`）：

```
app/astral_deck.go           HostDeckBackend：进程内实现 deck/v1 后端并装配 RunAstralDeck
app/astral_proxy.go          HostDeckBackend 的 HTTPS 代理生命周期、默认端口/IP 解析与网络快照投影
app/observability_hooks.go   流式实况/计量/KV/推理中断钩子装配（旧前端/导出/桌面 UI 钩子已移除）
app/runtime_hooks.go         统一推理运行时宿主端口（日志/进度/资源登记/实况）
engine/config/astral_flags.go -astral-* 命令行选项（最先注册，先于配置包 init 解析）
engine/telemetry/            宿主遥测层：日志管线、运行快照、流式轮次与模型计量（无任何终端 UI 依赖）
engine/logger/               统一结构化日志与旁路落盘（原 console/logger）
engine/logbuf/               环形日志缓冲、轮次/meter、脱敏与转写（原 console/logbuf）
engine/proxy/                HTTPS 桥接代理（原 console/proxy）
main.go 主程序统一进入 Astral Deck；旧 Bubble Tea 界面与依赖已移除
```

### 9.1 `deck/v1` HTTP 接口

| 方法与路径 | 作用 |
|---|---|
| `GET /healthz` | 健康检查：`{"ok":true,"contract":"deck/v1"}` |
| `GET /deck/v1/snapshot` | 一致版本快照：revision、seq、capabilities、health、metrics、runs/steps、`turns`（每轮思考、输出、结构化工具调用与结果）、`trace` 缓冲元信息、models、kv、changes、agents、config、`log_storage`、`network`（HTTPS 代理状态、默认端口、本机 IP 与连接数） |
| `GET /deck/v1/seq` | 最新日志序号（暂停/轻量轮询对账） |
| `GET /deck/v1/stream?from=S+1` | SSE 增量流：先补发 `seq >= from` 的 `log` 事件，再持续跟随；心跳注释 `: ping`，失败发 `event: error`，`from` 非整数返回 400 |
| `POST /deck/v1/logs` | 按 `LogQuery` 查询（支持 `after_seq` 游标；全量计数/直方图 + 分页 Items） |
| `GET /deck/v1/exports` | 导出任务列表 |
| `POST /deck/v1/exports` | 受理导出，返回任务（202 语义，实际 200 JSON） |
| `GET /deck/v1/exports/{id}` | 单个任务详情 |
| `POST｜DELETE /deck/v1/exports/{id}/cancel` | 取消任务 |
| `POST /deck/v1/actions` | 写操作：宿主侧 `run.cancel`、`model.load`、`model.unload`、`kv.release`、`export.cancel`、`proxy.start`、`proxy.stop`、`desktop.unlock`、`desktop.lock`、`desktop.stop`；Demo/独立适配器按能力支持对应子集 |
| `POST /deck/v1/config/preview` | 请求体 `{"drafts":{path:value}}`，返回变更/错误/需重启警告 |
| `POST /deck/v1/config/apply` | 校验 → 写盘 → 回读 → 审计，返回 `ConfigApplyResult` |

### 9.2 接入真实宿主

`internal/backend.Backend` 是宿主适配端口，只有 9 个方法：`Snapshot`、`LatestSeq`、`QueryLogs`、`StartExport`、`ListExports`、`CancelExport`、`PreviewConfig`、`ApplyConfig`、`Action` + `Close`。

**已实现：`internal/hostdeck` 真实上游适配器**（`astral-gateway --upstream <运行时URL>`）：

- 读取 `GET /agent/status`、`GET /agent/models`、`GET /agent/kv/caches`，聚合为 `deck/v1` 快照：4 个调度槽位（`gpu_generate` / `cpu_tool` / `tts` / `cpu_align`）的装载状态、模型 ID/类型/后端/模型文件；从 `backend.cuda.devices[0].memory_total_mib` 与 `memory_free_mib` 计算 GPU 已用/总量；KV 条目数与句柄分组。
- 动作映射：`model.load` / `model.unload` → `POST /agent/models/{load,unload}`（`{"model":id}`）；`kv.release` → `POST /agent/kv/caches`（`{"all":true}`）；`logs.clear` 删除全部历史日志分段并清空当前列表；真实执行成功/失败与上游不可达/恢复都写入适配器日志（`component=deck/host`），并由同一 `logcore.ExportManager` 支持导出。
- 只读模式（`--readonly`）拒绝模型与 KV 写操作；`run.*` 操作明确返回“不支持（宿主尚未暴露）”。
- **诚实边界**：真实运行时目前没有运行/步骤、智能体、结构化宿主日志、配置来源链端点，因此适配器快照中的 `runs`、`agents`、`config` 为空，`Health.Note` 明确标注“仅暴露推理槽位 / 模型 / KV”，不会伪造数据；`PreviewConfig`/`ApplyConfig` 返回未接入的明确说明，`Capabilities.Admin=false`。

**已接入真实宿主（进程内嵌）**：`subsystem/lunar_harness/app/astral_deck.go` 的 `HostDeckBackend` 直接实现同一 `Backend` 接口，由 `RunAstralDeck` 调用 `embedded.Run` 在宿主进程内运行 Astral Deck，不再经过 HTTP 网关：

- **快照**：读取宿主 `console.GetSnapshot()` 的 CPU/内存/goroutine/模型调用统计、`runtime.BackendInfo()/BackendSummary()` 的 GPU 显存、`runtime.SlotSnapshot()` 槽位、`runtime.Models()` 模型清单、`runtime.KVCatalog().LastStats()` 与 `console.GetKVCacheStats()` KV 观测，以及 `console.GetTurns()` 的流式轮次 → 运行步骤与智能体状态。
- **日志**：宿主日志管线 `console.GetLogsWithVersion(SourceRaw)` 每 200ms 增量投影为 `LogEvent`（RAW/INFO→INFO，WARN/ERROR/FATAL 自动标记重点并保留多行 payload）；落盘分段 JSONL、保留清理、`LOG_GAP_DETECTED` 等状态直接进入日志页与 `log_storage`。
- **配置**：`config.EditableConfigNames` 对应的 YAML 递归展开为带说明的参数表（`path` 形如 `general.system.developer`）；`PreviewConfig` 用 `config.ValidateGeneral` 等规则校验，`ApplyConfig` 调 `config.WriteConfigJSON` 原子写入并回读一致性校验（不生成备份），写审计日志。
- **KV 容量**：读取 KV 目录策略（RAM/SSD 总预算、水位、准入 token）与最近汇总计数（内存/磁盘条目、驻留命中、保存、恢复、跳过、驱逐、坏块），按模型水位聚合主体分布，并按最近一分钟事件流水计算读/写频次。
- **网络与桌面安全**：`Snapshot.Network` 投影代理运行态、默认/当前端口、本机 IP 候选、活动连接与 URL；二维码由 `go-qrcode` 位图按深色模块=/浅色模块生成半块文本，强制以黑字白底绘制并保留 2 模块静区，不随主题或 `--no-color` 反色。`proxy.start`/`proxy.stop` 由宿主统一启停（`system.auto_https_proxy` 自动启动也统一走后端并在退出时停止）；`proxy.ActiveInfo/ActiveConnections/StopActive` 提供无泄漏的全局查询。桌面密钥通过可选本机接口 `DesktopSecurity(ctx)` 读取（不进入 `Snapshot` / SSE / 远端网关），`desktop.unlock/lock/stop` 直接调用 `agents/desktop/access` 与 `agents/desktop/orchestrator`，审计日志不记录密钥明文。
- **思考流投影**：`Snapshot.Turns` 来自宿主 `telemetry.GetTurns()`，包含每轮角色的完整思考/输出文本、模型、阶段、耗时与结构化工具调用（名称、完整参数、返回摘要、状态）；轮次缓冲上限与单轮 48K 字符尾部限制由 `Snapshot.Trace` 如实告知，界面不额外摘要裁剪，并提示被缓冲淘汰或截断的情况。通用工具循环在 `protocol/agentbase` 兜底上报工具结果，`app/observability_hooks.go` 透传到 `StreamToolResultFor` 按工具名配对；工具内部已上报的结果不会重复覆盖。
- **创作进度投影**：`Snapshot.Tasks` 来自宿主 `engine/taskprogress`，按 key 前缀归类为绘画（`image:`，扩散生成/超分辨率阶段）、音乐（`music:`，旋律 AR/音色 DiT/声码 VAE）与故事/文件创作（`creation:`）；包含标签、阶段、百分比、状态（running/done/failed）、开始/更新时间与失败原因；任务标签只保存作品标题，不重复拼接类型前缀、不在数据层截断提示词（绘制/音乐/创作各自只提交纯标题或首行原文），类型由界面单独展示；失败任务保留在快照与总览关注事项中直到过期清理。宿主运行时会话通过 `host.TaskProgress` 端口注入 `Begin/Report/End/Fail`。
- **写操作**：`model.load`/`model.unload` 调 `runtime.TryLoad`/`TryUnload`；`kv.release` 调用运行时 `/agent/kv/caches`；`run.cancel` 调 `telemetry.InterruptModelInference()`；`export.cancel` 走同一 `ExportManager`；`proxy.start/proxy.stop` 管理 HTTPS 代理；`desktop.unlock/desktop.lock/desktop.stop` 管理桌面授权与任务；`window.open` 按窗口标识 `chat` / `crystal` / `memory` / `database` / `float` / `browser` / `bilibili` 调用宿主开窗路径（`OpenFrontendChat` / `openFrontendSurface`），已打开时置前、关闭后重建，TUI 通过 `w`、总览操作菜单与 `:前端 [目标]` 调用；只读模式下统一拒绝并说明原因。
- **开发者模式（`general.system.developer`）**：热项，配置页修改后即时写入 `engine/devmode` 门控，不重启即可切换；开启时宿主暂停人格 Tick 调度与桌宠运行、跳过启动时自动弹出前端、开放 WebView 内置开发者工具（新开窗口生效，F12 原生可用且无拦截），前端界面、消息入站回显、广播、QQ 桥接与其他业务机制保持原状态；旧的「完整模式 / 纯服务器模式」门控、`-ai-server` 参数与 `system.pure_server_mode` 已全部移除。告警调试快照全局始终生效（不依赖开发者模式），30 分钟窗口内的重复/相似告警合并为同一 zip 归档。
- **入口与生命周期**：`main.go` 完成全量装配后调用 `RunAstralDeck`；HTTPS 代理随 `HostDeckBackend` 自动启动与关闭，不再由 `main` 单独起停。无终端环境（tcell 初始化失败）时明确降级为无界面服务并等待中断信号。信号（Ctrl+C / SIGTERM）通过 context 取消控制台事件循环，退出后执行 `GracefulShutdown`。
- **架构整理**：旧 Bubble Tea 界面文件、视图测试、主题/布局/字形校准/终端渲染代码与 `portrelease` 已全部删除；保留的遥测能力重组为 `engine/telemetry`（无 UI 依赖）、`engine/logger`、`engine/logbuf`、`engine/proxy`，宿主钩子收敛为 `app/observability_hooks.go` 与 `app/runtime_hooks.go`，并移除 Bubble Tea / Lip Gloss / termenv 等依赖。
- **独立网关模式**：`astral-gateway --upstream <运行时URL>` 仍保留为跨进程观测/远程接入路径，观测边界与 `hostdeck` 相同（仅槽位/模型/KV，不伪造运行与配置）。

---

## 10. 验证与测试覆盖

- `internal/contract`：级别排序、全部过滤条件（IDs/run/step/agent/model/component/code/重点/等级/时间边界/多词全文/attrs/payload）、`after_seq` 游标边界、Clone 隔离、值格式化。
- `internal/logcore`：追加规范化与克隆隔离、并发读写、分页/Tail/总数与计数/直方图、脱敏（事件/配置/raw）、三种单文件格式与 zip 诊断包内容、manifest 与 SHA-256 核对、默认脱敏与 raw、payload 开关、范围=全部匹配而非屏幕页、仅选中、文件名净化、失败与取消无残留、并发任务；分段持久化回放与序号续写、按天/按大小清理、启动与运行期 `LOG_GAP_DETECTED`、损坏行跳过与 `LOG_CORRUPT_SKIPPED`、非法目录/文件路径报错、内存 Store 不受影响。
- `internal/backend`：初始快照与能力、只读、日志过滤、取消/重试/模型装载卸载/KV 释放、配置校验/预览/应用/回读/写入失败不产生副作用（不生成备份）、模拟时间推进、后台导出、关闭与路径辅助；`--log-dir` 跨重启回放且不重复种子、续写 `seq`、持久化失败降级为内存与 ERROR 告知。
- `internal/hostdeck`：用 `httptest` 假真实运行时验证槽位/模型/KV/GPU 指标映射、不支持面保持为空、上游故障与恢复各只记一次、加载/卸载/KV 释放转发与审计/失败日志、只读拒绝、配置预览/应用说明、导出与关闭后拒绝；适配器日志落盘跨重启回放且序号连续。
- `internal/httpdeck`：客户端全接口往返、只读网关、HTTP 状态码与错误 JSON、后端失败映射、关闭网关后的传输错误；SSE 游标补发、实时跟随新事件、心跳/错误格式、非法 `from` 与方法校验、客户端 `Stream` 接收与取消。
- `internal/ui`：80×24 / 100×30 / 160×44 × 彩色/无彩 ASCII 八页面渲染与字形泄漏检查；所有浮层渲染；断连/重连/暂停/滞后/小终端；导航、筛选、命令、帮助内搜索过滤/清除/无结果、执行页轮次切换/栏目循环/完整全文（含工具参数与结果）、日志重复展开与全文（含同 Run ±30 秒关联事件与原始 JSON 隔离）、导出 zip 与 raw 二次确认、配置直接保存/撤销/校验错误/后端拒绝保留输入/只读/secret、运行取消确认与只读、网络页端口输入与 IP 切换及代理启停确认、安全页密钥输入/解锁/锁定/任务中断、创作页任务选择/详情浮层/状态筛选/空态与总览创作进度条、总览资源摘要优先主推理模型且不显示 CPU 辅助模型、总览不再渲染运行模式开关条且无 `server.mode.toggle` 命中、`w` 与 `:前端 [目标]` 重开前端窗口与未知目标回执、二维码白底黑模块/静区/80×24 完整渲染与超小终端的 URL 降级、鼠标单击/双击/滚轮/右键/底部按钮/Shift 忽略、浮层滚动条拖动定位与范围夹取、正文拖选复制回执、`--reduced-motion` 刷新节拍（400ms / 1s）与帮助条目、退出确认、日志范围与跨页返回。
- `lunar_harness/app`（宿主集成测试）：`HostDeckBackend` 快照/能力/日志投影、完整思考与结构化工具调用投影、流式轮次转运行步骤与智能体、导出完成路径与取消、只读拦截写操作、配置预览/原子应用（不生成备份）、路径与配置展开辅助；桌面密钥解锁/锁定与恢复、网络快照投影与代理端口校验。
- 本轮已执行：Astral Deck 全模块与宿主 `app`/`engine/proxy` 的 `go vet`、`go test ./...`、`go test -race ./...` 均通过。

Demo 内置可驱动全部状态：活动/排队/失败/完成运行、带完整思考/输出/工具调用的智能体轮次、模型在位/空闲、异常智能体、示例 HTTPS 代理与可扫描接入二维码、示例桌面密钥与解锁状态、16 条初始日志（含 3 条连续重复、5 行 payload、错误/警告/重点/普通事件）、16 项分组配置（bool/int/float/string/enum/secret、hot/next/restart）。

---

## 11. 当前交付边界与下一阶段

已完成（可运行、有测试）：

- 独立模块、`deck/v1` 契约、演示后端、HTTP 网关与客户端、完整 TUI 八页/浮层/键鼠/帮助（含搜索）/命令/日志双模式（含关联事件）/导出/任务/配置直接保存与撤销/动作确认/只读保护/执行流思考与工具调用全文/HTTPS 代理与可扫描二维码/桌面密钥与任务控制/创作进度。
- 日志后台导出四种格式、原子落盘、manifest/SHA-256、取消与失败清理、诊断包。
- Demo 配置原子写盘、回读与审计（不生成备份）；资源不足的写入失败不更新内存配置。
- **SSE 增量流**：`GET /deck/v1/stream?from=S+1`、客户端 `Stream`、网关模式 TUI 事件唤醒 + 400ms 对账（断线自动重连，Demo 后端仍走轮询）。
- **真实运行时上游适配器**：`hostdeck` 已接入 `astral-gateway --upstream`，覆盖推理槽位/模型/GPU 显存/KV 观测与模型/KV 控制及审计日志。
- **日志分段持久化与保留策略**：`logcore.NewPersistentStore` / `--log-dir` 支持 JSONL 分段滚动、fsync、启动与运行期按天/按大小清理、保留原 `seq` 回放、损坏行跳过、`LOG_GAP_DETECTED`/`LOG_CORRUPT_SKIPPED`/`LOG_PERSIST_FAILED` 告知、`Snapshot.LogStorage` 与日志页落盘状态显示；Demo 与 `hostdeck` 均已接入。
- **宿主进程内接入并替换旧 TUI**：`embedded` 公开内嵌门面 + `HostDeckBackend` 投影宿主真实运行状态、流式轮次、模型槽位/KV、配置、日志与 HTTPS 代理；`main.go` 启动即进入 Astral Deck，退出后沿用原 `GracefulShutdown`；开发者模式统一由配置热项 `general.system.developer` 控制；`-astral-*` 提供主题/鼠标/只读/导出目录/日志持久化/降频刷新选项。
- **交互细节**：浮层右侧滚动条显示与拖动定位、正文区鼠标拖选复制（含系统剪贴板回退）、`--reduced-motion` / `-astral-reduced-motion` 刷新降频（1s）、上下文相关帮助同步更新。

当前边界：

1. 旧 TUI 已彻底删除；其代理管理、日志导出与桌面密钥能力已由 Astral Deck「网络」「安全」「日志」页重新实现，端口释放等无现代替代价值的旧专属屏不再保留。
2. 独立 `astral-gateway --upstream` 仍只覆盖运行时槽位/模型/KV 观测面；完整运行/智能体/配置/宿主日志/代理/桌面安全通过进程内 `HostDeckBackend` 获得。网关模式下桌面密钥不可见，页面会明确说明“仅本机控制台提供”。
3. 桌面操作解锁状态只保存在宿主进程内存中；退出控制台或重启进程后自动恢复锁定，需重新在「安全」页输入密钥解锁。
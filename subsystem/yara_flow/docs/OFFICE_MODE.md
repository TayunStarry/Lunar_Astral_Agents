# 办公模式（Office Mode）完整机制

> 状态：现状。最后核对：2026-11-05（核对任务状态流转、token 预算与配置键；行为细节未逐条复跑，代码入口见 [psyche](../internal/psyche)、[OFFICE_AGENT_IMPROVEMENT_PLAN](internal/OFFICE_AGENT_IMPROVEMENT_PLAN.md)）。

本文描述 YaraFlow 办公模式从“谁决定要做”到“结果怎么回到群里”的完整链路。读者不需要先读代码，也能理解每个状态、每个阈值和每个限制为什么存在。

---

## 1. 一句话概览

办公模式是一个**单 worker 的任务队列**：

- 心灵（自主思考）、群聊委托、网页手动派单三种来源创建 `psyche_tasks` 记录；
- 任务按 `queued → running → done / failed / interrupted / abandoned` 流转；
- worker 一次只跑一个任务，任务内部用原生 Function Calling 循环读文件、写文件、跑终端；
- 每个任务有独立预算（默认 60,000 token，按所有轮次的 prompt + completion 累计）；
- 早期工具输出会被折叠，但原文进观测仓，模型可用 `recall_step` 取回；
- 任务完成后由代码把产物发回来源群，或把结果卡写回心灵活动记录。

---

## 2. 角色分工

| 角色 | 职责 | 主要代码 |
|---|---|---|
| 心灵 / Watcher | 心跳、驱力、自主思考、决定是否派办公任务 | `internal/psyche/heartbeat.go`、`watcher.go`、`web.go` |
| 任务队列 / Store | 持久化任务、状态、步骤台账、产物 | `internal/psyche/task.go`、`store.go` |
| WorkRunner | 真正执行办公任务：拼上下文、调模型、执行工具 | `internal/psyche/lifeloop.go` |
| Sandbox | 文件路径边界、终端沙箱、下载/解压 | `internal/psyche/sandbox.go`、`sandbox_exec_windows.go` |
| Harness | 工具注册、命令校验、消息压缩、spill | `internal/harness/` |
| 聊天侧 | 群委托入口、任务完成后的语言组织和文件发送 | `internal/processor/`、`internal/webui/api_psyche_tasks.go` |
| 办公模型池 | 只服务办公任务的模型列表（`model_task_config.office`） | `internal/llm/provider_model.go` |

---

## 3. 任务生命周期与状态机

### 3.1 三种创建入口

1. **群聊委托**：群里有人明确让她做一件事，聊天侧调用 `StartWorkTask`，来源标记为 `chat`。产物隔离在 `office/tasks/<任务号>/`。
2. **自主任务**：心灵思考后选 `action=task`，由 `executeThinkAction` 入队，来源标记为 `psyche`。任务通常挂到某个愿望（`wish_id`），产物在 `life/notes/` 或 `life/projects/` 下。
3. **手动派单/点开链接**：WebUI 的 `POST /api/psyche/tasks`，来源标记为 `stimulus` 或 `chat`，不参与自主任务去重。

详见 `task.go` 的 `TaskSpec`（`internal/psyche/task.go:84`）和 `enqueueTaskInternal`（`internal/psyche/task.go:657`）。

### 3.2 状态

| 状态 | 含义 | 谁能进入 |
|---|---|---|
| `queued` | 已入队，等 worker | 创建、手动续跑 |
| `running` | worker 正在跑 | worker |
| `done` | 正常完成，结果卡 verdict 为 done | worker |
| `failed` | 执行失败、预算耗尽、结果不达标 | worker |
| `interrupted` | 进程崩溃/重启时把未完成的 running 标成 interrupted；也用于预算不足暂停 | 启动恢复、worker |
| `abandoned` | 人为放弃（包括运行中停止） | 用户/API |

状态常量定义在 `internal/psyche/task.go:20-32`。

### 3.3 队列与并发

- 只有**一个 worker**，`taskLoop` 串行消费 `taskCh`（`internal/psyche/task.go:323-335`）。
- 队列容量 256（`internal/psyche/watcher.go:185`），满时 `pushTask` 会异步阻塞投递，不丢任务。
- 办公任务不占用心灵前台的 `busy` 状态；两者互不阻塞。
- 串行是刻意选择：同一时间只允许一个任务写家目录，避免两个任务互相覆盖。

### 3.4 重复任务去重

自主任务（`TaskSpec.Auto=true`）入队前会检查：

- 同一 `wish_id` 是否已有 `queued/running` 任务；有则跳过；
- 同一愿望上一件任务是否刚 `failed` 且还在一个自主间隔（默认 1800 秒）内；是则跳过。

逻辑在 `internal/psyche/task.go:699-716`，查询在 `ActiveTaskIDByWish`（`internal/psyche/task.go:195`）和 `LastTaskByWish`（`internal/psyche/task.go:215`）。

在此之上还有两道保险：

- 自主 write/project 任务必须自带具体交付物和 `done_when`，否则不入队；
- 上一个任务留下的下一步如果还是“先读/定位/输出结论”，不允许自动升级成 write；最近连续 2 件失败/中断也会暂停自动改文件。

聊天委托和手动派单不受去重影响，用户明确要求做同一件事时仍然会入队。

### 3.5 取消 / 中断 / 放弃

- 还没开始的任务：`AbandonTask` 直接把状态改成 `abandoned`。
- 正在运行的任务：`AbandonTask` 通过 `taskCancel` 里登记的 `context.CancelCauseFunc` 发出 `errTaskAbandoned`，执行器在下一个模型或工具边界停下，保留已写出的步骤和产物，状态落成 `abandoned`（`internal/psyche/task.go:528-553`、`:812-821`）。
- 删除正在运行的任务仍然被拒绝，避免删除正在被写的目录。

取消只能打断下一轮或下一次工具调用；正在进行的单次 LLM HTTP 请求没有 context 参数，会等它返回或自身超时。这是当前实现边界，文档不把它说成“立即强杀”。

---

## 4. 启动、心跳与自主触发

### 4.1 心跳

- `StartHeartbeat` 每 `heartbeat_sec`（默认 10 秒）执行一次 `Tick`，只做状态演化，不调 LLM（`internal/psyche/heartbeat.go:45-68`）。
- 心跳负责：驱力增减、睡眠切换、待看过期、思考/日记/自我卡/主动发言的到期判断。

### 4.2 自主思考与任务派发

- 思考间隔默认 2700 秒（45 分钟），每小时最多 3 次（`configs/config_template.yaml:241-244`）。
- 驱力（无聊/好奇）达到 `drive_threshold`（默认 0.75）且超过 `next_autowatch_at` 时，会把 `wake` 置真；`wake` 或思考间隔到期都会触发 `ThinkNow`。
- 思考结果里的 `action=task` 才会创建办公任务；`task` 的 `mode` 默认 `auto`，由办公规划阶段决定是项目、写作还是只读。

### 4.3 启动时不会立刻跑

这是曾经的事故点。旧逻辑在启动后的第一次心跳直接读取数据库里的 `last_think_at` / `next_autowatch_at`；如果停机时间较长，这两个值早已过期，第一次心跳就满足“该思考了”，于是刚启动就派任务。

现在 `StartHeartbeat` 会调用 `Store.ResetAutoTimers`（`internal/psyche/store.go:830-845`、`heartbeat.go:56-59`）：

- `last_think_at = now`
- `next_autowatch_at = now + auto_watch_interval_sec`

含义是：**停机时间不算“欠下的思考”**；新进程至少等一个自主间隔，再按正常节奏触发。首次启动（`last_think_at=0`）同样被对齐，不会一启动就跑。

注意：这不会阻止“之前已经入队、还没跑”的任务。`RecoverTasks` 会把上次的 `running` 标成 `interrupted`，把 `queued` 任务重新投递（`internal/psyche/task.go:280-306`）。queued 是用户/心灵已经明确派过的活，重启后继续跑是正确行为。

### 4.4 一轮一报告

办公任务只跑一轮就交结果卡，不再自动续段，也不在任务层做相似度/冷却/交付物数量准入。
`partial` / `blocked` 会原样回写愿望进度，由愿望推进器按轮次决定什么时候再开下一轮
（`internal/psyche/wish_round.go`：同一愿望至少隔 30 分钟、一天最多 3 轮）。
人工可以在任务页 `resume` 继续同一件活，这条路径才受 `office_max_segments` 限制。

---

## 5. 上下文构造与预算

### 5.1 初始请求长什么样

办公任务第一次模型请求只有两条消息：

1. `system`：分段拼出的系统提示；
2. `user`：本次工单目标 + 为什么要做。

代码在 `internal/psyche/lifeloop.go:437-493`。

系统提示分段包括：

- 人设、工单、开工规则、读文件规则、终端规则；
- 写文件/项目规则、技能提示、验证规则、纪律、分享规则；
- 续跑提示、工作目录提示、开工索引、结果卡格式。

工具 schema 是独立的 function 定义数组，办公侧固定 22 个工具（`internal/psyche/lifeloop.go:1750-1768`、`:1830-2185`）。实测 22 个定义的 JSON 约 15,244 字符，对应初始请求约 6,600–6,800 token（示例：`session-68.jsonl` 第一条 `prompt=6541`）。

初始请求**不包含**记忆、历史任务、房间快照或文件正文；项目文件和源码都是第一轮工具调用之后才进入上下文。技能提示最多 2 条、每条正文截到 1,000 字；开工索引最多列 12 项。

### 5.2 任务预算不是上下文窗口

- `office_task_budget`（默认 60,000）是**单个任务累计计费 token**：每次请求的 `PromptTokens + CompletionTokens` 都累加。
- 由于每一步都会重新发送 system + 工具 schema + 历史，一个 7 步任务很容易累计到 60,000，但单次请求的上下文可能只有 6,000–11,000。
- 模型上下文窗口（`context_window`）是另一个概念，只影响单次请求能塞多少；办公池建议至少 32,768 token（`internal/llm/provider_model.go:102-126`）。
- 所以“任务显示 6 万 token”不等于“上下文 6 万”；查看真实上下文应看会话日志里每步的 `prompt` 字段。

### 5.3 工具输出如何进上下文

大小边界（`internal/psyche/observation.go:17-27`）：

- 单条观测入仓上限 64KB；
- 单任务观测总量上限 512KB；
- 最近 6 轮工具输出在上下文里保留全文；
- 更早的 tool 消息折叠成一行占位（带步骤号），原文仍在观测仓；
- 单条输出超过 8KB 时，上下文只放 4KB 头 + 1KB 尾，中间写明如何用 `recall_step` 取回；
- 超过 8KB 的输出同时落盘到 `tmp/obs/`，模型可以用 `read_file` 分页读。

实现见 `clampInlineObservation`（`observation.go:33-48`）、`spillObservation`（`observation.go:53-71`）、`maskObservations`（`observation.go:331-362`）、`recall`（`observation.go:151-184`）。

64KB 终端输出不会顶爆上下文：终端先保留 64KB，随后观测层把它压到约 5KB 内联，完整内容在观测仓和 spill 文件里。

### 5.4 压缩

- 触发：累计 token 达到任务预算的 3/5（60%）。
- 做法：把“开头 system/user 之后、最近 6 条消息之前”的历史交给模型压成一段交接摘要；摘要以 `[早先工作的摘要]` 标记插回；最多保留 3 块摘要，超过就合并最老的；压缩边界不会切断 assistant tool_calls 和对应 tool 结果。
- 保留：system、user 目标、最近 6 条消息、摘要块。
- 压缩摘要同时写进观测仓，之后 `recall_step` 只给 query 也能搜回来。

代码：`internal/psyche/lifeloop.go:605-630`、`internal/harness/compaction.go:33-125`。

这里用的是“任务预算”而不是“模型上下文窗口”：模型池里每个模型的窗口可能不同，预算又是已知的成本上限，因此以预算做保守触发。代价是可能比 dsh 更早压缩；好处是不依赖模型窗口配置。

---

## 6. 工具集

办公侧固定 22 个工具，全部在 `officeToolDefinitions`（`internal/psyche/lifeloop.go:1830-2185`）：

| 类别 | 工具 | 关键参数/语义 |
|---|---|---|
| 下载/压缩 | `download_file`、`list_archive`、`extract_archive`、`archive_files` | 下载到 `downloads/`；压缩包只读不执行；解压到 `tmp/` |
| 目录/读取 | `list_files`、`read_file`、`outline_file`、`search_text`、`find_symbol`、`find_references` | `read_file` 默认最多 2600 字、最多 8000；支持 `start_line/end_line` |
| 写入 | `write_file`、`edit_file`、`delete_file` | 写文件自动建父目录；改文件前必须先读过原文；删除限制在办公根内 |
| 任务控制 | `todo_write`、`submit_result`、`recall_step`、`present` | `todo_write` 整表替换；`submit_result` 是唯一结果入口；`recall_step` 取回折叠观测 |
| 终端/项目 | `run_command`、`run_project_check`、`git_checkpoint` | 终端见第 7 节；项目检查跑 `project.json` 的 argv；git 检查点 |
| 外部 | `browse`、`recent_messages` | 真实浏览器多步操作；跨群最近消息 |
| MCP | 动态追加 | 只追加投放到办公环境的 MCP 服务器工具 |

工具集不做按任务类型的裁剪：统一办公所有工具始终可见。这样做会让 schema 固定约 6k token，但避免模型“以为某个工具不存在”而绕路。

读改节奏：写任务累计读过约 12,000 字还没有任何 `write_file/edit_file` 时，系统会提醒一次；提醒后仍继续读，`read_file/list_files/outline_file/search_text/find_*` 会被暂时挡住，直到先产出一次改动；跑测试仍允许，因为失败信息是定位改动点所需的证据。只读任务不触发这个锁。

`run_command` 参数只有 `command` 和 `timeout_sec`；没有 `workdir` 参数，工作目录由任务沙箱固定。需要进入子目录时在命令里用相对路径（PowerShell 的 `Set-Location`/`cd`）。

---

## 7. 终端执行与沙箱

### 7.1 工作目录

- 群委托任务：`office/tasks/<任务号>/`。
- 心灵自己的任务：家目录或项目子目录（`life/projects/<项目>/`）。
- 终端启动目录固定为当前任务沙箱根；模型不能通过 `workdir` 参数切换。

### 7.2 Windows 沙箱

每次 `run_command` 前：

1. 给当前办公根目录显式授予当前用户 `(OI)(CI)F`（递归）；
2. 用 `icacls /setintegritylevel (OI)(CI)Low /T` 给根目录打低完整性标签；
3. 复制当前进程令牌，禁用管理员权限并压到 Low 完整性；
4. 建 Job Object，设置 `KILL_ON_JOB_CLOSE` 和最多 64 个活跃进程；
5. 子进程启动后挂进 Job，超时/取消时整棵进程树一起结束。

代码：`internal/psyche/sandbox_exec_windows.go:37-152`、`internal/psyche/sandbox.go:1313-1425`。

先授权再打标签是必须的：低完整性标签写进对象的安全描述符，需要 `WRITE_DAC`；办公目录从父目录继承的 `Modify` 权限不含这一项，直接 `setintegritylevel` 会报“拒绝访问”。这就是之前终端跑不起来的根因。

### 7.3 环境变量与编码

- `TEMP/TMP`、Go/npm/pip/XDG 缓存全部收拢到 `<根>/.sandbox/`，子进程写缓存不会越界。
- 继承宿主环境变量，但覆盖上述缓存变量。
- PowerShell 启动参数为 `-NoLogo -NoProfile -NonInteractive -Command`，并在命令前拼 UTF-8 输出设置：
  `[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = ...`
  这是为了修复 Windows PowerShell 5.1 按控制台代码页输出、中文变乱码的问题（`internal/psyche/sandbox.go:1351-1362`）。

### 7.4 命令校验

`harness.CheckCommand` 是文本层闸门（`internal/harness/command.go:17-120`）：

- 拦截格式化磁盘、关机、改注册表/服务/账户、下载即执行、提权、UNC 路径等危险命令；
- 拦截 `..`、家目录、磁盘根、办公根外的绝对路径、`downloads/` 里的可执行文件；
- 命令长度上限 4,000 字。

它不是 OS 沙箱的替代，而是第一道防线；真正的写入边界仍由低完整性令牌和目录标签保证。

### 7.5 超时与输出

- `timeout_sec` 默认 120 秒，最大 600 秒；工具层 `toolCallTimeout` 对 `run_command` 也是 600 秒上限（`internal/psyche/lifeloop.go:57-60`）。
- 任务级 context 上限 30 分钟，避免第一条 600 秒命令就用光整段任务时间（`internal/psyche/task.go:769-785`）。
- 单次终端输出保留 64KB，超出部分按“头 1/5 + 尾 4/5”保留，并在观测层落盘/折叠（`internal/psyche/sandbox.go:1313-1314`、`:1394-1405`）。
- 超时或取消时通过 Job Object 结束整棵进程树，不会留后台进程。

---

## 8. 观测仓、落盘与结果回传

### 8.1 步骤台账

每执行一个工具，任务会追加一条 `StepRecord`：步骤号、工具名、参数、是否成功、是否有新进展、输出摘要、观测原文（最多 64KB）、耗时。写入 `psyche_tasks.steps`（`internal/psyche/task.go:33-48`、`:304-318`）。

### 8.2 观测仓

- 内存里按步骤号保存工具原文，单条 64KB、总量 512KB；
- 超出总量从最旧的开始丢；
- `recall_step` 支持按步骤号、query、行区间取回，单次最多 2,000 字；
- 压缩摘要也进观测仓，可按关键词跨步骤搜。

### 8.3 结果卡与交付

- `submit_result` 是唯一结果入口：title、summary、verdict、missing、next_hint、artifacts、deliverables、draft 等。
- 模型用纯文本收尾会被提醒一次；坚持不用才由代码兜底。
- 任务完成后 `deliverTaskResult` 处理活动记录、念头、愿望进度、分享和通知（`internal/psyche/task.go:1238-1280`）。
- 群委托任务：产物直接发回来源群；文件多于 3 个会自动打包；失败时把半成品和原因一起发回去。
- 心灵自己的任务：只有模型主动填 `draft`/`target_group` 才分享；结果写回她的活动记录。

---

## 9. 失败恢复与并发约束

### 9.1 重启恢复

`RecoverTasks`（`internal/psyche/task.go:280-306`）：

- 所有 `running` 任务改成 `interrupted`，不自动续跑；
- 所有 `queued` 任务重新投递，最多 20 条；
- 用户可在任务页手动 `resume`。

这与 dsh 的“修复未闭合 turn”不同：dsh 修的是会话日志（补 synthetic tool result 和 `turn/end`），我们修的是任务状态；两者目标不同。

### 9.2 愿望轮次推进

任务层不再自动开下一段。空闲时由 `driveWishRound`（`internal/psyche/wish_round.go`）挑一个愿望排一轮：

- 愿望是 `active`，`rounds_started < max_rounds`；
- 距上一轮至少 30 分钟，当天最多 3 轮；
- 没有排队/运行中的办公任务，预算够；
- 同一愿望连续卡住的原因累计 3 轮才标 `blocked`，避免反复撞同一堵墙。

群聊/私聊委托仍由 Planner 直接派一次性任务，不进入这条推进链。

### 9.3 预算与额度

- 单任务预算默认 60,000；项目、写文件、auto 任务会放大到 1.5 倍，给“读→改→验证”留余量；
- 当日剩余额度不足时按剩余额度截断；
- 剩余不足 3,000 时不启动；
- 当日额度用完只停自主行为，聊天和手动任务不受影响（`internal/psyche/budget.go`）。

### 9.4 并发

- 办公任务单 worker，串行。
- 心灵前台活动、聊天回复、B 站轮询各自独立，不占用办公 worker。
- 同一任务的分段续跑也是串行，不会并行改同一个项目。

---

## 10. 配置项

| 配置 | 含义 | 默认 |
|---|---|---|
| `psyche.enabled` | 心灵总开关 | 配置值 |
| `psyche.heartbeat_sec` | 心跳间隔 | 10 |
| `psyche.auto_watch` | 是否允许自主安排活动 | true |
| `psyche.auto_watch_interval_sec` | 两次自主安排的最小间隔 | 1800 |
| `psyche.drive_threshold` | 驱力唤醒阈值 | 0.75 |
| `psyche.think_interval_sec` | 两次自主思考间隔 | 2700 |
| `psyche.think_max_per_hour` | 每小时思考上限 | 3 |
| `psyche.daily_token_budget` | 心灵每日自主 token 上限 | 100000 |
| `psyche.office_task_budget` | 单个办公任务累计 token 上限 | 60000 |
| `psyche.files.enabled` | 文件生活/办公开关 | 配置值 |
| `psyche.files.home_dir` | 办公家目录 | `YaraFlow/data/agent_home` |
| `psyche.files.terminal` | 是否允许终端 | 配置值 |
| `psyche.files.max_download_mb` | 单文件下载上限 | 配置值 |
| `model_task_config.office` | 办公模型池 | 必须配置 |
| 模型条目 `context_window` | 单模型上下文窗口 | 可选，建议填 |
| `local_models.ctx_size` | 本地模型上下文 | 默认 8192 |

配置模板见 `configs/config_template.yaml`，模型配置见 `configs/yara_config_template.json`。

---

## 11. 与 dsh 的差异

| 维度 | dsh | YaraFlow 办公 | 结论与原因 |
|---|---|---|---|
| 任务触发 | 用户 `send()` 创建 turn，agent 不会自己启动（`core/agent-loop/src/agent.ts:170-251`） | 心跳可自主思考并派任务；启动时重置自主计时 | 我们多做了“自主性”，这是产品设计；启动即跑已修复 |
| 队列 | 一个 agent 一个 driver，FIFO inbox；`cancel()` 中止当前 activity（`agent.ts:170-197`） | 单 worker 持久队列，queued/interrupted 落库 | 机制等价；我们用数据库状态支持重启恢复 |
| 取消 | `cancel()` 通过 AbortSignal 中止 turn | 运行中 `AbandonTask` 发 cancel cause，在下一个边界停 | 我们补了运行中停止；LLM HTTP 请求本身不可中断 |
| 去重 | 用户重复 send 会排队，没有业务级去重 | 自主任务按 wish + 冷却去重；聊天/手动不去重 | 我们多做了自主去重，避免每 30 分钟重烧同一项目 |
| 崩溃恢复 | 修复未闭合 turn：合成 tool result + `turn/end {interrupted}`（`core/session/src/repair.ts:201-210`） | running→interrupted，queued 重投；不自动续跑 interrupted | 目标不同：dsh 修日志，我们修任务状态 |
| system prompt | 静态 section + 动态 runtime-context 分开（`core/system-prompt/src/index.ts:262-342`、`runtime-context.ts:57-108`） | 动态 brief/index 直接进 system | 我们更简单，但会失去一部分 prompt 缓存复用 |
| 工具 schema | 按 preset 注册 read/write/edit/read_image + shell 等 | 固定 22 个办公工具 + 动态 MCP | 都是固定 schema；我们面向办公任务更全 |
| 压缩触发 | 上下文窗口 80%，保留 16% 原文尾部（`compaction-basic/src/config.ts:20-23`、`:75-79`） | 任务预算 60% 触发，保留 system/user + 最近 6 条 + 摘要块 | 我们更早、更保守；原因是模型池窗口不统一，预算才是已知上限 |
| 观测 | spill-policy 超过 12,500 token 的结果替换为预览+落盘定位（`spill/spill-policy/src/index.ts:99-120`，`bundle/base/cordis.patch.yml:410-413`） | 单条输出 64KB 入仓；上下文超 8KB 折成 4KB+1KB；落盘 `tmp/obs/` | 我们更严格，但可用 `recall_step`/`read_file` 取回 |
| 终端参数 | `command`、`timeoutMs`、`workdir`、`run_in_background`，可选 `sandbox_permissions`（`shell/tool-pwsh/src/index.ts:385-418`） | `command`、`timeout_sec`；工作目录固定，无后台任务 | 我们缺 workdir/background/审批升级；办公任务不需要后台作业，固定 cwd 更安全 |
| 终端默认值 | 120s 默认、600s 上限、64KB 输出、UTF-8 前置（`shell/pwsh-local/src/index.ts:126-130`、`:48-49`、`:193-195`） | 120s 默认、600s 上限、64KB 输出、UTF-8 前置 | 已对齐 |
| Windows 沙箱 | WRITE_RESTRICTED token + workspace SID + ACL 授权 + Low 标签（`sandbox-windows-acl/src/token.ts:181-206`、`grant.ts:90-107`） | Low 完整性 token + Job Object + ACL 授权 + Low 标签 | 我们更松：没有 write-restricted SID，只能靠 Low 标签挡普通 Medium 对象 |
| 命令校验 | 主要靠 OS 沙箱；无文本级命令白名单 | 文本级危险命令/路径扫描 + OS 沙箱 | 我们更严；文本层是额外防线，不是沙箱替代 |
| 并发 | 多 agent 可并行 | 单 worker 串行 | 我们更严；避免多个任务同时写家目录 |

---

## 12. 已知边界与排查

1. **任务显示 6 万 token**：这是累计计费，不是上下文。看 `tmp/harness/session-<id>.jsonl` 里每步的 `prompt` 才是单次上下文。
2. **启动后 30 分钟内没有自主任务**：正常，启动时重置了自主计时；等 `auto_watch_interval_sec` 或用户手动派单。
3. **终端报“拒绝访问”**：先确认办公根目录 ACL 是否有当前用户的显式 `(OI)(CI)F`，再确认 Low 标签是否设置成功；`sandbox_exec_windows.go` 会先授权再打标签。
4. **中文乱码**：确认 PowerShell 命令前有 UTF-8 前置；`sandbox.go` 的 `powershellEncodingPreamble` 已统一处理。
5. **运行中任务停不下来**：`AbandonTask` 只能在下一次模型/工具边界生效；单次 LLM 请求没有 context 中断。
6. **自动任务重复**：自主任务按愿望去重并带失败冷却；聊天/手动任务不参与去重，重复派单仍会执行。

---

## 13. 验证

```powershell
go build ./...
go vet ./internal/psyche/...
go test ./internal/psyche/ ./internal/harness/ -count=1
```

人工验证：

- 重启后观察日志：启动后的第一个自主间隔内不应出现“思考召回/办公任务入队”（除非有 queued 任务）。
- 新建办公任务，执行 `python -m pytest ...`：不应再出现“办公根目录没法标成低完整性”。
- 查看 `data/agent_home/tmp/harness/session-<任务号>.jsonl` 第一条 `assistant/usage`：`prompt` 约 6–7k，不是 6 万。
- 任务页对 running 任务点“停止”：任务应在下一个模型/工具边界变成 `abandoned`。

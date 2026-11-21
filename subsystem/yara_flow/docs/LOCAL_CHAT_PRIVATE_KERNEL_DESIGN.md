# 本地聊天 / 私聊内核设计（v2：steer + wait + 状态机）

> 历史说明：文中的 `internal/tower` 已于 2026-11-11 被 `internal/memory` 取代；
> 记忆相关段落仅作历史设计参考，当前实现见 [ARCHITECTURE.md](ARCHITECTURE.md)。
>
> 状态：M1 / M2 / M3 已实施（本文档与代码保持同步）
>
> 范围：本地聊天私聊内核；桌宠只保留扩展点，不包含桌宠改造步骤。
>
> 参考实现：MaiBot 私聊机制、月华主程序源码、dsh agent loop、通用 IM/Agent 框架实践。
>
> 月华参考源码已从 `origin/main` 导出到 `f:\Euton\_reference\月华\subsystem\lunar_harness`，未切换当前工作区分支、未 stash、未改动未提交文件。
>
> 实现状态：私聊内核、steer、wait、工具循环、历史/清空、长期记忆、SSE、表情渲染、多模态上传与扩展字段均已落地；群聊链路未改动。

---

## 1. 总体结论

本地聊天不是“群聊测试入口”，而是一套**独立私聊内核**。现有 `LocalChat` 只是初开发阶段的占位实现，可以整体重写，不保留旧兼容逻辑。

### 1.1 核心决策

| 决策 | 结论 |
|---|---|
| 会话模型 | 单用户单会话：`local:owner`，跨天连续，不按日期/调用方切片 |
| 服务端历史 | 服务端持有历史；前端只渲染，不再上传全量 history |
| 触发/门控 | 去掉 `TriggerController`、`TimingGate`、群聊 `PlanFC` 的“是否开口”判断 |
| 输入节奏 | 保留防抖 + 串行队列；默认 `dispatch_mode=steer`，运行中插话不打断当前 turn |
| Planner | 不保留群聊 Planner；改为 `PrivateAgentLoop`，工具调用 → 观察 → 再生成，必须产出回复 |
| 工具 | 第一版就必须带工具循环，默认 8 轮 / 12 次工具调用 |
| 中途等待 | 支持模型主动 `wait`；默认单次 30 秒、最长 120 秒、连续最多 3 次 |
| 状态机 | `idle / running / waiting / cancelled / completed`；同一会话最多一个 running turn |
| 记忆 | 临时上下文按私聊 session 隔离；长期记忆写 `local:owner`；默认 `isolated` |
| 桌宠 | 只预留 `source` / `caller_context` / `action_hint` 扩展点，不做桌宠改造 |

### 1.2 复用 / 新建 / 隔离

**直接复用**

- `llm`：模型调用、Function Calling、流式/非流式能力。
- `tool.ToolExecutor`、内置工具注册表、插件/扩展/MCP 工具发现。
- `reply.ReplyGenerator`：人设、风格、回复后处理（去前缀、复读防护、出站过滤）。
- `chat.ChatSession` / `ChatManager`：文本历史、压缩、摘要、持久化骨架。
- `tower`：人物事实、经历、画像。
- 情绪状态、心灵状态、WebUI 鉴权与 SSE 基础设施。

**新建**

- 私聊状态机与 turn worker。
- `PrivateAgentLoop`：私聊工具循环，不复用群聊 `PlanFC`。
- 私聊提示词：一对一、无群聊 attention、无 no_reply。
- 私聊工具投影：集中入口，默认开放全部工具，只排除群语义工具；不依赖 `GroupID` 推断。
- 私聊记忆作用域：`local:owner` 写入与召回。
- 私聊 API：消息、历史、清空、turn 状态、取消、SSE 事件。

**必须隔离**

- `GroupProcessor`、`TriggerController`、`TimingGate`、群聊 `PlanFC`。
- 群聊 session 键、群聊 TSM、群聊 @/多人画像。
- 只对群有意义、在私聊无法正确投递的工具：`list_groups`、`list_group_members`、`relay_task`、`scan_interest`。
- 依赖群投递但可适配的工具有本地实现，不再排除：`send_emoji`（本地渲染表情）、`download_file`（本地下载目录）、`search_messages`（本地历史）、`work_task` / `resume_work_task`（本地任务与产物）。
- 私聊消息不写入任何群聊 session；群聊经历默认不注入私聊。
- 现有 `private_<sender>` 只是 `GroupProcessor` 队列键和 `TimingGate` 状态键，不是私聊内核，不能复用为本地聊天会话。

---

## 2. 状态机与并发

### 2.1 状态定义

| 状态 | 含义 |
|---|---|
| `idle` | 会话空闲，无当前 turn；可以接受新消息 |
| `running` | 当前 turn 正在模型步/工具执行；接受新消息作为 steer |
| `waiting` | 当前 turn 被模型主动 `wait` 暂停；等待唤醒条件 |
| `cancelled` | 当前 turn 被用户/系统取消；终态，随后回到 idle 或启动下一轮 |
| `completed` | 当前 turn 已产出并交付回复；终态，随后回到 idle 或启动下一轮 |

`cancelled` / `completed` 是**单轮 turn 的终态**，不是会话永久状态；处理后会话回到 `idle`，若队列还有消息则直接进入下一轮 `running`。

### 2.2 状态转移

| 当前状态 | 事件 | 下一状态 | 动作 |
|---|---|---|---|
| `idle` | 新用户消息 | `running` | 创建 turn；入队/防抖后启动 `PrivateAgentLoop` |
| `running` | 模型返回工具调用 | `running` | 执行工具，追加 observation，下一模型步 |
| `running` | 新用户消息（steer 配额内） | `running` | 写入 steer buffer，不打断当前模型/工具；在安全边界注入 |
| `running` | 新用户消息（steer 配额已满） | `running` | 进入下一轮队列，不在本轮注入 |
| `running` | 模型调用 `wait` | `waiting` | 记录 wait 元数据；发出 `waiting` 事件；暂停模型循环 |
| `running` | 最终回复生成 | `completed` | 交付回复、落库、发出 `completed` 事件 |
| `running` | 用户/系统取消、致命错误 | `cancelled` | 取消当前模型/工具；保留队列；发出 `cancelled` 事件 |
| `waiting` | 用户新消息（默认唤醒） | `running` | 追加 wait 工具结果 + 新消息；恢复模型循环 |
| `waiting` | wait 超时 | `running` | 追加超时 tool result；恢复模型循环 |
| `waiting` | 用户取消/进程重启 | `cancelled` | 追加取消/中断结果；保留队列 |
| `completed` | 队列有后续消息 | `running` | 立即启动下一轮 |
| `completed` | 队列为空 | `idle` | 等待新消息 |
| `cancelled` | 队列有后续消息 | `running` | 立即启动下一轮 |
| `cancelled` | 队列为空 | `idle` | 等待新消息 |

### 2.3 并发语义

1. **同一会话同一时间最多一个 running turn**；`waiting` 也算当前 turn，不能再起新 turn。
2. 新消息按状态分流：
   - `idle`：新起一轮；
   - `running`：走 steer（配额内）或下一轮队列（配额满）；
   - `waiting`：唤醒当前 turn；
   - `cancelled` / `completed`：按 idle 处理，启动下一轮。
3. 工具调用串行执行；steer 只在**模型步边界**注入，工具执行过程中不打断。
4. 同一个 tool call 的 assistant tool_calls 消息和 tool results 必须保持连续；steer 只能追加在 tool results 之后。
5. 队列上限默认 8 条；超出后合并到下一轮，不静默丢弃；仍超限则拒绝并返回明确提示。
6. 取消当前 turn 不丢队列；已收到的 steer 若未注入，退回下一轮队列。

### 2.4 持久化与重启

- 文本历史由 `ChatSession` 快照持久化；服务端历史另存 `storage`（`platform=local`、`group_id=local:<user>`）。
- `waiting / steer / 队列`是易失状态：进程重启后当前 turn 丢失，不自动恢复等待；用户重新发消息即可继续。
- 已落库的 user/assistant 消息保留；未落库的 steer/wait 中间态丢弃。
- 重启后会话从 `idle` 开始；历史优先由 `ChatSession` 快照恢复，缺失时从本地 storage 恢复最近消息。
- 清空会写 `direction=clear` 标记；历史查询只返回标记之后的记录，长期记忆不删除。

---

## 3. 消息链路

### 3.1 入站

1. 鉴权：WebUI token；未来扩展走扩展 JWT。
2. 规范化：`content`、`client_msg_id`、`source`、可选 `caller_context`。
3. 幂等：`client_msg_id` 去重；重复请求返回同一 turn 状态或结果。
4. 会话定位：固定 `local:owner`；`source` 只作为调用方标签，不切分会话。
5. 入站落库：本地作用域 `local:owner`、`group_name=本地聊天`、`direction=in`。
6. 预处理：文本/图片/语音/表情；复用 `MessageProcessor` 和视觉分析。
7. 状态分流：按第 2 节状态机决定新起一轮、steer 或唤醒。
8. `PrivateAgentLoop`：构建私聊上下文 + 工具循环。
9. 后处理：复用回复器后处理与出站过滤。
10. 出站落库、发事件/返回结果。

### 3.2 出站与 API

当前实现为**同步 POST + SSE 并行推送**：POST 等待当前 turn 结束并返回最终回复，SSE 负责运行/等待状态与实时回复；扩展也可以只用状态轮询。

- `POST /api/local-chat`
  - 请求：`{content, client_msg_id?, source?, caller_context?, action_hint?, attachments?}`
  - 返回：`200 {status:"completed", reply, turn_id, attachments, source, caller_context, action_hint}`
  - 取消：`200 {status:"cancelled"}`
  - 运行中发送仍按状态机 steer / 排队 / 唤醒处理，但调用方会等到该 turn 结束才收到 HTTP 响应。
- `GET /api/local-chat/events?session_id=local:owner`：SSE 事件
  - `status` / `turn_started` / `waiting` / `wait_wake`
  - `reply` / `turn_completed` / `turn_cancelled`
  - 以 `id:` 行支持 `Last-Event-ID` 断线补发
- `GET /api/local-chat/status`：turn 状态快照（非 SSE 客户端）
- `POST /api/local-chat/cancel`：取消当前 turn
- `GET /api/local-chat/history?limit=60`：服务端历史
- `DELETE /api/local-chat/history`：清空上下文（写 clear marker）
- `POST /api/local-chat/upload`：上传图片/语音，原始文件落本地媒体目录
- `GET /api/local-chat/media/{id}`：读取本地媒体
- `GET/PUT /api/local-chat/mcp`：查看/切换本地 MCP 总开关
- `PUT /api/local-chat/mcp/servers/{id}`：切换单服务器本地投放

### 3.3 前端状态

- `idle`：普通输入框。
- `running`：输入框保持可用；发送后显示“已插话，将在下一步生效”；展示当前工具/阶段。
- `waiting`：显示“等待中（剩余 xx 秒）+ 原因”；输入框仍可用，发送即唤醒；“取消等待”按钮。
- `cancelled`：显示“本轮已取消”，队列消息继续。
- `completed`：追加助手消息；若队列有消息，显示“继续处理中”。

---

## 4. Steer（边跑边插话）

### 4.1 默认行为

`dispatch_mode` 默认 `steer`。用户在当前 turn 正在跑时发新消息：

- 不取消当前模型请求；
- 不打断正在执行的工具；
- 先把消息放入 `steerBuffer`；
- 在当前模型步结束、工具批次执行完成之后、下一次模型请求之前注入。

其它取值：`collect` / `followup` 都排队到下一轮（不打断当前 turn）；`interrupt` 会立即
取消当前 turn 的 ctx（模型请求随之中断），新消息排队到下一轮。

### 4.2 安全边界

允许注入的边界：

1. 模型返回 tool_calls 后，所有工具执行完成并追加 tool results；
2. 模型返回无 tool_calls 之前，若尚未进入最终交付；
3. 下一轮模型请求构建前。

禁止注入的边界：

- 工具执行中途；
- assistant tool_calls 消息与 tool results 之间；
- 最终回复已生成/已交付之后。此时 steer 进入下一轮，不重开当前最终回复。

### 4.3 注入顺序

- 多个 steer 按到达顺序合并为**一条** user 消息，避免连续 user role 和协议歧义。
- 建议格式：`[用户插话 1/2｜HH:MM:SS] 内容`。
- 追加位置：最近一批 tool results 之后、下一条 assistant 请求之前。
- 当前 turn 的最终回复应吸收 steer 内容；不单独为每条 steer 各回一条。

### 4.4 配额

- `max_steer_per_turn` 默认 `2`；超过配额的消息进入下一轮队列。
- steer 不增加工具轮数上限，但注入会多一次模型步；仍受 `max_rounds` / `turn_timeout` 约束。
- steer 不重置总 turn 超时；避免无限插话拖住会话。

### 4.5 失败/取消

- 若当前 turn 被取消，未注入的 steer 退回下一轮队列。
- 若当前 turn 以最终回复完成，未注入的 steer 直接启动下一轮。
- steer 本身失败不产生空回复；由当前 turn 正常收尾。

---

## 5. Wait（中途等待）

### 5.1 工具定义

模型可调用 `wait` 工具：

- `seconds`：5–120，默认 30；超过 `wait_max_seconds` 截断。
- `reason`：可选，显示在 UI/日志。
- `wake_on_user_message`：默认 `true`；为 false 时是固定等待。
- 本地私聊没有可靠的外部事件触发源，因此不提供 `wake_on_external_event`；
  需要主动投递时请走 `Submit(Source="system")`，由正常 turn 流程处理。

### 5.2 执行语义

1. 模型调用 `wait`，当前 turn 从 `running` -> `waiting`。
2. 记录 `wait_id`、`wait_started_at`、`wait_seconds`、`wait_reason`、`wait_count`、`tool_call_id`。
3. 不立即生成回复；发出 `waiting` 事件，UI 显示倒计时。
4. 等待期间，用户输入不进入 running，而是唤醒等待。

### 5.3 唤醒条件与顺序

| 唤醒 | 处理 |
|---|---|
| 用户新消息 | 追加 `wait` 的 tool result（“等待结束，期间收到新消息”）；再追加新用户消息；恢复模型步 |
| 超时 | 追加 `wait` 的 tool result（“等待超时，没有新消息”）；恢复模型步 |
| 用户取消 | turn -> `cancelled`；追加取消结果；不自动回复 |

顺序必须是：

```text
assistant(tool_calls: wait)
tool(wait result: wake reason / elapsed)
user(new messages, if any)
assistant(next model step)
```

这样既保持工具调用协议合法，也让模型看到“等待结果 + 新消息”的完整上下文。

### 5.4 上限与防滥用

- `wait_max_seconds` 默认 `120`；单次超过截断。
- `max_wait_count` 默认 `3`，按连续 wait 计数；非 wait 工具成功或 turn 完成时重置。
- 第 3 次 wait 后，`wait` 工具返回“连续等待已达上限”，模型必须直接回复或结束本轮；不得继续 wait。
- 等待期间没有新消息且达到上限：强制收尾，生成简短回复或结束。
- `wait` 不计入“必须产出回复”的豁免；最终仍必须有可见回复，除非用户取消。
- `wait` 不可在 finalizer 阶段调用。

### 5.5 等待期间的 UI

- 显示“等待中（剩余 xx 秒）+ 原因”。
- 输入框可用；发送即唤醒，并显示“已补充，继续处理”。
- 提供“取消等待”按钮。
- 等待超时后显示“等待结束，继续处理”。

### 5.6 与 steer 的区别

- `running` 时新消息 = steer；
- `waiting` 时新消息 = 唤醒；
- `wait` 是模型主动暂停；steer 是用户主动补充。
- 两者都不允许在工具执行中途注入/打断。

---

## 6. 上下文与提示词

### 6.1 上下文预算

- 默认 `context_messages=60`、`context_max_chars=12000`。
- 最近 2 轮工具结果保留全文；更早工具结果折叠到 300 字。
- 单条工具结果进入上下文最多 600 字；完整结果只保留在本轮内存，不额外落盘。
- 图片/语音只把描述与本地媒体 URL 放进上下文，不把 base64 写入历史。
- 私聊按 `context_messages` / `context_max_chars` 裁剪；底层 `ChatSession` 在超过 24 条或 9000 字符时把旧段压缩进 `ContextSummary`（保留最近 12 条原文）。
- 当前用户消息、最近助手回复、当前 tool call 链不可裁掉。
- 启动优先从 `sessions.json` 恢复；缺失时从本地 storage 恢复最近消息。

### 6.2 提示词组织

**system**

- 人设/身份（复用现有 identity）。
- 私聊场景：`你正在和{user}一对一私聊，对方每句话都是对你说的`。
- 私聊风格：简短、自然、口语化；默认 1–2 句；不提及群聊/其他人；不用 @。
- 工具规则：需要事实或操作时先调用工具；工具名、参数、观察过程是内部信息；最终只输出给用户看的回复。
- 记忆规则：默认只使用当前私聊上下文与本地记忆；不主动泄露群聊隐私。
- 可选 `local_chat.reply_prompt`。

**user**

- 时间 + 记忆参考 + 历史 + 当前消息批次。
- steer 消息带 `[用户插话]` 标记；wait 结果以 tool result 出现。

**final instruction**

- 直接输出回复本身，不输出 JSON、工具名、`名字：` 前缀、思考过程。

**禁止**

- 群聊 attention block。
- “是否开口”规则。
- `no_reply`。
- 多人对话消歧、@ 判定。

### 6.3 多模态

- 支持图片与音频文件上传：`POST /api/local-chat/upload`，原始文件落 `YaraFlow/data/local_chat_media`。
- 图片先用视觉模型生成描述；语音用现有 ASR 转写；上下文只放描述/转写，不出现 base64。
- 失败降级为文本占位（“图片内容无法识别” / “语音内容无法识别”），消息仍可正常发送。
- 历史消息通过 `image_urls` 保存媒体 URL，前端以图片/音频气泡渲染；模型上下文不重复读取原始文件。
- 媒体元数据（kind / mime / description）保存在同目录同名 `.json` 旁车文件，读取时做 ID 白名单校验，避免路径穿越。

---

## 7. 工具层

### 7.1 私聊默认工具集

本地私聊是用户本人一对一对话，信任级别最高，工具面按“默认开放、只排除群语义”执行。

**默认开放**

- 全部内置工具，除下方群语义排除项。
- 信息、记忆、自我、办公、下载、本地历史、表情等工具均可用；其中依赖群投递的工具走本地分支。
- 插件、扩展：未显式限制即可用。
- MCP：`allow_mcp_tools=true`（默认）时，投放声明了 `local` 环境的服务器工具。

**排除**

- 群管理：`list_groups`、`list_group_members`、`relay_task`
- 自我扫描：`scan_interest`（语义依赖群上下文）
- 内部发现：`tool_search`（本地直接全量投放，不需要 deferred 发现）
- 插件/扩展/MCP 自身声明“仅群聊可用”的条目。

新增排除项必须写明群语义理由；不得因为“本地用不到”而收回能力。

### 7.2 投影机制

- 投影逻辑集中在 `buildPrivateToolSet`，其他函数不再各自过滤。
- 私聊 `BuiltinToolContext`：`Platform=local`、`GroupID=""`、`UserID=local_user`、`IsGroupChat=false`、`SessionID=local:owner`。
- 内置工具取全量定义后过滤群语义项；`tool_search` 不投放，避免发现入口把已排除工具重新带回。
- 插件工具：走 `GetAllToolDefinitionsForLocal`；未配置 auth 或 `allowed_private` 非空即可用，只有“仅声明 `allowed_groups`、未声明 `allowed_private`”时排除。
- 插件按整体能力分三类：本地可用、群管理（不投影）、依赖群投递（投影但描述标记不可用，执行前拦截并返回原因）。群管理类在投影日志 `excluded_plugins` 中列出，群投递类在 `unavailable_plugins` 中列出。
- 扩展工具：`extensionEntryAllowed` 在本地保持宽松默认，只有插件自身声明需要群上下文时排除。
- MCP：`allow_mcp_tools=true` 时按 `local` 环境过滤；服务器声明 `environments: [local]`，或在 MCP 配置里设置 `local_enabled: true`，才会进入私聊。工具级 `tool_environments` 覆盖优先。
- 每次投影输出一条日志摘要：可用工具、排除的群语义工具、排除的发现工具。

### 7.3 工具循环

- 最大轮数 8；最大工具调用 12；整轮超时 300 秒；模型单步超时 120 秒；单工具超时 120 秒。
- 终止：
  - 模型无工具调用且最终文本非空 -> 完成；
  - 达到轮数/工具上限 -> 强制 finalizer；
  - 整轮超时/用户取消 -> 取消；
  - 循环护栏硬停 -> 强制 finalizer。
- 护栏：
  - 同工具同参数第 2 次：回放结果并提示换策略；
  - 第 3 次：硬停；
  - 同一工具连续 2 次失败：提示换工具或直接回答；
  - 连续 3 次失败：停止该工具。
- 失败降级：工具错误作为 observation；模型无法解决时直接生成“没查成/做不了”的回复，不允许空回复。
- 收尾池：同一模型直出为空/异常时，按 `finalizer_pool` 选择收尾模型；`replyer` 表示复用回复器，其他名字解析为模型任务池；收尾池也失败时最后回退回复器。
- 观察折叠：最近 2 轮全文，更早折叠到 300 字；单条进入上下文最多 `tool_result_inline_chars` 字。

### 7.4 并发

- 每会话一个 worker + mutex；同一会话绝不并发跑两个 turn。
- 工具调用默认串行；后续可对只读工具做受限并行。
- 每轮独立 `BuiltinToolContext` 快照，避免共享字段被其他会话覆盖。
- steer 只在模型步边界注入；工具执行中途不打断。

---

## 8. 记忆层

| 层 | 存储 | 写入 | 召回 | 默认 |
|---|---|---|---|---|
| 临时上下文 | `ChatSession` | user/assistant 消息；工具只存摘要 | 最近 60 条 / 12k 字符；超 24 条/9000 字符摘要 | 私聊 session 内 |
| 长期人物事实 | `tower` person facts | `ExtractPersonFacts` + `WritePersonFact(local_user)` | `ProfileContext` / `query_facts` | 仅本地用户 |
| 长期经历 | `tower` episodes | `storage` 本地消息 + `tower.OnMessage("local:owner")` | 默认 `ScopeGroup="local:owner"` | 仅本地 |
| 跨会话 | 可配置 | 不额外写 | `user_shared` / `global_shared` 时放宽 | 关闭 |

### 8.1 写入规则

- 入站/出站都写 `storage`：`group_id=local:owner`、`group_name=本地聊天`；`direction=in/out`。
- 禁止 `tower.OnMessage("")` 或 `_global`；否则蒸馏会按全库消息查询。
- 私聊消息不写入任何群聊 session。
- 工具完整输出不进入长期记忆；只保留结果摘要。

### 8.2 召回规则

- `isolated`（默认）：本地人物事实 + 本地经历；不召回群聊。
- `user_shared`：允许同一用户在不同会话/群聊中的人物事实；仍不召回其他人的私聊。
- `global_shared`：允许跨群经历；必须显式开启并接受隐私风险。
- 私聊默认不调用群聊 TSM；改用本地 scope 的 `tower` 召回。

### 8.3 清空与遗忘

- `clear_context`：写 clear marker，清空私聊文本历史与摘要；长期记忆保留。
- `clear_context` 不删除群聊记忆。
- `forget_memory`：本地工具，必须 `confirm=true`。只删除 `local:<user_id>` 的人物事实与本地经历，不删除聊天记录、不影响群聊记忆。
- 前端目前只提供“清空对话”；“忘记长期记忆”通过对话触发工具，避免误触。

### 8.4 隐私边界

- 默认 `local_user` 独立身份，避免本地事实污染群聊画像。
- 如果 `local_chat.user_id` 映射到 QQ 号，群聊 `QueryFactsContext` 可能读到本地事实；必须使用 `isolated` 或给事实加来源标签。
- 群聊经历默认不注入私聊；私聊内容不得写进群聊摘要/日记。

---

## 9. 配置与前端

### 9.1 配置项

```yaml
local_chat:
  enabled: true
  user_id: "local_user"
  user_name: "本地用户"

  context_messages: 60
  context_max_chars: 12000

  max_rounds: 8
  max_tool_calls: 12
  turn_timeout_sec: 300
  tool_timeout_sec: 120

  tool_result_inline_chars: 600
  tool_result_keep_rounds: 2

  memory_scope: "isolated"   # isolated / user_shared / global_shared
  memory_top_k: 3

  debounce_ms: 800
  dispatch_mode: "steer"     # steer / collect / followup / interrupt
  max_steer_per_turn: 2
  max_queue: 8

  wait_default_seconds: 30
  wait_max_seconds: 120
  max_wait_count: 3

  agent_pool: "tool_use"
  finalizer_pool: "replyer"  # 最终收尾模型池；replyer 表示复用回复器
  reply_prompt: ""
  allow_mcp_tools: true      # 默认开启；仍按 MCP 服务器的 local 环境过滤
  show_tool_trace: true
```

对应文件：`internal/config/types.go`、`internal/config/config.go`、`configs/config_template.yaml`；若通过 `/api/config/bot` 暴露，同步 `internal/webui/api_config.go`。

`wait` 目前固定为“用户新消息 / 超时”两种条件；`wait_wake_on_user_message`
与 `wait_wake_on_external_event` 均未做成配置项，按代码默认行为执行（外部唤醒已移除）。

### 9.2 WebUI 本地聊天页

- 页面加载 `GET /api/local-chat/history`；服务端历史是唯一来源。
- 发送传 `content` + `client_msg_id` + 可选 `source` / `caller_context` / `action_hint` / `attachments`。
- `GET /api/local-chat/events` 提供 SSE：状态快照、`waiting`、`wait_wake`、`reply`、`turn_completed`、`turn_cancelled`。
- 断线后 EventSource 自动重连；连接建立时服务端补发状态快照，并按 `Last-Event-ID` 补发断线期间事件，前端按 `turn_id` 去重。
- 历史与前端按顺序配对，不依赖 `turn_id`；不新增 `turn_id` 字段、不改存储表。
- 轮询接口保留给非 SSE 客户端，但本地聊天页不再 1 秒轮询。
- 运行中发送 -> steer；等待中发送 -> 唤醒；等待倒计时基于 `wait_until` 本地计算，不额外请求。
- 表情包在本地以图片气泡渲染，历史中同样可见。
- 图片/音频通过 `POST /api/local-chat/upload` 上传；消息气泡渲染图片或音频播放器。
- 清空按钮调用 `DELETE /api/local-chat/history`，提示“只清空对话上下文，长期记忆保留”。
- “忘记长期记忆”不单独放入口，由用户在对话里明确要求后触发 `forget_memory`（需 `confirm=true`）。
- `show_tool_trace=true` 时，助手气泡下方显示可折叠“工具过程”，默认收起；展开后展示每步工具名、参数、结果摘要、耗时与成功/失败。
- 顶栏“MCP”入口：展示 `allow_mcp_tools` 总开关、服务器列表、本地投放状态；可切换总开关与单服务器本地开关。

### 9.3 扩展点

- 请求保留 `source`、`caller_context`（行为/动作参数由调用方提供）。
- 响应保留 `turn_id`、`tool_trace`、`action_hint`。
- 未来扩展调用方使用扩展 JWT 的 local-chat 路由；本轮不改桌宠代码。

---

## 10. 里程碑与验收

### M1：私聊内核、状态机、steer、wait、工具循环

**目标**：本地聊天具备完整私聊机制；工具循环、steer、wait 全部可用；不依赖群聊管线。

**文件与改动**

| 文件 | 改动 |
|---|---|
| [local_chat.go](file:///f:/Euton/YaraFlow/internal/processor/local_chat.go) | 整体重写；去掉 `PlanFC`，改为私聊入口 |
| `internal/processor/private_chat_agent.go`（新建） | `PrivateAgentLoop`：模型步 → 工具 → 观察 → 再生成；轮数/调用上限、护栏、finalizer |
| `internal/processor/private_chat_session.go`（新建） | `idle/running/waiting/cancelled/completed` 状态机、turn worker、队列、steer、wait、幂等缓存 |
| `internal/processor/private_chat_prompt.go`（新建） | 私聊 system/user prompt、最终回复指令 |
| `internal/processor/private_chat_tools.go`（新建） | 私聊工具投影、bctx、插件/扩展/MCP 过滤 |
| `internal/processor/private_chat_media.go`（新建，M3） | 图片/语音上传、媒体目录、描述/转写入上下文 |
| [session_utils.go](file:///f:/Euton/YaraFlow/internal/chat/session_utils.go) | 增加 `local:owner` 键常量/识别 |
| [chat_manager.go](file:///f:/Euton/YaraFlow/internal/chat/chat_manager.go) | 本地会话不参与群聊冷场清理；本地上下文读取/裁剪/清空 |
| [api_local_chat.go](file:///f:/Euton/YaraFlow/internal/webui/api_local_chat.go) | 重写：turn_id、steer/wait/cancel、SSE、历史 |
| [server.go](file:///f:/Euton/YaraFlow/internal/webui/server.go) | 调整 `LocalChatProvider` 接口与路由 |
| [types.go](file:///f:/Euton/YaraFlow/internal/config/types.go) / [config.go](file:///f:/Euton/YaraFlow/internal/config/config.go) / [config_template.yaml](file:///f:/Euton/YaraFlow/configs/config_template.yaml) | `local_chat` 配置与默认值 |
| [LocalChat.tsx](file:///f:/Euton/YaraFlow/webui/src/pages/LocalChat.tsx) / [api.ts](file:///f:/Euton/YaraFlow/webui/src/lib/api.ts) / [types/api.ts](file:///f:/Euton/YaraFlow/webui/src/types/api.ts) | SSE/steer/wait/清空 UI |
| 新增测试 | `internal/processor/private_chat_test.go`、`internal/webui/api_local_chat_test.go` |

**验收**

- `go build ./...`、`go vet ./...`
- `go test ./internal/processor ./internal/webui ./internal/chat`
- 状态机测试：idle→running→waiting→running→completed；running→cancelled；等待中用户消息唤醒；超时唤醒。
- steer 测试：工具执行中不打断；tool results 之后注入；最终回复后进入下一轮；配额满进入队列。
- wait 测试：tool result 顺序正确；max wait 3；超时；取消；重启后 cancelled。
- 工具循环：工具失败不空回复；上限后 finalizer；同工具同参数 3 次硬停。
- 日志无 `TriggerController` / `TimingGate` / 群聊 `PlanFC` 决策阶段。

### M2：上下文预算、长期记忆、清空

**文件与改动**

| 文件 | 改动 |
|---|---|
| `internal/processor/private_chat_agent.go` | 本地 profile/facts/episodes 读写；`memory_scope` 三档 |
| [chat_bot_memory.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot_memory.go) | 本地 ingest；禁止空 `GroupID` 落 `_global` |
| `internal/storage/local_chat_repo.go`（新建） | 本地历史、clear marker、按时间过滤、媒体 URL |
| [chat_manager.go](file:///f:/Euton/YaraFlow/internal/chat/chat_manager.go) | 私聊上下文预算、裁剪、清空；摘要复用 `ChatSession` |
| [api_local_chat.go](file:///f:/Euton/YaraFlow/internal/webui/api_local_chat.go) | history GET/DELETE、status、cancel |
| [LocalChat.tsx](file:///f:/Euton/YaraFlow/webui/src/pages/LocalChat.tsx) | 历史加载、清空、等待状态 |
| [tower/defaults.go](file:///f:/Euton/YaraFlow/internal/tower/defaults.go) / [distiller.go](file:///f:/Euton/YaraFlow/internal/tower/distiller.go) | 保持 storage group_name 方案，未额外改造 tower |

**验收**

- `go test ./internal/processor ./internal/chat ./internal/storage ./internal/tower`
- 重启后历史恢复；超过 24 条/9000 字符后旧内容摘要（会话最终裁剪到 60 条/12k 字符）；当前消息不丢。
- 工具观察最近 2 轮全文，旧轮折叠到 300 字；完整输出仅保留本轮内存。
- 群聊 session/上下文不受影响；本地消息不进入 `_global`。
- 清空后历史为空，长期事实仍在；`forget` 另行验证。
- `memory_scope=isolated` 时群聊经历不注入私聊。

### M3：多模态、体验与扩展点（已实施）

**文件与改动**

| 文件 | 改动 |
|---|---|
| `internal/processor/private_chat_media.go`（新建） | 图片/语音预处理、媒体缓存、描述入上下文 |
| `internal/webui/local_chat_sse.go`（新建） | 本地聊天 SSE 事件总线、快照补发与重连 |
| [api_local_chat.go](file:///f:/Euton/YaraFlow/internal/webui/api_local_chat.go) | 图片上传/附件字段；媒体读取；SSE 路由；turn 状态查询 |
| [LocalChat.tsx](file:///f:/Euton/YaraFlow/webui/src/pages/LocalChat.tsx) | SSE 实时状态、图片/语音上传、表情气泡、等待倒计时 |
| [types.go](file:///f:/Euton/YaraFlow/internal/config/types.go) / [config_template.yaml](file:///f:/Euton/YaraFlow/configs/config_template.yaml) | `show_tool_trace`、`dispatch_mode` 等 |
| 扩展点 | 保留 `source` / `caller_context` / `action_hint`；不改桌宠代码 |

**验收**

- 前端改动后 `npm run build`，再 `go build`；确保 `go:embed dist/*` 更新。
- `go test ./internal/processor ./internal/webui`
- 图片消息生成描述并进入上下文；历史中不出现原始 base64。
- 工具过程可展示/折叠；清空、队列、steer、wait、错误提示正常。
- `source` 不影响会话共享；行为参数只作为调用方上下文。

---

## 11. 风险与待确认

### 已读代码确认

- 当前 `LocalChat` 是伪群聊：`GroupID="local_chat"`、走 `PlanFC`、工具按群上下文构建、回复器按群场景生成。
- 当前本地历史只在前端 state；清空只清前端；后端没有会话历史接口。
- `ChatSession` 快照不含图片 URL 与工具轮元数据；重启后这类信息会丢。
- `ChatManager` 有 30 分钟冷场清理；本地会话必须豁免。
- `tower.OnMessage("")` 会落到 `_global`；本地链路不能复用空 `GroupID` 写法。
- MCP 在 `groupID=""` 时不做群白名单检查，会暴露全部 MCP 工具；私聊必须显式关闭或加白名单。
- 插件私聊授权已存在：`allowed_private` 使用 `platform:scopeID`；扩展工具使用 `AllowedUsers`。
- `scan_interest`、`work_task`、`download_file`、`send_emoji` 等依赖 `ctx.GroupID`，私聊不能直接开放。
- `PlanFC` 使用群聊提示、`no_reply`、16 轮/30 次工具调用；不能原样作为私聊内核。
- MaiBot 私聊仍然进 Planner，只是绕过动态门控；它不是“绕过 Planner 直达回复器”。
- MaiBot `wait` 工具默认最长没有硬上限，连续 wait 上限默认 3；YaraFlow 需要补 `wait_max_seconds`。
- 月华没有 wait/steer 工具；它用全局 `awaitingResponse` + 私聊批量池做单请求串行。
- 月华的记忆库是全局集合检索，没有按私聊/群聊/用户隔离；不能直接照搬。
- 月华对话上下文是单份全局 `DialogueRole`，上限 48 条、图片窗口 20、工具轮次上限 5。
- 月华私聊有 1500ms 合并窗口，触发概率默认 1（仍保留概率配置）。
- dsh 的 turn/step 循环以“无工具调用”或工具结果 `concludesTurn` 结束；本身没有显式最大轮数，私聊必须额外加上限。

### 推测 / 待验证

- MaiBot `wait` 工具文本称“等待期间新消息不提前打断”，但私聊调度代码路径看起来会唤醒；需要实际跑一次确认。
- `dispatch_mode=steer` 与 800ms 防抖的组合是否最顺手；可能需要把防抖降到 300–500ms，或只在 idle 时防抖。
- `max_steer_per_turn=2` 是否会让小模型上下文过乱；实测后可降到 1。
- `wait_max_seconds=120` 是否足够；等待用户回复时可能需要更长，但会拖住 turn。
- `turn_timeout_sec=300` 是否覆盖 wait + 工具 + finalizer；需要按实际耗时调整。
- `agent_pool=tool_use` 的人设/口语化是否足够；不够则最终轮切 `replyer` finalizer。
- 本地 `user_id` 是否映射 QQ 号；映射会合并画像，也可能让群聊召回本地事实。
- MCP 私聊工具策略：默认开启，但仍要求服务器显式声明 `local` 环境；未声明的服务器不会进入私聊。
- 图片/语音已放入 M3 实施；后续可补录制、图片窗口与视频。
- 进程重启时 `waiting` turn 直接 cancelled 是否符合预期；也可以选择持久化等待状态并恢复。
- SSE 与轮询双接口是否都保留；扩展调用方可能只需要轮询。

---

## 12. 后续项与部署

### 12.1 明确留到后续的能力

- **麦克风录制**：当前只支持音频文件上传，没有浏览器内录音。缺口包括：`MediaRecorder` 权限与格式兼容（webm/opus）、后端转码到 ASR 支持格式、录制中取消/重录、录音时长与大小限制。成本明显高于本轮文件上传，暂不实现。
- **视频消息**：当前只支持图片与音频。缺口包括：视频抽帧/关键帧、视频理解模型、原文件落盘与窗口清理、播放器与历史回放、大小与时长限制。成本高于其余项，暂不实现。
- 以上两项不影响现有文本、图片、音频链路的验收。

### 12.2 本地模型现状（本轮只调查）

- 模型文件：`YaraFlow/models/Gemma4E4B/gemma-4-E4B-it-qat-UD-Q4_K_XL.gguf`（约 4.2GB），配套 `mmproj-F16.gguf` 与 MTP draft `mtp-gemma-4-E4B-it.gguf`。
- 启动方式：主程序托管 `llama-server`（`internal/llm/local_server.go`），路由模式启动；模型首次请求才加载，空闲后卸载。当前没有常驻 `llama-server` 子进程，说明 gemma 当下未被请求。
- 实际参数：`--models-preset YaraFlow/models/models.auto.ini`、`--host 127.0.0.1`、`--port 8080`、`--models-max 2`、`--no-ui`、`--flash-attn on`、`--jinja`、`--parallel 1`、`--batch-size 2048`、`--ubatch-size 1024`、`--threads CPU核数/2`、`--sleep-idle-seconds 300`。
- preset 实际值：`ctx-size = 8192`、`n-gpu-layers = 99`、`cache-type-k/v = q8_0`、`spec-type = draft-mtp`、`spec-draft-n-max = 2`。
- 模型池现状：`tool_use`、`replyer`、`planner` 全是远程模型；gemma 只在 `omni` / `vlm` 备选。因此本地聊天默认不会用到 gemma。
- 建议（本地聊天充分测试时）：把 gemma 加入 `tool_use` 与 `finalizer_pool` 对应池；`ctx-size` 提升到 16384（显存允许可 24576）；`max_loaded` 调 1；`parallel` 保持 1；`context_messages` 降到 30–40、`context_max_chars` 6000–8000、`tool_result_inline_chars` 400、`tool_result_keep_rounds` 1、`max_rounds` 6、`max_tool_calls` 10、`turn_timeout_sec` 300、`tool_timeout_sec` 120。8k 上下文下系统提示 + 工具定义已占很大比例，60 条历史会明显挤压工具调用空间。

### 12.3 构建与脱离 IDE 重启

- 构建脚本：[build.ps1](file:///f:/Euton/YaraFlow/build.ps1) 默认输出到 `f:\Euton\YaraFlow.exe`；运行中的进程会锁定该文件，不能直接覆盖。
- 本轮实际产物：`f:\Euton\YaraFlow.next.exe`（与 build.ps1 相同的 `-tags sqlite_fts5 -ldflags="-s -w" -trimpath` 参数，CGO 开启）。
- 重启脚本：[restart_yaraflow.ps1](file:///f:/Euton/YaraFlow/tools/restart_yaraflow.ps1)：停止当前实例、备份旧 exe、替换 `YaraFlow.next.exe`、以 `f:\Euton` 为工作目录启动。
- 计划任务脚本：[register_yaraflow_restart_task.ps1](file:///f:/Euton/YaraFlow/tools/register_yaraflow_restart_task.ps1)：注册 `YaraFlow Restart` 登录任务，Interactive principal；注册后用 `Start-ScheduledTask -TaskName "YaraFlow Restart"` 立即触发。
- 手动方式：右键“使用 PowerShell 运行” `restart_yaraflow.ps1`，或执行
  `powershell -NoProfile -ExecutionPolicy Bypass -File F:\Euton\YaraFlow\tools\restart_yaraflow.ps1`。
- 工作目录必须是 `f:\Euton`：代码使用 `./YaraFlow/data`、`./YaraFlow/configs` 等相对路径。
- 不要求重启 IDE；重启只影响主程序进程。

**重启后冒烟清单**

1. 打开本地聊天页，确认历史加载正常。
2. 发送一条普通消息，确认回复与 `tool_trace` 折叠块。
3. 制造 wait（或让模型调用 wait），确认倒计时、取消等待、用户消息唤醒。
4. 触发一次任务完成回投，确认前端无需刷新即可看到新回复。
5. 发送表情，确认图片气泡；刷新后历史仍有表情。
6. 上传图片/音频，确认上下文描述、气泡渲染与失败占位。
7. 断开/恢复网络或刷新页面，确认 SSE 重连与状态补发。
8. 清空对话，确认历史为空、长期记忆仍在。
9. 打开 MCP 面板，切换总开关与服务器本地开关，确认下一轮工具投放变化。

---

## 附录 A：MaiBot / 月华 / 采用对照

| 维度 | MaiBot 怎么做 | 月华怎么做 | 我们采用 | 为什么 / 不适用 |
|---|---|---|---|---|
| 会话模型 | 群聊 `platform+group`，私聊 `platform+user+private`；DB 持久化；私聊展示名“某某的私聊” [utils_session.py](file:///f:/Euton/_reference/MaiBot-main/src/common/utils/utils_session.py#L8-L42)、[chat_manager.py](file:///f:/Euton/_reference/MaiBot-main/src/chat/message_receive/chat_manager.py#L97-L199) | 单个全局 `DialogueRole` 上下文 + `messages.json`（最多 48 条）；私聊按用户做缓存池，但模型上下文全局共享 [conversation.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/conversation.go#L418-L446)、[model.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/model.go#L46-L64) | 单用户单会话 `local:owner`，复用 `ChatSession`，不按天/群切片 | 本地聊天只有一个 owner，需要跨天连续；但不能复用群聊 session，否则群聊上下文会污染 |
| 门控/触发器 | 私聊动态门控直接 trigger；`private_talk_value` 默认 1；群聊才走概率/时机 [gates.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/turn_trigger/gates.py#L62-L75)、[official_configs.py](file:///f:/Euton/_reference/MaiBot-main/src/config/official_configs.py#L514-L530) | 私聊触发概率默认 1，但仍有概率配置；1500ms 合并窗口；关键词立即触发 [private.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/private.go#L20-L177) | 去掉概率门控；保留 800ms 防抖/队列；默认 steer | 用户要求“说一句就该回一句”；概率门控不适用；批量只解决连发拆分，不决定回不回 |
| Planner/turn | 最多 10 轮；工具调用继续；无工具调用结束；`reply` 是工具；Planner 可打断但默认不打断 [reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L1064-L1166)、[runtime.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/runtime.py#L76-L78) | 递归 `DialogueRole`，`maxToolRounds=5`；工具轮满后 `finalizeWithoutTools`；有 action claim guard 和 fast ack [dialogue.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/dialogue.go#L27-L126)、[variable.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/variable.go#L154-L168) | 新建 `PrivateAgentLoop`：8 轮/12 次工具；无 no_reply；上限后 finalizer | 群聊 PlanFC 的“是否开口”规则不适用；月华 5 轮偏少；需要工具与长任务空间 |
| 上下文预算 | 私聊窗口 60；2 倍缓存窗口；每轮后超 2 倍裁到 1 倍；聊天回想摘要 [runtime.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/runtime.py#L226-L234)、[chat_loop_service.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/chat_loop_service.py#L1316-L1400)、[post_processor.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/context/post_processor.py#L21-L104) | 固定 48 条；图片窗口 20；没有会话摘要，靠全局长期记忆 [model.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/model.go#L46-L64)、[dialogue.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/dialogue.go#L193-L236) | 60 条 / 12k 字符；超 24 条/9000 字符摘要；工具结果折叠；图片只存描述与本地 URL | 月华 48 条对复杂工具任务偏紧；MaiBot 私聊 60 更接近；加入字符预算防止长文本撑爆 |
| 提示词 | 独立 `private_chat_prompts`；私聊 `query_memory` 更积极；回复器私聊模板 [official_configs.py](file:///f:/Euton/_reference/MaiBot-main/src/config/official_configs.py#L741-L755)、[chat_loop_service.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/chat_loop_service.py#L813-L828) | `dialogueRole.md`：身份、1 句话默认、工具分流、资源句柄、输出自检 [dialogueRole.md](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/prompts/dialogueRole.md#L1-L105) | 人设 + 私聊规则 + 工具规则；默认 1–2 句；可选 `reply_prompt` | 月华的短句/身份底线值得借用；群聊 attention、no_reply、多人规则不适用 |
| 工具作用域 | 框架有 `chat_scope`（all/group/private），但内置工具大多默认 all；deferred `tool_search` [builtin_tool/__init__.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/builtin_tool/__init__.py#L44-L56)、[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L451-L492) | `dialogue.go` 每轮拼同一套工具（agent 控制、资源、日程、联网、琉璃远程），没有私聊作用域过滤 [dialogue.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/dialogue.go#L64-L72) | 默认开放 + 仅排除群语义工具；插件/扩展宽松默认；MCP 按 `local` 环境或 `local_enabled` 过滤 | 本地私聊信任级别最高；不能假设 `GroupID=""` 自动安全；只收回真正依赖群上下文的能力 |
| 记忆隔离 | 启发式记忆按 session；群聊↔私聊默认关闭；聊天回想按当前 session [heuristic_injector.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/memory/heuristic_injector.py#L302-L321)、[mid_term.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/memory/mid_term.py#L324-L370) | 全局记忆集合，按语义路由；没有私聊/群聊/用户隔离 [memorizer.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/memorizer.go#L27-L68)、[memory/query.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/engine/memory/query.go#L21-L112) | MaiBot 式隔离 + `tower` local scope；默认 `isolated` | 月华全局记忆适合单用户桌面，不适合“群聊+私聊并存”；隐私边界必须默认隔离 |
| wait/steer/打断 | 有 `wait` 工具；连续 wait 上限默认 3；Planner 打断默认关闭；私聊等待期间新消息行为需确认 [wait.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/builtin_tool/wait.py#L10-L72)、[runtime.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/runtime.py#L1816-L1914) | 没有 wait/steer；用全局 `awaitingResponse` + `requestQueue` 串行；新消息进入池子等下一轮 [bridge.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/bridge.go#L101-L142)、[message.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/message.go#L419-L450) | 采用 MaiBot wait 工具思想 + 自己的 steer；状态机串行；工具中途不打断 | 月华只有 followup 队列，没有“边跑边插话”；MaiBot wait 没有时长上限，需要补；steer 是用户需求，需自行设计 |
| 多模态 | 图片/表情/语音预处理；VLM 描述；视觉占位刷新 [message.py](file:///f:/Euton/_reference/MaiBot-main/src/chat/message_receive/message.py#L142-L320)、[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L1323-L1386) | 多模态 `ContentItem`：`image_url/input_audio/video_url/audio_url`；图片窗口 20；超窗口降级为句柄+描述 [type.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/type.go#L14-L90)、[dialogue.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/dialogue.go#L193-L236) | 复用 YaraFlow 视觉分析 + ASR；上下文只放描述/转写与本地媒体 URL；原始文件落本地目录 | 月华的资源句柄思路值得借鉴；直接塞 base64 会撑爆上下文和长期记忆 |

---

## 附录 B：参考文件索引

### MaiBot 私聊关键文件

- 会话与生命周期：[utils_session.py](file:///f:/Euton/_reference/MaiBot-main/src/common/utils/utils_session.py#L8-L42)、[chat_manager.py](file:///f:/Euton/_reference/MaiBot-main/src/chat/message_receive/chat_manager.py#L97-L199)、[bot.py](file:///f:/Euton/_reference/MaiBot-main/src/chat/message_receive/bot.py#L504-L506)
- 门控/调度：[gates.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/turn_trigger/gates.py#L62-L100)、[scheduler.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/turn_trigger/scheduler.py#L30-L105)、[idle_backoff.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/turn_trigger/idle_backoff.py#L41-L76)
- Turn/tool：[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L655-L713)、[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L1064-L1166)、[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L2100-L2218)、[reply.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/builtin_tool/reply.py#L112-L225)
- Wait：[wait.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/builtin_tool/wait.py#L10-L72)、[runtime.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/runtime.py#L1816-L1914)、[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L1250-L1266)
- 上下文：[runtime.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/runtime.py#L316-L371)、[chat_loop_service.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/chat_loop_service.py#L1316-L1400)、[post_processor.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/context/post_processor.py#L21-L104)
- 提示词：[official_configs.py](file:///f:/Euton/_reference/MaiBot-main/src/config/official_configs.py#L741-L755)、[chat_loop_service.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/chat_loop_service.py#L813-L828)、[maisaka_generator_base.py](file:///f:/Euton/_reference/MaiBot-main/src/chat/replyer/maisaka_generator_base.py#L398-L423)
- 工具作用域：[builtin_tool/__init__.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/builtin_tool/__init__.py#L44-L56)、[builtin_tool/__init__.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/builtin_tool/__init__.py#L152-L169)
- 记忆：[heuristic_injector.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/memory/heuristic_injector.py#L302-L321)、[mid_term.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/memory/mid_term.py#L324-L370)
- 多模态：[message.py](file:///f:/Euton/_reference/MaiBot-main/src/chat/message_receive/message.py#L142-L320)、[reasoning_engine.py](file:///f:/Euton/_reference/MaiBot-main/src/maisaka/reasoning_engine.py#L1323-L1386)

### 月华关键文件

导出根目录：`f:\Euton\_reference\月华\subsystem\lunar_harness`。已导出 agents、engine（含 model/memory/multimodal/runtime/life/persistence/broadcaster 等）、prompts、server、clients、protocol、transport、main.go、go.mod、build.ps1；未导出 `local_data` 模型/配置数据。

- 私聊批量/触发：[private.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/private.go#L20-L177)、[type.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/type.go#L80-L120)
- 单请求串行：[bridge.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/bridge.go#L101-L142)、[message.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/DialogueBridging/message.go#L419-L450)
- 对话/turn：[dialogue.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/dialogue.go#L27-L126)、[loop.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/loop.go#L120-L217)
- 上下文预算：[model.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/model.go#L46-L64)、[variable.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/variable.go#L154-L168)、[conversation.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/conversation.go#L418-L446)
- 提示词：[dialogueRole.md](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/prompts/dialogueRole.md#L1-L105)、[prompt.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/prompt.go#L16-L25)
- 记忆：[memorizer.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/memorizer.go#L27-L68)、[memory/query.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/engine/memory/query.go#L21-L112)
- 调度：[tick_systems.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/tick_systems.go#L15-L43)、[tick_scheduler.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/agents/LunarPersonality/tick_scheduler.go#L100-L162)
- 模型/工具：[agentchat/core.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/engine/model/agentchat/core.go#L40-L120)、[loopguard.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/engine/model/loopguard/loopguard.go#L60-L120)
- 外部请求排队：[agent_endpoint.go](file:///f:/Euton/_reference/月华/subsystem/lunar_harness/server/agent_endpoint.go#L38-L79)

### YaraFlow 关键文件

- 现有本地聊天：[local_chat.go](file:///f:/Euton/YaraFlow/internal/processor/local_chat.go#L21-L108)、[api_local_chat.go](file:///f:/Euton/YaraFlow/internal/webui/api_local_chat.go#L10-L44)
- 群聊链路：[chat_bot.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot.go#L248-L429)、[chat_bot.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot.go#L665-L741)、[chat_bot.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot.go#L745-L960)
- 工具构建：[chat_bot.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot.go#L1379-L1478)、[plugin/manifest.go](file:///f:/Euton/YaraFlow/internal/plugin/manifest.go#L135-L145)、[mcp/mcp.go](file:///f:/Euton/YaraFlow/internal/mcp/mcp.go#L392-L416)
- 会话/持久化：[chat_manager.go](file:///f:/Euton/YaraFlow/internal/chat/chat_manager.go#L202-L235)、[chat_manager.go](file:///f:/Euton/YaraFlow/internal/chat/chat_manager.go#L2104-L2186)、[chat_manager.go](file:///f:/Euton/YaraFlow/internal/chat/chat_manager.go#L2257-L2356)
- 记忆：[memory_context.go](file:///f:/Euton/YaraFlow/internal/processor/memory_context.go#L27-L50)、[chat_bot_memory.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot_memory.go#L195-L215)
- 回复器：[generator.go](file:///f:/Euton/YaraFlow/internal/processor/reply/generator.go#L75-L83)
- 前端：[LocalChat.tsx](file:///f:/Euton/YaraFlow/webui/src/pages/LocalChat.tsx#L13-L77)

### dsh agent loop 关键文件

- turn/step 循环：[agent.ts](file:///f:/deepseek-harness/packages/core/agent-loop/src/agent.ts#L246-L330)、[agent.ts](file:///f:/deepseek-harness/packages/core/agent-loop/src/agent.ts#L332-L400)
- 工具调度：[tool-calls.ts](file:///f:/deepseek-harness/packages/core/agent-loop/src/tool-calls.ts#L59-L101)
- 并行上限：[constants.ts](file:///f:/deepseek-harness/packages/core/agent-loop/src/constants.ts#L5-L6)

---

## 附录 C：外部参考（通用实践）

| 来源 | 结论 | 采用方式 |
|---|---|---|
| OpenClaw Session management | 单用户 DM 默认共享一个 session；多人使用才需要 `dmScope` 隔离；session 复用直到 reset；默认无自动 reset，由 compaction 管理上下文；私聊跨会话召回默认关闭 | 单用户单会话 `local:owner`；默认隔离群聊记忆 |
| OpenClaw Session controller | 同一 session 请求按提交顺序执行；队列策略 `steer` / `followup` / `collect` / `interrupt`；停止/重置有明确边界 | 默认 steer；同一会话串行；取消保留队列 |
| Mastra multi-user channels | 每个 DM/thread 独立 thread；`threadId` 管会话、`resourceId` 管用户；并发消息默认 queue；支持 queue/debounce/batch/skip | 会话/用户作用域分离；默认串行队列 |
| Microsoft Agent Framework Chat History Memory | `storageScope` 管写入，`searchScope` 管检索；可按 session 存、按 user 搜；scope 必须来自可信 ID | 本地默认 local 存储；可配置更宽检索范围 |
| Qwen Code Channels | `sessionScope: user` 默认一用户一会话；session rotation；channel memory 按 chat/thread；dispatch 支持 steer/collect/followup | 单用户会话；可选会话轮换；dispatch 配置 |
| OpenAI Agents SDK Sessions | Session 是持久化记忆层，运行前自动取历史、运行后自动写入 | 服务端持有历史，前端不传全量 history |
| LangGraph Memory | Checkpointer 管 thread 内短期状态；Store 管跨 thread 长期记忆 | 临时上下文/长期记忆分层 |
| Anthropic Context Editing | 上下文接近上限时清理旧工具结果/旧思考，保留最近内容 | 工具观察折叠、上下文裁剪与摘要 |

外部来源：

- [OpenClaw Session management](https://docs.openclaw.ai/concepts/session)
- [OpenClaw Session controller](https://docs.openclaw.ai/concepts/session-controller)
- [OpenClaw Steering queue](https://docs.openclaw.ai/concepts/queue-steering)
- [Mastra: The Rise of Multi-User, Multi-Channel Agents](https://mastra.ai/blog/building-multi-user-multi-channel-agents)
- [Microsoft Agent Framework: Chat History Memory Provider](https://learn.microsoft.com/en-us/agent-framework/concepts/agents/conversations/chat-history-memory-provider)
- [Qwen Code Channels](https://qwenlm.github.io/qwen-code-docs/en/users/features/channels/overview/)
- [OpenAI Agents SDK Sessions](https://openai.github.io/openai-agents-python/sessions/)
- [LangGraph Stores](https://docs.langchain.com/oss/python/langgraph/stores)
- [Anthropic Context Editing](https://platform.claude.com/docs/en/build-with-claude/context-editing)
- [Anthropic Effective Context Engineering](https://www.anthropic.com/engineering/effective-context-engineering-for-ai-agents)

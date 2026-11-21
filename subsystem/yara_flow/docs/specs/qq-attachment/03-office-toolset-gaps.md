# 03 办公工具集补齐：read_image / web_search / web_fetch / present 归一

- 状态：**超出本轮范围，已搁置**（2026-11-08）。本轮只查“DSH 如何获取 QQ 文件”与“群文件→派单→办公循环是否带文件信息”，工具名册与本文不在范围内；保留备查，未删除。
- 状态：设计稿，未实现
- 日期：2026-11-08
- 前置阅读：[QQ文件接入与工具面清点-2026-11-07.md](../../QQ文件接入与工具面清点-2026-11-07.md)
- 约束：`internal/psyche` 上还有 `feat/autonomy-acceptance` 的并行改动。本文所有落在 `lifeloop.go` 的改动都设计成**小块 hunk**，其余实现放新文件，见 §5。

---

## 0. 结论

办公链路目前 22 个工具，缺三件事：

1. **看不了图**：`download_file` 能把图下下来，但没有 `read_image`，模型只能靠 `run_command` 猜（而且 `FileKind` 只认 jpg/png）。
2. **不能自己查资料**：聊天链路早就有 `web_search` / `fetch_url`（[private_chat_tools.go](file:///f:/Euton/YaraFlow/internal/processor/private_chat_tools.go#L50-L60)），办公链路没有；`stepLine` 里甚至已经留了 `web_search` 分支（[lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L3229)）却永远不会命中。
3. **两个交付入口**：`present` 与 `submit_result.deliverables` 最终并进同一个 `DeliverableSet`（[lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L1136-L1142)），模型要在两处做同一件事。

处理方式：

- 新增 `read_image`（走注入的 `llm.VisionProvider`）；
- `web_search` / `web_fetch` 直接用**已有的导出方法**注入，不剥依赖；
- 交付归一到 `submit_result.deliverables`，`present` 降级为兼容别名，从工具表与 prompt 移除。

---

## 1. 当前名册（22 个，已核实）

`officeToolDefinitions()` 在 [lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L1977-L2340)；执行分发在同一文件 `switch`（[:2439-L2655](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L2439-L2655)）。

| # | 工具 | 定义行 | 执行行 | 本次动作 |
|---|---|---|---|---|
| 1 | `download_file` | 1982 | 2439 | 不变 |
| 2 | `list_files` | 1996 | 2448 | 不变 |
| 3 | `list_archive` | 2009 | 2478 | 不变 |
| 4 | `extract_archive` | 2023 | 2487 | 不变 |
| 5 | `read_file` | 2037 | 2496 | 不变 |
| 6 | `outline_file` | 2054 | 2510 | 不变 |
| 7 | `find_symbol` | 2067 | 2512 | 不变 |
| 8 | `find_references` | 2082 | 2514 | 不变 |
| 9 | `todo_write` | 2098 | 805（循环内特判） | 不变 |
| 10 | `submit_result` | 2123 | 775（循环内特判） | **保留为唯一交付入口** |
| 11 | `recall_step` | 2147 | 3229 附近（`stepLine`） | 不变 |
| 12 | `git_checkpoint` | 2164 | 2516 | 不变 |
| 13 | `run_project_check` | 2179 | 2518 | 不变 |
| 14 | `run_command` | 2193 | 2544 | 不变 |
| 15 | `search_text` | 2208 | 2572 | 不变 |
| 16 | `write_file` | 2224 | 2625 | 不变 |
| 17 | `edit_file` | 2240 | 2635 | 不变 |
| 18 | `delete_file` | 2257 | 2578 | 不变 |
| 19 | `recent_messages` | 2272 | 2588 | 不变 |
| 20 | `browse` | 2287 | 2609 | 不变 |
| 21 | `archive_files` | 2303 | 2645 | 不变 |
| 22 | `present` | 2318 | 830 | **从定义中移除，执行路径保留** |

> MCP 投放到 office 环境的工具是动态追加的，不在这个 22 里。

---

## 2. `read_image`（新增）

### 2.1 现状

| 事实 | 位置 |
|---|---|
| `download_file` 只负责下载，返回类型字符串 | [lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L2439-L2447) |
| `FileKind` 只识别 `MZ`（exe）、zip、tar、jpg、png 等少量魔数 | [sandbox.go](file:///f:/Euton/YaraFlow/internal/psyche/sandbox.go#L376-L420) |
| `Sandbox` 只有文本读取，没有字节读取 | [sandbox.go](file:///f:/Euton/YaraFlow/internal/psyche/sandbox.go#L586) `ReadText` |
| `WorkRunner` 只有文本 LLM，没有视觉 provider | [lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L114-L135) |
| 视觉接口已存在 | [vision.go](file:///f:/Euton/YaraFlow/internal/llm/vision.go#L42-L51) `DescribeImage(data, prompt)` |

所以任务是"下完图之后能看"。

### 2.2 改成什么

**工具 schema**（新增，紧跟 `read_file` 之后即可，但实现建议放新文件）：

```json
{
  "name": "read_image",
  "description": "看办公目录里的一张图片：返回画面内容描述。支持 jpg/png/webp/gif，单张最大 8MB。需要确认图表、截图、设计稿里写了什么时用；不要用它读文本文件。",
  "parameters": {
    "path":   {"type": "string", "description": "图片在办公目录里的相对路径，例如 downloads/chart.png"},
    "prompt": {"type": "string", "description": "可选：你想重点看什么，例如“读出表格第三列的数字”"}
  },
  "required": ["path"]
}
```

**执行**：

1. `box.Resolve(path)`（已有的越界校验）；
2. `box.ReadBytes(rel, 8<<20)`（新增；超限直接报"图片超过 8MB"）；
3. 类型判定：先看 `FileKind`，jpg/png 直接过；webp/gif/bmp 用扩展名 + 魔数兜底；
4. 非图片 → `这不是图片（<kind>），文本请用 read_file`；
5. `r.vision.DescribeImage(data, promptOrDefault)`；
6. `r.vision == nil` → `没配视觉模型，读不了图片`；
7. 返回描述，并在末尾附 `（本地文件：<rel>）`，方便后续引用。

**依赖注入**：

```go
// lifeloop.go，紧挨 browser/mcp 字段
vision llm.VisionProvider

func (r *WorkRunner) SetVision(v llm.VisionProvider) { r.vision = v }
```

`cmd/agent/main.go` 在 `psycheWatcher.SetWorkRunner(...)`（[:398](file:///f:/Euton/YaraFlow/cmd/agent/main.go#L398)）之后：

```go
workRunner.SetVision(chatBot.VisionProvider())
```

需要给 `ChatBot` 加一个只读 getter（当前 `visionProvider` 是私有字段；`WebSearch`/`WebPageText` 已有同类导出方法，[chat_bot.go](file:///f:/Euton/YaraFlow/internal/processor/chat_bot.go#L1546-L1575)）。

**工具列表条件化**：`read_image` 只在 `r.vision != nil` 时出现，避免模型白调：

```go
func (r *WorkRunner) toolDefinitions() []llm.ToolDefinition {
    defs := officeToolDefinitions()
    if r.vision != nil {
        defs = append(defs, officeImageToolDefinitions()...)
    }
    return defs
}
```

### 2.3 牵动

| 调用方 | 影响 |
|---|---|
| `toolDefinitions()`（[lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L1972-L1974)） | 由静态变为"基础 + 条件追加" |
| 执行 switch | 新增 `case "read_image":`，一行 |
| `guardToolCall`（[:2889](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L2889)） | **不需要改**：只读，现有的写/命令边界不涉及 |
| prompt 的 acquire 段（[:500-L515](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L500-L515)） | 加一句"图先 `read_image`，不要用 `run_command` 猜" |

### 2.4 判据

1. `SetVision(nil)` → `toolDefinitions()` 不含 `read_image`；
2. `SetVision(fake)` → 含；调用 `read_image` 返回 fake 的固定描述；
3. 9MB 文件 → "图片超过 8MB"，不调用 fake；
4. 文本文件 → "这不是图片"；
5. `../` 或沙箱外路径 → 拒绝（复用 `Resolve` 错误）；
6. 多帧 GIF：只描述首帧，返回中注明 `（动图，仅看首帧）`。

### 2.5 回滚

不注入 `SetVision` 即完全消失；执行 case 留在 switch 里不会命中，无副作用。

---

## 3. `web_search` / `web_fetch`（下沉）

### 3.1 复用性结论

**可以直接复用，不需要剥依赖。**

| 能力 | 现成实现 | 依赖 |
|---|---|---|
| 搜索 | `BuiltinToolRegistry.WebSearch(ctx, query)`（[builtin_search.go](file:///f:/Euton/YaraFlow/internal/processor/tool/builtin_search.go#L405-L411)） | 内部只依赖 `webSearchSystem`；未启用时返回 `联网搜索未启用` |
| 读网页 | `BuiltinToolRegistry.WebPageText(rawURL)`（[:392-L403](file:///f:/Euton/YaraFlow/internal/processor/tool/builtin_search.go#L392-L403)） | 同上，只抓正文 |
| 已注入心灵 | `psycheWatcher.SetWebReader(chatBot.WebPageText)` / `SetWebSearcher(chatBot.WebSearch)`（[main.go](file:///f:/Euton/YaraFlow/cmd/agent/main.go#L407-L409)） | 已验证可用 |

也就是说，聊天侧已经为"心灵自动阅读/自动搜索"把依赖抽好了；**办公的 `WorkRunner` 只是没接**。用与 `SetBrowserAgent` / `SetMCP` 完全相同的函数字段注入即可（[lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L120-L140)），不需要让 `psyche` import `processor/tool`（会拖进下载器、无头浏览器等一整套依赖）。

### 3.2 改成什么

```go
// lifeloop.go 新字段
webSearch func(ctx context.Context, query string) (string, error)
webFetch  func(rawURL string) (string, error)

func (r *WorkRunner) SetWebSearch(fn func(context.Context, string) (string, error))
func (r *WorkRunner) SetWebFetch(fn func(string) (string, error))
```

接线（`main.go`，紧接 409 行之后）：

```go
workRunner.SetWebSearch(chatBot.WebSearch)
workRunner.SetWebFetch(chatBot.WebPageText)
```

工具 schema 放新文件 `internal/psyche/tools_web.go`：

```json
{"name":"web_search","parameters":{"query":{"type":"string"},"count":{"type":"integer","description":"要几条结果，默认 5，最多 10"}},"required":["query"]}
{"name":"web_fetch","parameters":{"url":{"type":"string"},"max_chars":{"type":"integer","description":"最多返回多少字，默认 8000"}},"required":["url"]}
```

执行：

- `web_search` → 直接返回注入函数的字符串；`fn == nil` 时工具**不出现在表里**；
- `web_fetch` → 返回正文，超过 `max_chars` 截断并注明；
- 两者都不下载、不落盘、不执行脚本；
- `web_fetch` 不允许 `file://`、内网地址（复用聊天侧已有的 URL 校验逻辑；若没有导出，则在 `tools_web.go` 里做最小校验：只允许 `http/https`）。

### 3.3 顺带修掉的历史遗留

`stepLine` 的 `case "web_search"`（[:3229](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L3229)）目前是死分支；工具接上后自然生效，**这一行不要改**，避免无谓冲突。

### 3.4 判据

1. 不注入 → `toolDefinitions()` 不含 `web_search` / `web_fetch`；
2. 注入 fake → 搜索返回 fake 串；`web_fetch` 超长文本被截断并带标记；
3. 未配置联网搜索（真实 `WebSearch` 返回错误）→ 工具返回 `联网搜索未启用`，不 panic；
4. `web_fetch("file:///etc/passwd")` → 拒绝；
5. prompt 中 acquire 段出现"先搜再下"的指引（快照测试）。

### 3.5 回滚

不注入两个函数即可；新文件可整文件删除。

---

## 4. `present` 与 `submit_result.deliverables` 归一

### 4.1 现状

| 事实 | 位置 |
|---|---|
| `present` 定义：最多 8 个文件，可带说明 | [lifeloop.go](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L2315-L2339) |
| `present` 执行：写进 `presented` | [:830-L853](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L830-L853) |
| `presented` 初始化 | [:576](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L576) |
| 合并：`submit_result.deliverables` 追加进同一个 `DeliverableSet` | [:1136-L1142](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L1136-L1142) |
| `submit_result` 定义：`deliverables []string` | [:2123-L2143](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L2123-L2143) |
| `submit_result` 必填 `title/summary/verdict` | 同上 |
| `presentDeliverables` 解析 `{files:[{path,description}]}` | [:1798](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L1798) |
| 两者都进 `DeliverableSet` | [deliverable.go](file:///f:/Euton/YaraFlow/internal/harness/deliverable.go)（`Add` 去重） |

**判定：留 `submit_result.deliverables`，`present` 降级为兼容别名。**

理由（按证据）：

1. `submit_result` 是**必调**的终态（`Required` 三个字段，且 `terminated=true`，[:775-L788](file:///f:/Euton/YaraFlow/internal/psyche/lifeloop.go#L775-L788)）；`present` 可调 0 次或多次，属于可选增量；
2. 两者末端是同一个集合（:1136-1142），留两个入口只增加模型选错的概率与 prompt 体积；
3. `present` 的能力（每文件说明）可以用 `deliverables` 的对象形式补齐，不必保留两个工具。

反面方案（删 `deliverables`、留 `present`）被否：`submit_result` 是任务终止协议，删字段比删一个可选工具破坏性更大。

### 4.2 改成什么

1. **定义**：从 `officeToolDefinitions()` 删除 `present` 块（2315-2339）。
2. **执行**：`present` 的 `if` 分支（830-853）**原样保留**，作为旧 prompt / 旧缓存的兼容入口；只是模型看不到它。
3. **schema 兼容**：`submit_result.deliverables` 从 `[]string` 放宽为"字符串或 `{path,description}` 对象"；`parseSubmitResultArgs` 统一解析成 `Deliverable`。这样从 `present` 迁移过来的模型不会因为格式不同失败。
4. **prompt**：删掉 `:511-L513` 里"先 present 再 submit"的整段，改成一句"最终文件全部填进 `submit_result.deliverables`，打包了就只填包"。
5. **`stepLine`**：保留 `present` 的展示分支（不删），历史步骤仍能正确显示。

### 4.3 兼容矩阵

| 模型行为 | 结果 |
|---|---|
| 只调 `submit_result`（新） | 正常交付 |
| 先 `present` 再 `submit_result` | 并集，`DeliverableSet` 去重（与今天一致） |
| 只调 `present` 不调 `submit_result` | 与今天一致（走兜底结果卡），不因本次改动变差 |
| `deliverables` 传字符串数组（旧） | 正常 |
| `deliverables` 传 `{path,description}`（新） | 正常 |

### 4.4 判据

1. `toolDefinitions()` 中不再出现 `present`；
2. 直接构造一个 `present` 工具调用 → 仍能登记成功（兼容路径未死）；
3. `submit_result.deliverables=["a.pdf"]` → 交付 `a.pdf`；
4. `deliverables=[{"path":"a.pdf","description":"最终版"}]` → 交付 `a.pdf`，说明被保留；
5. 同一文件同时出现在 `present` 与 `submit_result` → 只交付一次（`DeliverableSet` 去重）；
6. prompt 快照不含 `present` 字样。

### 4.5 回滚

把 `present` 的定义块加回 `officeToolDefinitions()`，prompt 段落恢复即可；执行路径从未删除。

---

## 5. 与 `feat/autonomy-acceptance` 的冲突控制

该分支正在改 `internal/psyche`，且当前工作区 `lifeloop.go` 之外已有未提交改动（`internal/chat`、`cmd/agent` 等）。为降低冲突：

| 文件 | 改动量 | 冲突风险 |
|---|---|---|
| `internal/psyche/tools_image.go` | **新文件**，`read_image` 的 schema + 执行 | 无 |
| `internal/psyche/tools_web.go` | **新文件**，两个 web 工具的 schema + 执行 | 无 |
| `internal/psyche/lifeloop.go` | 5 个小 hunk：① 字段 `vision/webSearch/webFetch`；② 三个 `Set*`；③ `toolDefinitions()` 条件追加；④ 执行 switch 加 3 个 `case`；⑤ 删 `present` 定义块 + prompt 两句 | **中高**（同一文件） |
| `internal/psyche/sandbox.go` | 新增 `ReadBytes`（追加在 `ReadText` 后） | 低 |
| `cmd/agent/main.go` | 3 行接线（408 行后） | 中（该文件已有未提交改动） |
| `internal/processor/chat_bot.go` | 加 `VisionProvider()` getter | 中 |
| `internal/harness/deliverable.go` | 若需支持对象式 deliverables，解析放在 `psyche` 侧，**不动 harness** | 无 |

**实施顺序建议**（等对方把 `lifeloop.go` 的主循环改动落定后再合）：

1. 先写两个新文件（不冲突）；
2. 再接 `lifeloop.go` 的字段与 `Set*`（小 hunk）；
3. 最后改 `toolDefinitions()`、switch、`present` 定义（容易与他人改动重叠，单独一个 commit，便于 rebase）。

---

## 6. 总体回滚

| 能力 | 回滚方式 |
|---|---|
| `read_image` | `SetVision` 不注入 |
| `web_search` / `web_fetch` | 两个 `Set*` 不注入 |
| `present` 归一 | 定义块加回、prompt 恢复 |

无数据库变更；无配置迁移。

---

## 7. 边界约束（补充约束一）：办公链路也不给"任意路径 / 任意地址"

DSH 的 `read` 无审批、cwd 不是安全边界、绝对路径可看整盘（报告 §10.2③）。办公链路虽然只服务受信任务，但工具一旦支持任意路径/任意 URL，就等于把宿主文件系统和内网暴露给模型。本设计追加以下硬约束。

### 7.1 路径怎么递给模型

| 场景 | 模型看到什么 | 模型能指定什么 |
|---|---|---|
| `read_image` | 办公目录内的**相对路径**（如 `downloads/chart.png`） | 只能是 `box.Resolve` 之后的相对路径；绝对路径 / `..` / 符号链接逃逸一律拒绝 |
| `read_file` / `write_file` / `edit_file` | 同上 | 同上（现有行为，本次不改） |
| `submit_result.deliverables` / `present` | 交付文件名 | 必须落在办公目录内；越界文件不登记 |

`read_image` 新增的 `box.ReadBytes(rel, 8<<20)` 必须复用现有 `box.Resolve`，**不允许**为了"方便"接受宿主绝对路径。

### 7.2 `read_image` 读之前

| 维度 | 规则 |
|---|---|
| 可见范围 | 仅当前办公任务的 `Sandbox` 根目录 |
| 大小 | 8 MB 硬上限，超限直接拒绝 |
| 类型 | jpg / png / webp / gif / bmp；文本文件明确拒绝并提示用 `read_file` |
| 注入 | 只在 `r.vision != nil` 时注册，不白调 |
| 审计 | 记录 `task_id / rel_path / bytes / kind / 结果`；不记图片内容 |
| 限流 | 单任务 ≤ 50 次（防止模型对同一图反复请求烧 VLM 配额） |

### 7.3 `web_fetch` 读之前

原 §3.2 只写了"只允许 http/https"，不足以覆盖 SSRF，补齐为：

| 维度 | 规则 |
|---|---|
| 协议 | 仅 `http` / `https`；`file://`、`ftp://`、`data:` 一律拒绝 |
| 地址 | 解析 DNS 后拒绝 `localhost`、`127.0.0.0/8`、`10/8`、`172.16/12`、`192.168/16`、`169.254/16`、`::1`、`fc00::/7`；**重定向后的地址也要再校验** |
| 大小 | 5 MB 响应上限、10 万字符正文上限 |
| 超时 | 30s 连接/读取总超时，最多 5 次重定向 |
| 类型 | 只返回文本族（html/text/json/xml）；二进制直接拒绝，不落盘 |
| 审计 | 记录 `task_id / host / status / bytes / 是否截断`；不记完整 URL 的 query |
| 限流 | 单任务 ≤ 30 次 |

`web_search` 只返回搜索结果文本，不接受 URL，不下载；`count` 上限 10。

### 7.4 回答："能不能借路径/链接读到宿主或内网的东西？"

**不能。** 办公工具的所有路径参数都先过 `box.Resolve`，根目录之外一律拒绝；所有网络请求都只接受 `http/https` 并在 DNS 解析后拦截内网地址；没有任何工具接受"宿主绝对路径"或"任意协议 URL"。与 DSH 的差别同 01/02：我们按"共享宿主 + 不可信输入"设计，不按"操作者就是本机主人"设计。

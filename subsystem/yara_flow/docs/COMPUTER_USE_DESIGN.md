# Computer Use 扩展设计（延后注入工具池）

> 状态：已实现。架构从「内嵌子智能体回环」重构为「延后注入工具池」，参考 mcp\_Computer\_Use（TRAE 的电脑操作 MCP）形态：扩展不再内嵌 LLM 决策，只暴露一组原子工具，由主智能体驱动。
> 定位：让 YaraFlow 主智能体获得"操作运行 bot 的这台电脑"的能力（截屏、键盘鼠标、shell、打开应用、发送文件），全部以细粒度工具提供，主智能体通过原生 Function Calling 逐个调用。

***

## 1. 目标与非目标

**目标**

- 主智能体在群里/私聊用自然语言下达电脑操作指令（"打开记事本打个字发给我""截屏某程序发来"）；

- 电脑操作能力以**工具池**形式供给：扩展只执行"单次动作并返回结果"，不自己思考；逐步决策由主智能体完成；

- 工具池以**延后注入（deferred）工具组**注册，不常驻占 token；主智能体需要时用 `tool_search` 发现，一次性注册整组；

- 观察有两种方式：**无障碍 UI 树纯文本**（get\_app\_state，语义优先）与**截图**（capture\_window/capture\_screen，坐标兜底），模型按目标应用特性自动选路。

**非目标**

- 扩展内部不设决策模型 / 决策回环（已删除 `Run()`、`prompt.go`）；

- 不做逐次操作确认/按应用授权审批；

- 多任务并发（键鼠是独占资源；以单次调用串行推进）。

***

## 2. 总架构

```
群里消息 ──► 主程序 (YaraFlow)
              └─ Planner FC 决策链
                   └─ tool_search("computeruse")  ──► findDeferredToolsByQuery
                                                    │    命中组 → merge 整组工具 + 注入 Group*Guide 总纲
                                                    ▼
              本轮 FC 拥有 17 个电脑操作工具 ──► 逐个原生 Function Calling 调用
                                                    │  POST /api/tools/run (tool_name + args)
                                                    ▼
扩展进程 com.yaraflow.computer-use (Go, 独立 HTTP 服务)
        └─ 只执行单次动作，返回文本结果（UIA 树 / 窗口截图 / 操作结果 / 文件路径）
```

- 扩展进程挂在 `internal/extension` 体系下，注册、JWT、面板、token 上报全部复用。

- **扩展不含 LLM**：无决策模型、无自循环，执行器只做"一条工具定义 + 一次动作 → 结果"。

- **Group / Guide 为主程序通用机制**：主程序不特化任何扩展。`ToolDef` 携带 `group`（组名）、`guide`（使用教程），deferred 组被发现时由主程序按字段通用处理。

***

## 3. 延后注入：显示名 computeruse

- 扩展在注册时把 17 个工具全部声明为 `visibility: "deferred"`、`group: "computeruse"`（`client.ToolDef`）。

- 注册链：[chat\_bot.go setupDecisionTools](../internal/processor/chat_bot.go#L1056-L1069) 把扩展 `ToolDefData` 按可见性分流：**deferred 工具只进** **`allToolDefs`，不进可见的** **`decisionTools`**。曾因扩展无条件进 `decisionTools`，被当 visible 全量注入（实测 `tool_count=26`、模型直接调 `list_windows` 绕过 tool\_search）——已修，电脑工具不再常驻每轮 FC。

- [plan\_fc buildFCToolDefinitions](../internal/processor/decision/plan_fc.go#L373-L383) 对 FC 可见列表再过滤一次 `deferred`，双保险防脱落到可见集。

- 主智能体系统提示词里，[deferredReminder](../internal/processor/decision/plan_fc.go#L331-L377) 按组归类展示：`- 工具组 computeruse：...（前方工具清单）...；搜索关键词 "computeruse" 即一次启用整组`。

- 主智能体调用 `tool_search(query="computeruse")` → [findDeferredToolsByQuery](../internal/processor/decision/decision.go#L104-L153)：

  - query 命中工具组名（Group）时返回**整组**全部工具（扩展 17 个 + 主程序侧 `inspect_image`）；

  - 否则退化为按单个工具 name/描述匹配（对无组工具保持原行为）。

- 注入点 [plan\_fc 动态注入](../internal/processor/decision/plan_fc.go#L266-L282)：把发现的 deferred 工具 `mergeToolDefs` 进本轮 FC 工具列表，同时把该组 `Guide`（使用总纲）拼进当轮 user 消息——**总纲跟随发现注入**，用完自然淡出上下文，不常驻占 token。

***

## 4. 工具池清单（扩展 17 + 组内 inspect\_image，Group=computeruse）

坐标约定：`index` 优先走 UIA 语义；或 `x,y` 为**绝对物理像素**（与 `get_app_state` 的 `Element.Rect` 一致）。`get_app_state` 的 Guide 承载整组使用总纲：

1. **先 get\_app\_state** 读目标窗口 UI 树，沿 `[索引]` 定位元素，优先 `perform_action(index)` / `set_value(index)` 语义操作，不盲目编坐标；
2. 若 `get_app_state` 返回"UIA 树不可用"（碎片率判废，见 §5），或是纯自绘壳（游戏等），改 `capture_window` / `capture_screen` 截图，再用 **`inspect_image`** 让 VLM 看图/定位目标，最后 `click x,y` 命中；
3. 打开应用用 `open_app`；输入文本优先 `set_value`，其次 `click + type_text`；
4. 需要把截图/文件交给用户，最后一步 `send_file`（传截图工具返回的本地路径）；
5. 每执行一步等结果再走下一步，串行推进，不并行堆多个动作。

| 工具                                       | 说明                                                    |
| ---------------------------------------- | ----------------------------------------------------- |
| `get_app_state`                          | 读目标窗口无障碍 UI 树（纯文本；缺省前台窗口）                             |
| `list_windows`                           | 列出所有顶级窗口（标题 + pid + 是否前台）                             |
| `capture_screen`                         | 整块主屏截图，返回本地路径                                         |
| `capture_window`                         | 指定程序窗口截图（可截被遮挡/屏幕外），返回本地路径                            |
| `click` / `left_double` / `right_single` | 单击 / 双击 / 右键（index 语义或 x,y 像素）                        |
| `drag`                                   | 起点 → 终点拖拽（x1,y1,x2,y2 物理像素）                           |
| `type_text`                              | 向焦点输入文本（可选 index/坐标定位）                                |
| `press_key`                              | 按键/组合键（modifiers: ctrl,alt,shift）                     |
| `scroll`                                 | 滚轮，direction up/down，amount 格数                        |
| `wait`                                   | 等待 N 秒（1-30），等窗口/程序响应                                 |
| `open_app`                               | 打开应用/系统组件（非 exe 走协议/命令），已运行则切前台                       |
| `perform_action`                         | UIA 语义动作：invoke（触发）/ focus（聚焦）                        |
| `set_value`                              | 给输入类元素直接写入值（比 type\_text 可靠）                          |
| `shell_exec`                             | 执行一条命令返回输出，危险命令拦截                                     |
| `send_file`                              | 把本地文件（含截图/图片/文档）发送到当前会话                               |
| `inspect_image`                          | **主程序侧工具（同组注入）**：用识图模型 VLM 读取本地截图文件，返回视觉分析/目标定位，供坐标点击 |

> 发送统一为 `send_file`：图片/文档/截图都是本地文件，不再区分 send\_image 路径。
> `inspect_image` 在无识图模型时返回明确错误（勿反复截图/发图刷屏，如实告知能力受限）。

***

## 5. 无障碍 UI 树质量保障

- 底层用 [uia.ps1](../extensions/com.yaraflow.computer-use/scripts/uia.ps1)：`Get-Tree` 与 `Find-Element` 用**同一 DFS + 全局单调索引**，保证每个元素索引唯一、且与语义动作可对应（修复了索引重复导致的操作错位）。

- 语义动作用 **TryGetCurrentPattern**（invoke/setValue/focus），不支持时返回元素中心物理像素坐标供坐标兜底。

- 文本取 Name→Value→Text，Force 幂等 + UTF-8 输出，中文不坏码。

- 输出过滤（[loop.go formatUITree](../extensions/com.yaraflow.computer-use/internal/agent/loop.go#L356-L391)）：

  - 丢弃宽高为 0、伪坐标副本（|坐标|>20000，规避 Chromium 代理窗口假 rect）、无可读文本的元素；

  - **碎片率判废**：有效语义元素 <3 直接判该窗口 UIA 树不可用、明确引导走截图（杜绝单字符 '\['、']' 碎片海污染上下文）；

  - **可视区裁剪**：取根窗口矩形当视口，剔除中心越出视口的元素——WebView 应用的虚拟列表会把滚出屏幕的项带出来（坐标为负、enabled=true 却点不到，实测新 QQ 大量 y=-2xxx 假元素），不裁掉会被置前误导模型点屏幕外。

- **边界（实测校正）**：UIA 对原生桌面/浏览器/终端应用足够；纯自绘壳（游戏、BetterGI）不暴露子元素 → 截图 + 坐标兜底。**新 QQ 用 WebView 渲染，会话/搜索/消息/群成员等多数界面 UIA 可用且质量高**；此前一次 get\_app\_state 返回 '\['、']' 碎片，是抓错了 QQ 的某个窗口/状态，并非主窗口不可用——遇到碎片应重试对目标 pid 取树，不要仅凭一次就断定某应用"树不可用"。

***

## 6. 安全与权限模型

- **白名单为唯一权威**：扩展 `config.yaml` 的 `allowed_groups`（`平台:群号`）、`allowed_users`（`平台:用户`）。

- **可见性过滤**：`extensionEntryAllowed` 按白名单过滤，无权群的 Planner 根本看不到电脑操作工具组。

- **全局开关**：`enabled: false` 时不接受新调用。

- **不做逐次确认**：白名单内用户即视为已授权。

- **危险命令拦截**：`shell_exec` / 文件删除等走内置危险清单（`format`、`del /s`、`rmdir /s`、注册表写等不可逆操作）拒绝执行。

- **屏幕浮层**：任务运行期间显示无边框提示条"正在自动操作电脑"+ 停止按钮，用户可感知每次真实操控。

***

## 7. 并发与中断

- 工具池为**单次原子调用**：`server` 用 `inFlight` 记录正在执行的那一次调用（长 `shell_exec` / `wait`），不再有全局单任务锁。

- **停止按钮 / 群消息停止**：`POST /api/abort` 设置取消，打断当前正在执行的调用。

- **兜底硬约束**：单次调用走扩展超时（对齐工具执行超时兜底，默认 300s）。

- 工具调用预算由主程序控制：`fcMaxToolCalls=30`（单次 Planner FC 会话最多工具调用次数，电脑操作常见 8\~15 次）、`fcMaxRounds=16`。

***

## 8. 面板与状态（WebUI）

- 面板轮询 `/api/state` 拿实时快照，`active` 表示是否有调用在跑；

- 快照的 `steps` 记录"最近调用"（动作名 + 描述 + 时间戳，上限保留近若干条），替代旧回环的步骤日志；

- 截图缩略图从 `data/screenshots` 静态服务；

- `history` / `history/{id}` 回看历史调用记录。

***

## 9. 扩展进程实现要点（Go）

```
extensions/com.yaraflow.computer-use/
├── manifest.json        # 复用扩展体系：id/entry/button/panel/tools
├── config.yaml          # enabled/白名单/超时/危险清单
├── main.go              # toolPool(): 17 个 deferred 工具 (Group=computeruse)，并上报
└── internal/
    ├── client/          # 注册上报（ToolDef 含 group/guide/visibility）
    ├── server/          # HTTP：/api/tools/run、/api/abort、/api/state、/api/history、/panel、/screenshots/
    ├── agent/           # engine.ExecuteTool(tc, toolName, args) 单次执行 + UIA 树格式化 + 快照
    ├── winapi/          # 键鼠（SendInput + PostMessage 双轨，处理 UIPI 提权窗口）、截屏（PrintWindow/BitBlt）
    ├── winui/           # 无障碍 UI 树封装
    └── execx/           # 应用启动（含系统组件协议/命令别名）
```

- **注册**：启动向主程序 `/api/extensions/register`，携带 toolPool()（17 工具，`visibility=deferred, group=computeruse`）与白名单；不再注册 `/电脑` 命令。

- **执行入口**：`POST /api/tools/run` ${tool\_name, args, group\_id, session\_id, user\_id, platform} → `engine.ExecuteTool` 同步执行单次动作并返回文本结果；`authorCheck` 按白名单鉴权。

- **任何扩展工具都能享受同一注入链**：主程序按 `ToolDef` 的 `group`/`guide`/`visibility` 字段通用处理，不特化 computeruse。

***

## 10. 主程序改动清单（通用，不特化扩展）

| # | 位置                                             | 改动                                                                                                                                  |
| - | ---------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| 1 | `internal/config/prompt_types.go`              | `ToolDefData` 新增 `Group`、`Guide` 字段（通用）                                                                                             |
| 2 | `internal/extension/types.go`                  | 扩展协议 `ToolDef` 新增 `group`、`guide`（json omitempty）                                                                                   |
| 3 | `internal/processor/extension_tools.go`        | `extensionToolToDefData` 透传 Group/Guide                                                                                             |
| 4 | `internal/processor/decision/decision.go`      | `findDeferredToolsByQuery` 按组命中（整组）+ 新增 `collectToolGuides`                                                                         |
| 5 | `internal/processor/decision/plan_fc.go`       | deferredReminder 按组归类展示；注入点 merge 工具时一并注入 Guide；`buildFCToolDefinitions` 过滤 deferred（双保险）；`fcMaxToolCalls 6→30`、`fcMaxRounds 10→16` |
| 6 | `internal/processor/chat_bot.go`               | 扩展工具注入决策链：**deferred 只进** **`allToolDefs`、不进可见** **`decisionTools`**（修复曾致电脑工具常驻 FC 的 bug）                                           |
| 7 | `internal/processor/tool/execute_extension.go` | 通用 `tool_name + args` 单工具转发（已有链路，computer-use 只是首个按 `tool_name` 非任务转发的模块）                                                           |
| 8 | `internal/processor/tool/builtin.go`           | 新增内置 `inspect_image`（读本地截图→VLM 看图），`visibility=deferred, group=computeruse`，随组发现注入                                                  |


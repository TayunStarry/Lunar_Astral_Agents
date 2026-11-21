# YaraFlow 插件系统架构文档（LTP9 引擎）

> 本文档描述 **LTP9 引擎** 体系：插件以单层包目录 + `metadata.json`（LTP9 标签）清单存在，主脚本为 `execute.js`，通过 `engine.*` 白名单 API 与主程序交互，权限由「代码哈希加密的 `permissions.key`」门控。
> 旧 LTP3 体系（`plugin.json`、`yara.*` 命名空间、Hook/EventHandler/LLMProvider 六组件、23 个注入器）已废弃，不再适用。

## 一、总体架构

### 1.1 架构层次

YaraFlow 插件系统采用 **Goja JavaScript 沙箱** 作为运行时：每个插件运行在**独立的 goja VM + 独立事件循环**（`goja_nodejs/eventloop`，自带 `setTimeout`/`setInterval`）中，插件使用 **JavaScript** 编写（单文件 `execute.js`，不支持 TypeScript），运行在由 Go 语言宿主管理的隔离沙箱里。

```
┌────────────────────────────────────────────────────────────────────┐
│                        YaraFlow 主程序                               │
│  ┌──────────┐  ┌──────────┐  ┌────────────────────────────────┐   │
│  │  LLM 引擎 │  │ 消息路由/  │  │  PluginManager (manager.go)    │   │
│  │ (模型池)  │  │ 发送通道  │  │   ├─ SetRootOverride(插件目录)   │   │
│  └────┬─────┘  └────┬─────┘  │   ├─ ltp9.Init() / Rescan()      │   │
│       │ 模型池注入    │ SetTransport│ ├─ SetTransport(send 分发)    │   │
│       ▼             ▼         │   └─ CallTool / Call / PluginStates│   │
│  ┌─────────────────────────┐  └──────────────┬─────────────────┘   │
│  │  ltp_host_facade.go 桥接  │                 │                     │
│  │  SetLTPDeveloperMode      │  ┌─────────────▼───────────────┐   │
│  │  InjectLTPModelPool       │  │   LTP9 引擎 (internal/plugin/ltp9)│
│  │  InjectLTPPlatformResolver│  │  engine.go 包扫描/对账/热加载   │   │
│  └────────────┬─────────────┘  │  plugin.go 单插件沙箱/生命周期    │   │
│               │                │  binder.go engine.* 权限门控注入  │   │
│               │                │  permission.go 权限密钥校验       │   │
│               │                └──────────────┬────────────────┘   │
│               │                               │                     │
│  ┌────────────▼───────────────────────────────▼────────────────┐   │
│  │  Goja Sandbox × N（每插件独立 VM + 独立事件循环）                │   │
│  │  ┌────────────────┐  ┌────────────────┐                      │   │
│  │  │ 插件 A           │  │ 插件 B           │  ...                │   │
│  │  │ engine.* + console│  │ engine.* + console│                   │   │
│  │  │ fetch/WebSocket  │  │ fetch/WebSocket  │                   │   │
│  │  └────────────────┘  └────────────────┘                      │   │
│  └──────────────────────────────────────────────────────────────┘   │
└────────────────────────────────────────────────────────────────────┘
```

### 1.2 核心模块

| 模块 | 文件 | 职责 |
| --- | --- | --- |
| **LTP9 引擎管理器** | `internal/plugin/ltp9/engine.go` | 包根目录扫描、插件加载/卸载、周期对账热加载、插件状态查询 |
| **单插件沙箱** | `internal/plugin/ltp9/plugin.go` | 插件实例生命周期：创建独立事件循环、加载/卸载、回调调用、事件派发、异步导出等待 |
| **engine.* 绑定** | `internal/plugin/ltp9/binder.go` | 组装 `engine` 对象，按 `allow-*` 权限决定注入哪些键（未授权键为 `undefined`） |
| **权限校验** | `internal/plugin/ltp9/permission.go` | `permissions.key` 代码哈希解密 → `allow-*` 权限集合 |
| **能力实现** | `api.go` / `api_ext.go` / `api_net.go` / `api_network.go` / `api_encoding.go` / `api_command.go` / `api_async.go` / `api_ws.go` | engine.* 各能力的 Go 侧实现（含宿主可注入的通道占位） |
| **常量与配置** | `variable.go` | `LTP9Tag` / `DefaultMain` / `DataDirName` / `AllowPermissionNames` 等 |
| **宿主桥接** | `internal/plugin/ltp_host_facade.go` | 主程序 → LTP9 的配置入口：开发模式、模型池注入、平台解析器注入 |
| **插件管理器（宿主侧）** | `internal/plugin/manager.go` | 聚合 LTP9 状态、`SetTransport` 发送分发、工具定义汇总、工具调用委托 |

### 1.3 宿主接线总览

- `cmd/agent/main.go` 启动时依次调用：`plugin.SetLTPDeveloperMode(goja.developer_mode)`、`plugin.InjectLTPModelPool()`（`engine.llm` 走主程序模型池）、`plugin.InjectLTPPlatformResolver()`（`engine.platform` 走平台驱动）。
- `manager.go` 的 `SetTransport` 把主程序的发送函数接入 `ltp9.SetSendInvoker`，完成 `engine.send` 的 image/hybrid/text 分发。
- 插件根目录由 `SetRootOverride(pm.pluginsDir)` 显式指定（默认 `plugins/`），引擎启动后每 3 秒周期对账实现热加载。

***

## 二、插件目录结构（包结构）

LTP9 插件是**单层目录**（没有子包、没有 `plugin.json`）：

```
plugins/
├── com.example.my-plugin/
│   ├── metadata.json      # 插件清单（必需；tags 必须含 "LTP9"）
│   ├── execute.js         # 主脚本（必需，固定文件名）
│   ├── permissions.key    # 权限密钥（必需，由 execute.js 哈希加密）
│   ├── config.yaml        # 插件配置（可选，首次运行可自动生成；engine.config 读写它）
│   ├── data/              # 插件数据目录（运行时自动创建，engine.file 等路径基准）
│   ├── README.md          # 说明文档（可选）
│   └── icon.webp          # 图标（可选）
└── com.example.another-plugin/
    └── ...
```

### 2.1 metadata.json

引擎只加载 `tags` 中含 **`LTP9`** 标签（不区分大小写）的包。字段：

```json
{
  "id": "com.yaraflow.weather",
  "title": "天气查询",
  "author": "作者",
  "version": "1.0.0",
  "type": "tool",
  "description": "插件功能描述",
  "tags": ["LTP9"],
  "icon": "icon.webp"
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `id` | 是 | 反向域名格式、小写、连字符分隔，与目录名一致 |
| `title` | 是 | 插件显示名 |
| `author` | 是 | 作者 |
| `version` | 是 | 三段式语义化版本（不含 `v` 前缀） |
| `type` | 是 | `plugin` / `tool` 等 |
| `description` | 是 | 功能描述 |
| `tags` | 是 | **必须包含 `LTP9`**；含 `Mini-LTP` / `Node-LTP` 标签的包不参与引擎加载，仅作为 `engine.agent` 的可选目标 |
| `icon` / `main` / `configFile` | 否 | 展示/提示用（`main` 恒为 `execute.js`、配置恒为 `config.yaml`，可不写） |

### 2.2 固定文件名常量

| 常量 | 值 | 说明 |
| --- | --- | --- |
| `LTP9Tag` | `"LTP9"` | metadata.json 标识 LTP9 包的标签 |
| `DefaultMain` | `execute.js` | 主脚本（打包后的单一 JS） |
| `DataDirName` | `data` | 插件运行时数据目录（写入隔离，哈希校验时跳过） |
| `DefaultConfigFile` | `config.yaml` | 插件配置文件（插件根目录） |
| `KeyFileName` | `permissions.key` | 权限密钥文件（被代码文件哈希加密的 allow-* 清单） |

***

## 三、组件模型

LTP9 插件有 **Command / Tool / Event / API** 四类组件，**全部由 JS 函数驱动注册**（`execute.js` 顶层执行即注册），`metadata.json` 不声明任何组件。**没有 `yara.hook`、`yara.eventHandler`、`yara.llmProvider`**——消息管线拦截不设独立 Hook 点，改由宿主桥接管线事件 + `engine.event.subscribe` 实现（订阅 `chat.receive.before_process`/`after_process` 并返回 `{cancel:true}` 拦截），LLM Provider 注册则不从插件侧进行（用 `engine.llm`，见「已知限制」）。

| 组件类型 | 注册 API | 说明 |
| --- | --- | --- |
| Command | `engine.command.register(name, pattern, handler, options)` | 按指令名/别名或正则匹配用户输入 |
| Tool | `engine.tool.register(name, {description, parameters}, handler)` | 供 LLM 函数调用（Function Calling）/ AtoA 发现调用的工具 |
| Event | `engine.event.subscribe(topic, cb, priority)` | 订阅事件总线（含宿主 `Emit` 的事件） |
| API（导出） | `engine.export(name, fn)` | 暴露跨插件可调用的导出函数（`engine.call` 目标） |

### 3.1 指令（Command）

- 注册：`engine.command.register("qy", "^/qy\\s+(?P<target>\\S+)...", handler, {aliases: [...]})`
  - `pattern` 为空时仅作指令名/别名精确匹配，不参与正则回退；支持 `/pattern/flags` 分隔符写法。
  - `options.aliases`（数组）注册别名，命中别名时按同一处理器派发。
- 触发：引擎侧 `Command(pluginID, text, context)` 或 `CommandAll(text, context)` 按 **指令名/别名精确匹配 → 注册正则逐一匹配首条命中** 的顺序派发。
- 处理器签名：`function(match, context)`。`match` 为捕获组数组（`match[0]` 为完整匹配，`match.groups` 可取命名组），`context` 为可选上下文（含 `groupId` / `userId` 等）。

```javascript
engine.command.register("qy", "^/qy\\s+(?P<target>\\S+)\\s+(?P<duration>\\d+)(?:\\s+(?P<reason>.+))?$",
  function(match, context) {
    var target = match.groups.target;
    var duration = match.groups.duration;
    // ...业务逻辑
    return result; // 返回给调用方
  });
```

### 3.2 工具（Tool）

- 注册：`engine.tool.register(name, {description, parameters}, handler)`，返回 `{success}`。
  - `parameters` 为参数定义数组：`{name, type, description, required}`，`type` 取值 `string | integer | number | float | boolean | array | object`。
  - handler 签名：`function(params, context)` —— `params` 为调用参数对象，`context` 为宿主透传的调用上下文（`platform` / `groupId` / `userId` / `image_urls` / `image_descriptions` / `messageIDMapping` 等）。
- 工具注册后由主程序汇总（`ltp9.PluginToolDefs`），供 LLM 函数调用或 AtoA 智能体按名发现并调用（`CallToolWithContext` → handler 第二参数 `context`）。
- 同名注册覆盖；`engine.tool.getDefinitions()` 可枚举本插件已注册的工具定义。
- **没有 autonomous（自主运行）工具类型**：LTP9 工具统一为「LLM/宿主可调用」，由 Tool 工具本身 + 事件订阅组合实现原先 Hook+自主工具的流程。

### 3.3 事件（Event）

- 订阅：`engine.event.subscribe(topic, cb, priority)` 返回订阅 id（单调递增，供精确退订）；`priority` 可选（0 最高，未设置者排在所有设置者之后按时间顺序）。
- 退订：`engine.event.unsubscribe(topic, id)`。
- 发布：`engine.event.publish(topic, payload)`（异步 fire-and-forget，不阻塞；**跳过发起插件自身的订阅器**，防回调内自锁；转发给宿主 outbound 供外部客户端消费）。
- 订阅器签名：`function(ev)`，`ev = {type: topic, payload: payload}`。支持返回对象控制派发：
  - `{intercept: true}` → 本次事件已消费，短路该插件后续订阅器；
  - `{modifiedData: X}` → 用 X 改写事件负载，供本插件后续订阅器读取；
  - `{cancel: true}` → 撤回本次事件，停止派发。

### 3.4 API 导出（Export）

- 导出：`engine.export(name, fn)` 在本插件沙箱注册导出函数。
- 调用：其他插件经 `engine.call(pluginID).run(fnName, args)`（需 `allow-call`），宿主经 `ltp9.Call(pluginID, fnName, args)` 调用。目标插件不存在/未导出该函数 → `xxx 包拒绝响应`。

***

## 四、生命周期

```
┌──────────┐  reconcile  ┌──────────┐    ┌──────────┐    ┌──────────┐
│  DISCOVER │───────────▶│   LOAD    │───▶│ RUNNING  │───▶│  UNLOAD   │
│ (对账发现) │            │ (加载)     │    │ (运行中)   │    │ (卸载)     │
└──────────┘             └────┬─────┘    └──────────┘    └──────────┘
                              │   ▲          │
                              │   └──────────┘
                              │     RELOAD（目录指纹变化 → 重建实例重载）
                              ▼
                         ┌──────────┐
                         │  ERROR    │（加载失败，目录变化后自动重试）
                         └──────────┘
```

### 4.1 发现阶段（Discover / reconcile）

1. 引擎扫描包根目录（`SetRootOverride` 指定的插件目录）下的所有**子目录**；
2. 读取各目录 `metadata.json`，`tags` 含 `LTP9` 即认定为 LTP9 插件；
3. 按目录名字典序逐个加载。

### 4.2 加载阶段（Load）

1. `newPlugin`：创建独立事件循环（`eventloop.NewEventLoop` + `Start`），自动创建 `data/` 目录，初始化事件/导出/指令/工具注册表；
2. 读取 `config.yaml`（只读解析；失败仅告警，不阻断加载）；
3. **权限校验**：`verifyPermissions()` 用当前 `execute.js` 的哈希解密 `permissions.key`，得到 `allow-*` 集合；
4. 读取 `execute.js`，在插件事件循环内：设置字段名映射（JSON 标签小写契约）、注入 `console`、注入 `engine`（按权限门控）、（有 `allow-network` 时）注入全局 `fetch` / `WebSocket`；
5. **执行脚本顶层代码**（即注册阶段），同步等待完成，**30 秒超时**（`pluginLoadTimeout`）——死循环脚本不再无限阻塞加载方（循环成为僵尸，由卸载的 `StopNoWait` 兜底）；
6. 检测顶层定义的 `onLoad` / `onUnload` / `onConfigUpdate` 函数；
7. 调用 `onLoad()`（异常仅告警，不阻断加载）。

### 4.3 运行阶段（Running）

- 通过 `engine.*` API 与主程序交互；注册的订阅器在事件派发时被回调；注册的指令/工具由宿主触发。

### 4.4 卸载阶段（Unload）

1. 探针确认事件循环仍可调度（被死循环卡死的循环 5 秒内不响应则 `StopNoWait`，定时器 goroutine 泄漏优于卸载方挂死）；
2. 在事件循环内同步执行 `onUnload()`，随后 `Terminate()`（顺带取消全部 `setTimeout`/`setInterval`）；
3. 清空事件订阅、导出、指令、工具、异步任务、`granted` 权限等全部状态。

### 4.5 生命周期函数

| 函数 | 签名 | 时机 |
| --- | --- | --- |
| `onLoad` | `function onLoad()` | 顶层脚本执行完毕后由引擎调用（异常仅告警） |
| `onUnload` | `function onUnload()` | 卸载时在事件循环内同步调用 |
| `onConfigUpdate` | `function onConfigUpdate(scope, config, version)` | `engine.config.setFile` 回写后异步触发（`scope="plugin"`，`version=""`） |

### 4.6 超时约定

| 场景 | 超时 |
| --- | --- |
| `execute.js` 顶层执行 | 30 秒 |
| 等待异步导出函数（Promise）敲定 | 90 秒（`callAwaitTimeout`） |
| 卸载时等待事件循环响应 | 5 秒（`unloadGraceTimeout`） |
| fetch / engine.http 请求 | 150 秒（默认） |
| 插件 WS handler 单次执行 | 10 秒 |
| network 套接字读/连接 | 默认 5 秒（可传参） |

***

## 五、权限系统

### 5.1 permissions.key 机制

`permissions.key` 是被**代码文件哈希**加密的 `allow-*` 权限清单（由插件作者签发）。

- **校验**：加载时对当前 `execute.js` 重新哈希并解密，解出 `allow-*` 集合；解码失败（代码与密钥不对应或密钥被篡改）→ **拒绝全部权限**（不退化到明文），只保留常驻基础 API。

### 5.2 获取权限密钥

> 🔑 **密钥由插件作者生成并随插件包（含 `permissions.key`）分发**；插件使用者直接使用作者提供的插件包，
> 缺密钥/失效时联系作者获取并重新签发（改过 `execute.js` 后尤为必要）。

> ⚠️ **`permissions.key` 与 `execute.js` 绑定**：修改 `execute.js` 后旧密钥失效，插件会被按「零权限」加载。

### 5.3 开发模式

`goja.developer_mode`（`SetLTPDeveloperMode`）为 `true` 时跳过权限密钥校验，默认授予全部 `allow-*` 权限（仅建议本地开发使用）。

### 5.4 权限全集（AllowPermissionNames）

| 权限 | 门控能力 |
| --- | --- |
| `allow-file` | `engine.file.*`、`engine.image.loadValid`（下载另需 `allow-network`） |
| `allow-network` | `engine.http.*`、`engine.network.*`、全局 `fetch` / `WebSocket` 客户端 |
| `allow-agent` | `engine.llm.*`、`engine.tool.register`、`engine.agent(id).run` |
| `allow-send` | `engine.send.*`、`engine.platform.*` |
| `allow-signal` | `engine.signal.*`、`engine.frontEvent` |
| `allow-certificate` | `engine.crypto.*`、`engine.encoder` / `engine.decoder` |
| `allow-call` | `engine.call(id).run`（跨插件导出调用） |
| `allow-memory` | `engine.memory.*`、`engine.emoji.*`（当前为占位，见已知限制） |
| `allow-database` | `engine.database.*`（当前为占位，见已知限制） |
| `allow-socket` | `engine.ws.*` |

### 5.5 权限门控注入方式

`bindEngine` 按 `p.hasPerm(name)` 决定是否设置对应键；**未授予的键在 `engine` 对象上呈 `undefined`**，脚本顶层调用即触发 `TypeError`。以下能力**常驻注入、不参与 allow-* 开关**：

- `engine.event`、`engine.time`、`engine.encoding`、`engine.command`、`engine.async`、`engine.export`、`engine.config`、`engine.sleep`、`console.*`

***

## 六、engine.* API 参考

### 6.1 通用返回结构

engine.* 中「读/写/调用」类方法统一返回 **`{success, text, error}`** 形态对象（Go 侧 `rwResult`，JSON 标签小写映射），方法同时返回 Go 侧 `error`（JS 中体现为抛异常或 `error` 字段）。判断成功一律看 `success`。

### 6.2 常驻能力

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.config.getFile` | `() => object` | 读取插件根目录 `config.yaml` 解析后的对象（无配置时为 `{}`） |
| `engine.config.setFile` | `(obj) => void` | 以对象整体回写 `config.yaml`，并触发 `onConfigUpdate("plugin", config, "")` |
| `engine.config.registerSchema` | `(sections: array) => void` | 声明配置节/字段的中文名、类型、说明（宿主 WebUI 据此渲染配置页；**中文由插件负责**，宿主不翻译，未声明项按值推断显示原 key。详见开发指南配置章节） |
| `engine.time.now` | `() => int` | 当前 Unix 时间戳（**秒**） |
| `engine.time.nowMs` | `() => int` | 当前 Unix 时间戳（毫秒） |
| `engine.sleep` | `(ms) => void` | 同步睡眠（毫秒） |
| `engine.encoding.base64Encode / base64Decode` | `(str) => str` | base64 编解码（全字符串，decode 失败返回 error） |
| `engine.encoding.hexEncode / hexDecode` | `(str) => str` | 十六进制编解码 |
| `engine.encoding.urlEncode / urlDecode` | `(str) => str` | URL 查询参数编解码 |
| `engine.encoding.utf8Encode / utf8Decode` | `utf8Encode(str) => int[]`；`utf8Decode(int[]/Uint8Array/ArrayBuffer/str) => str` | UTF-8 编码成字节整数数组 / 解码回文本（供二进制协议打包字符串） |
| `engine.command.register` | `(name, pattern, handler, options) => {success}` | 见 3.1 |
| `engine.event.subscribe / unsubscribe / publish` | 见 3.3 | 事件订阅/退订/发布 |
| `engine.export` | `(name, fn) => void` | 导出跨插件可调用函数 |
| `engine.async.run` | `(taskFn, {timeout, data}) => {success, text: taskId}` | 提交后台子任务；taskFn 收 `(task)`（`task.id` 即 taskId） |
| `engine.async.reportProgress` | `(id, progress) => {success}` | 上报任务进度 |
| `engine.async.getStatus` | `(id) => {success, taskId, status, progress}` | 查询任务状态（`running/done/error/timeout`） |
| `engine.async.list` | `() => [{taskId, status, progress}]` | 枚举任务 |
| `console.log / info / warn / error / debug` | `(...args)` | 输出走引擎日志（带 `[console.*]` 前缀） |

> 注意：`engine.async.run` 的任务函数仍在**插件事件循环线程**内执行（复用 `callFn`），运行期间会占用事件循环；其价值在于调用方可以先「把任务交出去」再继续主流程，且支持状态查询与看门狗超时标记（`timeout` 仅标记状态为 `timeout`，不强制中断）。

### 6.3 allow-file：文件与图像

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.file.write` | `(path, data) => {success}` | 写入文件（相对插件 `data/`） |
| `engine.file.read` | `(path) => {success, text}` | 读取文件 —— **返回 `{success,text}` 对象而非字符串** |
| `engine.file.delete` | `(path) => {success}` | 删除文件 |
| `engine.image.loadValid` | `(path) => {success, text: base64}` | 读取插件 `data/` 内图片，Go 侧校验文件头 magic（PNG/JPEG/GIF/WebP/BMP）后返回 base64 |
| `engine.image.download` | `(url, fileName) => {success, text: base64}` | 下载图片到插件 `data/`（需 `allow-network`），校验 magic 后返回 base64 |

### 6.4 allow-network：HTTP / 网络 / fetch / WebSocket

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.http.get` | `(url, headers?) => {status, body}` 或 `{status:0, body:"", error}` | 同步 GET（阻塞直到返回） |
| `engine.http.post` | `(url, body, headers?) => {status, body}` 或 `{...error}` | 同步 POST，body 为字符串 |
| `engine.http.download` | `(url, savePath) => {success, path, size}` | 同步下载到插件 `data/`（savePath 为空按 URL 末段命名，非法退化 `download.bin`） |
| 全局 `fetch` | `(url, init?) => Promise<Response>` | 标准形态：`init` 支持 `method/body/headers/timeout/redirect`；Response 含 `status/statusText/ok/url/redirected/headers` 与 `text()/json()/arrayBuffer()`（均返回 Promise） |
| 全局 `WebSocket` | `new WebSocket(url)` | 客户端：`onopen/onmessage/onerror/onclose`、`readyState`、`send(str)`、`close()`；`onmessage` 事件 `ev.data` 为字符串 |
| `engine.network.resolveDNS` | `(host, timeoutSec?) => {success, addresses}` | DNS 解析全部 IPv4/IPv6 |
| `engine.network.resolveSRV` | `(service, proto, host, timeoutSec?) => {success, targets:[{target, port}]}` | SRV 记录解析 |
| `engine.network.tcpConnect` | `(host, port, timeoutSec?) => socket` | TCP 连接，socket：`send(data)` / `receive(timeoutSec?)` / `close()` |
| `engine.network.udpConnect` | `(host, port, timeoutSec?) => socket` | 已「连接」的 UDP（单向发往固定目标） |
| `engine.network.udpListen` | `(host, port) => socket` | UDP 监听，socket 另有 `sendTo(host, port, data)` |

> `fetch` 的 body、`WebSocket` 的消息为 **UTF-8 字符串**；`network` 套接字**支持二进制收发**：`send(data)` 接受整数数组 / Uint8Array / ArrayBuffer / 字符串，`receive` 返回 `{success, data: [整数]}`（UDP 监听场景带 `host/port`），另有 `receiveString` 按文本读取。字节级协议（如 MC Ping/Query/RCON 的 VarInt / magic 字节）可直接在脚本侧用 `engine.network` 处理。
> TLS：fetch/http 默认校验服务端证书（防 MITM 篡改插件消费的数据）；`InsecureTLS`（`goja.insecure_tls`）显式置 true 才跳过。

### 6.5 allow-agent：LLM 与工具

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.llm.chat` | `(messages, opts?) => {success, text}`（函数调用时另含 `toolCalls`） | LLM 对话。`opts.taskType` 走主程序模型池（`replyer/planner/tool_use/vlm/voice` 等）；也支持 `temperature/max_tokens/system/tools/baseUrl/apiKey/model/timeout` |
| `engine.llm.embed` | `(input, opts?) => {success, embedding}` 或 `{success, embeddings}` | 文本嵌入；`input` 为字符串或字符串数组（或 `opts.text/opts.texts`） |
| `engine.llm.chatWithTools` | `(opts) => {success, text}` | 走模型函数调用（tools 透传；等价 chat） |
| `engine.llm.chatWithConfig` | `(opts) => {success, text}` | 等价 chat（可传 `taskType/groupId/selectionStrategy/model` 等走池或默认） |
| `engine.llm.getConfig / getAllConfigs / listTasks / getAvailableModels / getCallRecords / getCircuitBreakers` | `(...) => any` | 模型池查询/状态 API |
| `engine.tool.register` | `(name, {description, parameters}, handler) => {success}` | 注册工具（见 3.2） |
| `engine.tool.getDefinitions` | `() => [{name, description, parameters?}]` | 枚举本插件工具定义 |
| `engine.agent` | `(id) => {run(text)}` | 调用前端智能体（`Mini-LTP` / `Node-LTP` 包），返回执行文本 |

### 6.6 allow-send：发送与平台

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.send.text` | `(target, text) => {success}` | 发送文本到会话（target 为群/会话 ID） |
| `engine.send.image` | `(target, b64) => {success}` | 发送图片（base64 字符串） |
| `engine.send.hybrid` | `(target, segs) => {success}` | 图文混合；段格式 `{type:"text", content}` / `{type:"image", content:b64}` |
| `engine.platform.getName` | `() => string` | 当前平台名（如 `"qq"`） |
| `engine.platform.getGroupId` | `() => string` | 当前群 ID（宿主解析器当前返回空串，未接入上下文） |
| `engine.platform.lookupUser` | `(groupId, name) => string` | 按昵称解析用户 ID：优先 `user_info` 表（每条消息自动维护），未命中回退内存成员缓存 |
| `engine.platform.sendCommand` | `(command, args) => {success}` | 委托平台驱动执行平台命令：`GROUP_BAN`（禁言，args `group_id/qq_id/duration`）、`DELETE_MSG`（撤回，args `group_id/message_id`） |

发送通道由宿主 `SetTransport` 注入：`image` → `{HasImage, Images:[{URL:b64}]}`；`hybrid` → 提取文本与图片段（图片段 `content` 或 `image` 字段均可）；其余按文本。

### 6.7 allow-certificate：加密与编解码

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.crypto.signJWT` | `(claims, secret, algorithm?, kid?) => string` | JWT 签名：`HS256`（默认）/ `EdDSA`（Ed25519）/ `none`；`kid` 非空写入头（多密钥场景） |
| `engine.crypto.generateJWT` | `(claims, priv, kid?) => string` | Ed25519 生成 EdDSA JWT |
| `engine.crypto.md5 / sha1 / sha256` | `(data) => hex string` | 摘要（小写 hex） |
| `engine.crypto.hmacSha1 / hmacSha256` | `(key, data) => hex string` | HMAC（小写 hex） |
| `engine.crypto.ed25519Sign` | `(priv, data) => base64url` | Ed25519 签名（私钥支持 PKCS8 PEM / base64 DER / 32 字节种子） |
| `engine.encoder` | `(key, content) => string` | LTP9 编码（ltp9codec） |
| `engine.decoder` | `(key, cipher) => string` | LTP9 解码 |

### 6.8 allow-signal：广播

| API | 签名 | 说明 |
| --- | --- | --- |
| `engine.signal.all` | `(payload) => void` | 广播给**所有插件**的 `frontEvent.signal` 订阅器 + 宿主 outbound |
| `engine.signal.target` | `(id, payload) => void` | 广播给指定插件的 `frontEvent.signal` 订阅器 |
| `engine.frontEvent.signal.subscribe` | `(cb) => id` | 接收广播（异步触发，不阻塞） |
| `engine.frontEvent.signal.unsubscribe` | `(id) => void` | 退订 |

### 6.9 其他权限

| API | 签名 | 权限 | 说明 |
| --- | --- | --- | --- |
| `engine.call(id)` | `.run(fnName, args) => any` | `allow-call` | 跨插件调用导出函数 |
| `engine.memory.store / search` | `(v) => {success,...}` | `allow-memory` | 记忆库（当前为占位实现，返回「未接入」） |
| `engine.emoji.search / store / random` | `(query, opts?) => ...` | `allow-memory` | 表情包（复用记忆库 stickers 集合；当前为占位实现） |
| `engine.database.query / exec` | `(sql, params?) => ...` | `allow-database` | SQLite 查询/执行（当前为占位实现） |
| `engine.ws.expose` | `(path, handler) => {success, path}` | `allow-socket` | 挂载 WebSocket 服务端点；`handler(msg) => string` 同步返回响应 |
| `engine.ws.publish` | `(data) => {success}` | `allow-socket` | 向本插件挂载的 WS 路径广播 |

***

## 七、路径规则（重要）

- `engine.file` / `engine.image` / `engine.http.download` 的路径入参均**相对插件 `data/` 目录解析**：`scopedPath = filepath.Join(DataDir, path)`，并用 `filepath.Rel` 判定越界（前缀 HasPrefix 会放行 `../database/` 这类同前缀兄弟目录，故用 Rel）；绝对路径与含盘符/UNC 前缀的输入直接拒绝；父目录不存在时自动 `MkdirAll`。
- **配置里的 `"data/..."` 前缀必须去掉**：否则会双重嵌套成 `data/data/...`（旧 LTP9 版自我形象图读取失败的根因）。范例插件用 `stripDataPrefix` 处理。
- 配置文件本身是**插件根目录**的 `config.yaml`（`engine.config` 读写它），与 `data/` 文件写入区分开。

```javascript
// ✓ 正确：相对 data/ 目录
engine.file.read("cache/data.json");
engine.image.loadValid("selfie.png");          // 实际读取 data/selfie.png
engine.http.download(url, "downloads/a.bin");  // 保存到 data/downloads/a.bin

// ✗ 错误：会双重嵌套
engine.image.loadValid("data/selfie.png");     // → data/data/selfie.png

// ✗ 错误：路径越界
engine.file.read("../../../etc/passwd");
engine.file.read("../other-plugin/data.json");
engine.file.read("C:\\secret\\key.txt");       // 绝对路径直接拒绝
```

***

## 八、插件间通信

**每个插件运行在独立的 goja VM + 独立事件循环中，全局作用域、变量、对象完全隔离**：插件 A 无法读取或修改插件 B 的任何状态。所有跨插件交互由主程序作为中间人转发，只有两条通道：

| 通道 | API | 语义 |
| --- | --- | --- |
| 跨插件函数调用 | `engine.export(name, fn)` / `engine.call(id).run(fnName, args)` | 同步调用另一插件导出的函数，可传参并取回返回值 |
| 事件广播 | `engine.event.publish` / `engine.event.subscribe` | 异步广播/订阅事件（publish 跳过发起插件自身订阅器，防自锁） |

插件 A 导出的函数也可被宿主（`ltp9.Call`）调用；注册的工具经宿主汇总后供 LLM/智能体调用。

***

## 九、安全沙箱

### 9.1 隔离机制

- **独立 VM + 独立事件循环**：每插件 `eventloop.NewEventLoop()` 实例，互不干扰；JS 只在 loop 线程内访问。
- **权限门控注入**：未授予权限对应的 `engine` 键为 `undefined`，调用即 `TypeError`；未授权即「没有能力」，而非「运行时报错后被拦截」。
- **路径越界防护**：`scopedPath` 对 `data/` 做 Rel 边界检查，拒绝绝对路径/盘符/UNC。
- **TLS 默认校验**：fetch/http 默认校验证书（防中间人篡改插件消费的数据）。
- **事件发布并发上限**：同时派发的 publish 事件上限 256，满载后丢弃本次派发并告警——防止插件互激 re-publish（A→B→A…）导致 goroutine/CPU 无限爆炸。
- **死循环兜底**：加载 30 秒超时中止；卸载时探针确认循环存活，卡死则 `StopNoWait`（不挂死卸载方）。

### 9.2 沙箱内可用的全局对象

| 全局 | 说明 |
| --- | --- |
| `engine` | 主程序注入的 API 命名空间（白名单） |
| `console` | `log/info/warn/error/debug`，输出走引擎日志 |
| `fetch` | Promise 形态 HTTP（仅 `allow-network`） |
| `WebSocket` | 客户端（仅 `allow-network`） |
| `setTimeout` / `setInterval` / `setImmediate` / `clearTimeout` / `clearInterval` / `clearImmediate` | 事件循环定时器（eventloop 自带；延时单位为毫秒） |
| `JSON` / `Math` / `Date` / `RegExp` 等标准内建 | goja 提供 |

> 注意与旧 LTP3 的差异：LTP9 沙箱**有事件循环**，`setTimeout`/`setInterval` 可用（卸载时引擎会统一取消）；但同步阻塞式延时请用 `engine.sleep(ms)`。`require` 不是受支持 API，插件只应使用 `engine.*` + 上述全局。

### 9.3 禁止事项

- 不修改 `engine` 全局对象（覆盖键会破坏本插件后续 API 调用）。
- 不尝试绕过沙箱（`eval`、`new Function`、原型链逃逸等均不允许）。
- 不依赖跨插件共享全局状态（不存在）。
- 插件代码（`execute.js`）的哈希就是权限密钥，**修改代码后必须重新生成 `permissions.key`**，否则插件以零权限加载。

***

## 十、热加载

- **周期对账**：`reconcileLoop` 每 **3 秒**（`reconcileInterval`）计算包根目录指纹并与上次比对，变化即执行 `reconcile()` 对账。
- **指纹构成**：目录名 + `metadata.json` / `execute.js` / `permissions.key` / `config.yaml` 四个文件的 **mtime 与大小**（读失败返回空串，下次比对必不等，触发对账）。
- **对账动作**：
  - 新出现且带 `LTP9` 标签的目录 → 创建插件实例并加载；
  - 已存在的插件若此前**加载失败** → 随目录变化重建实例重试（`reloadPackage`）；
  - 磁盘上已消失的插件 → `unloadPackage` 卸载。
- **重载**：删除旧实例（先 `unload` 释放事件循环）→ 用同目录重建新实例 → 重新 `load()`。
- 宿主也可随时手动触发 `ltp9.Rescan()`。

***

## 十一、宿主接线现状（YaraFlow 主程序）

| 接线 | 入口 | 现状 |
| --- | --- | --- |
| 插件根目录 | `manager.go: SetRootOverride(pm.pluginsDir)` | 扫描 `plugins/` 下的 LTP9 包 |
| 开发模式 | `cmd/agent/main.go: SetLTPDeveloperMode(goja.developer_mode)` | 默认 `false` → 启用 permissions.key 校验 |
| 模型池 | `cmd/agent/main.go: InjectLTPModelPool()` | 主程序模型池可用则注入 `engine.llm`（`replyer` 任务能取到模型配置即视为可用）；不可用则不注入，由 LTP9 回退自带池/默认单模型路径 |
| 发送通道 | `manager.go: SetTransport(...)` → `ltp9.SetSendInvoker` | `engine.send` 的 image/hybrid/text 分发到主程序发送函数（图片段 b64 → `ImageInfo{URL}`） |
| 平台解析 | `cmd/agent/main.go: InjectLTPPlatformResolver()` | `engine.platform`：`getName` 返回平台驱动名（缺省 `"qq"`）；`getGroupId` 返回空串；`lookupUser` 走 `user_info` 表 → 成员缓存；`sendCommand` 委托平台驱动（`GROUP_BAN`/`DELETE_MSG`） |
| 工具/调用 | `manager.go` | `PluginToolDefs` 汇总工具定义；`ExecuteTool` → `ltp9.CallToolWithContext`；`CallPluginAPI` → `ltp9.Call` |

***

## 十二、已知限制

- **network 支持二进制**：`engine.network` 套接字收发支持二进制（send 接 `Uint8Array`/`ArrayBuffer`/整数数组；receive 返回 `{success,data:[int]}`，另有 `receiveString` 按文本接收）。
- **消息管线事件已桥接**：宿主把 `chat.receive.before_process` / `chat.receive.after_process` 转发到 `ltp9.Emit`（`BridgeMessageEvent`），插件订阅后返回 `{cancel:true}` 可拦截/改写消息管线（「沉默/拦截」类插件可移植）。
- **命令触发已接通**：`engine.command.register` 的命令会镜像登记到宿主命令处理器，主程序消息经 `FindCommand` → `ExecuteCommand` → `ltp9.Command` 触发；命令 context 含 `platform`/`groupId`/`userId`/`match`。
- **占位能力**：`engine.memory` / `engine.emoji` / `engine.database` 目前是引擎侧占位实现（统一返回「未接入」错误），宿主尚未注入真实实现；如插件需要请等待宿主接入或改用 `engine.file`/`engine.http` 自行实现。
- **platform.getGroupId 未接上下文**：宿主解析器当前返回空串，群上下文以调用侧传入的 `context.groupId` 为准。
- **异步任务不抢占**：`engine.async` 的任务函数仍在插件事件循环线程执行，`timeout` 只标记状态不中断阻塞中的任务；长时间任务请自行用 `engine.sleep` 分片或依赖请求级超时。
- **LLM 回退路径**：未注入主程序模型池且 `taskType` 未配置模型池时，`engine.llm.chat` 回退默认单模型直读（写死的兜底配置），请以宿主实际配置为准。
- **拆图/绘图参考**：多后端绘图、参考图生图、图层拆分（Seedream 5.0 pro）的完整范例见 `plugins/com.yaraflow.art/execute.js`。

***

## 十三、常见问题

**Q1：插件加载后没有任何权限，指令/工具全部失效？**
`execute.js` 被修改过但 `permissions.key` 未重新签发——代码哈希变了，旧密钥解密失败，引擎按零权限加载。需联系插件作者重新签发 `permissions.key`。

**Q2：`engine.image.loadValid("data/selfie.png")` 读不到图片？**
配置里的 `data/` 前缀会双重嵌套成 `data/data/...`。去掉前缀，改为相对 `data/` 的路径（`"selfie.png"`）。

**Q3：`engine.file.read` 为什么不是字符串？**
LTP9 的读取方法统一返回 `{success, text}` 对象（Go 侧 `rwResult` 契约）。用 `(r && r.success) ? r.text : ""` 取内容。

**Q4：`fetch` 和 `engine.http` 有什么区别？**
`fetch` 是 Promise 形态（`await`/`.then`），`engine.http.get/post` 是同步阻塞（返回普通对象）。两者都需 `allow-network`。同步脚本里用 `engine.http` 更直观。

**Q5：改 `config.yaml` 会触发什么？**
`engine.config.setFile(obj)` 整体回写 `config.yaml` 并异步触发 `onConfigUpdate("plugin", config, "")`；直接手改磁盘文件不会触发回调，但会在下次插件重载时被读入。

**Q6：插件里能用 `setTimeout` 吗？**
能。LTP9 沙箱有独立事件循环（goja_nodejs eventloop），自带 `setTimeout`/`setInterval`/`setImmediate` 及对应 clear 函数；同步阻塞延时用 `engine.sleep(ms)`。

**Q7：如何调试插件？**
`console.log/info/warn/error/debug` 输出会带 `[console.*]` 前缀进入引擎日志；插件加载/卸载/权限校验均有对应日志（`LTP9 插件已加载`、`插件权限密钥解码失败` 等）。

**Q8：插件怎么让 LLM 调用我？**
`engine.tool.register` 注册工具（描述清晰、参数明确），主程序会把全部插件工具汇总进 LLM 函数调用（`PluginToolDefs`），LLM 按名调用，handler 收 `(params, context)`。

**Q9：改插件目录下的文件会自动重载吗？**
对账周期（3 秒）比对 `metadata.json`/`execute.js`/`permissions.key`/`config.yaml` 的 mtime+大小，变化即重载；`data/` 内文件不参与指纹，不会触发重载。

**Q10：为什么 `engine.platform.getGroupId()` 返回空串？**
宿主解析器目前未接入群上下文注入（见已知限制）；以调用侧 `context.groupId` 为准。

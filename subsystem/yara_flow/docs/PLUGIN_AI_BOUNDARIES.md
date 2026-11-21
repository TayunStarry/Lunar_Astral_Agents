# YaraFlow 插件开发 AI 安全边界文档（LTP9 引擎）

> **重要：本文档专门为 AI 助手编写 YaraFlow 插件时提供安全指导。**
> 所有由 AI 生成的插件代码必须严格遵守本文档中定义的所有边界和限制。
> 本文档对应 **LTP9 引擎** 体系：插件 = `metadata.json`（含 `LTP9` 标签）+ `execute.js` + `permissions.key`，API 统一为 `engine.*`。旧 LTP3 体系（`plugin.json`、`yara.*`、`yara.hook`、`yara.eventHandler`、`yara.llmProvider`、字符串权限名）已废弃，**不得出现在新代码中**。

***

## 一、核心原则

### 1.1 沙箱隔离原则

YaraFlow 插件运行在 **Goja JavaScript 沙箱 + 独立事件循环** 中。这意味着：

- **插件只能访问主程序通过** **`engine`** **对象显式暴露的 API**（以及受 `allow-network` 门控的全局 `fetch` / `WebSocket`、`console`、事件循环定时器）
- **插件无法直接访问 Go 运行时、任意文件系统路径（只能经 `engine.file` 操作插件 `data/` 目录）、进程、系统调用**
- **插件之间相互隔离**：每个插件运行在独立的 VM + 独立事件循环实例中，全局作用域互不可见
- **代码即权限契约**：`permissions.key` 由 `execute.js` 的哈希加密，**代码与密钥必须一一对应**

### 1.2 最小权限原则

**永远不要申请插件不需要的权限。** 每个 `allow-*` 权限都是一个潜在攻击面：

- 只做 HTTP 请求的插件 → 只申请 `allow-network`
- 需要发消息 → 增加 `allow-send`
- 需要让 LLM 调用工具 → 增加 `allow-agent`
- **不要**为省事申请全部权限

### 1.3 声明即授权原则（密钥门控）

LTP9 的权限**不在清单里声明**，而是由 **`permissions.key`（权限密钥）** 门控：

- `permissions.key` 随插件包由**插件作者**提供，与 `execute.js` 内容绑定；
- 引擎加载时对**当前** `execute.js` 校验密钥；**解码失败/密钥与代码不对应 → 拒绝全部权限**（只保留常驻基础 API，对应的 `engine` 键为 `undefined`，调用即 `TypeError`）；
- `goja.developer_mode = true` 时跳过校验并授予全部权限（仅限本地开发）。

> ⚠️ **修改 `execute.js` 后必须让作者重新签发 `permissions.key`**，否则插件以零权限加载。

***

## 二、绝对禁止的行为

以下行为 AI **绝对不允许** 在插件代码中执行：

### 2.1 禁止使用未注入的 Node.js / 浏览器 API

```javascript
// ❌ 绝对禁止（沙箱中不存在或不受支持）
import ... from ...          // 没有 ES Module 导入
require("fs")                // require 不是受支持 API
XMLHttpRequest               // 不存在
localStorage                 // 不存在，用 engine.file / engine.config 代替
sessionStorage               // 不存在
document / window            // 不存在（不是浏览器环境）
process.env                  // 不存在
globalThis                   // 不存在
```

### 2.2 禁止绕过沙箱

```javascript
// ❌ 绝对禁止任何绕过沙箱的尝试
eval("...")                    // 虽然可能可用，但禁止使用
new Function("...")            // 禁止
this.constructor.constructor() // 禁止任何原型链逃逸
arguments.callee.caller        // 禁止
```

### 2.3 禁止操作主程序数据

```javascript
// ❌ 禁止直接操作主程序数据库、配置、文件
// 插件只能通过 engine.* API 访问主程序资源
```

### 2.4 禁止申请用不到的权限

插件作者签发的 `permissions.key` 中，应**只申请插件实际用到的权限**：
- 一次性把全部 `allow-*` 都签进去是**反模式**；
- 只签发实际需要的最小权限集（如只用网络就只签 `allow-network` + `allow-send`）。

### 2.5 禁止使用不存在的权限名

**LTP9 只有以下 10 个合法权限名**（非法权限名即使写入密钥也会被引擎跳过）：

```
allow-file | allow-network | allow-agent | allow-send | allow-signal |
allow-certificate | allow-call | allow-memory | allow-database | allow-socket
```

***

## 三、必须遵守的约束

### 3.1 metadata.json 必须完整且带 LTP9 标签

```json
{
  "id": "com.example.plugin-name",
  "title": "插件名称",
  "author": "作者",
  "version": "1.0.0",
  "type": "tool",
  "description": "插件功能描述",
  "tags": ["LTP9"]
}
```

- `tags` **必须包含 `LTP9`**，否则引擎不会加载该包；
- **没有 `plugin.json`**：不要生成 `plugin.json`、不要写 `permissions`、`main`、`config` 等旧字段。

### 3.2 固定文件与命名约束

```
plugins/com.example.my-plugin/
├── metadata.json      # 必需（LTP9 标签）
├── execute.js         # 必需（主脚本，固定文件名）
├── permissions.key    # 必需（随插件包由作者提供）
├── config.yaml        # 可选（自动生成）
└── data/              # 运行时自动创建（engine.file 路径基准）
```

- `execute.js` 是唯一主脚本文件名（`main` 字段不存在）；
- `id` 反向域名格式、小写、连字符分隔、与目录名一致；
- `version` 三段式语义化版本（不加 `v` 前缀）。

### 3.3 工具参数类型必须有效

```javascript
// ✓ 有效的参数类型
"string" | "integer" | "number" | "float" | "boolean" | "array" | "object"

// ✗ 无效的参数类型
"int" | "bool" | "str" | "dict" | "any" | "mixed"
```

### 3.4 事件主题与回调签名

```javascript
// 订阅：回调签名 function(ev)，ev = {type: topic, payload: payload}
engine.event.subscribe("weather.query", function(ev) {
  var p = ev.payload || {};
  return { result: doQuery(p.city) };   // 返回值作为订阅结果
});

// 支持的控制对象（仅在需要时返回）：
//   { intercept: true }      → 短路本插件后续订阅器
//   { modifiedData: X }      → 改写负载供后续订阅器读取
//   { cancel: true }         → 撤回本次事件，停止派发
```

### 3.5 不存在的旧概念（禁止使用）

| 旧 LTP3 概念 | LTP9 对应 | 说明 |
| --- | --- | --- |
| `yara.hook.register` | `engine.event.subscribe`（管线事件） | 消息管线已桥接：订阅 `chat.receive.before_process`/`after_process`，返回 `{cancel:true}` 拦截/改写 |
| `yara.eventHandler.register` | `engine.event.subscribe` | 事件订阅 |
| `yara.llmProvider.register` | 无 | LLM 接入由宿主注入模型池，插件侧用 `engine.llm` |
| `yara.model` | `engine.llm` | LLM 对话/嵌入 |
| `yara.logger` | `console.*` | 日志 |
| `yara.config` | `engine.config` | 配置读写 |
| `yara.file.readData` | `engine.file.read` | 返回 `{success, text}` 对象 |
| `plugin.json` | `metadata.json` | 清单 |

***

## 四、运行时边界

### 4.1 超时限制

- **`execute.js` 顶层执行：30 秒超时。** 顶层死循环会使插件加载中止（循环成为僵尸，由卸载兜底）。
- **fetch / engine.http：默认 150 秒超时。**
- **异步导出调用（Promise）：90 秒。**
- **engine.async 子任务：可传 `{timeout: N}`（毫秒）看门狗，超时标记为 `timeout` 状态（不强制中断）。**

**AI 必须确保插件代码不会导致加载超时：**

```javascript
// ✗ 坏：顶层执行长任务（占用 30 秒加载预算）
var data = engine.http.get("https://slow.example.com/big"); // 顶层同步网络请求
engine.command.register("mycmd", "/mycmd", handler);

// ✓ 好：顶层只注册，业务放回调里
engine.command.register("mycmd", "/mycmd", function(match, context) {
  var resp = engine.http.get("https://slow.example.com/big");
  return resp;
});
```

### 4.2 内存限制

- 不把大量数据一次性加载进内存（如超大文件、超长响应全文）；
- 避免无限循环/无界递归；需要轮询时用 `engine.sleep(ms)` 分片并设退出条件。

### 4.3 文件操作边界

- **只能经 `engine.file` / `engine.image` / `engine.http.download` 操作插件 `data/` 目录内的文件**；
- **路径相对 `data/` 解析**，路径遍历、绝对路径、盘符/UNC 会被 `scopedPath` 拒绝；
- 配置里的 `"data/..."` 前缀必须去掉（会双重嵌套成 `data/data/...`）。

```javascript
// ✓ 正确：在插件 data/ 目录内操作
engine.file.write("cache/data.json", content);
var r = engine.file.read("downloads/file.txt");   // r = {success, text}
if (r.success) use(r.text);

// ✗ 错误：会被拒绝
engine.file.read("../../../etc/passwd");           // 路径遍历
engine.file.read("../other-plugin/data.json");     // 跨插件目录
engine.file.read("C:\\secret\\key.txt");           // 绝对路径
engine.image.loadValid("data/selfie.png");         // 双重嵌套 → data/data/selfie.png
```

### 4.4 二进制数据边界

LTP9 网络层是**全字符串模型**：`fetch` body、`WebSocket` 消息、`engine.network` 收发均为 UTF-8 字符串。**二进制数据必须 base64 包裹**：

```javascript
// ✓ 正确：二进制用 base64 传递
var b64 = engine.encoding.base64Encode(rawText);
engine.send.image(target, b64);
var rawText = engine.encoding.base64Decode(b64);

// ✗ 错误：network 套接字无法收发原始字节流
// engine.network.tcpConnect(...).send("\xFE\x01")  // 字节流协议（如 MC Ping/RCON）不支持
```

***

## 五、API 使用边界

### 5.1 消息发送边界

```javascript
// ✓ 正确：发送合理的消息
engine.send.text("group-123", "你好！");
engine.send.text("group-123", "查询结果如下：...");

// ✓ 图文混合：hybrid 图片段 {type:"image", content: b64}
engine.send.hybrid("group-123", [
  { type: "text", content: "这是结果：" },
  { type: "image", content: b64 }
]);

// ✗ 禁止：循环刷屏、发送超长文本（建议单条不超过 2000 字符）
for (var i = 0; i < 100; i++) engine.send.text("group-123", "第" + i + "条"); // 刷屏
```

发送前检查返回值（发送通道未注入/目标非法时 `success=false`）：

```javascript
var sr = engine.send.text(target, "内容");
if (!sr || !sr.success) console.warn("发送失败: " + (sr && sr.error));
```

### 5.2 HTTP 请求边界

```javascript
// ✓ 正确：使用 engine.http（同步）或 fetch（Promise）
var resp = engine.http.get("https://api.example.com/data");
var resp2 = engine.http.post("https://api.example.com/submit", JSON.stringify(body), headers);

// ✓ fetch 需 await / .then（返回 Promise<Response>）
var r = await fetch("https://api.example.com/data");
var data = await r.json();

// ✗ 禁止：请求内网/本机服务（127.0.0.1、localhost、内网网段）
// ✗ 禁止：请求 YaraFlow 自身 API 端点
// ✗ 禁止：把插件 API Key 等敏感信息打进 URL 查询串并外发
```

**SSRF 提示**：插件代码若被注入恶意 URL，可能被利用探测内网。AI 编写插件时应：

- 对用户提供的 URL/域名做白名单/协议校验；
- 不拼接用户输入直接请求内网地址；
- 绘图等插件引用 ComfyUI 等本地服务时，需在宿主环境配置放行（默认 TLS 校验服务端证书）。

### 5.3 模型调用边界

```javascript
// ✓ 正确：使用 engine.llm（走主程序模型池，按 taskType 选模型）
var resp = engine.llm.chat(
  [{ role: "user", content: "问题" }],
  { taskType: "replyer" }        // replyer/planner/tool_use/vlm/voice 等
);
if (resp.success) use(resp.text);

// ✓ 嵌入
var e = engine.llm.embed("文本");
if (e.success) use(e.embedding);

// ✗ 禁止：绕过 engine.llm 直接用 engine.http 调 OpenAI/Anthropic 等 LLM 服务
// 所有 LLM 调用必须经 engine.llm（统一走模型池/熔断/选择策略）
```

> `engine.llm.chat` 返回 `{success, text}`；模型走函数调用时还带 `toolCalls`。不要假设 `text` 恒存在。

### 5.4 平台命令边界（禁言/撤回是特权操作）

`engine.platform.sendCommand` 委托平台驱动执行**特权命令**（`GROUP_BAN` 禁言、`DELETE_MSG` 撤回），AI 编写的插件必须：

- **插件内部先做权限校验**（群白名单、操作者白名单，见 `com.yaraflow.qingyan` 范例），不能无条件放行；
- 执行结果检查 `success`；
- 不要把用户输入未经校验直接作为 `duration`/`message_id` 传入。

```javascript
// ✓ 正确：先校验再执行
if (!isAllowedGroup(context.groupId)) return "当前群组没有权限";
var r = engine.platform.sendCommand("GROUP_BAN", {
  group_id: context.groupId,
  qq_id: userId,
  duration: String(durationSec)
});
if (!r || !r.success) return "禁言失败: " + (r && r.error);
```

### 5.5 文件/配置读写边界

```javascript
// ✓ 正确：配置文件走 engine.config（读的是插件根目录 config.yaml）
var cfg = engine.config.getFile();
engine.config.setFile({ plugin: { enabled: true } });  // 整体回写并触发 onConfigUpdate

// ✓ 正确：业务数据文件走 engine.file（相对 data/）
engine.file.write("daily_count.json", JSON.stringify({date: "2026-09-17", count: 1}));

// ✗ 禁止：直接拼路径访问插件目录外
// ✗ 禁止：把敏感信息（API Key、token）明文写进会被同步的 data/ 文件而不做保护
```

***

## 六、组件注册边界

### 6.1 指令（Command）注册边界

```javascript
// ✓ 正确：注册有意义的指令
engine.command.register("translate", "^/翻译\\s+(.+)", function(match, context) {
  return "译文: " + translate(match[1]);
});

// ✓ 支持别名与命名组
engine.command.register("qy", "^/qy\\s+(?P<target>\\S+)", handler, { aliases: ["禁言"] });

// ✗ 禁止：注册过于宽泛的正则（如 .*）
// ✗ 禁止：注册空指令名或空 handler
// ✗ 禁止：pattern 非法的正则（register 返回 {success:false, error:"正则编译失败"}）
```

### 6.2 工具（Tool）注册边界

```javascript
// ✓ 正确：签名 engine.tool.register(name, {description, parameters}, handler)
//   handler 收 (params, context)；context 含 platform/groupId/userId/image_urls 等宿主透传信息
engine.tool.register("get_weather", {
  description: "查询指定城市的实时天气和未来2天预报",
  parameters: [
    { name: "city", type: "string", description: "城市名称", required: true }
  ]
}, function(params, context) {
  var result = queryWeather(params.city);
  if (result.error) return { error: result.error };
  return result;
});

// ✗ 禁止：注册功能过于宽泛/与主程序核心功能重复的工具
// ✗ 禁止：handler 抛异常不处理（LLM 会拿到错误）
// ✗ 禁止：工具描述含糊（LLM 无法判断何时调用）
```

### 6.3 事件订阅边界

```javascript
// ✓ 正确：订阅自己的业务事件，回调签名 function(ev)
var id = engine.event.subscribe("weather.query", function(ev) {
  var p = ev.payload || {};
  return getWeather(p.city);
});
// 不再需要时退订
engine.event.unsubscribe("weather.query", id);

// ✓ 需要优先处理时传 priority（0 最高）
engine.event.subscribe("weather.query", handler, 0);

// ✗ 禁止：在订阅器里做阻塞长任务（占用插件事件循环）
// ✗ 禁止：事件回调里无限循环/递归
// ✗ 禁止：用 engine.event.publish 发布系统内部事件名（发布只用于业务事件）
```

### 6.4 广播（signal）边界

```javascript
// ✓ 正确：把自己的业务结果广播给前端/其他插件
engine.signal.all({ topic: "weather.query", result: result });

// ✓ 接收广播
engine.frontEvent.signal.subscribe(function(payload) { use(payload); });

// ✗ 禁止：广播他人隐私数据、token、会话内容
```

***

## 七、插件间交互边界

### 7.1 跨插件调用

```javascript
// ✓ 正确：先导出，再跨插件调用（调用方需 allow-call）
// 提供方（插件 A）：
engine.export("getWeather", function(params) { return getWeather(params.city); });

// 调用方（插件 B）：
var r = engine.call("com.example.plugin-a").run("getWeather", [{ city: "北京" }]);
if (r && r.error) console.warn("调用失败: " + r.error);

// ✗ 禁止：尝试通过 engine.file 读取其他插件目录
// ✗ 禁止：硬编码不可达的插件 ID（目标未导出 → "xxx 包拒绝响应"）
```

### 7.2 事件发布边界

```javascript
// ✓ 正确：发布自定义业务事件（publish 是异步 fire-and-forget，跳过发起插件自身订阅器）
engine.event.publish("plugin.customEvent", { data: "value" });

// ✗ 禁止：发布系统内部事件名（引擎只按订阅的主题字面量匹配，系统事件名无特殊含义，避免误用即可）
// ✗ 禁止：在事件回调内再 publish 同一主题造成风暴（引擎有并发上限兜底，但应避免）
```

***

## 八、错误处理边界

### 8.1 必须处理错误

```javascript
// ✓ 正确：所有外部调用都检查错误
function query() {
  var resp = engine.http.get("https://api.example.com/data");
  if (!resp || resp.error) {            // 网络错误：{status:0, body:"", error}
    console.warn("API 请求失败: " + (resp && resp.error));
    return { error: "请求失败" };
  }
  if (resp.status !== 200) {            // 业务状态码
    return { error: "HTTP 状态异常: " + resp.status };
  }
  try {
    return JSON.parse(resp.body);
  } catch (e) {
    return { error: "响应解析失败: " + e.message };
  }
}

// ✗ 禁止：不检查 resp.error/status 直接 JSON.parse
// ✗ 禁止：catch 后静默吞掉错误
```

### 8.2 生命周期函数必须安全

```javascript
function onLoad() {
  try {
    ensureConfigFile();
    registerTools();
  } catch (e) {
    console.error("初始化失败: " + e.message);   // 异常仅告警，不阻断加载
  }
}

function onUnload() {
  try {
    cleanup();
  } catch (e) {
    console.error("清理失败: " + e.message);
  }
}

function onConfigUpdate(scope, config, version) {
  try {
    applyConfig(config);
  } catch (e) {
    console.error("配置更新处理失败: " + e.message);
  }
}

// ✗ 禁止：生命周期函数抛出未捕获异常（onLoad 异常仅告警，但会留下半初始化状态）
```

***

## 九、代码质量边界

### 9.1 必须定义的生命周期函数

即使为空也应定义 `onLoad` 和 `onUnload`：

```javascript
function onLoad() { console.info("插件已加载"); }
function onUnload() {}
```

### 9.2 沙箱隔离与全局作用域

**每个插件运行在独立的 VM + 事件循环中，全局作用域是插件私有的**：不需要用 IIFE/命名空间防污染。需要遵守：

- **不要修改 `engine` 全局对象**（覆盖键会破坏本插件后续 API 调用，如 `engine.config = null`）；
- **不要依赖跨插件共享的全局状态**（不存在）；跨插件通信只有 `engine.call`（函数调用）与 `engine.event.publish/subscribe`（事件广播）两条通道；
- 内部逻辑建议组织在对象/命名空间里（编码规范，非安全要求）。

```javascript
// ✓ 正确：直接用插件自己的全局变量（隔离，不影响其他插件）
var myCounter = 0;
function inc() { return ++myCounter; }

// ✗ 禁止：engine = null; 或 engine.send = null;（破坏本插件 API）
```

### 9.3 日志使用规范

```javascript
// ✓ 正确：使用合适的日志级别
console.info("用户查询了天气: " + city);
console.warn("API 请求失败，使用缓存数据");
console.error("严重错误: " + error.message);
console.debug("调试信息: " + JSON.stringify(data));

// ✗ 禁止：循环里大量输出日志
// ✗ 禁止：日志中输出敏感信息（API Key、密码、token、私钥）
```

### 9.4 敏感信息管理

- API Key / 私钥等**只放 `config.yaml`**（或 `data/` 内受控文件），**不硬编码进 `execute.js`**——`execute.js` 的哈希是权限密钥，改一行代码整个权限密钥都要重签，且代码是分发主体；
- 日志、广播（`engine.signal`）、跨插件调用中**不得携带凭据**；
- `engine.crypto.ed25519Sign` 等需要的私钥从配置读取，不在代码里写死示例密钥。

***

## 十、安全检查清单

AI 生成插件后必须逐项检查：

### 文件结构检查

- [ ] 目录为单层结构，存在 `metadata.json` / `execute.js` / `permissions.key`？
- [ ] `metadata.json` 的 `tags` 包含 `LTP9`？`id` 反向域名、小写、连字符、与目录名一致？
- [ ] `version` 三段式、无 `v` 前缀？
- [ ] **没有** `plugin.json`？
- [ ] `permissions.key` 是对**当前** `execute.js` 签发的（修改代码后找作者重新签发过）？

### 权限检查

- [ ] 只申请了实际需要的 `allow-*` 权限？
- [ ] 权限名都在 10 个合法权限名内？
- [ ] 未在开发模式下依赖「自动全权限」（生产环境 `developer_mode=false` 会按密钥校验）？

### 代码检查

- [ ] 定义了 `onLoad` 和 `onUnload`（及需要时的 `onConfigUpdate`）？
- [ ] 没有使用不存在的 API（`yara.*`、`require`、`XMLHttpRequest`、`localStorage`、`process` 等）？
- [ ] 没有绕过沙箱的尝试（`eval`、`new Function`、原型链逃逸）？
- [ ] 所有外部调用（`engine.http`/`fetch`/`engine.llm`/`engine.send`/`engine.platform.sendCommand`）都有错误处理？
- [ ] 顶层只做注册，没有阻塞长任务？
- [ ] 没有路径遍历风险？没有用 `data/` 前缀导致双重嵌套？
- [ ] 日志/广播/跨插件调用中没有敏感信息？
- [ ] 没有循环刷屏/超长消息？
- [ ] 没有无限循环/递归？
- [ ] 二进制数据都走了 base64 包裹？
- [ ] 禁言/撤回等特权操作有插件内权限校验？

### 安全边界检查

- [ ] 只通过 `engine.*` + 受控全局与主程序交互？
- [ ] 没有尝试访问其他插件数据/主程序内部状态？
- [ ] 没有硬编码 API Key、私钥等凭据？
- [ ] 用户输入没有被直接拼进 URL 请求内网/本机？

***

## 十一、模板示例

以下是一个 AI 生成 LTP9 插件时应遵循的模板：

### 目录结构

```
plugins/com.example.my-plugin/
├── metadata.json
├── execute.js
└── permissions.key        # 权限密钥（随插件包由作者提供）
```

### metadata.json

```json
{
  "id": "com.example.my-plugin",
  "title": "示例插件",
  "author": "作者",
  "version": "1.0.0",
  "type": "tool",
  "description": "插件的简要描述",
  "tags": ["LTP9"]
}
```

### execute.js

```javascript
/**
 * 示例插件（LTP9）
 * 权限：allow-network（HTTP）、allow-send（发消息）
 */

// ===== 配置 =====

function getConfig() {
  try { return engine.config.getFile() || {}; }
  catch (e) { return {}; }
}

function ensureConfigFile() {
  var cfg = getConfig();
  if (cfg && Object.keys(cfg).length > 0) return cfg;
  engine.config.setFile({ plugin: { enabled: true } });
  return getConfig();
}

// ===== 业务逻辑 =====

function processRequest(input) {
  var resp = engine.http.get("https://api.example.com/process?q=" + engine.encoding.urlEncode(input));
  if (!resp || resp.error) return { error: "请求失败: " + (resp && resp.error) };
  if (resp.status !== 200) return { error: "HTTP " + resp.status };
  try { return JSON.parse(resp.body); }
  catch (e) { return { error: "解析失败: " + e.message }; }
}

// ===== 组件注册（顶层执行） =====

engine.command.register("mycmd", "^/mycmd\\s+(.+)", function(match, context) {
  var result = processRequest(match[1]);
  if (result.error) return result.error;
  var text = "结果: " + JSON.stringify(result);
  try { engine.send.text(context.groupId, text); } catch (e) {}
  return text;
});

engine.tool.register("my_lookup", {
  description: "查询示例服务并返回结构化结果",
  parameters: [
    { name: "input", type: "string", description: "查询内容", required: true }
  ]
}, function(params, context) {
  var result = processRequest(params.input);
  return result.error ? { error: result.error } : result;
});

// ===== 生命周期 =====

function onLoad() {
  ensureConfigFile();
  console.info("示例插件已加载");
}

function onUnload() {
  console.info("示例插件已卸载");
}
```

***

## 十二、常见违规示例

### 错误 1：残留 yara.* 旧 API

```javascript
// ❌ 错误（LTP3 废弃概念）
yara.logger.info("...");
yara.http.get(url);
yara.model.chat({ messages: msgs, taskType: "replyer" });
yara.hook.register("chat.receive.before_process", handler);

// ✓ 正确（LTP9）
console.info("...");
engine.http.get(url);
engine.llm.chat(msgs, { taskType: "replyer" });
// Hook 对应 LTP9 的消息管线事件：订阅 chat.receive.before_process / after_process 返回 {cancel:true} 拦截
engine.event.subscribe("chat.receive.before_process", function(ev) {
  if (应当沉默) return { cancel: true }; // 撤回：停止派发，不回复
  return {};
}, 0);
```

### 错误 2：顶层执行长任务导致加载超时

```javascript
// ❌ 错误：顶层做慢网络请求/大循环（30 秒加载预算被耗尽）
var data = engine.http.get("https://slow.example.com/big.json");

// ✓ 正确：顶层只注册，慢逻辑放回调
function loadBig() { return engine.http.get("https://slow.example.com/big.json"); }
engine.tool.register("big", { description: "..." }, function(params) { return loadBig(); });
```

### 错误 3：不检查 engine.file.read 的返回结构

```javascript
// ❌ 错误：read 返回的是 {success, text} 对象，不是字符串
var content = engine.file.read("a.txt");           // 拿到的是对象
use(content.length);                                // undefined

// ✓ 正确
var r = engine.file.read("a.txt");
var content = (r && r.success) ? String(r.text || "") : "";
use(content.length);
```

### 错误 4：路径带 data/ 前缀双重嵌套

```javascript
// ❌ 错误：engine.* 路径已相对 data/ 解析，再加前缀变 data/data/...
engine.image.loadValid("data/selfie.png");

// ✓ 正确
engine.image.loadValid("selfie.png");

// ✓ 配置文件例外：config.yaml 在插件根目录，用 engine.config 读写，与文件路径无关
```

### 错误 5：不处理 HTTP 错误

```javascript
// ❌ 错误
var resp = engine.http.get(url);
var data = JSON.parse(resp.body);   // resp.error 时 body 为空 / 非 2xx 时可能是错误页

// ✓ 正确
var resp = engine.http.get(url);
if (!resp || resp.error) { console.warn("请求失败: " + resp.error); return; }
if (resp.status !== 200) { console.warn("HTTP 状态异常: " + resp.status); return; }
var data = JSON.parse(resp.body);
```

### 错误 6：在循环中发送消息

```javascript
// ❌ 错误：可能导致刷屏
for (var i = 0; i < 100; i++) engine.send.text(target, "第 " + i + " 条消息");

// ✓ 正确：合并为一条消息
var parts = [];
for (var i = 0; i < 100; i++) parts.push("第 " + i + " 条数据");
engine.send.text(target, parts.join("\n"));
```

### 错误 7：特权命令不校验

```javascript
// ❌ 错误：无条件执行禁言/撤回
engine.platform.sendCommand("GROUP_BAN", { group_id: gid, qq_id: uid, duration: "60" });

// ✓ 正确：先做群组/操作者权限校验（参考 com.yaraflow.qingyan）
if (!isAllowedGroup(gid)) return "当前群组没有权限";
if (!isAllowedOperator(uid)) return "你没有操作权限";
var r = engine.platform.sendCommand("GROUP_BAN", { group_id: gid, qq_id: uid, duration: "60" });
if (!r || !r.success) return "操作失败: " + (r && r.error);
```

### 错误 8：忘记重新签发 permissions.key

```bash
# ❌ 错误：改完 execute.js 直接重启 —— 代码变了，旧密钥失效 → 插件零权限
# ✓ 正确：每次修改 execute.js 后，联系插件作者重新签发 permissions.key 并随插件包更新
```

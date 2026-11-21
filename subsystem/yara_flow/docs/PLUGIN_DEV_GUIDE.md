# YaraFlow 插件开发指南（LTP9 引擎版）

> 本文档面向 **LTP9 引擎**（`internal/plugin/ltp9`）的插件开发者。LTP9 是 YaraFlow 当前唯一的插件运行时：
> 每个插件是一个**独立目录**（`metadata.json` + `execute.js` + `permissions.key`），在**独立的 goja 沙箱 + 事件循环**中运行，
> 通过全局对象 `engine.*` 访问宿主能力。所有权限经 **permissions.key 代码哈希加密**校验，未授予的能力在 JS 中呈 `undefined`。
>
> 文档中所有 API 签名、返回结构与示例均与当前源码（LTP9 引擎）一一对应，示例代码取自仓库内真实插件
> `plugins/com.yaraflow.art`、`plugins/com.yaraflow.weather`、`plugins/com.yaraflow.qingyan`。

## 目录

1. [快速开始](#快速开始)
2. [包结构（metadata.json）](#包结构metadatajson)
3. [权限与 permissions.key](#权限与-permissionskey)
4. [配置（engine.config）](#配置engineconfig)
5. [完整 API 参考](#完整-api-参考)
6. [工具 (Tool) 开发](#工具-tool-开发)
7. [指令 (Command) 开发](#指令-command-开发)
8. [事件与插件间通信](#事件与插件间通信)
9. [生命周期](#生命周期)
10. [调试与日志](#调试与日志)
11. [从 LTP3 迁移指南](#从-ltp3-迁移指南)
12. [已知限制](#已知限制)
13. [常见问题](#常见问题)
14. [附录：API 速查表](#附录api-速查表)

***

## 快速开始

### 最小插件示例

**目录结构**（单层目录，无 `plugin.json`）：

```
plugins/com.example.hello/
├── metadata.json      # LTP9 标签清单（必需）
├── execute.js         # 插件主脚本（必需，固定文件名）
├── permissions.key    # 权限密钥（必需，随插件包由作者提供）
├── config.yaml        # 插件配置（可选，首次运行可自动生成）
└── data/              # 运行时数据目录（可选，engine.file 写入隔离区）
```

**metadata.json**：

```json
{
  "id": "com.example.hello",
  "title": "你好插件",
  "author": "YaraFlow",
  "version": "1.0.0",
  "type": "plugin",
  "description": "一个简单的 LTP9 示例插件",
  "tags": ["LTP9"]
}
```

**execute.js**：

```javascript
// 顶层执行：注册工具 / 订阅事件 / 导出函数 / 初始化（同步执行）
engine.tool.register("hello", {
  description: "打个招呼。当用户说你好、hello、hi 时调用。",
  parameters: [
    { name: "name", type: "string", description: "打招呼对象的名字", required: false }
  ]
}, function(params, context) {
  var name = (params && params.name) ? params.name : "世界";
  var groupId = context ? context.groupId : "";
  var r = engine.send.text(groupId, "你好呀，" + name + "！我是你好插件~");
  return r && r.success ? "已打招呼" : "发送失败: " + (r && r.error ? r.error : "未知错误");
});

// 生命周期：插件加载完成时调用
function onLoad() {
  console.info("你好插件已加载");
}

// 生命周期：插件卸载时调用
function onUnload() {
  console.info("你好插件已卸载");
}

// 生命周期：config.yaml 回写后触发（engine.config.setFile 调用后）
function onConfigUpdate(scope, config, version) {
  console.info("配置已更新: scope=" + scope + " version=" + version);
}
```

### 获取权限密钥

> 🔑 **权限密钥由插件作者生成，并随插件包（含 `permissions.key`）一起分发。**
> 插件使用者直接使用作者提供的插件包即可，**不需要自行生成密钥**；
> 缺少密钥 / 密钥失效 / 改了 execute.js 需要重新签发时，**联系插件作者**获取新密钥。

> ⚠️ **改过 execute.js 就必须让作者重新签发 permissions.key**：密钥与代码绑定，代码一变旧密钥即失效，生产模式下该插件权限会被全部拒绝。

### 加载与触发

- 插件放进 `plugins/` 目录（或配置的 `goja.script_path`）后，引擎启动时扫描加载，之后每 3 秒对账一次，目录变化自动热加载/卸载。
- 插件注册的工具由主程序模型池发现，LLM 在对话中自主决定是否调用；工具 handler 同步执行，返回值作为工具结果文本回给模型。
- 插件注册的命令经宿主命令处理器匹配后，以 `Command(pluginID, text, context)` 触发对应插件。
- 插件事件默认不参与主程序消息管线（见 [事件](#事件与插件间通信) 的已知限制）。

***

## 包结构（metadata.json）

LTP9 插件是**单层目录**，不再有 `plugin.json` 清单（LTP3 时代的 `plugin.json`、`index.js`、`main` 字段均已废弃）。
引擎按目录下的 `metadata.json` 中 `tags` 含 `"LTP9"` 识别插件，目录名即插件目录名（`id` 为空时用目录名兜底）。

### metadata.json 字段

| 字段 | 类型 | 必需 | 说明 |
|------|------|------|------|
| `id` | string | 是 | 插件唯一 ID（建议 `com.xxx.yyy` 反域名格式）。为空时用目录名 |
| `title` | string | 是 | 插件显示名（前端列表 / 日志使用） |
| `author` | string | 否 | 作者名 |
| `version` | string | 否 | 版本号（如 `1.0.0`） |
| `type` | string | 否 | 插件类型，惯例填 `"plugin"` |
| `description` | string | 否 | 插件描述 |
| `tags` | string[] | 是 | **必须含 `"LTP9"`**（引擎以此识别）；`"Mini-LTP"`/`"Node-LTP"` 标签表示前端智能体包（不参与本引擎加载） |
| `icon` | string | 否 | 图标路径（如 `icon.svg`） |

以 `plugins/com.yaraflow.art/metadata.json` 为真实范例：

```json
{
  "id": "com.yaraflow.art",
  "title": "绘画",
  "author": "YaraFlow",
  "version": "1.0.0",
  "type": "plugin",
  "description": "根据聊天内容自主画图并发送到群聊。支持多个绘图后端切换、自我形象图生图（画自己）、引用聊天图片做参考图生图、每日次数上限零点自动重置。",
  "tags": ["LTP9"]
}
```

### 目录内其他文件

| 文件 | 必需 | 说明 |
|------|------|------|
| `execute.js` | 是 | 插件主脚本（固定文件名）。顶层执行注册组件，之后按生命周期回调 |
| `permissions.key` | 是 | 权限密钥（**由插件作者生成并随插件包分发**，见『获取权限密钥』章节） |
| `config.yaml` | 否 | 插件配置（引擎启动时读取解析；缺失时插件自行生成，见配置章节） |
| `data/` | 否 | 运行时数据目录。`engine.file` / `engine.image` 的**所有路径都相对此目录解析**，写入隔离，哈希校验时跳过 |
| `icon.svg` 等 | 否 | 前端展示资源 |

***

## 权限与 permissions.key

插件的 `engine.*` 能力按 `permissions.key` 中的 `allow-*` 权限门控：**未纳入的权限对应方法不会注入**（JS 中呈 `undefined`），脚本顶层调用即抛 `TypeError`。
`permissions.key` 由插件作者随插件包提供，与 `execute.js` 绑定（见[获取权限密钥](#获取权限密钥)）。

### 权限全集（10 项）

| 权限名 | 注入的 engine.* 能力 |
|--------|----------------------|
| `allow-file` | `engine.file`（read/write/delete）、`engine.image`（loadValid；下载另需 allow-network） |
| `allow-network` | `engine.http`、`engine.network`、全局 `fetch`、全局 `WebSocket` |
| `allow-agent` | `engine.llm`（chat/embed/模型池查询）、`engine.tool`（register/getDefinitions）、`engine.agent` |
| `allow-send` | `engine.send`（text/image/hybrid）、`engine.platform`（getName/getGroupId/lookupUser/sendCommand） |
| `allow-signal` | `engine.signal`（all/target）、`engine.frontEvent`（signal.subscribe/unsubscribe） |
| `allow-certificate` | `engine.crypto`（JWT/摘要/HMAC/Ed25519）、`engine.encoder`/`engine.decoder` |
| `allow-call` | `engine.call`（跨包函数调用） |
| `allow-memory` | `engine.memory`（store/search）、`engine.emoji`（search/store/random） |
| `allow-database` | `engine.database`（query/exec） |
| `allow-socket` | `engine.ws`（expose/publish） |

**常驻基础能力（不参与 allow-* 开关，始终注入）**：`engine.config`、`engine.event`、`engine.time`、`engine.sleep`、`engine.encoding`、`engine.command`、`engine.async`、`engine.export`、全局 `console`。

### 密钥签发与失效

`permissions.key` 由**插件作者**用其密钥工具按 `execute.js` 内容签发，并随插件包分发；**改过 `execute.js` 必须让作者重新签发**。

`permissions.key` 与 `execute.js` 内容强绑定。**任何对 execute.js 的修改**都会使旧密钥无法解密。
此时插件**仍会加载**（加载不失败），但权限清单为空 → 所有 `allow-*` 能力不注入：
调用 `engine.send.*` / `engine.http.*` 等会得到 `TypeError: engine.send is undefined`。
引擎日志（Warn 级）会输出：

```
插件权限密钥解码失败，已拒绝全部权限
```

另外两种降级情况：

- `permissions.key` 文件缺失 → 按无权限加载，日志：
  `插件缺少权限密钥文件，按无权限加载（仅保留基础 engine API）`
- 解出的权限名不在允许集合内 → 该项被跳过，日志：`插件权限密钥解出非法权限名`

### 开发模式

宿主可配置 `goja.developer_mode: true`（`config.yaml` 的 `goja` 段，见 `cmd/agent/main.go`）开启开发模式：
**跳过权限密钥校验，默认授予全部 allow-* 权限**。开发阶段调试便捷，生产环境请关闭。

***

## 配置（engine.config）

插件配置存放在插件根目录的 `config.yaml`，引擎加载时读取并解析为对象（解析失败仅告警，不阻断加载）。

### engine.config.getFile()

```javascript
// 签名：engine.config.getFile() → object
// 返回：config.yaml 解析后的对象；无配置或解析失败时为空对象
var config = engine.config.getFile();
var apiKey = config.api ? config.api.key : "";
```

### engine.config.setFile(对象)

```javascript
// 签名：engine.config.setFile(对象) → 无返回值
// 行为：1) 内存中替换配置对象；2) 把对象序列化为 YAML 回写插件根目录 config.yaml；
//       3) 触发生命周期回调 onConfigUpdate("plugin", config, "")
```

> ⚠️ `setFile` **只接收 JS 对象**，不接收 YAML 字符串。想以 YAML 文本方式写配置请用
> `engine.file.write("config.yaml", yaml字符串)`（见 weather 插件范例）。

### engine.config.registerSchema(配置声明) —— 让 WebUI 渲染你的配置

插件**自己负责**配置项的中文名/说明/类型：在 execute.js 顶层调用 `registerSchema` 声明各配置节与字段，
宿主 WebUI 的插件配置页会据此渲染可视化表单（中文名、类型控件、说明文案）。
**宿主不做任何翻译**——未声明的配置项由宿主按值自动推断类型并显示原 key。

```javascript
engine.config.registerSchema([
  {
    name: "components",
    label: "组件开关",                 // 节的中文名
    order: 1,                          // 展示顺序（小者在前）
    fields: [
      { name: "enable_silence_tool", label: "启用沉默工具", type: "boolean",
        description: "是否允许 LLM 通过 set_silence 工具自主进入沉默" }
    ]
  }
]);
```

- `type` 可选值：`boolean` / `integer` / `number` / `string` / `array` / `object`；省略时按默认值推断。
- `object` 类型（键值映射）可额外声明 `template`：它是一个对象，用来描述"新增条目"应有的字段。
  WebUI 点"添加条目"时会按它铺开一套字段，而不是只给一个空的键值对：

  ```javascript
  { name: "some_mapping", label: "某个映射", type: "object",
    template: { field_a: "", field_b: 0, field_c: "" } }   // 字段名与默认值由插件自定
  ```

  要点：
  - `template` 只管新增条目，不影响已有配置；`template` 的键就是新增条目的字段名，字段数量不限，值类型决定子字段控件（数字 → 数字框，其余 → 输入框）。
  - 同一节里有多个 `object` 字段时，各自声明自己的 `template`，互不影响。
  - `template` 只来自插件声明，宿主**不会**从 `config.yaml` 里的真实数据推断，所以不用担心把别人的真实配置当模板抄进新条目。
- 节名与 `config.yaml` 顶层 key 对应；`plugin` 节字段会并入 WebUI 的"插件设置"总开关区（`enabled` 由总开关管理，无需声明）。
- 建议所有用户可见配置文本使用简体中文（对齐 MaiBot 插件生态的约定：中文由插件作者维护，宿主只做通用渲染）。

### 首次无配置时的默认生成（推荐写法）

参考 `plugins/com.yaraflow.art/execute.js`：顶层定义 `DEFAULT_CONFIG` 对象，`ensureConfigFile()` 检测到配置为空时 `setFile(DEFAULT_CONFIG)` 自动生成：

```javascript
var DEFAULT_CONFIG = {
  plugin: { enabled: true },
  models: {
    default_model_id: "model1",
    backends: {
      model1: {
        name: "可图 Kolors",
        base_url: "https://api.siliconflow.cn/v1",
        api_key: "your-api-key-here",
        model: "Kwai-Kolors/Kolors"
      }
    }
  },
  limits: { daily_max: 20 }
};

function ensureConfigFile() {
  try {
    var config = engine.config.getFile();
    if (config && Object.keys(config).length > 0) return config;
  } catch (e) {}
  console.info("绘画插件: 配置文件不存在，自动生成默认配置");
  try {
    engine.config.setFile(DEFAULT_CONFIG);
  } catch (e) {
    console.error("无法生成配置文件: " + e.message);
  }
  return engine.config.getFile();
}

function getConfigValue(path, defaultValue) {
  var config = ensureConfigFile();
  var keys = path.split(".");
  var val = config;
  for (var i = 0; i < keys.length; i++) {
    if (val === null || val === undefined || typeof val !== "object") return defaultValue;
    val = val[keys[i]];
  }
  return (val !== undefined && val !== null) ? val : defaultValue;
}
```

**配置迁移**（weather 插件范例）：检测到缺少新版字段时，先备份旧配置再写默认配置，合并用户已有项后 `setFile` 回写。注意判断字段要用 `=== undefined` 而不是 `!值`，避免空字符串合法值导致每次加载都误判迁移、形成"迁移→重载→再迁移"死循环。

### onConfigUpdate(scope, config, version)

```javascript
function onConfigUpdate(scope, config, version) {
  // scope: 固定 "plugin"
  // config: 回写后的配置对象
  // version: 空字符串 ""
  // 典型用途：配置变化后重新注册/注销工具（见 art 的 layer_split 条件注册）
}
```

> 该回调由 `setFile` 以 fire-and-forget 方式派发，入场即返回，不阻塞调用方。

***

## 完整 API 参考

> **全局约定**：
> - 所有 API 为**同步阻塞**调用，返回普通对象（非 Promise）。需要异步等待时用 `engine.sleep` 轮询。
> - 通用返回结构 `rwResult`：`{ success: bool, text?: string, error?: string, tool_calls?: [...] }`（JSON 小写字段名）。
> - 图片一律以 **base64 字符串**传递；二进制数据经 Go→JS 字符串转换会损坏，**图片校验/转 base64 必须走 `engine.image`（Go 侧按真实字节校验）**。
> - 文件路径（`engine.file` / `engine.image` / `engine.http.download`）**均相对插件 `data/` 目录**解析，配置里的 `"data/..."` 前缀需去掉（否则会双重嵌套成 `data/data/...`）。

### 6.1 时间与休眠

| API | 签名 | 返回 |
|-----|------|------|
| `engine.time.now()` | `() → int64` | 当前 Unix 时间戳（秒） |
| `engine.time.nowMs()` | `() → int64` | 当前 Unix 时间戳（毫秒） |
| `engine.sleep(ms)` | `(ms: number)` | 无返回，同步阻塞指定毫秒 |

```javascript
var now = engine.time.now();        // 秒
var nowMs = engine.time.nowMs();    // 毫秒

// 同步轮询等待（参考 art 的魔搭任务轮询）
engine.sleep(5000);
```

- 日期格式化引擎不提供，需 JS 自行实现。参考 art 插件的 `today()`：

```javascript
function today() {
  var d = new Date(engine.time.now() * 1000);
  var y = d.getFullYear();
  var m = d.getMonth() + 1;
  var day = d.getDate();
  return y + "-" + (m < 10 ? "0" + m : m) + "-" + (day < 10 ? "0" + day : day);
}
```

- 插件事件循环（goja_nodejs）自带 `setTimeout` / `setInterval` 定时器，回调异步排在插件自己的循环上。
  但宿主对命令/工具的调用是**同步阻塞**的，同步调用期间定时器回调不会被调度；需要"等待一段时间"请用 `engine.sleep`。

### 6.2 日志与调试（console）

沙箱注入全局 `console`，输出路由到引擎日志（zap logger），带 `[console.xxx]` 前缀：

| API | 日志级别 |
|-----|----------|
| `console.log(...)` / `console.info(...)` | Info |
| `console.debug(...)` | Info |
| `console.warn(...)` | Warn |
| `console.error(...)` | Error |

```javascript
console.info("绘画插件: 提示词优化完成: " + content);
console.warn("天气查询: 和风天气失败，回退到 Open-Meteo");
console.error("绘图出现错误: " + errMsg);
```

### 6.3 配置（engine.config）

见 [配置（engine.config）](#配置engineconfig) 章节。

| API | 签名 | 返回 |
|-----|------|------|
| `engine.config.getFile()` | `() → object` | 解析后的配置对象 |
| `engine.config.setFile(v)` | `(v: object)` | 无返回；回写 config.yaml 并触发 `onConfigUpdate` |
| `engine.config.registerSchema(sections)` | `(sections: array)` | 声明配置节/字段的中文名、类型、说明（供 WebUI 渲染，见 [配置章节](#配置engineconfig)） |

### 6.4 文件（engine.file，allow-file）

所有路径相对插件 `data/` 目录解析，越界路径（`..`、绝对路径、盘符/UNC 前缀）直接拒绝。

| API | 签名 | 返回 |
|-----|------|------|
| `engine.file.read(path)` | `(path: string)` | `{success, text}`（成功）或 `{success:false, error}` |
| `engine.file.write(path, data)` | `(path, data: string)` | `{success:true}` 或 `{success:false, error}` |
| `engine.file.delete(path)` | `(path: string)` | `{success:true}` 或 `{success:false, error}` |

> ⚠️ `read` 返回的是 **`{success, text}` 对象，不是裸字符串**！取内容用 `r.text`。

```javascript
// 写
var wr = engine.file.write("daily_count.json", JSON.stringify(record));
if (!wr.success) console.error("写入失败: " + wr.error);

// 读（注意解包 .text）
var r = engine.file.read("daily_count.json");
var raw = (r && r.success) ? String(r.text || "") : "";
var data = raw ? JSON.parse(raw) : { date: "", count: 0 };

// 删
engine.file.delete("tmp.bin");
```

### 6.5 图片（engine.image，allow-file；下载另需 allow-network）

图片的**校验与 base64 转换在 Go 侧完成**（按真实字节检查 magic：PNG/JPEG/GIF/WebP/BMP），
不要用 `engine.file.read` 读图片再自行 base64（二进制经 JS 字符串会损坏）。

| API | 签名 | 返回 |
|-----|------|------|
| `engine.image.loadValid(path)` | `(path: string)` | `{success:true, text: base64}` 或 `{success:false, error}` |
| `engine.image.download(url, fileName)` | `(url, fileName: string)` | 下载到 `data/`，校验 magic 后 `{success:true, text: base64}` 或 `{success:false, error}` |

```javascript
// 读取本地图片（路径相对 data/；配置里的 "data/" 前缀要去掉）
function stripDataPrefix(path) {
  return String(path || "").replace(/^data[\/\\]/, "");
}
var path = stripDataPrefix(getConfigValue("selfie.image_path", "data/selfie.png"));
var r = engine.image.loadValid(path);
var b64 = (r && r.success && r.text) ? r.text : null;

// 下载网络图片（自动保存到 data/ 并返回 base64；下载失败/非图片返回 {success:false}）
var dl = engine.image.download(url, "ref_1.png");
if (dl && dl.success && dl.text) {
  return dl.text; // base64，可直接用于 engine.send.image / engine.http.post
}
```

### 6.6 HTTP（engine.http，allow-network）

同步阻塞，返回普通对象。**无异步超时参数**（引擎内置超时见下）。

| API | 签名 | 返回 |
|-----|------|------|
| `engine.http.get(url, headers?)` | `(url: string, headers?: object)` | `{status, body}` 或 `{status:0, body:"", error}` |
| `engine.http.post(url, body, headers?)` | `(url, body: string, headers?: object)` | 同上 |
| `engine.http.download(url, savePath?)` | `(url, savePath?: string)` | 保存到 `data/`，`{success:true, path, size}` 或 `{success:false, error}` |

```javascript
// GET
var resp = engine.http.get("https://api.open-meteo.com/v1/forecast?latitude=39.9&longitude=116.4");
if (resp.error) { console.error("请求失败: " + resp.error); }
if (resp.status !== 200) { console.error("状态码: " + resp.status); }
var data = JSON.parse(resp.body);

// POST（headers 为普通对象；示例参考 art 的 buildAuthHeaders）
var resp2 = engine.http.post(endpoint, JSON.stringify(payload), {
  "Content-Type": "application/json",
  "Authorization": "Bearer " + apiKey
});

// 下载二进制文件（savePath 相对 data/；留空按 URL 末段命名，非法则 download.bin）
var dl = engine.http.download("https://example.com/a.png", "ref_1.png");
// → { success:true, path:"ref_1.png", size:12345 }
```

> - **图片下载优先 `engine.image.download`**（Go 侧校验 + 直接得 base64）；`engine.http.download` 不校验内容类型。
> - 引擎内置 HTTP 超时 150 秒（`fetchTimeout`）；TLS 默认校验服务端证书（`ltp9.InsecureTLS` 置 true 才跳过，当前宿主未接线）。

### 6.7 全局 fetch / WebSocket（allow-network）

沙箱还提供标准形态的网络能力（同为 allow-network 门控）：

**fetch**：`fetch(url, init?) → Promise<Response>`，`init` 支持 `method` / `body` / `headers` / `timeout`(秒) / `redirect:"manual"`。
`Response` 对象：`status` / `statusText` / `ok` / `url` / `redirected` / `headers`（`get`/`has`/`entries`/`raw`，小写键）/ `text()` / `json()` / `arrayBuffer()`。

```javascript
var resp = await fetch("https://api.example.com/data", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ q: "天气" }) });
var data = await resp.json();
```

**WebSocket 客户端**：`new WebSocket(url)`，属性 `readyState`（`CONNECTING`/`OPEN`/`CLOSING`/`CLOSED`），
事件回调 `onopen` / `onmessage`（事件对象含 `data`）/ `onerror`（含 `error`）/ `onclose`，方法 `send(text)` / `close()`。
回调经 `RunOnLoop` 排到插件自己的事件循环线程执行，保证 goja 线程安全。

### 6.8 网络（engine.network，allow-network）

裸 TCP/UDP/DNS（同步阻塞模型，覆盖 WebSocket 替代不了的非 HTTP 场景）。**套接字支持二进制收发**：`send` 接受整数数组 / Uint8Array / ArrayBuffer / 字符串，`receive` 返回字节整数数组，另有 `receiveString` 按文本读取。

| API | 签名 | 返回 |
|-----|------|------|
| `engine.network.resolveDNS(host, timeoutSec?)` | `(host: string, timeoutSec?: number)` | `{success, addresses: string[]}` 或 `{success:false, error}` |
| `engine.network.resolveSRV(service, proto, host, timeoutSec?)` | `(s, p, h: string, t?: number)` | `{success, targets: [{target, port}]}` 或 `{success:false, error}` |
| `engine.network.tcpConnect(host, port, timeoutSec?)` | `(host: string, port: number, t?: number)` | 套接字对象或 `{success:false, error}` |
| `engine.network.udpConnect(host, port, timeoutSec?)` | 同上 | 已连接 UDP 套接字 |
| `engine.network.udpListen(host, port)` | `(host: string, port: number)` | UDP 监听套接字 |

套接字对象方法（`netSockObject`）：

| 方法 | 签名 | 返回 |
|------|------|------|
| `sock.send(data)` | `(data: string\|int[]\|Uint8Array\|ArrayBuffer)` | `{success:true}` 或 `{success:false, error}`（原始字节直接写入连接） |
| `sock.receive(timeoutSec?)` | `(t?: number)` | `{success:true, data: number[], host?, port?}` 或 `{success:false, error}`（默认超时 5 秒；data 为字节整数数组，UDP 监听场景带 host/port） |
| `sock.receiveString(timeoutSec?)` | `(t?: number)` | `{success:true, data: string}` 或 `{success:false, error}`（与 receive 同源，只把字节按 UTF-8 转字符串） |
| `sock.sendTo(host, port, data)` | `(host: string, port: number, data: string\|int[]\|Uint8Array\|ArrayBuffer)` | UDP 未连接监听场景向指定目标发送（字节写入） |
| `sock.close()` | `()` | `{success:true}` |

### 6.9 LLM（engine.llm，allow-agent）

| API | 签名 | 返回 |
|-----|------|------|
| `engine.llm.chat(messages, opts?)` | `(messages: array, opts?: object)` | `{success:true, text}`（模型走 tool_calls 时含 `tool_calls`）或 `{success:false, error}` |
| `engine.llm.embed(input, opts?)` | `(input: string\|string[], opts?: object)` | 单条 `{success:true, embedding: number[]}`；多条 `{success:true, embeddings: number[][]}` |
| `engine.llm.vision(opts)` | `(opts: { images: string[], prompt: string, taskType?: string })` | `{success:true, text}` 或 `{success:false, error}`；`images` 为 base64（可带 data URI），走 `vlm` 池，最多 6 张 |
| `engine.llm.chatWithTools(opts)` | `(opts: object)` | 等价 `chat`，`opts.messages` 必填 |
| `engine.llm.chatWithConfig(opts)` | `(opts: object)` | 等价 `chat`，可传 `taskType/groupId/selectionStrategy/model` 等 |
| `engine.llm.getConfig(taskType)` | `(taskType: string)` | 某任务的模型池配置 |
| `engine.llm.getAllConfigs()` | `()` | 全部任务模型池配置 |
| `engine.llm.listTasks()` | `()` | 任务列表 |
| `engine.llm.getAvailableModels()` | `()` | 可用模型列表 |
| `engine.llm.getCallRecords(n)` | `(n: number)` | 最近 n 条调用记录 |
| `engine.llm.getCircuitBreakers()` | `()` | 熔断器状态 |

`chat` 的 `opts` 支持字段：

| 字段 | 说明 |
|------|------|
| `taskType` | 任务类型（`"tool_use"` / `"replyer"` / `"planner"` / `"vlm"` / `"voice"` / `"embedding"`），路由主程序模型池选择模型 |
| `baseUrl` / `apiKey` / `model` | 显式指定模型后端直连（三字段同时给出时优先于模型池） |
| `temperature` / `max_tokens` | 采样参数 |
| `system` | 系统提示词（前置为一条 system 消息，不改动原 messages） |
| `tools` | 函数/工具定义数组（AtoA 智能体给模型接头用） |

路由顺序：宿主注入的模型池 invoker（YaraFlow 主程序已注入）→ 内置模型池（`taskType`）→ 默认单模型直读。

```javascript
// 提示词优化（art 范例：taskType 走主程序模型池的 tool_use 任务）
var resp = engine.llm.chat([
  { role: "system", content: systemPrompt },
  { role: "user", content: userPrompt }
], { taskType: "tool_use" });
var content = (resp && resp.success && resp.text) ? resp.text : "";
if (!content) { console.warn("提示词优化返回为空，降级使用原始描述"); }

// 嵌入
var emb = engine.llm.embed("要嵌入的文本");
// → { success:true, embedding:[0.001, ...] }

// 识图：把图片交给 vlm 模型池分析（images 为 base64 数组，可带 data URI 前缀）
var look = engine.llm.vision({
  images: [b64],
  prompt: "用英文标签描述这张图的人物、服装、构图、光线和画风",
  taskType: "vlm"
});
// → { success:true, text:"..." } 或 { success:false, error }
```

### 6.10 发送（engine.send，allow-send）

| API | 签名 | 返回 |
|-----|------|------|
| `engine.send.text(target, text)` | `(target: string, text: string)` | `{success:true}` 或 `{success:false, error}` |
| `engine.send.image(target, b64)` | `(target: string, b64: string)` | 同上（b64 为图片 base64） |
| `engine.send.hybrid(target, segs)` | `(target: string, segs: array)` | 同上（图文混合分段） |

- `target` 为**群 ID**，来自工具 handler 的 `context.groupId`。
- hybrid 分段约定：图片段 `{ type:"image", content:b64 }`（兼容 `{type:"image", image:b64}` 写法），文本段 `{ type:"text", content:"..." }`。
- 宿主把 `engine.send` 组装成平台消息透传发送通道（`SetTransport` → `SetSendInvoker`）；通道未注入时返回 `{success:false, error:"未注入发送通道"}`。
- 经验：单条 hybrid 消息不要超过 8 张图（平台单条消息图片数上限，见 art 拆图分批发消息）。

```javascript
// 纯文本
var r = engine.send.text(groupId, "已成功撤回消息");
if (!r || !r.success) console.error("发送失败: " + (r && r.error));

// 图片（base64）
var sr = engine.send.image(groupId, b64);

// 图文混合
var segs = [
  { type: "text", content: "已拆出底图 + 3 个图层：" },
  { type: "image", content: base64_1 },
  { type: "image", content: base64_2 }
];
var r2 = engine.send.hybrid(groupId, segs);
```

### 6.11 平台（engine.platform，allow-send）

| API | 签名 | 返回 |
|-----|------|------|
| `engine.platform.getName()` | `()` | 平台名（如 `"qq"`） |
| `engine.platform.getGroupId()` | `()` | 当前群 ID（宿主未注入时为空串） |
| `engine.platform.lookupUser(groupId, name)` | `(groupId, name: string)` | 按昵称解析用户 ID（优先数据库，未命中回退内存成员缓存） |
| `engine.platform.sendCommand(command, args)` | `(command: string, args: object)` | `{success:true}` 或 `{success:false, error}` |

`sendCommand` 支持的平台命令（宿主 `InjectLTPPlatformResolver` 委托平台驱动执行）：

| 命令 | args |
|------|------|
| `GROUP_BAN`（禁言） | `{ group_id, qq_id, duration }` |
| `DELETE_MSG`（撤回） | `{ group_id, message_id }` |

```javascript
// 禁言（qingyan 范例）
var banResult = engine.platform.sendCommand("GROUP_BAN", {
  group_id: groupId,
  qq_id: userId,
  duration: String(durationInt)
});
if (!banResult || !banResult.success) {
  return "禁言命令执行失败: " + (banResult && banResult.error ? banResult.error : "平台命令发送失败");
}

// 撤回（qingyan 范例）
var result = engine.platform.sendCommand("DELETE_MSG", {
  group_id: groupId,
  message_id: messageId
});

// 解析用户 ID
var userId = String(engine.platform.lookupUser(groupId, displayName) || "");
```

> 平台解析器未注入时（宿主未初始化平台驱动），`engine.platform.*` 统一返回 `{success:false, error:"未接入平台（宿主未注入 platformResolver）"}`（`getName` 例外回退 `"qq"`）。

### 6.12 工具（engine.tool，allow-agent）

```javascript
// 签名：engine.tool.register(name, definition, handler) → {success:true} 或 {success:false, error}
engine.tool.register("get_weather", {
  description: "查询指定城市的实时天气和未来2天预报。支持中文城市名，如'北京'、'上海'。",
  parameters: [
    { name: "city", type: "string", description: "城市名称", required: true }
  ]
}, function(params, context) {
  // params:  工具参数对象（LLM 按 parameters 定义填充）
  // context: 宿主注入的调用上下文（见下）
  var city = params.city;
  var result = getWeather(city);
  if (result.error) return { error: result.error };
  return result;   // 返回对象/字符串，宿主以 fmt.Sprintf("%v", ...) 转成文本回给模型
});
```

**工具定义只读取 `description` + `parameters` 两个字段**，其余字段忽略；`parameters` 为数组，元素建议
`{ name, type, description, required }`（原样透传给 LLM）。

**context 字段清单**（宿主 `buildToolContextForMsg` 构造，`internal/processor/tool/execute_plugin.go`）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `sessionId` | string | 会话 ID |
| `platform` | string | 平台名（如 `qq`） |
| `groupId` | string | 群 ID（发送目标） |
| `userId` | string | 发送者 ID |
| `senderName` | string | 发送者昵称 |
| `messageId` | string | 当前消息 ID |
| `replyMessageId` | string | 被回复的消息 ID（可作撤回目标） |
| `messageIDMapping` | object | 短 ID → 真实消息 ID 映射（`{ "m1": "真实id", ... }`，撤回用） |
| `image_urls` | string[] | 会话内图片 URL 列表（`[图片1]` 对应 `image_urls[0]`） |
| `image_descriptions` | string[] | 图片描述列表（`[图片N：描述]` 中的描述，免重新识别） |
| `isGroup` | bool | 是否群聊 |

```javascript
// context 典型用法（art）
var groupId = (context && context.groupId) ? context.groupId : "";
var imageUrls = (context && context.image_urls) ? context.image_urls : [];
var imageDescs = (context && context.image_descriptions) ? context.image_descriptions : [];
// 参考图：聊天记录 [图片1] → imageUrls[0] → engine.image.download 得到 base64

// context 典型用法（qingyan 撤回：短ID映射 + 被回复消息兜底）
var realID = context.messageIDMapping[messageId];
if (realID) messageId = realID;
if (!messageId && context.replyMessageId) messageId = context.replyMessageId;
```

**其他要点**：

- 工具执行是**同步**的，handler 返回字符串文本（或对象，宿主字符串化）。
- 同名注册**覆盖**旧工具（可安全重复注册）。
- **条件注册**：可以在 `onLoad`/`onConfigUpdate` 里按配置决定是否注册（art 的拆图工具仅在配置含火山方舟 Seedream 5.0 pro 后端时注册）。
- `engine.tool.getDefinitions()` 返回已注册工具定义数组（`{name, description, parameters?}`），供自查。
- 宿主侧：工具定义经 `PluginToolDefs()` 汇总后交给 LLM 工具系统发现调用；`FindPluginByToolName` 按工具名定位插件。

### 6.13 指令（engine.command，常驻）

```javascript
// 签名：engine.command.register(name, pattern, handler, options?) → {success:true} 或 {success:false, error}
engine.command.register("qy", "^/qy\\s+(?P<target>\\S+)\\s+(?P<duration>\\d+)(?:\\s+(?P<reason>.+))?$", function(match, context) {
  // match:   捕获组数组（match[0] 完整匹配文本，match[1..n] 各分组）
  //          命名分组可经 match.groups 对象访问，如 match.groups.target / match.groups.duration
  // context: 触发上下文（platform / groupId / match）
  var target = match.groups.target;
  var duration = match.groups.duration;
  var reason = match.groups.reason || "管理员操作";
  return executeMute(target, duration, reason, context.groupId);
}, { aliases: ["qy1", "禁言"] });
```

| 参数 | 说明 |
|------|------|
| `name` | 指令名（唯一），同时作为精确匹配的触发词（如 `/qy` 或 `禁言`） |
| `pattern` | 正则模式；支持 `/regex/` 分隔符写法（`/.../` 会被剥离）或裸正则（`^/qy...`）；**留空则仅按指令名/别名精确匹配**，不参与正则回退 |
| `handler` | `(match, context)` 处理器，返回结果文本 |
| `options.aliases` | 别名数组（string[]），别名与指令名等同参与精确匹配 |

**触发路径**：宿主命令处理器按注册的模式匹配到指令后，经 `ExecuteCommand` → `ltp9.Command(pluginID, text, context)` 派发到对应插件；
引擎先精确匹配指令名/别名，再按注册正则逐一匹配首条命中，命中即调用 handler。`CommandAll` 可向全部插件派发。

### 6.14 事件（engine.event，常驻）

```javascript
// 订阅：返回订阅 id（供 unsubscribe 精确退订）
var id = engine.event.subscribe("weather.query", function(event) {
  // event: { type: topic, payload: 载荷 }
  var p = event.payload || {};
  var result = getWeather(p.city);
  engine.signal.all({ topic: "weather.query", result: result });
  return result;
}, 0 /* priority，0 最高，可省略 */);

// 退订
engine.event.unsubscribe("weather.query", id);

// 发布：异步分发给其它插件的订阅器 + 转发宿主 outbound；跳过发起插件自身订阅器（防自锁自循环）
engine.event.publish("my.topic", { foo: 1 });
```

**回调返回值可控制事件流**（`fireEvent` 契约，按优先级排序后逐订阅器派发）：

| 返回值 | 效果 |
|--------|------|
| `{ intercept: true }` | 拦截：事件已被消费，短路**该插件内**后续订阅器（宿主 Emit 汇总中标记 `intercepted`，不阻断其它插件） |
| `{ modifiedData: X }` | 改写：用 X 替换事件负载，供后续订阅器读取（含其余插件；宿主侧还会汇总到 EmitResult.Data） |
| `{ cancel: true }` | 撤回：停止派发，事件不再向后续插件扩散（全局停止） |
| `{ return: X }` | 回传业务结果给事件发起方（宿主 Go 层 EmitResult.Return 消费） |

**优先级**：`priority` 0 最高，越小越先执行；未设置优先级的订阅排在所有设置者之后（保持时间顺序）。

**消息管线事件已桥接**：宿主主程序已把消息管线关键节点转发到 `ltp9.Emit`（`BridgeMessageEvent`）。插件可订阅
`chat.receive.before_process` / `chat.receive.after_process` 并返回 `{cancel:true}` 拦截回复、`{modifiedData:X}` 改写负载
（详见「已知限制」章节中已适配项说明）。

### 6.15 广播与前端事件（engine.signal / engine.frontEvent，allow-signal）

```javascript
// 向所有插件的 frontEvent.signal 订阅器 + 宿主 outbound 广播（__all__）
engine.signal.all({ topic: "weather.query", result: result });

// 只发给指定插件 ID
engine.signal.target("com.yaraflow.weather", payload);

// 接收端（前端/其它 Go 客户端消费的广播通道）
var sid = engine.frontEvent.signal.subscribe(function(payload) {
  console.info("收到广播: " + JSON.stringify(payload));
});
engine.frontEvent.signal.unsubscribe(sid);
```

### 6.16 跨包调用（engine.export / engine.call / engine.agent）

```javascript
// 被调用方：导出函数（常驻能力）
engine.export("translate", function(text, toLang) {
  return "翻译结果";
});

// 调用方（allow-call）：
var handle = engine.call("com.example.translator");
var out = handle.run("translate", ["你好", "en"]);
// 目标插件不存在或未导出 → "xxx 包拒绝响应"

// 前端智能体（allow-agent）：把 appID + 自然语言指令转交 Mini-LTP / Node-LTP 包执行
var agent = engine.agent("com.example.agent");
var text = agent.run("帮我查一下今天的天气");
// 未注入 → "xxx 包拒绝响应"
```

### 6.17 编解码（engine.encoding，常驻）

| API | 签名 | 返回 |
|-----|------|------|
| `engine.encoding.base64Encode(data)` | `(data: string) → string` | base64 编码 |
| `engine.encoding.base64Decode(s)` | `(s: string) → string`（失败抛错） | base64 解码 |
| `engine.encoding.hexEncode(data)` / `hexDecode(s)` | 同上 | hex 编解码 |
| `engine.encoding.urlEncode(s)` / `urlDecode(s)` | 同上 | URL 编解码（QueryEscape 语义） |
| `engine.encoding.utf8Encode(s)` / `utf8Decode(v)` | `utf8Encode: (s: string) → number[]`；`utf8Decode: (number[]\|Uint8Array\|ArrayBuffer\|string) → string` | UTF-8 编码成字节整数数组 / 解码回文本（供二进制协议打包字符串） |

base64/hex/url 的入参与返回均为字符串；`utf8Encode` 返回字节整数数组（供 `engine.network.send` 等二进制收发打包），`utf8Decode` 接受整数数组 / Uint8Array / ArrayBuffer / 字符串并还原文本。二进制数据如需整体 base64 传递请用 `base64Encode` 包裹。

### 6.18 加解密（engine.crypto / engine.encoder / engine.decoder，allow-certificate）

| API | 签名 | 返回 |
|-----|------|------|
| `engine.crypto.signJWT(claims, secret, algorithm, kid?)` | `(claims: object, secret: string, algorithm: string, kid?: string) → string` | 生成 JWT；algorithm 支持 `HS256`（默认）/ `EdDSA` / `none`；kid 非空写入 JWT 头 |
| `engine.crypto.generateJWT(claims, privKey, kid?)` | 同上 | 用 Ed25519 私钥生成 EdDSA JWT |
| `engine.crypto.md5(data)` / `sha1(data)` / `sha256(data)` | `(data: string) → string` | 小写 hex 摘要 |
| `engine.crypto.hmacSha1(key, data)` / `hmacSha256(key, data)` | `(key, data: string) → string` | 小写 hex HMAC |
| `engine.crypto.ed25519Sign(privKey, data)` | `(priv, data: string) → string` | Ed25519 签名（base64url） |
| `engine.encoder(key, content)` | `(key, content: string) → string` | ltp9codec 加密 |
| `engine.decoder(key, cipher)` | `(key, cipher: string) → string` | ltp9codec 解密 |

```javascript
// 和风天气 JWT 认证（weather 范例）
var now = Math.floor(engine.time.now()) - 30;
var jwtToken = engine.crypto.signJWT({
  "sub": projectID,
  "iat": now,
  "exp": now + 900
}, privateKey, "EdDSA", keyID);
headers["Authorization"] = "Bearer " + jwtToken;
```

### 6.19 数据库 / 记忆库 / 表情包（占位，未接入）

以下能力保留签名与权限门控，但当前宿主**未注入真实实现**，调用统一返回"未接入"错误：

```javascript
// allow-database
engine.database.query(sql, params)   // → {success:false, error:"未接入数据库(host 未注入)"}
engine.database.exec(sql, params)    // → 同上

// allow-memory
engine.memory.store(obj)             // → {success:false, error:"未接入记忆库(host 未注入)"}
engine.memory.search(obj)            // → 同上

// allow-memory（表情包，复用记忆库 stickers 集合，未接入）
engine.emoji.search(query, opts)     // → {success:false, error:"未接入表情包(stickers 集合，宿主未注入记忆库)"}
engine.emoji.store(image)            // → 同上
engine.emoji.random(query)           // → 同上
```

> 开发新插件请勿依赖这三个能力；宿主接入后本文档会同步更新。

### 6.20 WebSocket 服务端（engine.ws，allow-socket）

| API | 签名 | 返回 |
|-----|------|------|
| `engine.ws.expose(path, handler)` | `(path: string, handler: (msg: string) => string)` | `{success:true, path: 访问地址}` 或 `{success:false, error}` |
| `engine.ws.publish(data)` | `(data: string)` | `{success:true}` 或 `{success:false, error}` |

```javascript
var r = engine.ws.expose("/stream", function(msg) {
  // msg: 客户端发来的文本；返回字符串作为响应回给客户端
  console.info("WS 收到: " + msg);
  return "pong";
});
// r.path 即挂载后的访问地址；handler 单次执行超时 10 秒

// 向该插件挂载的 WS 路径广播
engine.ws.publish(JSON.stringify({ status: "ok" }));
```

宿主未注入 WebSocket 传输时返回 `{success:false, error:"未注入 WebSocket 传输"}`。

### 6.21 异步子任务（engine.async，常驻）

```javascript
// 启动后台子任务（返回 taskId；taskFn 收到 { id, data }）
var r = engine.async.run(function(task) {
  // 注意：taskFn 仍在插件事件循环线程内执行（复用 callFn），运行期间占用循环
  engine.async.reportProgress(task.id, "处理中 50%");
  return "完成";
}, { timeout: 60000, data: { key: "value" } });
// → { success:true, text:"1" }（text 即 taskId）

// 查询状态 / 上报进度 / 列出任务
engine.async.getStatus(1);         // → { success:true, taskId:1, status:"running"|"done"|"timeout"|"error", progress }
engine.async.reportProgress(1, 80); // → { success:true }
engine.async.list();                // → [{ taskId, status, progress }]
```

任务状态看门狗：`timeout` 毫秒后仍 running 的任务被标记 `timeout`（仅标记，不强制中断阻塞中的任务）；已终结记录保留 1 小时自动清理。

***

## 生命周期

LTP9 插件的执行模型：

1. **顶层执行**（加载时）：引擎读取 `config.yaml` → 校验 `permissions.key` → 在插件事件循环内绑定 `engine.*` 并整段执行 `execute.js`。
   组件注册（`engine.tool.register` / `engine.command.register` / `engine.event.subscribe` / `engine.export`）都在顶层完成。
   **顶层执行有 30 秒超时**：死循环脚本不会无限阻塞加载方（循环本身成为僵尸，由卸载时的 StopNoWait 兜底），日志输出
   `execute.js 顶层执行超过 30s 未完成（可能存在死循环），加载中止`。
2. **onLoad()**：顶层执行完成后调用（若定义了该函数）；异常仅告警不阻断加载。
3. **onConfigUpdate(scope, config, version)**：`engine.config.setFile` 回写后触发（fire-and-forget）。
4. **onUnload()**：卸载时调用，随后取消全部定时器并终止插件事件循环。

```javascript
function onLoad() {
  ensureConfigFile();
  registerLayerSplitIfSupported();   // 条件注册工具
  console.info("绘画插件已加载");
}

function onConfigUpdate(scope, config, version) {
  ensureConfigFile();
  registerLayerSplitIfSupported();   // 配置变化后重新评估条件注册
  console.info("绘画插件配置已更新");
}

function onUnload() {
  console.info("绘画插件已卸载");
}
```

**隔离性**：每个插件拥有**独立的 goja VM + 独立事件循环**，全局完全隔离（不共享任何 JS 全局状态）；跨插件通信只能走
`engine.call`（导出函数）、`engine.event.publish` / `engine.signal`（广播）、或宿主中转。

**热更新**：引擎每 3 秒对账一次包目录（比对 `metadata.json` / `execute.js` / `permissions.key` / `config.yaml` 的 mtime+size），
目录变化自动重载/卸载；加载失败的插件在目录变化后自动重试。

***

## 工具 (Tool) 开发

工具是 LTP9 插件的主入口：工具定义经 `PluginToolDefs()` 汇总进主程序工具系统，LLM 在对话中自主调用。
工具 handler 同步执行并返回文本结果，作为工具调用结果回给模型。

### 完整示例（weather 插件风格）

```javascript
engine.tool.register("get_weather", {
  description: "查询指定城市的实时天气和未来2天预报。返回温度、天气状况、湿度、风力、体感温度等信息。支持中文城市名，如'北京'、'上海'。",
  parameters: [
    { name: "city", type: "string", description: "城市名称，中文或英文均可，示例: 北京、上海", required: true }
  ]
}, function(params, context) {
  try {
    var result = getWeather(params.city);
    if (result.error) {
      return { error: result.error };
    }
    return result;   // 返回对象，宿主字符串化后作为工具结果
  } catch (e) {
    return { error: "天气查询发生异常: " + e.message };
  }
});
```

### 条件注册（art 的 layer_split 范例）

```javascript
var layerSplitRegistered = false;

function supportsLayerSplit() {
  var config = ensureConfigFile();
  var backends = (config && config.models && config.models.backends) || {};
  for (var id in backends) {
    if (!Object.prototype.hasOwnProperty.call(backends, id)) continue;
    var b = backends[id] || {};
    if (String(b.base_url || "").toLowerCase().indexOf("ark.cn-beijing.volces.com") !== -1 &&
        String(b.model || "").toLowerCase().indexOf("seedream-5-0-pro") !== -1) {
      return true;
    }
  }
  return false;
}

function registerLayerSplitIfSupported() {
  if (layerSplitRegistered) return;
  if (!getConfigValue("layer_split.enabled", true)) return;
  if (!supportsLayerSplit()) return;
  engine.tool.register("layer_split", {
    description: "把聊天中的图片拆解为底图和多个独立图层...",
    parameters: [
      { name: "image_ref", type: "integer", description: "要拆解的图片序号，对应[图片1]、[图片2]...", required: true },
      { name: "prompt", type: "string", description: "描述要拆分哪些元素（可选）", required: false }
    ]
  }, function(params, context) {
    return handleLayerSplit(params, context);
  });
  layerSplitRegistered = true;
}

// onLoad / onConfigUpdate 中调用 registerLayerSplitIfSupported()
```

### 工具开发要点

1. **description 写清楚"何时调用"**：LLM 靠描述决定是否触发（weather/qingyan 的 description 都直接写"当用户要求 xxx 时调用"）。
2. **parameters 定义严谨**：`name`/`type`/`description`/`required`，description 里给示例值（如 `示例: 北京`）。
3. **handler 第一行取 `context.groupId`** 作为发送目标；没有 groupId 时不要发送（art：`if (groupId) { engine.send.image(...) }`，否则返回错误文本）。
4. **参考图**：`context.image_urls` 是 URL 数组，`[图片N]` 对应 `image_urls[N-1]`；下载统一走 `engine.image.download(url, "ref_N.png")`（自动存 data/ 并校验返回 base64）。
5. **图片描述**：`context.image_descriptions[N-1]` 即聊天记录 `[图片N：描述]` 的描述文本，可直接拼进提示词，无需重新识别图片。
6. **失败一律返回可读文本**（带上错误原因），不要静默；用 `console.info/error` 记录关键路径（art 每个工具都带 `[群 xxx]` 前缀）。
7. **工具执行同步**：涉及耗时轮询（绘图任务等）用 `engine.sleep` 同步循环，注意控制总时长（art 魔搭轮询 24 次 × 5 秒）。

***

## 指令 (Command) 开发

### 完整示例（qingyan 的 /qy 禁言命令）

```javascript
engine.command.register("qy", "^/qy\\s+(?P<target>\\S+)\\s+(?P<duration>\\d+)(?:\\s+(?P<reason>.+))?$", function(match, context) {
  var target = match.groups.target;       // 命名分组
  var duration = match.groups.duration;
  var reason = match.groups.reason || "管理员操作";

  // 操作者权限校验（userId 来自 context）
  var userId = context ? context.userId : "";
  var permCheck = checkUserPermission(userId);
  if (!permCheck.allowed) {
    try { engine.send.text(context.groupId, "❌ " + permCheck.reason); } catch (e) {}
    return "";
  }

  var result = executeMute(target, duration, reason, context.groupId);
  return result.message;   // 结果文本；回复由 LLM 自行决定
});
```

### 指令开发要点

1. **pattern 支持 `/正则/` 或裸正则**；命名分组 `(?P<name>...)` 在 handler 里经 `match.groups.<name>` 读取，未命名分组用 `match[1]`、`match[2]`。
2. **name 同时是精确触发词**：用户消息与 `name` 或 `aliases` 完全相等时直接命中（无需正则）；`pattern` 留空则只走精确匹配。
3. handler 的 `context` 含 `platform` / `groupId` / `match`（宿主匹配的原始分组 map）。
4. 命令结果文本会被主程序作为命令输出处理；需要主动发消息提示时用 `engine.send.text(groupId, ...)`。

***

## 事件与插件间通信

### 事件总线（engine.event）

插件间通信的主要途径：

```javascript
// 发布方（A 插件）
engine.event.publish("weather.query", { city: "北京" });

// 订阅方（B 插件）
engine.event.subscribe("weather.query", function(event) {
  var p = event.payload || {};
  var result = getWeather(p.city);
  engine.signal.all({ topic: "weather.query", result: result });
  return result;   // 返回给发起方（宿主 Emit 场景）或供拦截/改写使用
}, 0);
```

`publish` 异步派发（fire-and-forget）：派发给**其它**插件的订阅器 + 转发宿主 outbound；跳过发起插件自身订阅器，避免自锁/自循环。
并发派发上限 256，满载时丢弃本次派发并告警（防插件互激 re-publish 死循环）。

### 广播（engine.signal，allow-signal）

`engine.signal.all(payload)` 向所有插件的 `frontEvent.signal` 订阅器 + 宿主 outbound 广播；`engine.signal.target(id, payload)` 只发指定插件。
接收端（外部 Go 程序/前端）也可以经 `engine.frontEvent.signal.subscribe(cb)` 接收。

### 跨包函数调用（engine.export / engine.call，allow-call）

```javascript
// A 插件导出
engine.export("fetchSummary", function(url) { return "摘要"; });

// B 插件调用（需 allow-call）
var out = engine.call("com.example.a").run("fetchSummary", ["https://x"]);
```

### 与消息管线的交互（已桥接）

宿主主程序已把消息管线关键节点转发到 `ltp9.Emit`，插件可订阅管线事件：

- 插件可订阅 `chat.receive.before_process` / `chat.receive.after_process`，返回 `{cancel:true}` 撤回（停止派发、不回复）、`{modifiedData:X}` 改写负载；
- 因此"沉默/拦截/改消息"类插件（如 `com.yaraflow.silence`）可移植到 LTP9；
- `engine.event.publish` 只派发给其它插件与宿主 outbound，不进入消息管线（管线事件由宿主 `BridgeMessageEvent` 单独桥接）。

***

## 调试与日志

### 日志输出

- `console.log/info/debug` → 引擎 Info 级日志（`[console.log]`/`[console.info]`/`[console.debug]` 前缀）；
- `console.warn` → Warn 级；`console.error` → Error 级。
- 建议所有关键路径打日志（art 插件惯例：带插件名与群 ID 前缀，如 `console.info("绘画插件: [群 " + groupId + "] 图片生成成功")`），
  失败路径用 `console.error` 输出原因文本。

### 加载失败排查

- 插件加载失败不会让程序崩溃，日志输出 `LTP9 插件加载失败`，含 `err` 字段（`execute.js 执行失败: ...` / `读取 execute.js 失败: ...` / 30 秒超时提示等）。
- `onLoad` 异常仅告警：`插件 onLoad 执行异常`。
- 权限问题：日志输出 `插件权限密钥解码失败，已拒绝全部权限` / `插件缺少权限密钥文件`；此时 `engine.send` 等为 `undefined`，调用即 `TypeError`。
- 配置问题：`config.yaml 解析失败`（仅告警，配置对象为空）。

### 开发模式

`goja.developer_mode: true` 时跳过权限密钥校验并授予全部权限，改 execute.js 后无需重新生成 key，适合调试；
发布前务必关闭并重新生成 `permissions.key`。

***

## 从 LTP3 迁移指南

LTP3（`yara.*` API + `plugin.json`）与 LTP9（`engine.*` API + `metadata.json`）差异较大，迁移按以下步骤进行：

### 1. 包结构迁移

| LTP3 | LTP9 |
|------|------|
| `plugin.json`（manifestVersion/id/main/permissions 数组） | `metadata.json`（`tags: ["LTP9"]`），**无 plugin.json** |
| `index.js` | `execute.js`（固定文件名） |
| `config.yaml` + 默认配置节 | `config.yaml` + `engine.config.setFile(DEFAULT_CONFIG)` 自动生成 |
| （无） | `permissions.key`（**权限密钥，随插件包由作者提供**） |
| （无） | `data/` 运行时数据目录（所有文件路径相对它解析） |

### 2. API 映射表

| LTP3（yara.*） | LTP9（engine.*） | 差异要点 |
|----------------|------------------|----------|
| `yara.config.getFile()` | `engine.config.getFile()` | 一致 |
| `yara.config.setFile(对象)` | `engine.config.setFile(对象)` | 一致；**只收对象不收 YAML 字符串** |
| `yara.logger.info/warn/error/debug` | `console.info/warn/error/debug` | 沙箱全局 console |
| `yara.time.format(ms, fmt)` | JS 自行格式化 | 引擎只提供 `engine.time.now()`（秒）/`nowMs()`（毫秒） |
| `yara.file.read(path)` | `engine.file.read(path)` | **返回 `{success, text}` 对象**，取内容用 `.text` |
| `yara.file.write(path, data)` / `delete` | `engine.file.write/delete` | 返回 `{success}` 对象；路径相对 `data/` |
| `yara.file.readData(path)` | `engine.image.loadValid(path)` | 图片必须走 engine.image（Go 侧校验 magic 转 base64） |
| `yara.image.loadValid(path)` | `engine.image.loadValid(path)` | **去掉配置里的 `data/` 前缀**（stripDataPrefix），否则 `data/data/...` |
| `yara.image.getCached(...)` | 无对应 API | 直接 `engine.image.download` 回退下载 |
| `yara.image.download(url, name)` | `engine.image.download(url, fileName)` | 返回 `{success, text: base64}`，自动存 `data/` |
| `yara.model.chatWithTask(task, messages)` | `engine.llm.chat(messages, {taskType:"tool_use"})` | 返回 `{success, text}`；taskType 路由主程序模型池 |
| `yara.model.chatWithConfig/chatWithTools` | `engine.llm.chatWithConfig/chatWithTools(opts)` | opts.messages 必填 |
| `yara.http.get(url, headers)` | `engine.http.get(url, headers)` | 返回 `{status, body}` 或 `{status:0, body:"", error}` |
| `yara.http.post(url, body, headers, timeout)` | `engine.http.post(url, body, headers)` | **无超时参数**（引擎内置 150 秒） |
| `yara.http.download(url, savePath)` | `engine.http.download(url, savePath)` | 保存到 `data/`，返回 `{success, path, size}` |
| `yara.send.text(groupId, text)` | `engine.send.text(target, text)` | target 即群 ID（context.groupId） |
| `yara.send.image(groupId, b64)` | `engine.send.image(target, b64)` | 返回 `{success}` 或 `{success:false, error}` |
| `yara.send.hybrid(groupId, segs)` | `engine.send.hybrid(target, segs)` | 图片段 `{type:"image", content:b64}`（兼容 `image` 字段） |
| `yara.tool.register(...)` | `engine.tool.register(name, {description, parameters}, handler)` | handler `(params, context)`；定义只读 description+parameters |
| `yara.command.register(name, pattern, handler, opts)` | `engine.command.register(name, pattern, handler, {aliases})` | pattern 支持 `/regex/` 或裸正则；handler `(match, context)` |
| `yara.hook.register(...)` | `engine.event.subscribe(...)` | 消息管线事件已桥接：订阅 `chat.receive.before_process` / `after_process` 并返回 `{cancel:true}` 拦截/改写（见「消息管线事件」） |
| `yara.event.subscribe(...)` | `engine.event.subscribe(topic, cb, priority)` | 回调收 `{type, payload}`；支持 intercept/modifiedData/cancel 返回 |
| `yara.network.tcpConnect(...)` | `engine.network.tcpConnect(...)` | **支持二进制收发**（send 接 `Uint8Array`/`ArrayBuffer`/整数数组；receive 返回 `{success,data:[int]}`，另有 `receiveString`） |
| `yara.time.nowMs() 忙等待` | `engine.sleep(ms)` | 同步阻塞替代 |
| `yara.encoding.base64Encode(...)` | `engine.encoding.base64Encode(...)` | 一致（还有 hex/url/utf8） |
| `yara.crypto.*` | `engine.crypto.*` | JWT/摘要/HMAC/Ed25519 能力对齐 |
| `yara.emoji.*` / `yara.database.*` / `yara.memory.*` | `engine.emoji.*` / `engine.database.*` / `engine.memory.*` | **当前为未接入占位**，返回未接入错误 |
| 白名单认证节（auth.allowed_groups） | 保留 | 配置仍在 config.yaml，插件内自行校验（qingyan 范例） |

### 3. 典型迁移步骤

1. 建目录结构：`metadata.json`（加 `"LTP9"` 标签）+ 把 `index.js` 改名/复制为 `execute.js`；
2. 全局替换：`yara.logger` → `console`、`yara.config` → `engine.config`、`yara.send` → `engine.send`、
   `yara.tool` → `engine.tool`、`yara.command` → `engine.command`、`yara.event` → `engine.event`；
3. 逐处调整返回解包：`engine.file.read` 取 `.text`；`engine.http.get/post` 判 `resp.error` 再 `resp.body`；`engine.llm.chat` 判 `resp.success` 再 `resp.text`；
4. 图片路径全部改相对 `data/`：配置里的 `"data/xxx"` 先 `stripDataPrefix` 再去 `engine.image.loadValid` / `download`；
5. 移除 `yara.hook` / `yara.image.getCached` 等不存在的能力：hook 类插件改用订阅管线事件（`engine.event.subscribe("chat.receive.before_process", cb, 0)` + 返回 `{cancel:true}` 拦截）替代；
6. 向插件作者获取随插件包分发的 `permissions.key`（缺密钥/失效时找作者重新签发）；
7. 本地测试（可开 `goja.developer_mode: true`），确认加载日志无告警。

***

## 已知限制

如实记录当前引擎（LTP9，EngineBuild `2026-09-10`）的能力边界：

1. **改 execute.js 忘重新签发 key**：密钥与代码强绑定，代码一变旧密钥失效 → 无任何权限 → `engine.send` 等为 `undefined`，调用即 `TypeError`。加载不报错，只看日志告警。需**联系插件作者重新签发** `permissions.key`。
2. **config.setFile 只收对象**：传 YAML 字符串会被当作对象处理导致回写异常；要写 YAML 文本用 `engine.file.write("config.yaml", ...)`。
3. **engine.file.read 返回对象**：`{success, text}`，不是裸字符串；忘了取 `.text` 会得到 `[object Object]`。
4. **二进制经 JS 字符串损坏**：读图片/下载图片一律走 `engine.image`（Go 侧按真实字节校验 magic 并转 base64）；用 `engine.file.read` 读图片再 base64 会因非 UTF-8 字节被替换而校验失败。
5. **下载图片统一落 `data/`**：`engine.image.download` / `engine.http.download` 的保存路径都相对 `data/`，且 `engine.image.download` 的 `fileName` 不能带子目录以外的越界路径（`..`、绝对路径会被拒）。
6. **database / memory / emoji 未接入**：三个能力返回"未接入"占位错误，插件勿依赖。
7. **事件总线与消息管线隔离**：`engine.event.publish` 只派发给其它插件与宿主 outbound，不进入消息管线；管线事件由宿主 `BridgeMessageEvent` 单独桥接（需订阅者在 `before_process` / `after_process` 上订阅）。
8. **顶层执行 30 秒超时**：execute.js 顶层死循环会导致加载中止（循环成为僵尸，卸载时 StopNoWait 兜底）。
9. **同步模型**：命令/工具/事件回调都是同步执行的；`setTimeout` 回调在同步调用期间不会被调度，等待请用 `engine.sleep`。

***

## 常见问题

**Q1：插件加载了，但调用 `engine.send.text` 报 `TypeError: engine.send is undefined`？**
A：权限未授予或密钥失效。检查：① 插件包是否含有效 `permissions.key`（由作者生成，缺失/失效找作者获取新包）；② 是否改过 execute.js 忘了让作者重新生成 key；③ 日志是否出现"权限密钥解码失败/缺少权限密钥文件"；④ 开发模式 `goja.developer_mode: true` 可临时跳过校验。

**Q2：`engine.file.read` 返回 `[object Object]`？**
A：`read` 返回 `{success, text}` 对象，需 `String(r.text || "")` 取内容（参考 art 的 `loadDailyCount`）。

**Q3：自我形象图/参考图读取失败，路径变成 `data/data/...`？**
A：配置里写了 `data/selfie.png` 前缀。LTP9 所有 `engine.file`/`engine.image` 路径已相对 `data/` 解析，需 `stripDataPrefix` 去掉前缀（这是 art 插件自我形象图读取失败的根因）。

**Q4：图片下载返回 `{success:false, error:"下载内容非有效图片（链接可能过期）"}`？**
A：`engine.image.download` 在 Go 侧校验了图片 magic（PNG/JPEG/GIF/WebP/BMP）。链接失效、被平台移除或返回了 JSON/HTML 错误体都会这样。检查 URL 是否仍有效；纯二进制下载用 `engine.http.download`（不校验类型）。

**Q5：`engine.config.setFile(yaml字符串)` 没有生效？**
A：`setFile` 只接收对象。传 YAML 文本请用 `engine.file.write("config.yaml", 文本)`（weather 插件写法），或把配置构造成对象再 `setFile`。

**Q6：`engine.llm.chat` 返回 `{success:false, error:"缺少 messages"}`？**
A：messages 必须是数组，元素为 `{role, content}`。`chatWithTools`/`chatWithConfig` 走 `opts.messages`。

**Q7：改配置后工具没变化？**
A：`engine.tool.register` 按同名覆盖，`onConfigUpdate` 里重新注册即可（art 的 `registerLayerSplitIfSupported` 模式）；但**注销**已注册工具需要重载插件（引擎无 unregister API）。

**Q8：插件想让 LLM 调用自己，工具不出现？**
A：工具定义经 `PluginToolDefs()` 在**加载后**汇总进主程序工具系统。确认：① 插件已加载（日志 `LTP9 插件已加载`）；② `engine.tool.register` 在顶层或 `onLoad` 里执行了；③ 工具需要 `allow-agent` 权限。

**Q9：想给群发多条图文（>8 张图）？**
A：拆成多条 `engine.send.hybrid`，每条不超过 8 张图（art 拆图工具按 `c += 8` 分批发送）。

**Q10：插件里的日期/时间格式化？**
A：引擎不提供格式化 API，用 `new Date(engine.time.now() * 1000)` 自行实现（art 的 `today()` 范式）。

**Q11：怎么在命令/工具里拿到发送者信息？**
A：工具 handler 第二参数 `context` 含 `userId`/`senderName`/`groupId`/`messageId`/`replyMessageId`/`messageIDMapping` 等（见 [工具 context 字段清单](#工具-tool-开发)）；命令 handler 的 `context` 含 `platform`/`groupId`/`match`。

**Q12：插件之间怎么互通？**
A：`engine.export` 导出 + `engine.call(id).run(fnName, args)`（需 allow-call）；或 `engine.event.publish` 事件总线 / `engine.signal` 广播。

***

## 附录：API 速查表

### engine.* 全量签名

| 分组 | API | 权限 |
|------|-----|------|
| 配置 | `config.getFile() → object`；`config.setFile(obj)` | 常驻 |
| 文件 | `file.read(path) → {success,text}`；`file.write(path,data) → {success}`；`file.delete(path) → {success}` | allow-file |
| 图片 | `image.loadValid(path) → {success,text:base64}`；`image.download(url,fileName) → {success,text:base64}` | allow-file（下载另需 allow-network） |
| HTTP | `http.get(url,headers?) → {status,body}`；`http.post(url,body,headers?)`；`http.download(url,savePath?) → {success,path,size}` | allow-network |
| 网络 | `network.resolveDNS(host,t?)`；`network.resolveSRV(s,p,h,t?)`；`network.tcpConnect(host,port,t?)`；`network.udpConnect(...)`；`network.udpListen(host,port)`；sock: `send/receive/sendTo/close` | allow-network |
| fetch | `fetch(url, init?) → Promise<Response>`；`new WebSocket(url)` | allow-network |
| LLM | `llm.chat(messages, opts?) → {success,text}`；`llm.embed(input, opts?)`；`llm.chatWithTools(opts)`；`llm.chatWithConfig(opts)`；`llm.getConfig(taskType)`；`llm.getAllConfigs()`；`llm.listTasks()`；`llm.getAvailableModels()`；`llm.getCallRecords(n)`；`llm.getCircuitBreakers()` | allow-agent |
| 工具 | `tool.register(name, {description,parameters}, handler) → {success}`；`tool.getDefinitions() → [...]` | allow-agent |
| 发送 | `send.text(target,text) → {success}`；`send.image(target,b64)`；`send.hybrid(target,segs)` | allow-send |
| 平台 | `platform.getName()`；`platform.getGroupId()`；`platform.lookupUser(groupId,name)`；`platform.sendCommand(command,args)` | allow-send |
| 命令 | `command.register(name, pattern, handler, {aliases?}) → {success}` | 常驻 |
| 事件 | `event.subscribe(topic, cb, priority?) → id`；`event.unsubscribe(topic, id)`；`event.publish(topic, payload)` | 常驻 |
| 信号 | `signal.all(payload)`；`signal.target(id, payload)`；`frontEvent.signal.subscribe(cb) → id`；`frontEvent.signal.unsubscribe(id)` | allow-signal |
| 跨包 | `export(name, fn)`；`call(id) → {run(fnName, args)}`；`agent(id) → {run(text)}` | export 常驻；call allow-call；agent allow-agent |
| 时间 | `time.now() → 秒`；`time.nowMs() → 毫秒`；`sleep(ms)` | 常驻 |
| 编解码 | `encoding.base64Encode/Decode`、`hexEncode/Decode`、`urlEncode/Decode`、`utf8Encode/Decode` | 常驻 |
| 加解密 | `crypto.signJWT(claims,secret,algorithm,kid?)`、`crypto.generateJWT(claims,priv,kid?)`、`crypto.md5/sha1/sha256`、`crypto.hmacSha1/hmacSha256`、`crypto.ed25519Sign`；`encoder(key,content)`、`decoder(key,cipher)` | allow-certificate |
| WS 服务端 | `ws.expose(path, handler) → {success,path}`；`ws.publish(data) → {success}` | allow-socket |
| 异步 | `async.run(taskFn, {timeout?,data?}) → {success,text:taskId}`；`async.reportProgress(id,progress)`；`async.getStatus(id)`；`async.list()` | 常驻 |
| 数据库 | `database.query(sql, params?)`；`database.exec(sql, params?)` | allow-database（未接入） |
| 记忆 | `memory.store(obj)`；`memory.search(obj)` | allow-memory（未接入） |
| 表情 | `emoji.search(query, opts?)`；`emoji.store(image)`；`emoji.random(query)` | allow-memory（未接入） |
| 日志 | `console.log/info/debug/warn/error(...)` | 常驻 |
| 生命周期 | `onLoad()`；`onUnload()`；`onConfigUpdate(scope, config, version)` | 定义即生效 |

### 通用返回结构

```jsonc
// rwResult（多数 engine.* 的统一返回）
{ "success": true,  "text": "...", "tool_calls": [...] }   // 成功
{ "success": false, "error": "原因" }                      // 失败

// engine.http
{ "status": 200, "body": "..." }                            // 成功
{ "status": 0, "body": "", "error": "..." }                 // 失败

// 工具调用 context（宿主 buildToolContextForMsg）
{
  "sessionId": "...", "platform": "qq", "groupId": "...", "userId": "...",
  "senderName": "...", "messageId": "...", "replyMessageId": "...",
  "messageIDMapping": { "m1": "真实id" }, "image_urls": ["..."], 
  "image_descriptions": ["..."], "isGroup": true
}
```

***

> 本文档与 `internal/plugin/ltp9` 引擎源码同步维护。API 行为如有出入，以源码为准。
> 真实范例：`plugins/com.yaraflow.art/execute.js`（9 种绘图后端、参考图下载、自我形象图生图、拆图、每日次数、条件注册工具）、
> `plugins/com.yaraflow.weather/execute.js`（多提供者回退、JWT 签名、配置迁移）、
> `plugins/com.yaraflow.qingyan/execute.js`（禁言/撤回工具、engine.platform.sendCommand、命令注册、权限校验）。

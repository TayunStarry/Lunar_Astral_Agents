---
alwaysApply: false
globs: subsystem/lunar_harness/clients/**/*.js,subsystem/lunar_harness/clients/**/*.html,subsystem/lunar_harness/clients/**/*.css,subsystem/lunar_harness/assets/**/*.js,subsystem/lunar_harness/assets/**/*.css
---
# 星月智能 前端开发指南

---

## 一、技术栈与依赖约束

### 1.1 强制约束

| 层 | 技术 | 说明 |
|----|------|------|
| 语言 | HTML5 + CSS3 + Vanilla JS (ES6+) | **禁止 Python** |
| 模块 | ES Modules (`type="module"`) | 使用 `import`/`export` |
| 样式 | 纯 CSS + CSS Variables | 无预处理器 |
| 图标 | Font Awesome 6.4.0 | `<i class="fas fa-xxx">` |
| 通信 | WebSocket（主）+ Fetch（辅） | 实时双向通信 |

### 1.2 已验证依赖库

| 库 | 用途 |
|----|------|
| marked.js | Markdown 渲染 |
| ECharts 5.4.3 | 数据图表 |
| Mermaid 10.5.0 | 流程图/时序图 |
| highlight.js 11.7.0 | 代码高亮 |
| KaTeX | 数学公式 |
| QRCode.js | 二维码 |

---

## 二、JS 架构：ES Module + 类封装

跨项目共有两种架构模式，按复杂度选择：

**复杂应用** — ES Module 类架构（`subsystem/lunar_harness/clients/lunar`、`subsystem/lunar_harness/clients/crystal`）：
- 每个功能域封装为独立类（`WebSocketClient`、`AudioQueue`）
- 主入口 `App` 类聚合各模块，通过 `DOMContentLoaded` 启动
- 代码分隔符 `// ==== 区块名 ====` 标记功能边界

**简单应用** — 函数式架构（`lunar.math-studio`、`lunar.translate-studio`）：
- 全局 DOM 引用平铺于文件头部（`const xx = document.getElementById('xx')`）
- 公共能力以统一模板提供：深色模式切换（`localStorage` 持久化）、Toast 提示、历史记录（`localStorage` 持久化 + 渲染）
- 代码分隔符 `// ===== 区块名 =====` 标记功能边界，按「DOM 引用 → 主题 → 状态 → 渲染 → 事件 → 消息监听 → 初始化」顺序组织
- 所有函数平铺在同一文件

---

## 三、HTML 结构模式

**统一使用 `html-page-skeleton` 技能**：先按页面类型选骨架——产品内页面用应用骨架 A/B/C（终端 / 资源库 / 移动端），独立展示页用骨架 D（背景层 + 玻璃蒙层 + 双栏）。标题格式、`data-page` / `data-tab` 约定、依赖管控规则（按需引用扁平化清单中的正式包、禁止外部依赖、`/assets/` 内置共享依赖路径）全部以该技能为准。

---

## 四、设计风格：两条轨道

先判断页面类型，**两套视觉语言不得混用**：

| 页面类型 | 规范来源 | 令牌 |
|---|---|---|
| **产品内页面**（`clients/lunar`、`clients/library`、`clients/mobile`、`clients/crystal`） | `qqnt-design` 技能 | `/assets/styles/tokens.css` 的 `--qq-*` |
| **独立展示页**（`portfolio/`、作品集、单页演示、评审材料） | `glassmorphism-design` 技能 | 玻璃拟态 `--glass-*` |

### 4.1 产品内页面（默认）

产品内页面统一走 QQNT 令牌：浅淡通透、靠留白与 1px 分隔线建立层次，**不用重玻璃拟态与大面积模糊**。

1. **引入顺序**：`tokens.css` → `qqnt.css`（用共享组件时）→ `background.css`（壁纸背景时）→ `message-view.css`（消息气泡时）→ 页面私有样式。
2. **禁止各端另写一套颜色**：只消费 `--qq-*`；`--shared-*` 只是共享组件的兼容别名，不参与布局。
3. **共享组件先用现成的**：`.qq-avatar` / `.qq-avatar-btn` / `.qq-iconbtn` / `.qq-btn` / `.qq-switch` / `.qq-seg` / `.qq-empty` / `.qq-modal-*` / `.qq-scroll`，不得重写。
4. **主题**：桌面端与资源库用 `body.dark-mode` + `localStorage`；移动端用 `prefers-color-scheme` 自动跟随。组件只消费令牌，深色特例（代码高亮、SVG data-uri 箭头）才在 `.dark-mode` 下覆盖并注释原因。
5. **断点**：桌面端 ≤768px 跳 `/mobile/`；资源库 ≤1120px 收起详情、≤860px 转抽屉、≤620px 极窄堆叠；移动端用 safe-area 与 `100dvh`。
6. **背景层**：壁纸模式用 `background.css` 的 `.lunar-bg` + `--bg-scrim` + `body.has-bg`，不用时不要引入。

### 4.2 独立展示页（例外）

仅当页面脱离产品外壳、作为静态展示时使用，须在页面或提交说明里写明用途。骨架与令牌全部以 `glassmorphism-design` 技能为准，页面必须自包含、不依赖后端接口。

禁止硬编码颜色、圆角、阴影与尺寸——无论走哪条轨道，都只能用该轨道的令牌。

---

## 五、通信模式

跨项目统一的通信架构：

| 通道 | 端点模式 | 用途 |
|------|----------|------|
| WebSocket | `/ws` | 实时消息流、流式响应 |
| HTTP Fetch | `/v1/chat/completions` | OpenAI 兼容 API 调用 |
| HTTP 上传 | `/file/write` | 文件上传（`X-File-Name` 头传路径） |
| HTTP 静态 | `/assets/` | 内置共享 JS/CSS 库（`/file/read/package/<包名>/` 为扩展包自有资源） |

WebSocket 客户端统一实现：自动重连（最多 5 次，间隔 3 秒）、消息处理器注册模式。

---

## 六、前端模块开发速查

1. **HTML 骨架**：调用 `html-page-skeleton` 技能；产品内页面选应用骨架 A/B/C，独立展示页选骨架 D
2. **标题**：`『 星月智能 』模块名`
3. **设计风格**：产品内页面用 `qqnt-design` 技能（`tokens.css` + `qqnt.css`）；独立展示页用 `glassmorphism-design` 技能
4. **JS**：简单用函数式（`// ===== 区块名 =====` 分区），复杂用 ES Module 类架构
5. **语言**：`lang="zh-CN"`，中文注释
6. **命名**：CSS kebab-case，状态类 `.active` / `.visible` / `.hidden`

---

## 七、前端代码组织

单个文件尽量满足「不超过 10 个函数」**或**「不超过 300 行」中的至少一条（非硬性标准，按更宽松的一条判断）：

1. **按职责拆分**：入口文件只保留编排与对外 API，渲染、请求、状态、工具函数拆到同名子目录
2. **入口路径不变**：保留原入口文件，新增目录承载拆分模块，调用方无需改动
3. **禁止目录索引导入**：`rollup` 未启用 node-resolve 插件，`import` 必须写到具体文件名（如 `./painter/tools/index`），不能写 `./painter/tools`
4. **拆分优先级**：先抽纯函数与常量（无副作用），再抽只依赖显式参数的处理器，最后才考虑基类/组合
5. **合并同理**：同一职责的零散小函数应合并回同一模块；拆分目标是可读性与可定位性，不为拆而拆
6. **命名**：前端文件名 kebab-case，类型名与函数名保持原样

> 后端 Go 规范见同目录 [backend-development-guide.md](backend-development-guide.md)。

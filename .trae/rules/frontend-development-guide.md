---
alwaysApply: false
globs: subsystem/assets_embed/assets/clients/**/*.js,subsystem/assets_embed/assets/clients/**/*.html,subsystem/assets_embed/assets/clients/**/*.css,subsystem/assets_embed/assets/frontend/**/*.js,subsystem/assets_embed/assets/frontend/**/*.css
description: 开发或改版 subsystem/assets_embed/assets 下的前端页面、样式与脚本时使用
---
# 前端开发指南

> 范围：`subsystem/assets_embed/assets/clients/` 与 `subsystem/assets_embed/assets/frontend/`。通用红线（语言、依赖、Python 仅限 `environment/training/`、禁外部 CDN）见 [development-constraints.md](development-constraints.md)。

---

## 一、技术栈与资源

1. **无构建步骤**：HTML5 + CSS3 + 原生 JavaScript（ES6+）；新代码优先使用原生 ES Modules（`type="module"`），不引入预处理器或打包器。样式使用纯 CSS + CSS Variables。
2. **依赖全部本地化**：图标用 `assets/frontend/fontAwesome/`（`<i class="fas fa-xxx">`）；共享库用 `marked`（Markdown）、`echarts`（图表）、`mermaid`（流程图）、`highlight`（代码高亮）、`katex`（公式），全部从 `/assets/` 引用；页面私有资源放各自目录。禁止外部 URL 与 CDN。
3. **通信方式**：
   - 实时消息、流式响应、任务状态与资源库命令：WebSocket `/ws`（含 `?channel=` 分流）；客户端实现自动重连，处理器按消息类型注册。
   - 文件上传：`POST /file/write`；媒体/文件读取：`/file/read/`；静态资源：`/assets/`。
   - 扩展包工具：`GET /ltpx/tools` 拉取工具链，`/ltpx/call` 异步受理返回 `request_id`，`/ltpx/result` 回执结果。
   - 聊天主链路与流式输出走 WebSocket，不直接调用 `/agent/*` 引擎直驱端点。

## 二、页面结构

- 页面目录为 `clients/<站点>/index.html` + 同目录 `styles/`（或 `styles.css`）与 `js/`；站点包括 `host`（主控端）、`crystal`（琉璃桌面）、`guest`（访客端）、`library`、`memory`、`database`。
- 共享资源根为 `assets/frontend/`，对外挂载为 `/assets/`（样式位于 `/assets/styles/`）；页面私有样式与脚本放各自站点目录。
- 页面标题统一为 `『 星月智能 』模块名`；琉璃端为 `『 星月智能 - 琉璃 』`；`host` 与 `guest` 使用「前端群聊」。
- 标签页使用按钮 + `data-tab` + `role="tab"`；需要向多个页面扩散时沿用同名属性。
- 主题：主控端与资源库使用 `body.dark-mode` + `localStorage` 持久化；访客端用 `prefers-color-scheme` 自动跟随。新页面按所在端的主题机制实现。

## 三、JS 组织

1. **按复杂度选择形态**：功能复杂、跨页面复用（`host`、`crystal`）采用 ES Module + 类封装，按功能域拆分（如 `WebSocketClient`、`AudioQueue`）；简单页面（`memory`、`database`、`library`）采用模块化平铺函数，按「DOM 引用 → 主题 → 状态 → 渲染 → 事件 → 消息监听 → 初始化」组织，并用 `// ==== 区块名 ====` 标记边界。
2. **按职责拆分**：入口文件只保留启动与编排；渲染、请求、状态、工具函数拆到同站点子目录，保持入口路径不变；同一职责的零散小函数合并回同一模块。
3. **原生模块路径**：浏览器直接解析 ES Module，`import` 必须写到具体文件路径，禁止目录索引导入（如 `./painter/tools/index`）。
4. **命名**：前端文件与 CSS 类 kebab-case；状态类用 `.active` / `.visible` / `.hidden`；类型名与函数名保持原样。
5. **文件规模为软约束**：尽量保持单文件聚焦；超过约 300 行或 10 个函数时按职责拆分。

## 四、设计系统

1. **共享令牌**：[`frontend/styles/tokens.css`](../../subsystem/assets_embed/assets/frontend/styles/tokens.css) 以 `--qq-*` 定义颜色、字体、圆角、间距、动效与层级；共享组件位于 [`frontend/styles/qqnt.css`](../../subsystem/assets_embed/assets/frontend/styles/qqnt.css)。
2. **引入顺序**：`tokens.css` → `qqnt.css`（使用共享组件时）→ `background.css`（壁纸背景时）→ `message-view.css` / `message-thread.css`（消息气泡时）→ 页面私有样式。
3. **新增与改版页面统一接入共享令牌**：只消费 `--qq-*`，不另写一套全局颜色；优先复用 `.qq-avatar` / `.qq-avatar-btn` / `.qq-iconbtn` / `.qq-btn` / `.qq-switch` / `.qq-seg` / `.qq-empty` / `.qq-modal-*` / `.qq-scroll` 等共享组件，不重写同类组件；禁止硬编码颜色、圆角、阴影与尺寸。`memory`、`database` 现有独立样式按页面现状维护，新改动逐步收敛到共享令牌。
4. **浅淡通透的 QQNT 风格**：靠留白与 1px 分隔线建立层次，不叠重玻璃拟态与大面积模糊；组件只消费令牌，深色特例（代码高亮、SVG data-uri 箭头）才在 `.dark-mode` 下覆盖并注释原因。
5. **背景层**：壁纸模式用 `background.css` 的 `.lunar-bg` + `--bg-scrim` + `body.has-bg`；不使用壁纸时不引入。
6. **响应式**：主控端窄屏（≤768px）跳转 `/guest/`；资源库按详情收起（≤1120px）→ 抽屉（≤860px）→ 单列堆叠（≤620px）响应；访客端使用 safe-area 与 `100dvh`。
7. 新增脱离产品外壳的静态展示页时，页面必须自包含、不依赖后端接口、自带令牌，同样不得引入外部依赖。

## 五、相关文档

- 后端规范：[backend-development-guide.md](backend-development-guide.md)
- 共享令牌：`subsystem/assets_embed/assets/frontend/styles/tokens.css`
- 资源端点与扩展包：[07 外部工具与扩展包](../../local_data/references/dev/07-外部工具与扩展包.md)

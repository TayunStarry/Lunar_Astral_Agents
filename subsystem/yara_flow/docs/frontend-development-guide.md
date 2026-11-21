# 星月智能 前端开发技能指南
---

## 一、设计语言：玻璃拟态 (Glassmorphism)

三套前端资源**无一例外**采用半透明毛玻璃设计，是项目最核心的视觉标识。

```css
/* 玻璃面板基础公式 */
background: rgba(255, 255, 255, 0.28);
border: 1px solid rgba(255, 255, 255, 0.25);
backdrop-filter: blur(18px);
border-radius: 12px;
```

| 属性 | 取值区间 | 作用 |
|------|----------|------|
| 背景透明度 | `rgba(255,255,255, 0.18~0.35)` | 亮色模式面板 |
| 背景透明度(暗) | `rgba(38,38,42, 0.75~0.85)` | 暗色模式面板 |
| 模糊强度 | `blur(12px ~ 28px)` | 毛玻璃核心效果 |
| 圆角 | `0.75rem ~ 2rem` | 统一圆润感 |
| 边框 | `rgba(255,255,255, 0.25~0.45)` | 半透明玻璃边缘 |

**背景图层结构**（三层叠加）：
1. 底层：`url('/background')` 全屏背景图 → `filter: blur(8px)` 模糊
2. 中层：`rgba(255,255,255,0.1)` 半透明覆盖 → `backdrop-filter: blur(5px) saturate(180%)`
3. 顶层：内容面板叠加玻璃效果

---

## 二、配色体系

### 亮色 / 暗色双主题

所有项目通过 **`:root` + `.dark-mode` 覆写 CSS 变量** 实现主题切换，无需额外 JS 逻辑。

| 语义色 | 亮色值 | 用途 |
|--------|--------|------|
| 品牌主色 | `#6c9bcf` | 链接、主按钮、品牌标识 |
| 强调色 | `#9d6bff` | 交互高亮、AI 消息边框 |
| 成功 | `#20c997` | 确认操作、成功状态 |
| 危险 | `#dc3545` | 删除、错误 |
| 警告 | `#fbbf24` | 警告提示 |

| 中性色 | 亮色 | 暗色 (`.dark-mode`) |
|--------|------|---------------------|
| 面板背景 | `rgba(250,250,250,0.85)` | `rgba(38,38,42,0.85)` |
| 文字主色 | `rgba(15,30,15,1)` | `rgba(244,244,245,1)` |
| 文字辅色 | `rgba(80,80,80,1)` | `rgba(180,180,180,1)` |
| 边框 | `rgba(225,230,240,1)` | `rgba(80,80,80,1)` |

### 字体

```css
body  { font-family: 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif; }
code  { font-family: 'SF Mono', 'Cascadia Code', 'Consolas', monospace; }
```

- 基准字号：`15px`（PC），`13px`（移动端）
- 全局过渡：`--transition: all 0.45s ease`

---

## 三、技术栈

### 强制约束

| 层 | 技术 | 说明 |
|----|------|------|
| 语言 | HTML5 + CSS3 + Vanilla JS (ES6+) | **禁止 Python** |
| 模块 | ES Modules (`type="module"`) | 使用 `import`/`export` |
| 样式 | 纯 CSS + CSS Variables | 无预处理器 |
| 图标 | Font Awesome 6.4.0 | `<i class="fas fa-xxx">` |
| 通信 | WebSocket（主）+ Fetch（辅） | 实时双向通信 |
| 文件保护 | 禁止修改 `agentSystem.js` | 该文件为编译产物，非源代码，**严禁**任何篡改 |

### 已验证依赖库

| 库 | 用途 |
|----|------|
| marked.js | Markdown 渲染 |
| ECharts 5.4.3 | 数据图表 |
| Mermaid 10.5.0 | 流程图/时序图 |
| highlight.js 11.7.0 | 代码高亮 |
| KaTeX | 数学公式 |
| Live2D Cubism 4 + PixiJS 5.3.12 | 角色动画 |
| QRCode.js | 二维码 |

**Live2D 加载顺序**（不可颠倒）：
```
live2dcubismcore.min.js → pixi.5.3.12.min.js → pixi-live2d-display-cubism4.min.js
```

### 3.3 Go 后端代码规范

项目后端采用 Go 语言，遵循严格的**文件职责分离**原则：

| 文件 | 职责 | 强制要求 |
|------|------|----------|
| `type.go` | 所有类型定义（struct、interface、type alias） | **必须**集中存放，禁止在其他文件定义导出类型 |
| `variable.go` | 所有全局变量与常量声明 | **必须**集中存放，禁止与业务逻辑代码混合 |

**目录结构示例**：
```
module/
├── type.go       # 类型定义集中管理
├── variable.go   # 变量/常量集中管理
├── handler.go    # 请求处理逻辑
└── main.go       # 入口与路由注册
```

此规范确保代码结构清晰、职责分明，避免类型或变量散落各文件导致的维护困难。

---

## 四、代码结构模式

### 4.1 CSS 架构：变量驱动 + 关注点分离

三套项目均采用 **CSS 变量统一定义设计令牌**，然后按功能维度拆分样式文件。

```
:root {
    --glass-bg: rgba(255,255,255,0.28);
    --glass-border: rgba(255,255,255,0.45);
    --glass-blur: 18px;
    --radius-sm: 0.5rem;
    --radius-md: 0.75rem;
    --radius-lg: 1rem;
    --shadow-glass: 0 4px 24px rgba(0,0,0,0.10);
    --transition: all 0.45s ease;
}
```

**样式拆分策略**（按功能维度）：
- 变量/动画/布局/组件/按钮/面板/消息/图表的样式各自独立文件
- 主入口通过 `@import` 聚合

**样式命名**：kebab-case，状态类用 `.active` / `.visible` / `.hidden`
**组件变体**：基础类 + 修饰类，如 `.btn-glass` → `.btn-glass-primary` / `.btn-glass-danger`

### 4.2 JS 架构：ES Module + 类封装

跨项目共有两种架构模式，按复杂度选择：

**复杂应用** — ES Module 类架构（`lunar_astral`、`different_lunar`）：
- 每个功能域封装为独立类（`WebSocketClient`、`Live2D`、`AudioQueue`）
- 主入口 `App` 类聚合各模块，通过 `DOMContentLoaded` 启动
- 代码分隔符 `// ==== 区块名 ====` 标记功能边界

**简单应用** — 函数式架构（`database_manager`、`image_generation`）：
- 全局 `elements` 对象聚合 DOM 引用
- `init()` → `bindEvents()` → `loadData()` 三段式初始化
- 所有函数平铺在同一文件

### 4.3 HTML 结构模式

所有页面以 `config_assistant/index.html` 为基准模板，共享同一骨架，确保每个页面自动加载完整的标准依赖库：

```html
<!DOCTYPE html>
<html lang="zh-CN">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>『 星月智能 』模块名</title>
    <!-- 标准样式库 -->
    <link rel="stylesheet" href="/file/read/package/standard_dependency/styles.css">
    <!-- 标准脚本库 -->
    <script src="/file/read/package/standard_dependency/script.js"></script>
    <!-- 项目私有样式 -->
    <link rel="stylesheet" href="styles.css">
    <!-- 项目私有脚本 -->
    <script defer src="script.js"></script>
</head>
<body>
    <!-- 背景层 -->
    <div class="background"></div>
    <!-- 玻璃效果层 -->
    <div class="glass-effect"></div>
    <!-- 主容器 -->
    <div class="container">
        <!-- 页面内容 -->
    </div>
</body>
</html>
```

**关键约定**：
- 标题格式固定：`『 星月智能 』模块名`
- 页面/标签切换统一使用 `data-page` / `data-tab` 属性 + `.active` 类
- 按钮均以 Font Awesome 图标 + 文字组合
- 全局隐藏滚动条但保留滚动：`scrollbar-width: none` + `::-webkit-scrollbar { display: none }`

**依赖管控规则** — 标准依赖库**仅限** `script.js`（L23-L44）和 `styles.css`（L1-L8）两个文件：

| 规则 | 说明 |
|------|------|
| 禁止私自扩展 | 不得在标准依赖库文件中增删任何引入项 |
| 禁止外部依赖 | **严禁**从 CDN 或网络引入任何第三方模块、样式库、脚本资源 |
| 本地资源路径 | 所有静态资源必须通过 `/file/read/package/` 路径加载 |
| 例外条件 | 仅当核心功能**确实无法**用现标准依赖实现时，经评审后可附加，但不随意修改标准依赖库本身 |

| 类型 | 文件 | 涵盖资源 |
|------|------|----------|
| 样式 | `styles.css` | Font Awesome 图标、highlight.js GitHub 主题、KaTeX 数学公式、多媒体预览样式 |
| 脚本 | `script.js` | marked.js、ECharts、highlight.js、Live2D Cubism4 + PixiJS、QRCode.js、KaTeX + 自动渲染、多媒体预览 |

### 4.4 交互模式

| 交互 | 实现方式 |
|------|----------|
| 键盘输入 | Enter 发送，Shift+Enter / Ctrl+Enter 换行 |
| 文件拖拽 | 全局 `dragover` → `dragleave` → `drop` 事件链 |
| 模态框 | 遮罩层 + 玻璃面板，点击遮罩层关闭 (`e.target === overlay`) |
| 状态提示 | Toast 组件，`visible` 类控制显隐，`setTimeout` 自动消失 |
| 空状态 | `.empty-state` 占位，图标 + 标题 + 引导文案 |
| 加载状态 | CSS `spin` 动画圆圈 + 可选文字 |

### 4.5 响应式

三断点策略，覆盖所有设备：

```css
@media (max-width: 1024px) { /* 平板：缩小侧边栏 */ }
@media (max-width: 768px)  { /* 手机横屏：堆叠布局 */ }
@media (max-width: 480px)  { /* 手机竖屏：最小适配 */ }
```

---

## 五、通信模式

跨项目统一的通信架构：

| 通道 | 端点模式 | 用途 |
|------|----------|------|
| WebSocket | `/ws` | 实时消息流、流式响应 |
| HTTP Fetch | `/v1/chat/completions` | OpenAI 兼容 API 调用 |
| HTTP 上传 | `/file/write` | 文件上传（`X-File-Name` 头传路径） |
| HTTP 静态 | `/file/read/package/` | 共享 JS/CSS 库 |

WebSocket 客户端统一实现：自动重连（最多 5 次，间隔 3 秒）、消息处理器注册模式。

---

## 六、新模块开发速查

### 前端模块

1. **HTML 模板与依赖**：严格遵循 §4.3 骨架模板，仅用两个标准依赖文件，禁止外部资源
2. **标题**：`『 星月智能 』模块名`
3. **语言**：`lang="zh-CN"`，中文注释
4. **样式**：CSS 变量定义令牌，`.glass-panel` 面板，`.btn-glass` 按钮
5. **主题**：`:root` 亮色 + `.dark-mode` 暗色覆盖
6. **图标**：Font Awesome 6.4.0
7. **布局**：背景层 + 玻璃效果层 + 主容器三层结构
8. **JS**：复杂用 ES Module 类架构，简单用函数式 `init/bindEvents/loadData`
9. **交互**：Enter 发送、拖拽上传、遮罩关闭模态框、Toast 提示
10. **响应式**：1024px / 768px / 480px 三断点
11. **滚动条**：全局隐藏

### Go 后端模块

1. **类型定义**：统一放在 `type.go` 文件中
2. **变量声明**：统一放在 `variable.go` 文件中
3. **职责分离**：业务逻辑不得与类型/变量定义混在同一文件
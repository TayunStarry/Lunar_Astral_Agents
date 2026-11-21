# 桌宠扩展：心情/动作单轮化 + Koharu 模型切换 验证报告

日期：2026-11-05
范围：`extensions/com.yaraflow.desktop-pet`（独立扩展仓库，未执行 `git init`）

---

## 结论（先看这里）

1. **调用链已变成单轮推理。** 每轮对话仍是 **2 次模型请求**：1 次回复（`POST /api/local-chat`）+ 1 次心情/动作判定（`POST /api/extensions/com.yaraflow.desktop-pet/llm-chat`，`model_pool=replyer`）。判定与回复**并发**，回复落地后最多等 **300ms**。相比改造前：请求次数没变、等待上限没变；**去掉的是 `tools` 参数、`tool_use` 模型池、扩展侧自造的「tool loop」调用协议**。判定结果由本进程解析 `{mood, action, reason}`，不再依赖任何工具调用语义。
2. **模型换成 Live2D 官方 Sample Data 的 Koharu（Koharu & Haruto 包中的女孩）。** 授权为 Live2D Free Material License（Live2D original character 类别），可商用/非商用，随作品分发；**不得单独再分发素材原件，不得修改**。
3. **动作白名单从 2 组变成 6 组**：`Tap / FlickUp / FlickDown / FlickLeft / FlickRight / Idle`，共 11 个 `.motion3.json`；白名单从新模型 `koharu.model3.json` 自动读取，未硬编码。
4. **包体积**：4,277,148 B → **1,849,937 B**（-2,427,211 B，-56.7%），贴图 1 张 2048×2048。
5. 构造、单测、端到端（桩）验证均通过；**真实主程序 + 真实模型联调仍未做**（见第 5 节）。

---

## 1. 单轮化改动

### 1.1 改造后的调用链

```
前端 POST /api/chat
  └─ bridge.respond(text)            // turnMu.TryLock，忙则 429
       ├─ goroutine: inferMood(text) // 1 次 chat completion，replyer 池
       │    └─ llmChatCtx(ctx, "replyer", moodPrompt(...), nil)   // 无 tools 参数
       │         └─ extractJSONObject → 六维校验 → matchMotion 硬白名单
       └─ localChat(text)            // 回复链路（失败时 SSE 补拿 / llm-chat 降级）
       └─ 回复落地后 select moodCh / time.After(300ms)
            └─ mood_from = "model" | "fallback"
前端 ChatBubble.say → view.playMotion(action) → 不在模型 Motion 列表则回落 Idle
```

关键文件：

- [mood.go](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/mood.go)：`inferMood` / `moodPrompt` / `parseMoodJSON` / `matchMotion` / `extractJSONObject` / `logMoodFailure`
- [bridge.go](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/bridge.go#L303-L312)：`llmChatCtx` 只发 `content` + `model_pool`，`history` 为空时不带
- [app.go](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/app.go)：`loadModel` / `loadModelMotions` 自动发现模型与动作组
- [main.ts](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/frontend/src/main.ts)：`MODEL_MOOD_VALID_MS = 90_000`、`applyModelMood`、`playMotion` 二次拦截、`model_url` 不再写死

### 1.2 保留的护栏（与改造前一致）

| 护栏 | 行为 |
|---|---|
| 与回复并发 | `go func(){ moodCh <- b.inferMood(text) }()`，不等判定才开始回复 |
| 等待上限 300ms | `moodWaitBudget`，超时直接 `mood_from=fallback`，丢弃判定结果 |
| 判定超时 6s | `moodTimeout`（context 截止） |
| 解析/校验失败整轮丢弃 | 无 JSON、缺维度、0~1 越界、动作不在白名单 → `moodResult{}` + 节流日志 |
| 结果有效期 90s | `MODEL_MOOD_VALID_MS`，期间 `/api/status` 六维不覆盖表情 |
| 前端二次拦截 | `playMotion(name)` 返回 false 时回 `Idle`，并上报 `/api/action-ack` |

### 1.3 清理掉的死代码

- 假工具定义（原 `tool_use` 池里的 motion 工具 schema）与 `tools` 请求参数；
- `matchMotion` 之前那层「模拟 tool loop / 工具结果回填」的调用；
- `TestRespondUsesLocalChatAndToolMood` 等命名与断言改为单轮模型口径（`TestRespondUsesLocalChatAndModelMood`、`TestMoodTimeoutDoesNotBlockReply`）；
- 前端 `TOOL_MOOD_VALID_MS` / `applyToolMood` 全部改名，`mood_from` 判定改为 `"model"`。

代码中已无 `tool_use` / `tools` / `tool_choice` 引用（仅 [mood.go](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/mood.go#L15) 一行注释解释为何不使用）。

### 1.4 单轮化验证

- `GOWORK=off go vet ./...` → 退出码 0
- `GOWORK=off go test ./... -count=1` → `ok yaraflow-desktop-pet 6.056s`（8 个用例）
- `build.ps1` 四步（npm install / tsc / vite / go build）→ `BUILD_EXIT=0`，`desktop-pet.exe 38.61 MB`
- 桩日志实测：每轮只出现 **1 条** `POST llm-chat pool=replyer schema=True`，无 `tool_use`：

```
04:30:17.012 POST llm-chat pool=replyer schema=True action=Tap
04:30:20.121 POST llm-chat pool=replyer schema=True action=FlickLeft
04:30:23.231 POST llm-chat pool=replyer schema=True action=FlickUp
04:30:26.355 POST llm-chat pool=replyer schema=True action=FlickDown
04:30:29.501 POST llm-chat pool=replyer schema=True action=FlickRight
04:36:48.045 POST llm-chat pool=replyer schema=True action=Idle
04:37:15.741 POST llm-chat pool=replyer schema=True action=NopeMotion
04:37:32.184 POST llm-chat pool=replyer schema=True action=Tap
```

> 说明：扩展现有 `/llm-chat` 端点没有 JSON 模式（`response_format` 未实现），因此按约定用纯文本 + 容错解析（`extractJSONObject`），不额外增加调用次数。

---

## 2. 模型调研（≥5 个候选，逐项给出处）

### 2.1 判定口径

- 动作数按 **Motion 组**计（模型给的动作名就是组名，组内是不同动画文件）；
- 授权必须是官方 Free Material / 官方 sample / 明确开源；
- 体积优先 10–20MB 以内；
- 必须能被 `pixi-live2d-display` cubism4 + Cubism Core 4 加载。

### 2.2 候选对比（体积、贴图、动作均为本地实测）

数据来源：官方 [Live2D/CubismWebSamples](https://github.com/Live2D/CubismWebSamples) 仓库 `Samples/Resources`
（本次实测 commit `b1de66b0b1f1cb881d95fb6158622aeb6a2827bd`，2026-04-02）；Koharu 为官方 Sample Data
[Koharu & Haruto](https://www.live2d.com/en/learn/sample/koharu-haruto/)（经镜像
[gzamon/luna-ai/Live2D/live2d-model/koharu](https://github.com/gzamon/luna-ai/tree/main/Live2D/live2d-model/koharu) 下载）。

| 模型 | 动作组（组内文件数） | Motion 文件 | 表情 | 物理 | Cubism | 贴图 | 整包大小 | 授权类型 | 可直接分发 |
|---|---|---|---|---|---|---|---|---|---|
| **Koharu** | Tap(4) / Idle(3) / FlickUp(1) / FlickDown(1) / FlickLeft(1) / FlickRight(1) = **6 组** | **11** | 无 | 有 | 3 | 2048×2048 ×1 | **1,849,937 B (1.76MB)** | Free Material（Live2D original character） | 可随作品分发；不可单独再分发原件、不可修改 |
| Haru | Idle(2) / TapBody(4) = 2 组 | 6 | 8 | 有 | 3 | 2048×2048 ×2 | 4,277,148 B (4.08MB) | Free Material | 可 |
| Hiyori | Idle(9) / TapBody(1) = 2 组 | 10 | 无 | 有 | 3 | 2048×2048 ×2 | 4,923,918 B (4.70MB) | Free Material（Individual terms：不得改动设计） | 可（不得改设计） |
| Mao | Idle(2) / TapBody(6) = 2 组 | 8 | 8 | 有 | 3 | 2048×2048 ×1 | 4,321,713 B (4.12MB) | Free Material | 可 |
| Mark | Idle(6) = 1 组 | 6 | 无 | 有 | 3 | 2048×2048 ×1 | 691,046 B (0.66MB) | Free Material（须保留漫画角色特性） | 可 |
| Rice | Idle(1) / TapBody(3) = 2 组 | 4 | 无 | 有 | 3 | 2048×2048 ×2 | 3,152,599 B (3.01MB) | Free Material | 可 |
| Ren | Idle(1) / TapBody(2) = 2 组 | 3 | 5 | 有 | 3 | 2048×2048 ×1 | 2,530,402 B (2.41MB) | Free Material | 可 |
| Wanko | Idle(3) / TapBody(2) = 2 组 | 5 | 无 | 有 | 3 | 1024×1024 ×1 | 765,549 B (0.73MB) | Free Material（须尊重麻糬主题） | 可 |
| ~~Natori~~ | Idle(3) / TapBody(5) = 2 组 | 8 | 11 | 有 | 3 | 2048×2048 ×1 | 3,485,976 B (3.32MB) | **Collaboration Character** | **不可**：不得商用、不得修改、不得分发 |

（Haruto 与 Koharu 同属一个官方 Sample 包，本次未单独下载测量，不列入候选。）

### 2.3 授权核对（模型授权 与 Cubism Core 授权分开）

#### A. 模型素材：Live2D Free Material License

- 协议：[Free Material License Agreement（EN）](https://www.live2d.com/eula/live2d-free-material-license-agreement_en.html)
- 补充条款：[Terms of Use for Live2D Cubism Sample Data](https://www.live2d.com/eula/live2d-sample-model-terms_en.html)
- 官方页面：[Koharu & Haruto](https://www.live2d.com/en/learn/sample/koharu-haruto/)（页面明确写明使用需同意上述两份协议）
- 类别：Sample Data Terms 的 *Live2D Original Characters* 列表包含 **Koharu & Haruto**；Natori 属于 *Collaboration Characters*（不可商用/不可分发）。

原文关键句（Free Material License Agreement）：

> **2.1.3 Live2D Original Character License** — “The Customer … is licensed to **use, alter and Distribute** Live2D Original Character for Purpose of Use only.”
>
> **2.1.3.1 Use by General User or Small-Scale Enterprise User** — “Purpose of Use: **irrespective of commercial or Non-commercial purposes**”
>
> **4.1.1 No Redistribution** — “Except as expressly permitted in this Agreement, the Customer may not **Redistribute all or part of the Material** to third party.”
>
> **4.1.2 No Modifications** — “Except as expressly permitted …, the Customer may not modify (including significantly altering the original balance of the body …), port, adapt, or translate the Material”
>
> **2.1.5 Copyright Notice** — “The Customer, in the Derivative Work developed through using the Material, **shall indicate the copyright notice** designated in terms and conditions …”

版权声明原文（Sample Data Terms）：

> “This content uses sample data owned and copyrighted by Live2D Inc. The sample data are utilized in accordance with terms and conditions set by Live2D Inc. This content itself is created at the author’s sole discretion.”

结论：**可商用、可随作品分发**；**不可单独把模型素材再分发**，**不可修改模型**，**必须保留版权声明**。
本目录已附 [LICENSE-NOTICE.md](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/assets/live2d/Koharu/LICENSE-NOTICE.md) 记录来源、协议链接与声明原文。

如需把本扩展作为独立可下载的「模型素材包」发布，则超出 4.1.1，需要另行获得 Live2D 许可。

#### B. Cubism Core：Live2D Proprietary Software License（另一份协议）

- 协议：[Live2D Proprietary Software License Agreement（EN）](https://www.live2d.com/eula/live2d-proprietary-software-license-agreement_en.html)
- 本地文件头部原文（[live2dcubismcore.min.js](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/assets/live2d/core/live2dcubismcore.min.js)）：

> “This file is licensed pursuant to the license agreement below.
> This file corresponds to the **‘Redistributable Code’** in the agreement.”

- 协议原文关键句：

> **1.14 “Redistribute”** — “to perform, show, publicly transmit, display or distribute of part or whole duplicate of the Software …”
>
> **1.15 “Redistributable Code”** — “the Object Code form or Source Code form which is indicated in the **‘RedistributableFiles.txt’** file included in the Software …”
>
> **2.1 Software License and Exemption of Publication** — “Live2D grants the Customer … a limited, non-exclusive, non-sublicensable, and non-transferable license to use the Software for the sole purpose of Publishing the Derivative Work. However, except for the case falling under Section 2.2, the Customer may not Publish or Distribute Derivative Work … unless otherwise agreed in writing with Live2D.”
>
> **2.2 Exemption … General Users, Qualified Educational Institutions and Small-Scale Enterprises** — “Live2D may exempt such party from entering into ‘Live2D Publication License Agreement’ and paying the applicable license fee.”

结论：**Core 与模型是两套授权**。Core 文件本身是协议定义的 Redistributable Code，随作品分发；发布侧另受 SDK Publication/Release License 约束——企业上年度销售额 ≥1000 万日元需取得
[Cubism SDK Release License](https://www.live2d.com/en/download/cubism-sdk/release-license/)
（`CubismWebSamples/LICENSE.md` 原文：“All business users must obtain a Cubism SDK Release License. ‘Business’ means an entity with the annual gross revenue more than ten million (10,000,000) JPY …”）。

#### C. 加载兼容性

- `pixi-live2d-display` README（[GitHub](https://github.com/guansss/pixi-live2d-display)）：

> “Cubism 4 is **backward-compatible with Cubism 3 models**.”
>
> “Requirements — PixiJS: 6.x / **Cubism core: 2.1 or 4**”

- Koharu 的 `model3.json` 为 `"Version": 3`，由现有 `live2dcubismcore.min.js` + cubism4 分支加载成功（第 3 节实测）。

### 2.4 选型理由

**为什么是 Koharu，而不是动作总数最多的那个：**

- 需求是 **Motion 组 ≥6**，因为动作白名单按组名下发（模型只能返回组名）。候选里只有 Koharu 达到 6 组。
- 动作总数最多的 Hiyori（10 个文件）有 **9 个都堆在 Idle 组**，实际只暴露 `Idle`/`TapBody` 两个可判定动作；Mao（8 个）同理只有 2 组。选它们等于换皮不换能力。
- Haru 是原本就在用的模型（2 组、4.08MB）；换 Koharu 后组数 ×3、体积 -56.7%。
- Natori 动作够多且能加载，但属于 Collaboration Character，**明确不可商用、不可分发**，直接排除。
- Koharu 的四个 Flick 方向组天然适配桌宠的拖拽/甩动方向（后续可接手势），Idle 组有 3 个动画可轮播，符合桌宠「不呆站」的需求。
- 体积 1.76MB，远低于 10–20MB 目标；单张 2048 贴图，桌宠小尺寸显示足够。

---

## 3. 换上去并验证

### 3.1 落盘与自动发现

- 目录：`assets/live2d/Koharu/`（`koharu.model3.json`、`koharu.moc3`、`koharu.physics3.json`、`koharu.cdi3.json`、`koharu.2048/texture_00.png`、`motion/01..09 + idle + idle_02`），Core 路径未改（`assets/live2d/core/live2dcubismcore.min.js`）。
- 启动日志：

```
动作白名单=[FlickDown FlickLeft FlickRight FlickUp Idle Tap]（来源 koharu.model3.json）
```

白名单由 [app.go](file:///f:/Euton/YaraFlow/extensions/com.yaraflow.desktop-pet/app.go) 的 `loadModel` / `loadModelMotions`
扫描 `assets/live2d/*/*.model3.json` 并读取 `FileReferences.Motions` 得到，**没有硬编码**。
前端也不再写死模型路径，由 `/api/pet` 的 `model_url` 下发。

### 3.2 体积差

| | 文件数 | 字节 | MiB |
|---|---|---|---|
| 换前 Haru | 47 | 4,277,148 | 4.08 |
| 换后 Koharu | 16 | 1,849,937 | 1.76 |
| 差值 | -31 | **-2,427,211** | **-56.7%** |

（`desktop-pet.exe` 不变，仍为 38.61MB；模型是外部资产目录，不打进 exe。）

### 3.3 动作逐组播放截图（6/6 组）

桩把每轮 `action` 依次设为组名，每轮点开气泡发送后截图：

| # | action | 桩日志 | 前端回执 | 截图 |
|---|---|---|---|---|
| 1 | Tap | `pool=replyer schema=True action=Tap` | `played=true mood_from=model` | [01_Tap.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/01_Tap.png) |
| 2 | FlickLeft | `action=FlickLeft` | `played=true mood_from=model` | [02_FlickLeft.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/02_FlickLeft.png) |
| 3 | FlickUp | `action=FlickUp` | `played=true mood_from=model` | [03_FlickUp.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/03_FlickUp.png) |
| 4 | FlickDown | `action=FlickDown` | `played=true mood_from=model` | [04_FlickDown.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/04_FlickDown.png) |
| 5 | FlickRight | `action=FlickRight` | `played=true mood_from=model` | [05_FlickRight.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/05_FlickRight.png) |
| 6 | Idle | `action=Idle` | `played=true mood_from=model` | [06_Idle.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/06_Idle.png) |

说明：按组逐个播放，Tap 组内 4 个、Idle 组内 3 个文件未穷举（每次只随机播组内一个），11 个文件均通过 `model3.json` 可被引擎解析。

### 3.4 非法动作拦截

桩返回 `action=NopeMotion`：

- pet 日志：`心情动作判定降级：动作不在白名单: "NopeMotion"`
- 前端无动作回执（未播放），气泡正常出字 → [07_illegal_NopeMotion_rejected.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/07_illegal_NopeMotion_rejected.png)
- 下一轮恢复：日志 `action=Tap`、回执 `played=true`

### 3.5 模型缺失 / 文件损坏降级（不白屏）

| 场景 | 日志 | 结果 |
|---|---|---|
| 模型目录整体缺失 | `动作白名单=[Idle]（来源 .）` | 前端提示未找到 `*.model3.json`，回落 2D 形象（`models/deepseek.psd`）→ [08_degraded_no_model.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/08_degraded_no_model.png) |
| `model3.json` 截断损坏 | `动作白名单=[Idle]（来源 broken.model3.json）` | Live2D 加载抛错被捕获，回落 2D 形象 → [09_degraded_broken_model.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/09_degraded_broken_model.png) |
| 正常 | `动作白名单=[FlickDown … Idle Tap]（来源 koharu.model3.json）` | Koharu 正常渲染 → [10_final_koharu.png](file:///f:/Euton/YaraFlow/docs/live2d-verification/10_final_koharu.png) |

> 注：最后两轮验证时桌面处于锁屏，普通屏幕截图取不到窗口，改用 `PrintWindow(PW_RENDERFULLCONTENT)` 直接抓窗口内容；图中透明区域呈黑色属正常现象（窗口本身是透明置顶的）。

### 3.6 请求数与延迟

- 每轮仍为 2 次请求（回复 1 + 判定 1）；**没有因为单轮化变成 3 次**；
- 判定与回复并发，回复落地后等待上限 `300ms` 未变；
- 去掉 `tools` 参数后判定请求体更小；不再有扩展侧模拟的工具调用往返，因此判定链路的**实际耗时只会减少，不会增加**（没有新增调用）。

---

## 4. 交付物

- 代码：见 1.1 文件列表
- 模型：`assets/live2d/Koharu/`（含 `LICENSE-NOTICE.md`）
- 截图：`docs/live2d-verification/01..10_*.png`
- 构建产物：`extensions/com.yaraflow.desktop-pet/desktop-pet.exe`（38.61MB）

模型目录与扩展仓库均未进 git（扩展目录无 `.git`，未执行 `init`）。

---

## 5. 还没做的（如实标注）

1. **真实主程序联调未做。** 本次端到端用的是本地桩（`localhost:8088` 模拟 register / heartbeat / status / local-chat / llm-chat / events），未接入真实 YaraFlow 主程序，因此 `local:<UserID>` 会话归属、记忆落库、真实 persona/表达约束**未实测**。
2. **SSE 断线补拿未实测。** 桩对 `/api/local-chat/events` 返回 204，`sseRecoverWait` 路径只有单元测试覆盖。
3. **高 DPI / 多显示器未测。** 本次环境为 100% 缩放单屏（2048×1280）；150% 缩放下漫游边界换算未回归。
4. **Koharu 没有 Expressions。** 心情只能通过物理 + 参数（`live2dPet.ts` 的六维映射）表达；若需要「表情」级反馈要另找带 Expressions 的模型（Haru/Mao/Natori 有 8–11 个表情，但动作组不足）。
5. **Haruto 未单独测量/评估**（与 Koharu 同包）。
6. **Flick 四个方向组尚未接拖拽手势**，目前仅由心情判定触发；接入属于后续产品化改动。
7. **授权提示**：企业年销 ≥1000 万日元时，发布还需 Cubism SDK Release License；单独分发模型素材包需另行授权（Free Material License 4.1.1）。

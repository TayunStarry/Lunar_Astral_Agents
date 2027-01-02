# 演出视频（Performance video）任务体系定义

> 适用：星月艺术工坊 `subsystem/art_studio` 的「演出」分类节点与 `performance` 工作流模板。本文描述已实现的代码契约与任务定义；演出静态资源已全部纳入 `subsystem/assets_embed` 并随 `Lunar_ArtStudio.exe` 嵌入，完整流程已通过真实模型端到端验收。

## 1. 任务目标

以 `subsystem/assets_embed/assets/performance` 内嵌的星月科普局三人动作帧（`.webp`）、16:9 背景包（`.webp`）、BGM 曲库（`.ogg`）与音色为素材基底（制作源保留在 `environment/resource`，运行期不再读取），内嵌资源在作品 HTML/show 中统一通过 HTTP API 引用而不复制，输入任意话题原始素材与可选指定图片，自动完成：

```
主持团 + 话题素材 + 可选指定图片
        ↓
联网检索补充资料（可关闭）
        ↓
三人（可动态调整）姐妹式演出剧本
        ↓
逐句角色专属 TTS 配音 + 场景背景 / 讲解配图 / 转场 CG + BGM
        ↓
统一作品文件夹（HTML 演出视频 / 实时录制视频 / 两者）
```

最终交付可直接运行的节点化工作流（模板「演出视频自动生成」）、完整任务体系定义（本文件），以及统一归档、可直接播放的演出视频产物。

## 2. 素材基底

| 资源 | 路径 | 说明 |
|---|---|---|
| 主持团清单 | `subsystem/assets_embed/assets/performance/hosts/manifest.json` | 角色、动作帧目录（`frame_dirs`：`yuehua→lunar-frames`、`liuli→crystal-frames`、`yutong→yutong-frames`）、WebP 帧格式与分类元数据（经 `assets.ReadArtStudioHostManifest` 读取） |
| 透明动作帧 | `subsystem/assets_embed/assets/performance/hosts/<frameDir>/<action>.webp` | WebP RGBA 透明底，共 72 张；`/api/performance/asset/{host}/{action}.webp` 输出，作品夹不复制 |
| 16:9 舞台背景 | `subsystem/assets_embed/assets/performance/backgrounds/16x9/*.webp` + `backgrounds/manifest.json` | 6 场景（`chat_room / explainer_studio / formal_stage / interview_lounge / roundtable_room / starlit_observatory`）× 3 风格（`clean / cozy / starry`）共 18 张；清单 `assets.pattern` 指向 `.webp`，保留 16:9 / 4:3 / 9:16 全比例布局与 `single / duo / trio / multi` 站位框，演出固定使用 16:9 |
| 角色参考音色 | `subsystem/assets_embed/assets/voice/*.wav` | 月华 `lunar-template.wav`、琉璃 `crystal-template.wav`、语瞳 `yara-flow-template.wav` |
| 预生成 BGM 曲库 | `subsystem/assets_embed/assets/performance/music/*.ogg` + `music/manifest.json` | 13 首 `.ogg`，文件名统一为无空格 ASCII 安全名（`take-01/02`、`deepseek-4-1-flash`、`qwen-3-7-pro`、`minimax-music-045/050/051` 等），`manifest.json` 保留可读展示名与标题；`/api/performance/bgm/<safe-file>` 提供流并支持 Range，构建时不复制 |

动作帧精确 ID（24 个）：`c01_speak_open`、`c02_speak_closed`、`c03_puffed`、`c04_shy`、`c05_angry`、`c06_laugh`、`c07_cry`、`c08_dizzy`、`c09_shock_oo`、`c10_sweat_speechless`、`c11_blank`、`c12_cross_no`、`c13_heart`、`c14_praise`、`c15_sit`、`c16_magnifier`、`c17_drink`、`c18_jump`、`c19_carry`、`c20_gt_lt_open`、`c21_wink_tongue`、`c22_gt_lt_closed`、`c23_uwu`、`c24_eq_eq`。

## 3. 角色设定

主持团定义在 `performance.go` 的 `perfHostSeeds`，`GET /api/performance/catalog` 统一返回；`performance.js` 的 `PERF_HOST_FALLBACK` 仅在后端不可用时兜底。

### 月华（`yuehua`）
- 定位：星月科普局大姐，犀利吐槽担当。
- 优势：擅长绘画与音乐，知识储备广，嘴硬心软。
- 风格：毒舌金句、吐槽与拆台，关键时刻护妹；配色 `#D84463 / #2C2229`。
- 参考音色：`lunar-template.wav`。

### 琉璃（`liuli`）
- 定位：星月科普局二姐，温柔知识解说。
- 优势：擅长操作音乐与写文件，条理清晰、善于把复杂知识讲明白。
- 风格：温柔补刀、慢条斯理拆解，偶尔腹黑；配色 `#6E7BE8 / #8FD0FA`。
- 参考音色：`crystal-template.wav`。

### 语瞳（`yutong`）
- 身份：星月科普局新晋主持、月华和琉璃最小的妹妹，团队里的元气甜心与脑洞提问担当。
- 外观：绯粉与浅蓝配色的活力少女，俏皮马尾与星星发饰，明亮大眼睛，常带麦克风与科普手卡。
- 性格：好奇心旺盛、情绪外放、直球爱吐槽；脑回路跳跃，敢在两位姐姐面前提出看似幼稚却切中要害的问题；被夸会害羞，被敷衍会气鼓鼓；遇到不懂会立刻追问，认准的事实认真查证，不装懂。
- 表达视角：初学者直觉派，始终站在普通观众一侧，用生活直觉和奇怪比喻追问「为什么」，负责把专业概念翻译成人话，也负责戳破两位姐姐绕口令式甩锅。她不是只会卖萌的吉祥物，常用最朴素的问题戳中核心。
- 说话风格：口语化、短句多、语气词活泼（诶、等等、真的假的、好离谱）；吐槽时奶凶，撒娇和卖萌自然；会接梗但不堆砌网络烂梗，不刻意降智，每句推进话题或制造互动。
- 口头禅：「诶等等，这不对吧？」「所以……重点到底是哪个啊！」「姐姐们别吵了，先听我说完嘛。」「这个我必须替观众问一句！」「好家伙，知识它突然攻击我。」
- 互动关系：与月华互怼其实是在求关注，月华被外人质疑时会第一时间护姐；与琉璃最亲，常拉着二姐结盟吐槽大姐，但被琉璃温柔补刀时会气鼓鼓；观点冲突来得快去得也快，转场后能自然接梗。
- 默认动作：`c01_speak_open`。
- 参考音色：`subsystem/assets_embed/assets/voice/yara-flow-template.wav`（`GET /api/performance/voice/yutong`）。

## 4. 输入定义

| 输入 | 节点 | 说明 |
|---|---|---|
| 话题原始素材 | `perf.brief.topic` 或 `text` 输入端口 | 科普资料、新闻内容、普通话题文本、画面内容探讨等任意形式 |
| 补充要求 | `perf.brief.extra` | 可选，例如吐槽力度、结尾引导、强调角色 |
| 指定图片 | `perf.brief.image` / `images` 端口 | 可选，单张或多张；由 `perf.visuals` 全部编排进逐句讲解配图，确保成片出现 |
| 出演阵容 | `perf.hosts` | 默认勾选月华 / 琉璃 / 语瞳全员；`mode=all` 全员出场，`mode=auto` 由 AI 从勾选池按话题动态选择 1–3 位 |
| 联网检索 | `perf.search.enabled` + `keywords` | 默认开启；需要补充事实、数据或背景时调用宿主联网搜索 |
| 剧本参数 | `perf.script.title / tone / targetDuration / transitions` | 标题可留空；默认目标 90 秒、2 次转场 |
| 输出形式 | `perf.generate.presentation / outputFormat / title` | 呈现：`dialogue` 动态对话框 / `subtitle` 底部视频字幕；输出：`html` / `video` / `both` |
| 配乐来源 | `perf.bgm.source / presetId / style / lyrics / duration / volume / loop` | `preset` 预生成曲库、`generate` 动态合成、`library` 现成音频、`none` 不使用 |

## 5. 节点与自动化工作流

模板：`performance`「演出视频自动生成」，12 节点 16 连线：

| 节点 | 输入端口 | 输出端口 | 关键配置 |
|---|---|---|---|
| `perf.hosts` 演出主持团 | — | `PERF_CAST` | 角色多选卡片（默认全员）、`mode` all/auto、刷新目录 |
| `perf.brief` 演出素材 | `text?` `image?` `images?` | `PERF_BRIEF` | 话题 textarea、补充要求、指定图片 |
| `perf.search` 演出联网检索 | `brief?` `query?` | `RESEARCH` | `enabled` 开关、补充关键词 |
| `perf.script` 演出剧本 | `model` `cast?` `brief?` `research?` `topic?` `notes?` | `PERF_SCRIPT` `TEXT` | 文本模型、标题、风格、目标时长、转场数量 |
| `perf.voice` 演出配音 | `model` `script` | `PERF_AUDIO` | 语音模型（需 `voiceClone` 能力） |
| `perf.visuals` 演出视觉 | `model?` `script` `brief?` | `PERF_VISUALS` | 图像模型（可选）、负面提示词、逐句配图上限 0–12（默认 6） |
| `perf.bgm` 演出配乐 | `model?` `script?` `audio?` | `BGM` | 来源、曲目 / 风格 / 歌词 / 时长、音量、循环 |
| `perf.generate` 演出合成 | `script` `voice` `visuals?` `bgm?` | `PERFORMANCE` | 呈现形式、输出形式、作品名称 |
| `perf.preview` 演出预览 | `PERFORMANCE` | — | iframe / video 预览、打开页面、放大视频 |

模型加载器由模板自带 3 个：文本（`chat`）、语音（`tts`）、图像（`image`），通过 `local_data/config/models.yaml` 推导默认方案；默认配乐走预生成 BGM 曲库，不装载音乐模型。需要工作流动态合成时，从节点菜单添加「模型加载器（音乐）」并连到 `perf.bgm` 的 `model` 端口即可。

## 6. 剧本阶段契约

`perf.script` 将文本模型输出归一化为：

```json
{
  "title": "作品标题",
  "subtitle": "副标题",
  "logline": "一句话看点",
  "tone": "轻松有趣、姐妹互怼、有知识含量",
  "estimatedDuration": 92,
  "cast": ["yuehua", "liuli", "yutong"],
  "scenes": [
    { "id": "s1", "title": "场景名", "purpose": "场景目的", "backgroundPrompt": "16:9 背景提示", "bgmMood": "轻快" }
  ],
  "transitions": [
    { "index": 1, "afterLine": 6, "title": "转场标题", "caption": "转场字幕", "cgPrompt": "转场 CG 提示" }
  ],
  "lines": [
    {
      "index": 1, "speaker": "yutong", "speakerName": "语瞳",
      "text": "台词", "mood": "好奇", "action": "c18_jump",
      "sceneId": "s1", "visualPrompt": "讲解配图提示", "pauseAfter": 0.32
    }
  ],
  "bgm": { "title": "配乐名", "style": "音乐风格", "lyrics": "可选歌词", "volume": 0.28 },
  "outro": {
    "message": "片尾收束金句（承接本期看点，不重复台词原文）",
    "signoff": "感谢观看 · 记得点赞关注，我们下期见！",
    "teaser": "可选的下期预告短句"
  }
}
```

约束：
- 剧情必须有起承转合，包含观点冲突、互相调侃、互怼、补刀与反转；避免单向输出。
- 转场数量与 `transitions` 节点配置一致；`afterLine` 严格递增（1 起始的行号），不重复、不越界。
- `action` 必须属于 24 个标准动作之一；非法值按角色默认动作或 `c01_speak_open` 兜底；连续同一说话人超过 3 句自动轮换。
- **收束谢幕**：剧本最后 2–3 句必须专门承担收尾职责——收束金句、温柔余味或互动发问，最后一句必须是明确的谢幕/道别或下期预告（动作优先 `c13_heart` / `c14_praise` / `c15_sit`），不能停在知识点上突然结束；同时输出结构化 `outro`（`message` 缺省回退 `logline`，`signoff` 缺省「感谢观看 · 记得点赞关注，我们下期见！」）。
- `castMode=auto` 时模型从勾选池返回 1–3 位 `cast`，前端再按角色池过滤；`all` 时固定为勾选的全部角色。
- 模型输出偶发未转义英文双引号、字符串内直接换行、尾随逗号或被截断时，前端 `parsePerfScriptJson` 会先做定向修复与截断补齐；仍无法解析时 `perf.script` 自动重试一次（提示改用中文引号、不换行、严格输出单一 JSON），避免偶发格式问题中断整条工作流。
- `perf.search` 检索到的资料作为 `research` 注入提示词；无检索时仅使用话题素材与补充要求。

## 7. 资源匹配与生产规则

1. **逐句配音**：`perf.voice` 按 `speaker` 读取 `/api/performance/voice/<id>` 的参考 WAV（base64 data URL），逐句调用 `POST /api/run/tts`（`ephemeral:true`），返回临时 WAV data URL 与真实时长；任何一句失败即中止并报出句号与角色；参考音色缺失或模型不支持克隆会显式拒绝。
2. **视觉素材与内嵌背景包**：
   - 每幕场景自动从内嵌 `backgrounds/manifest.json` 选择场景类型、风格与 `16x9` 站位布局：按标题/用途/背景提示/配乐情绪做关键词评分（优先级 `starlit_observatory → explainer_studio → roundtable_room → chat_room → interview_lounge → formal_stage`，讲解室补充 `大屏/图文/示意图`、圆桌补充 `白板/围桌` 线索），无命中按轮转兜底；风格规则为 `starlit_observatory → starry`、`chat_room / interview_lounge → cozy`、其余 `clean`（文本含 宇宙/天文/物理/科技/星空/银河 时用 `starry`）；前后端使用同一套规则；
   - 后端在 `layout` 中保留 `overlay_zones / protected_zones` 并归一化出 `visualZone / visualZoneKind / visualZoneLabel` 作为讲解配图落位框（讲解室关键展示面 `display_screen`、圆桌白板 `whiteboard`、访谈留白墙 `info_wall` 统一扩大为右侧宽幅展示区 `{x:.525,y:.062,w:.462,h:.655}`，左起 52.5%、右至 98.7%，比旧预留面更大并向右延展；其他场景无展示面返回空，由播放器回退右侧浮动卡）；
   - 未显式提供 `visuals.backgrounds` 时，`/api/performance/build` 不复制内嵌背景，而是为每幕写 `sceneType / style / backgroundSource / layout`（`stage/positions/overlay_zones/protected_zones/visualZone/usage`），`background` 写 `/api/performance/background/<scene>/<style>` 且 `backgroundSource` 为 `embedded`；显式指定或模型生成的背景仍优先写入本地 `assets/backgrounds/bg-XX.*` 覆盖并标记 `backgroundSource:"custom"`，同时保留内嵌站位布局，但播放器不再把配图塞进不匹配的内嵌背景预留位；
   - `perf.visuals` 提供「场景背景来源」下拉：默认 `embedded` 直接使用内嵌背景包并跳过场景背景生成，只生成转场 CG（16:9）与选中的逐句讲解配图（4:3）；切到 `generated` 且连接图像模型时才生成场景背景覆盖；未连接图像模型时不报错：只编排指定图片 + 使用内嵌背景包，并在节点字段中警告；
   - 「演出素材」的全部指定图片按台词位置均匀分配进 `visuals`，保证出现；
   - 所有生成图使用 `ephemeral:true`，不写资源库；由 `/api/performance/build` 统一保存一份到作品夹。
3. **BGM 三条路径**：
   - `preset`：`GET /api/performance/catalog` 的 `bgmPresets`（内嵌 `assets_embed:performance/music`，13 首 `.ogg`）直接调用 `/api/performance/bgm/<safe-file>`，构建时只在 show.json / HTML 写入 API 地址；
   - `generate`：调用 `/api/run/music` 动态合成；`style` / `lyrics` 可使用节点覆盖，缺省取剧本 `bgm.style` / `bgm.lyrics`，均为空时生成纯音乐哼唱式兜底；
   - `library`：使用连接的 `AUDIO` 输入（如 `audio.source` 或 `music.generate`）。
   - 统一支持音量与是否循环。
4. **动效与呈现**：
   - 发言角色强调（图层置顶 + 透明度）：所有主持保持等大基线 `scale=1`；当前发言者图层置顶（`z-index:4` / Canvas 最后绘制）、`opacity:1`，进入新台词/新动作帧时触发一次独立阻尼弹性 Q 弹缩放（`0.56s`，`perfElasticPop`：`0.30 * exp(-3.2p) * sin(2π*1.35p)`，先过冲后回弹并收束回 `1.0`）；`c01_speak_open` / `c02_speak_closed` 口型帧按 `0.16s` 交替且不重复触发 Q 弹；
   - 非发言角色：保持等大 `scale=1`、`opacity:.68`、不置顶；发言者切换或说完后立即恢复原图层顺序与半透明状态；
   - 主持站位按当前场景 `layout.positions` 的 `single / duo / trio / multi` 框（以框底部中心为锚点、框高为方图高度）布置，无 layout 时回退旧固定站位；整组按 Q 弹最大过冲 `1.30×` 与 4.2% 安全边距平移，保证最左侧月华在静立与弹起时都不贴边、不出画；Canvas 录制与 HTML 播放器共用；
   - 场景背景交叉淡入（内嵌背景走 `/api/performance/background/<scene>/<style>`）；讲解配图卡在对应台词期间滑入并落入当前场景 `layout.visualZone` 右侧宽幅展示区（自定义背景/无展示面场景回退右侧浮动卡），图层位于主持人之下、由前景主持人自然叠压；Canvas 与 HTML 均按 `contain` 完整呈现 4:3 配图并带居中胶囊说明字幕；转场 CG 全屏覆盖，只显示主题标题与字幕，不显式标注「转场」；
   - 对话呈现二选一：`dialogue` 动态对话框（含角色名与角色主题色）或 `subtitle` 底部字幕条。
5. **音画同步时间轴**（前后端一致）：`leadIn=0.65s`、默认句间隙 `0.32s`（`pauseAfter` 夹取 0.18–1.15s）、转场停顿 `1.78s`（转场 `start=prevEnd+0.08`，持续 `1.58s`）；逐句时长来自 WAV 真实时长。最后一句结束后留 `0.25s` 呼吸再进入固定 `3.6s` 的片尾谢幕卡，演出总时长以谢幕卡结束时间为准（`show.outro = {start, end, message, signoff, teaser}`，HTML 播放器、Canvas 录制视频与三份归档文件共用）。
6. **片尾谢幕卡**：星月谢幕海报式结尾图（HTML 与 Canvas 录制一致）——深紫星月底叠加星轨弧线、双椭圆轨道、渐变月牙、舞台光晕与地面反射线；左侧编辑式排版：星月徽记 +「星月科普局 · 本期完」胶囊、大字标题、副标题、渐变星点分隔线、左侧渐变引文竖条承载收束金句、金粉渐变道别胶囊与可选下期预告；左下 `CAST · 本期出演` 名单含角色定位；右侧主持团按 56% 画面高度（单/双/多人自适应）错落排布并完整落在安全区内，直接放大展示透明全身比心动作帧 `c13_heart`，不套圆形头像框、不裁切出画；底部 `LUNAR ASTRAL AGENTS · 星月智能` 落款与 `END · 本期完 / SEE YOU NEXT TIME` 收尾。进入片尾时 BGM 平滑淡出，HTML 播放器保留谢幕画面与「再看一遍」按钮。
7. **联网搜索**：`perf.search` → `/api/web-search` → 宿主 `/web-search/`；只用于补充资料，可随时关闭；宿主不可达或搜索失败时显式报错并提示可关闭重试。
8. **统一作品归档**：`/api/performance/build` 只将本作品产出写入 `local_data/multimedia/generated/performances/<作品名>/`——逐句 WAV、显式自定义背景、讲解配图、转场 CG、资源库/动态合成 BGM、独立主题封面 `cover.*`、`show.json` / `script.json` / `timeline.json` / `performance.html`（可选 `performance.webm/.mp4`）；内嵌背景（`.webp`）、主持动作帧（`.webp`）与预生成 BGM（`.ogg`）一律通过 `/api/performance/background|asset|bgm/...` HTTP API 引用，不复制到作品夹。封面优先接收前端画布合成的 `coverDataUrl`（1280×720 首幕背景 + 出演主持比心帧 + 正式标题；主持按 1536×1536 动作帧完整包围盒预留安全边距，三/双/单人构图右侧与底部均不裁切），未提供时按转场 CG → 配图 → 自定义背景 → 内嵌背景兜底。失败清理新建目录。所有媒体读取只接受 data URL、`local_data` 文件、`assets_embed:performance/...` 内嵌资源或 `/api/performance/bgm/` 引用，拒绝路径穿越与开发目录读取。详细目录见 README。

## 8. 输出标准

- HTML 演出视频：`performance.html` 可直接在浏览器打开并播放，无外部 CDN，资源同目录相对引用。
- 视频文件：浏览器实时录制输出（优先 MP4，其次 WebM），音画同步混入逐句配音与 BGM。
- 两者：同时生成上述两种产物。
- 资源库与节点：`perf.preview` 节点内嵌预览；资源库里的 `performance.html` 可直接预览，也可插入为「演出预览」节点。

## 9. 运行方式

1. 手动启动 `Lunar_Harness.exe`（需包含 `/web-search/` 端点；AI 能力与非人格资源库依赖其存活）。
2. 重新构建并启动 `Lunar_ArtStudio.exe`；演出静态资源随 exe 内嵌，可执行文件复制到任意干净 Windows 目录（仅需 `-root` 指向可写数据目录）即可独立启动，不依赖 `environment/resource` 或 `subsystem` 目录。
3. 新建模板「演出视频自动生成」，在「演出素材」填写话题（可选连接图像素材作为指定图片），确认模型加载器默认方案，按拓扑顺序运行或在画布上一键运行全部节点。
4. 打开「演出预览」查看 HTML 或视频；作品统一位于 `local_data/multimedia/generated/performances/<作品名>/`。

## 10. 已知边界与验证状态

- 2026-12-28 本轮验证：`gofmt`、`go test ./...`（Art Studio 与 assets_embed）、`node --check` 通过；真实红月亮正式流程 `test-performance-redmoon.mjs` 见 `out/perf-redmoon-report.json`（详见 README）。
- 2026-12-28 上一轮验证：真实彩虹正式流程 `test-performance-rainbow.mjs` 22 项全部通过：正式标题《彩虹为什么是弯的？》、12 节点全部完成、脚本 2 幕（大屏图文讲解室 + 圆桌讨论室）/ 14 句 / 3 人 / 1 次转场、逐句真实 TTS、仅生成 1 张转场 CG + 3 张讲解配图、BGM + HTML + MP4（116.27s）、首句/第 10 句配图分别精确落入 `display_screen` / `whiteboard` 预留区、发言者 `z-index:4` 不透明且其余 `opacity:.68` 等大、片尾 3 人放大无圆框比心、零控制台/网络错误；产物：`local_data/multimedia/generated/performances/彩虹为什么是弯的？/`（旧版本地副本布局）。
- 视频录制依赖浏览器 `MediaRecorder` 与 `captureStream` 能力，需页面在前台；编码器决定输出为 MP4 或 WebM。
- 逐句配音以 base64 data URL 串联，`/api/performance/build` 请求体上限为 160MB；台词过多或同时内嵌视频时需留意体积。
- 图像模型不支持自定义宽高时，`perf.visuals` 自动跳过宽高参数，由模型默认尺寸输出。
- 预生成 BGM 曲库来自 `subsystem/assets_embed/assets/performance/music`（13 首 `.ogg`）；仅嵌入 16:9 背景 18 张 `.webp`，清单中的 4:3 / 9:16 布局保留但未嵌入对应图片；`Lunar_ArtStudio.exe` 约 41.8 MiB（43,806,720 字节，WebP/OGG 压缩后内嵌，相较旧 340.11 MiB 显著缩减）。
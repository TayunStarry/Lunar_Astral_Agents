package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	assets "LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/agents/AudioAligner"
	"LunarSubsystem/LunarHarness/agents/AudioTranscriber"
	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/agents/Musician"
	"LunarSubsystem/LunarHarness/agents/Painter"
	"LunarSubsystem/LunarHarness/agents/Search"
	"LunarSubsystem/LunarHarness/agents/Storyboard"
	"LunarSubsystem/LunarHarness/agents/file/FileSupport"
	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/clients"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/debugsnap"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/knowledge"
	"LunarSubsystem/LunarHarness/engine/library"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	module "LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/protocolwire"
	"LunarSubsystem/LunarHarness/engine/remote"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/websocket"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/server"
	"LunarSubsystem/LunarHarness/server/ltpxhost"
	broadcaster "LunarSubsystem/SelenodeRuntime/broadcaster"
	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

// Assemble 装配各子系统：引导与计量 → protocol 配置注入 → 跨层能力注入 →
// 传输层 → HTTP 服务 → 远程桥接 → 人格层（月华 / 琉璃）→ LTPX 前端依赖 → 消费层启动。
// 各层按依赖顺序初始化，跨层依赖（引擎上行观测、结构化消息桥接）在此注入，
// 避免包间反向依赖，亦避免各人格包互相 import。
// 消费层（月华 200ms Tick 驱动的人格回合与 LTPX 前端沙箱）排在末段启动，
// 保证其回合循环/前端调用之时，HTTP、llama 代理、记忆库与 LTPX 协调层均已就绪。
//
// 装配遵循 Lunar Harness Flash：轻上下文密度 + 快速上下文交接。上下文预算优先给
// 记忆、人格状态、工具结果与路径快照这类当下最有用的内容；同一份系统提示词与工具
// Schema 对同一人格保持稳定，让引擎按「模型指纹 + 智能体标识」保存的 KV 快照能够命中。
// 不为了塞进更多无关内容而打断可复用的上下文前缀。
func Assemble() {
	// ==== 首次启动：模型目录缺失时补齐骨架 ====
	// 必须在统一引擎装配之前完成目录创建；只建目录，不再拉起下载页。
	ensureModelsSkeleton()
	// ==== 模型调用计量：读回上次累计值 ====
	// 调用次数、上下文总量、缓存命中、峰值与平均输出保存在 local_data/database，
	// 重启后接着累加，而不是从零开始。
	if err := logbuf.LoadModelStats(); err != nil {
		logger.Warn("LunarHarness", "读取模型调用计量失败，本次从零累计: %v", err)
	}
	// ==== protocol 配置注入：必须在任何智能体调用模型之前 ====
	// protocol/agentbase 与 loopguard 只消费端点/阈值，不直接 import engine/config。
	protocolwire.Wire()
	// ==== 统一推理运行时的宿主端口：必须在引擎装配之前 ====
	// 运行时是独立模块，日志、数据根目录、任务进度、句柄登记与直驱入口都靠注入；
	// 晚注入会丢掉装配期的日志与首个产物的句柄登记。
	wireRuntimeHostPorts()
	// protocol/agentbase 的日志同样经注入：默认走标准库日志，这里改接统一日志层，
	// 保证 protocol 层既不直接 import engine/logger，又能留下同样的日志。
	agentbase.SetLogHook(func(level, message string) {
		switch level {
		case "warn":
			logger.Warn("CrystalAstral", "%s", message)
		case "error":
			logger.Error("CrystalAstral", "%s", message)
		default:
			logger.Info("CrystalAstral", "%s", message)
		}
	})

	// ==== 跨层注入：文件编辑 ====
	// 模型调用统一由独立智能体承载：engine 侧只保留装配钩子，不直接调用模型。
	resource.TranscribeAudioFunc = AudioTranscriber.Transcribe
	// 歌词时间轴改用强制对齐：人声分离定位人声区间，逐字对齐拿真实起唱点。
	lyricsync.AlignFunc = AudioAligner.Align
	lyricsync.SeparateFunc = AudioAligner.Separate
	// 统一引擎直写 multimedia/generated 的产物不经过写盘观察者，这里把句柄登记入口
	// 注入绘图引擎：图片创建完成的当下就登记句柄并参与「内容哈希 + 后缀」判重。
	module.SetGeneratedRegisterHook(resource.RegisterAbsPath)
	// 演绎链复用同一绘制智能体与参考图解析链路，不另起绘图实现。
	Storyboard.PaintHook = paintStoryImage
	// 音乐 MV 的分镜同样复用演绎链的静默绘制通道：图片只登记为资源，
	// 由最终拼出的 MV 页面统一引用；分镜的行号锚点由 Musician 自己负责。
	Musician.ImageHook = func(ctx context.Context, req Musician.ShotImageRequest) (Musician.ShotImageResult, error) {
		cast := make([]Storyboard.CastMember, 0, len(req.Cast))
		for _, member := range req.Cast {
			cast = append(cast, Storyboard.CastMember{
				Name: member.Name,
				Role: member.Role,
				Look: member.Look,
			})
		}
		result, err := paintStoryImage(ctx, Storyboard.PaintRequest{
			Prompt:       req.Prompt,
			Ratio:        "16:9",
			Style:        req.Style,
			Cast:         cast,
			Previous:     req.Previous,
			Task:         "音乐 MV 分镜",
			OutputFolder: req.Folder,
			Silent:       true,
		})
		if err != nil {
			return Musician.ShotImageResult{Summary: result.Summary}, err
		}
		if len(result.Handles) == 0 {
			return Musician.ShotImageResult{Summary: result.Summary},
				fmt.Errorf("分镜绘制未产出资源句柄：%s", clipPaintReason(result.Summary))
		}
		return Musician.ShotImageResult{Summary: result.Summary, Handle: result.Handles[0]}, nil
	}
	// 演绎链逐镜配音复用统一播报链路：朗读的是本镜故事原文，返回 WAV 字节。
	Storyboard.VoiceHook = func(ctx context.Context, req Storyboard.VoiceRequest) (Storyboard.VoiceResult, error) {
		type outcome struct {
			audio string
			err   error
		}
		done := make(chan outcome, 1)
		go func() {
			encoded, err := broadcaster.SynthesizeBase64(broadcaster.TTSRequest{
				Text:              req.Text,
				Temperature:       0.8,
				TopK:              50,
				TopP:              0.9,
				RepetitionPenalty: 1.1,
				Threads:           int32(hconfig.DefaultCPUThreads()),
			})
			done <- outcome{audio: encoded, err: err}
		}()
		select {
		case <-ctx.Done():
			return Storyboard.VoiceResult{}, ctx.Err()
		case result := <-done:
			if result.err != nil {
				return Storyboard.VoiceResult{}, result.err
			}
			audio, err := base64.StdEncoding.DecodeString(result.audio)
			if err != nil {
				return Storyboard.VoiceResult{}, fmt.Errorf("配音音频解码失败：%w", err)
			}
			return Storyboard.VoiceResult{Audio: audio}, nil
		}
	}
	// 演绎链的资料准备阶段复用现有网络搜索能力。
	Storyboard.WebSearchHook = func(query string) (string, error) {
		return Search.Run("请检索并简明总结以下主题，重点给出可直接用于画面设定的事实：\n" + query)
	}
	// 演绎任务状态变化同样推送到资源库前端。
	Storyboard.TaskEventHook = func(view Storyboard.TaskView) {
		if websocket.Instance != nil {
			websocket.Instance.TryBroadcastMessageToChannel(libraryTerminalChannel, "storyboard_task", view)
		}
	}
	// 对话者工具执行器与资源解读能力：链侧只提供实现，注入点与顺序在这里显式决定。
	wireChainHooks()

	// ==== 跨层注入：HTTP 层所需能力 ====
	// 必须在 server.Start 之前接线：消息写入 / 代理 / 视觉读取 / 外部推理排队。
	wireServerHooks()

	// ==== 开发者模式告警快照：日志钩子装配 ====
	// 必须在其他子系统之前接上：装配期出现的警告也应留下调试快照。
	wireDebugSnapshot()
	// 告警提示音与调试快照同批装配：警告及以上级别由宿主钩子负责播放音效。
	wireAlertSound()

	// ==== 传输层：统一 WebSocket 集线器 ====
	websocket.Instance = websocket.NewHub()
	go websocket.Instance.Run()
	// 资源库前端的命令通道：上行命令与下行回执都在 /ws?channel=library 内完成。
	websocket.ClientMessageHandler = server.HandleLibraryWSMessage

	// ==== 传输层：结构化广播 ====
	// 动作匹配由前端渲染引擎自行完成（嵌入模型 + 动作列表），后端不观测引擎上行帧。

	// ==== 跨层注入：结构化广播 & 下行桥接 ====
	// 智能体下行走结构化广播（type/data），QQ 桥接挂在结构化旁路上（原始字节广播不触发）
	persona.PushMessageFunc = websocket.Instance.BroadcastMessage
	websocket.OnStructuredMessage = DialogueBridging.BridgeStructuredMessage

	// ==== 跨层注入：资源库编辑状态实时推送 ====
	// 文件编辑智能体每次操作都会写入资源库变更库，这里把同步信号只推给资源库前端。
	// 必须按频道定向投递：library_sync 是编辑器状态事件，不是聊天消息；
	// 若走全量广播，消息终端会把无法识别的结构体当成内容渲染到聊天记录里。
	if err := library.Init(); err != nil {
		logger.Warn("LunarHarness", "资源库变更库初始化失败: %v", err)
	}
	library.SetBroadcast(func(msgType string, data any) {
		websocket.Instance.BroadcastMessageToChannel(libraryTerminalChannel, msgType, data)
	})

	// ==== 前端静态资源：消息终端 / 移动端 / 琉璃桌面 / 资源库 / 记忆库 / 数据库 ====
	StaticRootsProvider = func() server.StaticRoots {
		return server.StaticRoots{
			Lunar:    lunarStaticRoot(),
			Mobile:   clients.MobileFS(),
			Crystal:  crystalStaticRoot(),
			Library:  clients.LibraryFS(),
			Memory:   clients.MemoryFS(),
			Database: clients.DatabaseFS(),
		}
	}

	// ==== HTTP 服务：单端口承载两个前端与全部端点 ====
	// 必须在人格层之前启动：月华的智能体运行时一经装配即开始人格回合，
	// 其内部会经本机端点回调静态资源与媒体文件，若此时监听尚未就绪，
	// 这些回调会因连接被拒而失败。
	srv, err := server.Start(StaticRootsProvider())
	if err != nil {
		// 启动失败与警告统一由日志层播放失败音效（logger.Fatal 会同步播完再退出）
		logger.Fatal("LunarHarness", "服务启动失败: %v", err)
	}
	httpServer = srv

	// ==== 远程桥接：经公网中转把本机 HTTP 服务延伸到手机 ====
	// 配置了中转地址与身份密钥时，以 server 角色加入同一房间；
	// 手机端经加密隧道把请求转发到本机 BasicPort，局域网未开放也能使用。
	// 地址或密钥为空时 Start 直接返回，不产生任何连接。
	remote.Start(remote.Config{
		RelayURL: config.RemoteBridgeURL,
		Key:      config.RemoteBridgeKey,
		Target:   fmt.Sprintf("127.0.0.1:%d", config.BasicPort),
	})

	// 前端群聊的资源库 / 琉璃应用入口：窗口规格归装配层，server 只负责转发 /window/open
	server.OpenDesktopWindowFunc = openFrontendSurface
	server.CloseDesktopWindowFunc = closeFrontendSurface

	// ==== 人格层：月华 ====
	if err := assembleLunar(); err != nil {
		logger.Fatal("LunarHarness", "月华人格局装配失败: %v", err)
	}

	// ==== 人格层：琉璃 ====
	if err := assembleCrystal(); err != nil {
		logger.Fatal("LunarHarness", "琉璃人格格装配失败: %v", err)
	}

	// ==== 琉璃前端依赖：LTPX 派发的自动唤起与就绪探针 ====
	// 月华的机制运行不依赖前端（前端仅显示与记录），但 LTPX 的功能实现依托前端
	// （ltpx_call 派发与 LTPX 前端沙箱都在琉璃桌面页面执行）。琉璃调用 LTPX 工具时，
	// 经与 /window/open（id=crystal）完全相同的开窗路径自动唤起其桌面前端：
	// 未打开则创建、已打开则置前，用户手动关闭后下次调用仍会重新打开。
	// 这条自动唤起只服务于 LTPX 派发，不恢复 TUI 里的启动选项。
	ltpxhost.SetFrontendLauncher(func() error {
		return openFrontendSurface(WindowCrystal)
	})
	ltpxhost.SetFrontendReadyProbe(func() bool {
		return websocket.Instance != nil && websocket.Instance.ChannelBusCount(websocket.DefaultBusChannel) > 0
	})

	// TTS 引擎由统一推理引擎调度器按 models.yaml 的 idle_unload_seconds 回收，
	// 首次合成请求时经 selenode_runtime/broadcaster 惰性加载。

	// ==== 消费层启动：月华 Go 原生人格回合（200ms Tick） ====
	// 必须最后启动：回合循环一经运行即可能消费愿望到期等任务，若此时 llama 模型、
	// 记忆库、LTPX 协调层尚未就绪，到期任务会在依赖缺失下执行。
	if err := startLunarPersona(); err != nil {
		logger.Fatal("LunarHarness", "月华智能体运行时启动失败: %v", err)
	}
}

// resolveCast 把分镜角色表交给绘制层解析：角色库里已有的名字优先使用库中档案，
// 库中没有的才使用分镜给出的外观。
func resolveCast(cast []Storyboard.CastMember) string {
	members := make([]Painter.CastMember, 0, len(cast))
	for _, member := range cast {
		members = append(members, Painter.CastMember{
			Name: member.Name,
			Role: member.Role,
			Look: member.Look,
		})
	}
	return Painter.ResolveCast(members)
}

// paintStoryImage 演绎链与音乐 MV 共用的单幅绘制：解析参考图、按需静默、
// 走同一绘制智能体，并保证返回至少一个资源句柄。
func paintStoryImage(ctx context.Context, req Storyboard.PaintRequest) (Storyboard.PaintResult, error) {
	// 单镜绘制结束回到分镜状态（下一步 Advance 会续期），避免「绘画中」挂住不改。
	defer agentstatus.Clear(agentstatus.Drawing)
	refs, err := persona.PainterReferences(req.References)
	if err != nil {
		return Storyboard.PaintResult{}, fmt.Errorf("参考资源解析失败：%w", err)
	}
	reference := &Painter.Reference{Explicit: true}
	if len(refs) > 0 {
		reference.Handle = refs[0].Handle
		reference.Source = refs[0].Source
		reference.Desc = refs[0].Desc
		reference.Extras = refs[1:]
	}
	// 角色库里已有的名字以库为准，库中没有的才使用分镜给出的外观。
	cast := resolveCast(req.Cast)
	paintReq := Painter.InstructionRequest{
		Prompt:     req.Prompt,
		Ratio:      req.Ratio,
		Style:      req.Style,
		Cast:       cast,
		Previous:   req.Previous,
		Change:     req.Change,
		Output:     req.Output,
		Task:       req.Task,
		References: append([]string(nil), req.References...),
	}
	// 演绎链与音乐 MV 分镜按需静默：只登记图片资源，不推送到月华前端、不写记忆、不发 QQ。
	var env Painter.Env = persona.PainterHost{}
	if req.Silent {
		env = silentPainterHost{}
	}
	// 兜底出图：模型若把画面描述当成需求来确认、整轮不调用工具，
	// 就按这同一份描述直接出图，保证单镜一定有句柄。
	size := Painter.OutputSize(req.Ratio)
	directPrompt := strings.TrimSpace(req.Prompt)
	if cast != "" {
		directPrompt = "全片人物设定：" + cast + "。本帧画面：" + directPrompt
	}
	if previous := strings.TrimSpace(req.Previous); previous != "" {
		directPrompt += "。承接上一帧：" + previous
	}
	if style := strings.TrimSpace(req.Style); style != "" {
		directPrompt += "，" + style
	}
	directPrompt += "。画面中不要出现任何文字、字幕、水印或 logo。"
	direct := &Painter.GenerateImageParams{
		Prompt: directPrompt,
		Width:  size.Width,
		Height: size.Height,
	}
	if len(refs) > 0 && strings.TrimSpace(refs[0].Source) != "" {
		direct.InitImg = refs[0].Source
		if change := strings.TrimSpace(req.Change); change != "" {
			direct.Prompt += " 修改要求：" + change
		}
	}
	options := Painter.Options{Silent: req.Silent, OutputFolder: req.OutputFolder, Direct: direct}
	var result Painter.Result
	if req.Silent {
		// 演绎链与音乐 MV：画面描述已在推理阶段定稿，绘制阶段连续直出，
		// 不为每一镜再启动一轮画家推理，避免文本模型与绘图模型反复切换。
		result, err = Painter.Render(ctx, *direct, env, options)
	} else {
		result, err = Painter.Perform(ctx, Painter.BuildInstruction(paintReq), reference, env, options)
	}
	if err != nil {
		return Storyboard.PaintResult{Summary: result.Summary}, err
	}
	if len(result.Handles) == 0 {
		return Storyboard.PaintResult{Summary: result.Summary},
			fmt.Errorf("图片绘制未产出资源句柄：%s", clipPaintReason(result.Summary))
	}
	return Storyboard.PaintResult{Summary: result.Summary, Handles: result.Handles}, nil
}

// clipPaintReason 截断绘图失败原因，避免错误日志与任务状态过长。
func clipPaintReason(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "图片绘制智能体没有返回任何结果"
	}
	runes := []rune(text)
	if len(runes) > 300 {
		return string(runes[:300]) + "…"
	}
	return text
}

// silentPainterHost 演绎链专用的静默宿主：
// 仍登记图片资源并返回可查看地址，但跳过前端推送、近期记忆写入与 QQ 通知。
type silentPainterHost struct {
	persona.PainterHost
}

func (silentPainterHost) PushImages(images []string) []string {
	return persona.RegisterPainterImages(images)
}

func (silentPainterHost) PushImagesSilently(images []string) []string {
	return persona.RegisterPainterImages(images)
}

// wireDebugSnapshot 装配开发者模式下的告警调试快照。
//
// 触发条件由日志层把守（developer 模式 + WARN 及以上），本函数只负责接上钩子；
// 快照实现（engine/debugsnap）只读取日志缓冲 / 实况轮次 / 智能体上下文并落盘，
// 调用链中不包含任何前端窗口打开逻辑（不弹前端界面）。
func wireDebugSnapshot() {
	logger.SetDevMode(config.Developer)
	logger.SetAlertHook(debugsnap.HandleAlert)
}

// windowIconPath 取内嵌图标解出后的本地路径。
// 发布版不含源码目录，图标必须来自可执行文件自身携带的资源；
// 解出失败时返回空串，由窗口层回退默认内嵌图标。
func windowIconPath(name string) string {
	path, err := assets.IconPath(name)
	if err != nil {
		logger.Error("LunarHarness", "窗口图标 %s 解出失败: %v", name, err)
		return ""
	}
	return path
}

// chatWindowSpec 前端群聊窗口规格
func chatWindowSpec() browser.DesktopWindowSpec {
	base := fmt.Sprintf("http://127.0.0.1:%d", config.BasicPort)
	return browser.DesktopWindowSpec{
		ID:     WindowChat,
		URL:    base + server.DesktopEntryPath(),
		Title:  "[星月智能] : 前端群聊",
		Width:  chatWindowWidth,
		Height: chatWindowHeight,
		// 桌面布局不降级为移动端，最小尺寸必须能容纳侧栏 + 消息区
		MinWidth:  chatWindowMinWidth,
		MinHeight: chatWindowMinHeight,
		IconPath:  windowIconPath(assets.IconDefault),
	}
}

// crystalWindowSpec 琉璃桌面窗口规格（由前端群聊「页面开启」按需唤起）
func crystalWindowSpec() browser.DesktopWindowSpec {
	base := fmt.Sprintf("http://127.0.0.1:%d", config.BasicPort)
	return browser.DesktopWindowSpec{
		ID:       WindowCrystal,
		URL:      base + server.DesktopPrefix,
		Title:    "[星月智能] : 钛宇-琉璃",
		Width:    crystalWindowWidth,
		Height:   crystalWindowHeight,
		IconPath: windowIconPath(assets.IconCrystal),
		// 琉璃桌面被外部链接 _self 跳转走后，仍可经悬浮按钮回到琉璃主页面
		InitJS: browser.BuildReturnButtonJS(base + server.DesktopPrefix),
	}
}

// libraryWindowSpec 资源库窗口规格（由前端群聊「页面开启」按需唤起）
func libraryWindowSpec() browser.DesktopWindowSpec {
	base := fmt.Sprintf("http://127.0.0.1:%d", config.BasicPort)
	return browser.DesktopWindowSpec{
		ID:     WindowLibrary,
		URL:    base + server.LibraryPrefix,
		Title:  "[星月智能] : 资源库",
		Width:  libraryWindowWidth,
		Height: libraryWindowHeight,
	}
}

// memoryWindowSpec 记忆库内容管理窗口规格（由前端群聊「页面开启」按需唤起）
func memoryWindowSpec() browser.DesktopWindowSpec {
	base := fmt.Sprintf("http://127.0.0.1:%d", config.BasicPort)
	return browser.DesktopWindowSpec{
		ID:     WindowMemory,
		URL:    base + server.MemoryPrefix,
		Title:  "[星月智能] : 记忆库",
		Width:  memoryWindowWidth,
		Height: memoryWindowHeight,
	}
}

// databaseWindowSpec 数据库管理窗口规格（由前端群聊「页面开启」按需唤起）
func databaseWindowSpec() browser.DesktopWindowSpec {
	base := fmt.Sprintf("http://127.0.0.1:%d", config.BasicPort)
	return browser.DesktopWindowSpec{
		ID:     WindowDatabase,
		URL:    base + server.DatabasePrefix,
		Title:  "[星月智能] : 数据库",
		Width:  databaseWindowWidth,
		Height: databaseWindowHeight,
	}
}

// openFrontendSurface 由前端群聊唤起指定前端桌面窗口（/window/open 的装配层实现）。
// LTPX 派发前的自动唤起也复用本函数，保证两条入口走同一套窗口规格与开窗逻辑。
// 同 ID 窗口已存在时窗口层会自动改为置前，因此重复点击/重复派发不会产生多个窗口。
func openFrontendSurface(id string) error {
	switch id {
	case WindowChat:
		OpenFrontendChat()
		return nil
	case WindowCrystal:
		return browser.OpenDesktopWindow(crystalWindowSpec())
	case WindowFloat:
		return desktoppet.Open(desktoppet.Options{
			OnOpenChat: func() { OpenFrontendChat() },
		})
	case WindowLibrary:
		return browser.OpenDesktopWindow(libraryWindowSpec())
	case WindowMemory:
		return browser.OpenDesktopWindow(memoryWindowSpec())
	case WindowDatabase:
		return browser.OpenDesktopWindow(databaseWindowSpec())
	default:
		return fmt.Errorf("未知的前端窗口标识: %s", id)
	}
}

// closeFrontendSurface 关闭指定前端窗口（/window/close 的装配层实现）。
// 桌面悬浮窗由原生分层窗口承载，其余窗口走窗口层的关闭接口。
func closeFrontendSurface(id string) error {
	if id == WindowFloat {
		desktoppet.Close()
		return nil
	}
	return browser.CloseDesktopWindow(id)
}

// OpenFrontendChat 打开前端群聊窗口（/）。
//
// 控制台（TUI）是程序主界面，该窗口是它的可视化前端：窗口关闭不会退出程序，
// 用户可在控制台「运行实况」屏的前端窗口区块重新唤起（入口键 1）。
// 资源库与琉璃的应用界面不在 TUI 留启动项：前者由前端群聊按需打开，
// 后者除前端群聊入口外，还会在琉璃调用 LTPX 工具时自动唤起。
func OpenFrontendChat() {
	spec := chatWindowSpec()
	if err := browser.OpenDesktopWindow(spec); err != nil {
		logger.Error("LunarHarness", "前端窗口 [%s] 打开失败: %v", spec.ID, err)
	}
}

// GracefulShutdown 优雅关闭全部子系统（控制台退出后由 main 调用）：
// 关闭顺序：前端窗口 → HTTP 服务 → 人格层资源 → WebSocket 集线器。
// 优雅关闭放在独立 goroutine 并设兜底超时：卡在 webview Run() 中的窗口
// （见 engine/browser/desktop.go 文件头）可能使关闭无法及时返回，超时后交由 main 的 os.Exit(0) 收尾。
func GracefulShutdown(reason string) {
	logger.Info("LunarHarness", "%s，正在关闭...", reason)

	done := make(chan struct{})
	go func() {
		defer close(done)
		// 模型调用计量：先落盘再关子系统，后续关闭即便卡住也不会丢掉累计值
		if err := logbuf.SaveModelStats(); err != nil {
			logger.Warn("LunarHarness", "保存模型调用计量失败: %v", err)
		}
		browser.CloseAllDesktopWindows()
		desktoppet.Close()
		// 先停远程桥接：不再接受新的隧道连接，再关闭 HTTP 服务
		remote.Stop()
		server.Shutdown(httpServer)
		shutdownLunar()
		// 统一资源目录：关闭 SQLite 连接（内容仓库中的 blob 不动，句柄持久保留）
		if err := resource.Close(); err != nil {
			logger.Warn("LunarHarness", "关闭资源目录失败: %v", err)
		}
		// 知识库与领域库（media / web / text / character）一并释放
		if err := knowledge.Close(); err != nil {
			logger.Warn("LunarHarness", "关闭知识库与领域数据库失败: %v", err)
		}
		// 资源库变更库（library.db）
		if err := library.Close(); err != nil {
			logger.Warn("LunarHarness", "关闭资源库变更库失败: %v", err)
		}
		// 文件版本库（versions.db）
		if err := FileSupport.Close(); err != nil {
			logger.Warn("LunarHarness", "关闭文件版本库失败: %v", err)
		}
		if websocket.Instance != nil {
			websocket.Instance.CloseAll()
		}
	}()

	select {
	case <-done:
	case <-time.After(shutdownTimeout):
		logger.Warn("LunarHarness", "优雅关闭超时（%s），强制退出", shutdownTimeout)
	}
}

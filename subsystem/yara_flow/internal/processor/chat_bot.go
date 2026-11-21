package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/bus"
	"YaraFlow/internal/chat"
	"YaraFlow/internal/clock"
	"YaraFlow/internal/config"
	"YaraFlow/internal/dedupe"
	"YaraFlow/internal/download"
	"YaraFlow/internal/eventlog"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/hook"
	"YaraFlow/internal/jargon"
	"YaraFlow/internal/knowledge"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/metrics"
	"YaraFlow/internal/monitor"
	"YaraFlow/internal/personality"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin"
	"YaraFlow/internal/processor/decision"
	"YaraFlow/internal/processor/pipeline"
	"YaraFlow/internal/processor/reply"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/storage"
	"YaraFlow/internal/voice"
	"YaraFlow/internal/webui"
)

type ProcessResponse struct {
	Content        string
	DisableSplit   bool
	CommandHandled bool   // 插件命令已自行发送回复（如 yara.send.hybrid），管线无需再发
	QuoteTargetID  string // Planner 选择引用回复时，目标消息的真实平台ID（发为QQ引用段）
	// Voice 本轮已合成的语音；非空时群聊优先发语音条，驱动不支持则降级文字。
	Voice *VoiceOutput
	// RecordAfterSend 语音轮尚未写历史：等群发确认成功后再由发送侧统一补记。
	// 保证"发送成功前上下文/历史/DB 里不会出现这条语音消息"。
	RecordAfterSend bool
}

// VoiceOutput 一轮已合成的语音文件。
type VoiceOutput struct {
	Path        string
	Format      string
	Language    string
	MessageText string // 通用语音消息文本，如 "[语音：こんにちは]"，冒号后是真正合成的文本
}

// PsycheProvider 心灵模块对聊天链路的只读接口：一行状态 + 结构化状态。
type PsycheProvider interface {
	StatusContext() string
	StatusJSON() map[string]any
	RecentJSON(limit int) map[string]any
	ScanInterest(groupID string) ([]string, error)
	WishesJSON(limit int) map[string]any
	ManageWish(action, title string, id int64) (string, error)
	ManageWishFrom(action, title string, id int64, source string) (string, error)
	StartWorkTask(groupID, goal, requester, workspace string, attachments []string) (int64, error)
	ResumeWorkTask(groupID string) (int64, error)
	WaitTask(taskID int64, timeoutSec int) (summary string, artifacts []string, err error)
}

// ExtensionManagerProvider 扩展模块管理器的最小接口（由 main 注入，实际为 extension.Manager）
type ExtensionManagerProvider interface {
	FindModuleByToolName(toolName string) *extension.ModuleInfo
	ExtensionToolDefs() []extension.ExtensionToolInfo
}

// gateOutput 门控阶段的输出，传递给决策阶段
type gateOutput struct {
	memorySummary  string
	memoContext    string // 备忘录参考内容，注入到 replyContextSummary
	profileContext string // 人物画像（发送者/@/被回复者，最多 3 人），注入 Planner 上下文
	lightMemory    string // 轻量记忆检索结果，始终主动检索，注入到 Planner 和 Replyer 上下文
	memoryFacts    string // 记忆模块注入块（事实/情景/画像，来自 memory.BuildInjection），注入到 Planner 和 Replyer 上下文
}

// decideOutput 决策阶段的输出，传递给回复阶段
type decideOutput struct {
	decisionResult     *types.DecisionResult
	toolAccumulatedCtx string
	replacedQuery      string
	chatHistory        string            // 文本摘要上下文，与 Planner 看到的一致
	chatMessages       []llm.ChatMessage // 结构化消息列表，与 Planner 看到的一致
	contextSummary     string            // [对话历史摘要] 长期记忆摘要，用于回复器
	emotionalContext   string            // 当前情绪档位（注入 Planner，用于判断该不该开口）
	// replyEmotionalContext 给 Replyer 的情绪背景：只写"此刻的底子 + 来由"，
	// 不带工具指引、也不下"请贴合"的命令，避免每轮把口气钉死。
	replyEmotionalContext string
	// voice 本轮 Planner 通过 send_voice 记录的语音意图；nil 表示没有要求语音。
	voice *types.VoiceRequest
}

type ChatBot struct {
	config             *config.Config
	llmProvider        llm.LLMProvider
	visionProvider     llm.VisionProvider
	toolLLMProvider    llm.LLMProvider
	emotionLLMProvider llm.LLMProvider // 情绪兜底专用（复用 replyer 模型档，低频调用）
	messageProcessor   *MessageProcessor
	triggerController  *TriggerController
	timingGate         *TimingGate
	decisionMaker      *decision.DecisionMaker
	toolExecutor       *tool.ToolExecutor
	builtinRegistry    *tool.BuiltinToolRegistry
	// memModule 记忆模块（唯一读路径）。nil 表示未装配，本轮不产生注入。
	memModule           *memory.Memory
	psycheProvider      PsycheProvider
	psycheEnabled       atomic.Bool // 心灵运行时开关：关闭时不注入状态、不暴露生活工具
	psycheReplyObserver func(groupID string, isAtMe bool)
	replyGenerator      *reply.ReplyGenerator
	voiceOutput         *voiceOutput
	commandProcessor    *CommandProcessor
	messageCounter      int64
	emotionalState      *personality.EmotionalState
	emotionStore        *personality.EmotionStore
	emotionTimeline     *personality.EmotionTimelineStore
	// 统一时钟：接上之后，情绪回落不再自己起 ticker。
	clockHub           *clock.Hub
	clockDispatcher    clock.Dispatcher
	emotionDecayOnce   sync.Once
	emotionDecayCh     chan struct{}
	eventStore         *personality.EmotionEventStore
	knowledgeManager   *knowledge.Manager
	voiceService       *voice.Service
	deduplicator       *dedupe.Deduplicator
	jargonManager      *jargon.JargonManager
	extensionMgr       ExtensionManagerProvider     // 扩展模块管理器（工具注入/命令执行）
	mcpManager         tool.McpToolProvider         // MCP 工具管理器（工具注入/执行）
	extCommandBindings map[string]extCommandBinding // 扩展命令名 -> 绑定（由扩展注册驱动，非写死）

	privateChatMu                    sync.Mutex
	privateChatSessions              map[string]*privateChatSession
	privateIdentity                  *privateIdentityStore
	privateOffice                    *privateOfficeStore
	privateAgentProviderOverride     func(pool string) (llm.ToolCallingProvider, bool)
	privateFinalizerProviderOverride func(pool string) (llm.ToolCallingProvider, bool)
	// privateForumRunner 论坛智能体入口：本地聊天提到论坛时直接交给它执行，
	// 不再让私聊模型自己拼 forum_* 工具。nil 表示论坛未装配。
	privateForumRunner func(ctx context.Context, instruction string) (string, error)
}

func NewChatBot(cfg *config.Config, llmProvider llm.LLMProvider, visionProvider llm.VisionProvider) *ChatBot {
	plannerProvider := llm.NewRandomModelProvider("planner")
	toolProvider := llm.NewRandomModelProvider("tool_use")
	replyProvider := llm.NewRandomModelProvider("replyer")
	dm := decision.NewDecisionMaker(cfg, plannerProvider)
	// 向量能力由 main 在 embedder 就绪后通过 SetToolEmbedder 注入；
	// 未注入时 tool_search 自动退化为关键词匹配。
	te := tool.NewToolExecutor(cfg, visionProvider)
	te.SetToolLLMProvider(toolProvider)

	if plugin.DefaultPluginManager != nil {
		te.SetPluginExecutor(plugin.DefaultPluginManager)
		plugin.DefaultPluginManager.SetImageCacheFn(tool.GetCachedImageBase64)
	}

	// 初始化消息去重器
	dedupeWindow := 5 * time.Minute
	dedupeMaxSize := 10000
	if cfg.Dedupe.WindowMs > 0 {
		dedupeWindow = time.Duration(cfg.Dedupe.WindowMs) * time.Millisecond
	}
	if cfg.Dedupe.MaxSize > 0 {
		dedupeMaxSize = cfg.Dedupe.MaxSize
	}
	deduplicator := dedupe.New(dedupeWindow, dedupeMaxSize)
	dedupe.DefaultDeduplicator = deduplicator

	voice.InitService()

	bot := &ChatBot{
		config:             cfg,
		llmProvider:        llmProvider,
		visionProvider:     visionProvider,
		toolLLMProvider:    toolProvider,
		emotionLLMProvider: llm.NewRandomModelProvider("replyer"),
		privateIdentity:    newPrivateIdentityStore(localChatIdentityPath),
		privateOffice:      newPrivateOfficeStore(localChatOfficePath),
		messageProcessor:   NewMessageProcessor(cfg, visionProvider),
		triggerController:  NewTriggerController(cfg),
		timingGate:         NewTimingGate(cfg),
		decisionMaker:      dm,
		toolExecutor:       te,
		replyGenerator:     reply.NewReplyGenerator(cfg, replyProvider),
		voiceOutput:        newVoiceOutput(cfg),
		commandProcessor:   NewCommandProcessor(cfg),
		emotionalState:     personality.NewEmotionalState(),
		voiceService:       voice.DefaultService,
		deduplicator:       deduplicator,
		jargonManager:      jargon.NewJargonManager(llmProvider),
		extCommandBindings: make(map[string]extCommandBinding),
	}

	// TTS 服务就绪后立即预热，避免第一条语音把冷启动算进用户延迟。
	if bot.voiceOutput != nil {
		go bot.voiceOutput.Warmup(context.Background())
	}

	// 全局情绪：启动时读回上次快照，让情绪跨会话延续（含离线衰减基准）。
	bot.emotionStore = personality.NewEmotionStore()
	if bot.emotionStore.LoadInto(bot.emotionalState) {
		logger.Info("[情绪] 已读回上次情绪快照")
	}
	// 情绪事件台账：跨群记录"最近为什么不开心"，心情差时能解释原委。
	bot.eventStore = personality.NewEmotionEventStore()
	bot.emotionTimeline = personality.NewEmotionTimelineStore()

	// 内置工具注册（记忆相关工具统一读四层记忆塔，不经旧记忆系统）。
	registry := tool.NewBuiltinToolRegistry()
	bot.builtinRegistry = registry
	bot.toolExecutor.SetBuiltinTools(registry)
	registry.SetSearchLLMProvider(bot.toolLLMProvider)
	registry.SetVisionProvider(bot.visionProvider)
	registry.StartDownloadCleanup(context.Background())

	// 异步工具（如生图）完成后，通过上下文通知让 Planner 在下一轮规划时知晓结果
	te.SetAsyncNotifyFn(bot.InjectPlannerContext)

	// 让触发率也能感知语瞳自己当前的情绪（低落/无聊更想聊，疲惫/焦躁少理）。
	// 纯规则、始终开启：情绪管理统一走 emotionalState 这一处，触发率与回复都用它。
	bot.triggerController.SetSelfBonus(func() float64 {
		if bot.emotionalState == nil {
			return 0
		}
		return bot.emotionalState.ReplyBonus()
	})
	bot.triggerController.SetReplyStats(bot.replyStats)

	// 情绪后台随真实时间回落：冲击(一阵子的开心低落)定时褪回，只看时间、不受聊天频率干扰，
	// 让"好心情被反复累加顶格、无聊被减到恒0"不再发生。
	// 情绪回落由 main 在注入统一时钟之后再启动，见 StartEmotionDecay。

	return bot
}

// replyStats 返回会话最近 5 分钟内的机器人发言占比。
func (bot *ChatBot) replyStats(groupID, senderID string) ReplyStats {
	session, ok := chat.DefaultChatManager.GetSession(chat.CalculateSessionID(&platform.Message{
		GroupID:  groupID,
		SenderID: senderID,
	}))
	if !ok {
		return ReplyStats{}
	}

	now := platform.NowMilliseconds()
	botQQ := bot.config.Bot.QQ
	total := 0
	self := 0
	for _, msg := range session.SnapshotRecentMessages(60) {
		if msg == nil || msg.Timestamp <= 0 || now-msg.Timestamp > 5*60*1000 {
			continue
		}
		total++
		if botQQ != "" && msg.OriginalMessage.SenderID == botQQ {
			self++
		}
	}
	if total == 0 {
		return ReplyStats{}
	}
	return ReplyStats{RecentSelfRatio: float64(self) / float64(total)}
}

// StartEmotionDecay 启动情绪回落。情绪回落只走统一时钟，不再保留自带 ticker。
// 必须在 SetClock 之后调用。
func (bot *ChatBot) StartEmotionDecay() {
	if bot.emotionalState == nil {
		return
	}
	if bot.clockHub == nil || bot.clockDispatcher == nil {
		logger.Sugar.Errorw("[情绪] 未接上统一时钟，情绪回落不会启动")
		return
	}
	bot.emotionDecayOnce.Do(func() {
		if err := bot.clockDispatcher.Register(clock.Schedule{
			ID:     "chat.emotion_decay",
			Scope:  "chat",
			Class:  clock.Business,
			Every:  10 * time.Minute,
			Reason: "emotion_decay",
		}); err != nil {
			logger.Sugar.Errorw("[情绪] 回落注册到统一时钟失败，情绪回落不会启动", "error", err)
			return
		}
		bot.emotionDecayCh = make(chan struct{}, 1)
		bot.clockHub.Subscribe("chat.emotion_decay", func(clock.Tick) {
			select {
			case bot.emotionDecayCh <- struct{}{}:
			default:
			}
		})
		go func() {
			for range bot.emotionDecayCh {
				bot.decayEmotionOnce()
			}
		}()
		logger.Sugar.Infow("[情绪] 回落已交给统一时钟", "interval", "10m")
	})
}

// decayEmotionOnce 推进一次情绪回落，并把变化写进存储和时间线。
func (bot *ChatBot) decayEmotionOnce() {
	if bot.emotionalState == nil {
		return
	}
	note := bot.emotionalState.Decay()
	if note == nil {
		return
	}
	if bot.emotionStore != nil {
		if err := bot.emotionStore.Save(bot.emotionalState); err != nil {
			logger.Sugar.Warnw("[情绪] 平复保存失败", "error", err)
		}
	}
	if bot.emotionTimeline != nil {
		if _, err := bot.emotionTimeline.Add(personality.EmotionTimelineEntry{
			Initiator:  "self",
			Kind:       "decay",
			Mood:       note.Mood,
			Delta:      note.Delta,
			Confidence: 1,
			Reason:     note.Reason,
			CreatedAt:  note.At,
		}); err != nil {
			logger.Sugar.Warnw("[情绪] 平复写时间线失败", "error", err)
		}
	}
}

func (bot *ChatBot) ProcessMessage(message platform.Message) (*ProcessResponse, error) {
	// 基础超时由 decision_timeout 决定，深度搜索时更长
	timeout := time.Duration(bot.config.Decision.DecisionTimeout) * time.Second
	// 深度搜索预算已从用户配置剔除（架构文档 6.9），此处硬编码内部默认（默认开启，MaxGapRounds=3）
	const researchMaxGapRounds = 3
	{
		researchTimeout := time.Duration(researchMaxGapRounds)*120*time.Second + 600*time.Second
		if researchTimeout > timeout {
			timeout = researchTimeout
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	pl := pipeline.NewPipeline(ctx, message.ID)
	traceID := pl.TraceID
	pl.GroupID = message.GroupID
	traceLog := logger.WithTrace(traceID)
	metrics.RecordMessageReceived()

	// 只有真正走到门控的消息才计入"连续沉默/回复"统计：
	// 去重、预处理失败等提前返回不算一轮。
	gateEvaluated := false
	defer func() {
		if !gateEvaluated {
			return
		}
		if pl.ShouldReply {
			bot.triggerController.RecordReply(message.GroupID, message.SenderID)
		} else {
			bot.triggerController.RecordSilence(message.GroupID, message.SenderID)
		}
	}()

	traceLog.Debugw("消息处理开始",
		"group_id", message.GroupID,
		"sender_id", message.SenderID,
		"content_len", len([]rune(message.Content)),
	)

	webui.PushMessageStatus(webui.MessageStatusEvent{
		Type:     "pipeline_start",
		TraceID:  traceID,
		MsgID:    message.ID,
		Content:  types.Truncate(message.Content, 50),
		GroupID:  message.GroupID,
		SenderID: message.SenderID,
	})

	defer func() {
		if r := recover(); r != nil {
			logger.Sugar.Errorw("[PANIC] 消息处理崩溃，已恢复",
				"trace_id", traceID, "group_id", message.GroupID, "panic", r)
		}
		pl.Done()
		pl.LogSummary()
		sessID := message.GroupID
		if sessID == "" {
			sessID = message.SenderID
		}
		monitor.RemoveStage(sessID)
	}()

	// Stage 1: 滑动窗口去重
	skip, err := pl.RunStage(pipeline.StageDedupe, func(ctx context.Context) (bool, error) {
		if bot.deduplicator != nil && bot.config.Dedupe.Enabled {
			if bot.deduplicator.IsDuplicate(message.ID) {
				logger.WithTrace(traceID).Infow("[去重] 消息重复，跳过处理", "msg_id", message.ID)
				metrics.RecordMessageDeduped()
				return true, nil
			}
		}
		return false, nil
	})
	if skip || err != nil {
		return &ProcessResponse{}, err
	}

	bot.toolExecutor.ResetVisionCache()

	// 单条消息图片过多时跳过处理，避免大量图片消耗 VLM 资源
	// 对于转发消息，图片可能出现在 ForwardComponent.Content（嵌套）或顶层（message.Images），
	// 取两者较大值作为实际图片数
	totalImages := message.ForwardImageCount
	if len(message.Images) > totalImages {
		totalImages = len(message.Images)
	}
	if totalImages > bot.config.MessageReceive.ForwardMaxImages {
		logger.WithTrace(traceID).Infow("消息图片过多，跳过处理",
			"forward_image_count", message.ForwardImageCount,
			"top_level_images", len(message.Images),
			"total_images", totalImages,
			"max_allowed", bot.config.MessageReceive.ForwardMaxImages,
		)
		return &ProcessResponse{}, nil
	}

	// Stage 2: 消息预处理（图片/视觉/语音/表情）
	var session *chat.ChatSession
	var processedMsg *platform.ProcessedMessage
	skip, err = pl.RunStage(pipeline.StagePreProcess, func(ctx context.Context) (bool, error) {
		var preErr error
		session, processedMsg, preErr = bot.preProcessMessage(traceID, &message)
		if preErr != nil {
			return true, preErr
		}
		if processedMsg == nil {
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	if skip {
		return &ProcessResponse{}, nil
	}

	// Stage 3: Gate — 门控（过滤→命令→触发→TimingGate→记忆）
	var gateResp *ProcessResponse
	var gateResult *gateOutput
	skip, err = pl.RunStage(pipeline.StageGate, func(ctx context.Context) (bool, error) {
		gateEvaluated = true
		gateResp, gateResult = bot.gateMessage(ctx, traceID, processedMsg, &message, session)
		if gateResp != nil {
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	if skip {
		// 命令或过滤等提前返回时，设置 pipeline 回复信息，让前端 SSE 能看到
		if gateResp != nil {
			if gateResp.Content != "" {
				pl.ShouldReply = true
				pl.ReplyContent = types.Truncate(gateResp.Content, 50)
			} else if gateResp.CommandHandled {
				pl.ShouldReply = true
				pl.ReplyContent = "插件已处理"
			}
		}
		return gateResp, nil
	}

	// Stage 4: Decide — 决策（PlanFC）
	var decideResp *ProcessResponse
	var decideResult *decideOutput
	skip, err = pl.RunStage(pipeline.StageDecide, func(ctx context.Context) (bool, error) {
		decideResp, decideResult = bot.decideMessage(ctx, traceID, processedMsg, &message, session, gateResult)
		if decideResp != nil {
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	if skip {
		if decideResp != nil && decideResp.Content != "" {
			pl.ShouldReply = true
			pl.ReplyContent = types.Truncate(decideResp.Content, 50)
		}
		// 规划器直接回复：以触发消息时间戳标记已读边界
		session.MarkReplySnapshot(message.Timestamp)
		return decideResp, nil
	}

	// no_reply 路径：规划器已处理但决定不回复。
	// 若本次处理中已通过工具发送过消息（表情等），RecordBotReply 已把已读边界推进到发送时刻，
	// 此时不覆盖；否则以触发消息时间戳兜底，保证未读标记放在触发消息后面。
	if decideResult != nil && session.GetLastReplyTime() <= message.Timestamp {
		session.MarkReplySnapshot(message.Timestamp)
	}

	// Stage 5: Reply — 回复生成（插件动作→回复生成→记忆摄入）
	var replyResp *ProcessResponse
	_, err = pl.RunStage(pipeline.StageReply, func(ctx context.Context) (bool, error) {
		var repErr error
		replyResp, repErr = bot.replyMessage(ctx, traceID, processedMsg, &message, session, gateResult, decideResult)
		if repErr == nil && replyResp != nil && replyResp.Content != "" {
			pl.ShouldReply = true
			pl.ReplyContent = pipelineReplyContent(replyResp)
		}
		return false, repErr
	})
	if err != nil {
		return nil, err
	}

	// 清理异步视觉分析缓存，避免内存泄漏
	if message.HasImage {
		tool.GlobalVisionCacheCleanup(message.ID)
	}

	return replyResp, nil
}

// DirectReply 系统事件直达回复器：跳过 Planner，把已知事件直接交给回复模型组织语言。
// 办公任务结果这类"要说什么已经确定"的通知不需要再规划一轮，省掉一次决策开销。
func (bot *ChatBot) DirectReply(message platform.Message) (*ProcessResponse, error) {
	traceID := logger.GenerateTraceID()
	timeout := time.Duration(bot.config.Decision.DecisionTimeout) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	session, processedMsg, err := bot.preProcessMessage(traceID, &message)
	if err != nil {
		return &ProcessResponse{}, err
	}
	if processedMsg == nil {
		return &ProcessResponse{}, nil
	}
	decide := &decideOutput{
		decisionResult: &types.DecisionResult{
			Thought:     "把刚做完的事用你的口吻告诉委托人：做完了就说做完了；没做完就如实说还差什么、现在没有在跑，不要承诺“马上就好”，除非通知里明确说已经接着做了",
			Actions:     []string{"reply"},
			ReplyNeeded: true,
			DidAction:   true,
		},
	}
	resp, rerr := bot.replyMessage(ctx, traceID, processedMsg, &message, session, nil, decide)
	if rerr == nil && resp != nil && resp.Content != "" {
		session.MarkReplySnapshot(message.Timestamp)
		bot.triggerController.RecordReply(message.GroupID, message.SenderID)
	}
	return resp, rerr
}

// PreProcessOnly 对消息只做去重+预处理（写入会话历史），不触发门控和回复
// 用于 GroupProcessor 批处理：批内的前置消息先写入历史，
// 让最后一条消息的 Planner 能通过会话历史看到整批新消息的上下文。
// 返回预处理后的消息（被去重/过滤时返回 nil），调用方可用它做触发判断。
func (bot *ChatBot) PreProcessOnly(message platform.Message) *platform.ProcessedMessage {
	traceID := logger.GenerateTraceID()

	if bot.deduplicator != nil && bot.config.Dedupe.Enabled {
		if bot.deduplicator.IsDuplicate(message.ID) {
			return nil
		}
	}

	_, processedMsg, err := bot.preProcessMessage(traceID, &message)
	if err != nil || processedMsg == nil {
		return nil
	}

	logger.Sugar.Debugw("[预处理] 消息已写入会话历史（不触发回复）",
		"group_id", message.GroupID,
		"content_len", len([]rune(processedMsg.Content)),
	)

	return processedMsg
}

func (bot *ChatBot) preProcessMessage(traceID string, message *platform.Message) (*chat.ChatSession, *platform.ProcessedMessage, error) {
	sessionID := chat.CalculateSessionID(message)
	session := chat.DefaultChatManager.GetOrCreateSession(sessionID, message.SenderID, message.GroupID)
	session.SetLLMProvider(bot.toolLLMProvider)
	session.SetBotIdentity(bot.config.Bot.QQ, bot.config.Bot.Nickname)

	bus.DefaultBus.Publish("message.received", message)

	imageTags := bot.handleMessageImages(message)

	// LTP9 事件桥接：chat.receive.before_process（插件订阅可经 {cancel:true} 拦截本条消息，如沉默插件）
	var beforeProcessLogSuffix string
	if canceled, _, logSuffix := plugin.BridgeMessageEvent("chat.receive.before_process", map[string]any{
		"groupId":   message.GroupID,
		"senderId":  message.SenderID,
		"platform":  message.Platform,
		"isAtMe":    message.IsAtMe,
		"content":   message.Content,
		"messageId": message.PlatformMessageID,
	}); canceled {
		logger.WithTrace(traceID).Debugw("Hook chat.receive.before_process 被插件撤回（LTP9）",
			"group_id", message.GroupID,
			"sender_id", message.SenderID,
		)
		return session, nil, nil
	} else {
		beforeProcessLogSuffix = logSuffix
	}

	hookCtx := map[string]any{
		"session": session,
	}
	if hookResult, err := hook.DefaultHookManager.Trigger(hook.HookChatReceiveBeforeProcess, message, hookCtx); err != nil {
		logger.WithTrace(traceID).Errorw("Hook chat.receive.before_process 触发失败", "error", err)
	} else if !hookResult.AllowContinue {
		return session, nil, nil
	} else {
		beforeProcessLogSuffix += hookResult.LogSuffix
		if hookResult.ModifiedData != nil {
			if modifiedMsg, ok := hookResult.ModifiedData.(*platform.Message); ok {
				message.Content = modifiedMsg.Content
			}
		}
	}

	processedMsg, err := bot.messageProcessor.Process(*message)
	if err != nil {
		logger.WithTrace(traceID).Errorw("消息预处理失败", "error", err)
		return nil, nil, err
	}

	// 先处理表情包标签，让 [消息] 日志能显示 [表情包：标签]
	if len(imageTags) > 0 {
		processedMsg.Content = bot.buildContentWithEmojiTags(processedMsg, imageTags)
	}

	// 在有会话上下文后，处理回复格式：从会话历史中查找 ReplySenderID 对应的真实发送者名字
	// 输入: "[回复: 我现在正准备出门买蛋糕呀～] ..."
	// 输出: "[回复 {昵称}（你）：我现在正准备出门买蛋糕呀～]，说：..."
	if processedMsg.ReplySenderID != "" {
		targetName := bot.lookupReplyTargetName(session, bot.config.Bot.QQ, bot.config.Bot.Nickname, processedMsg.ReplySenderID)
		if targetName != "" && bot.config.Bot.QQ != "" && processedMsg.ReplySenderID == bot.config.Bot.QQ {
			targetName = targetName + "（你）"
		}
		processedMsg.Content = platform.ReformatReplyContent(processedMsg.Content, targetName)

		// 兜底：适配器有时不发送回复原文（[回复: ] 内容为空），从会话历史中查找被回复消息的原文
		processedMsg.Content = bot.fillMissingReplyContent(traceID, processedMsg.Content, session, processedMsg.ReplySenderID, targetName)
	}

	// 黑名单检查：在预处理阶段过滤，不浪费 VLM 调用
	filterResult := chat.DefaultMessageFilter.Filter(processedMsg.Content)
	if !filterResult.Allowed {
		logger.WithTrace(traceID).Infow("消息被过滤", "reason", filterResult.Reason)
		return nil, nil, nil
	}

	// 同步视觉分析：在预处理阶段处理所有图片，确保 [消息] 日志和上下文都包含图片描述
	// 所有图片并行分析，同一张图片的 VLM 结果会被缓存，下次直接命中
	// 用 processedMsg.HasImage/Images：文件形式发送的图片由 detectFileShare 在预处理阶段
	// 才补进 processedMsg，原始 message 上并不带图片，只看 message 会漏掉这些图。
	if processedMsg.HasImage && len(processedMsg.Images) > 0 {
		results, err := bot.toolExecutor.SyncAnalyzeImages(processedMsg.Images)
		if err == nil && len(results) > 0 {
			oldContent := processedMsg.Content
			processedMsg.Content, _ = bot.replaceImagePlaceholders(processedMsg.Content, results)
			if processedMsg.Content != oldContent {
				logger.WithTrace(traceID).Debugw("视觉分析完成，已更新图片描述",
					"image_count", len(results))
			}
		}
	}

	// 语音消息：启用ASR时整体替换content
	if processedMsg.HasVoice && bot.config.Voice.Enabled {
		processedMsg.Content = bot.processVoiceMessage(processedMsg)
	}

	// 系统事件不持久化到数据库
	if !message.IsSystemEvent {
		var imageURLs []string
		for _, u := range processedMsg.Images {
			if u = strings.TrimSpace(u); u != "" {
				imageURLs = append(imageURLs, u)
			}
		}
		msgRowID, saveErr := storage.SaveMessageReturningID(storage.MessageRecord{
			MessageID:         message.ID,
			PlatformMessageID: message.PlatformMessageID,
			Platform:          message.Platform,
			SenderID:          message.SenderID,
			SenderName:        message.SenderName,
			GroupID:           message.GroupID,
			GroupName:         message.GroupName,
			Content:           processedMsg.Content,
			Direction:         "in",
			IsAtMe:            message.IsAtMe,
			HasImage:          message.HasImage,
			ReplyToMsgID:      message.ReplyMessageID,
			Timestamp:         message.Timestamp,
			ImageURLs:         imageURLs,
		})
		if saveErr != nil {
			logger.WithTrace(traceID).Warnw("[记忆] 消息落库失败，跳过异步抽取",
				"message_id", message.ID, "direction", "in", "error", saveErr)
		} else {
			bot.ingestStoredMessage(msgRowID, message.GroupID, message.SenderID)
		}
	}

	// 系统事件（如跨群带话任务、下载结果通知）仅用于触发规划器处理，
	// 不写入会话历史，避免污染聊天记录（与不落数据库保持一致）。
	if !message.IsSystemEvent {
		session.SetContext(processedMsg)
	}
	bot.messageCounter++

	// 消息过多时自动压缩，防止上下文膨胀
	session.CompactHistory(bot.config.Bot.QQ)

	// [消息] 日志：在所有预处理完成后输出，此时表情包标签和图片识别已完成。
	// 系统事件（如跨群带话）仅用于触发规划器，不刷 info 日志，避免"假消息"刷屏。
	if message.IsSystemEvent {
		logger.WithTrace(traceID).Debugw("[系统事件] "+processedMsg.Content,
			"group_id", message.GroupID, "is_at_me", processedMsg.IsAtMe)
	} else {
		logger.WithTrace(traceID).Infow("[消息] "+message.GroupName+" "+message.SenderName+": "+processedMsg.Content+beforeProcessLogSuffix,
			"user_id", message.SenderID,
			"is_at_me", processedMsg.IsAtMe,
			"has_image", processedMsg.HasImage,
		)
	}

	metrics.RecordMessageProcessed()

	// P2 影子写入：入站消息落 agent_events。系统事件是合成指令，不是外部事实，不记。
	if !message.IsSystemEvent {
		recordInboundEvent(traceID, message.ID, message, processedMsg)
	}

	bus.DefaultBus.Publish("message.processed", processedMsg)

	// LTP9 事件桥接：chat.receive.after_process（插件订阅可经 {cancel:true} 停止后续回复派发）
	if canceled, _, _ := plugin.BridgeMessageEvent("chat.receive.after_process", map[string]any{
		"groupId":   message.GroupID,
		"senderId":  message.SenderID,
		"platform":  message.Platform,
		"isAtMe":    processedMsg.IsAtMe,
		"content":   processedMsg.Content,
		"messageId": message.PlatformMessageID,
	}); canceled {
		logger.WithTrace(traceID).Debugw("Hook chat.receive.after_process 被插件撤回（LTP9）",
			"group_id", message.GroupID,
			"sender_id", message.SenderID,
		)
		return session, nil, nil
	}

	if hookResult, err := hook.DefaultHookManager.Trigger(hook.HookChatReceiveAfterProcess, message, hookCtx); err != nil {
		logger.WithTrace(traceID).Errorw("Hook chat.receive.after_process 触发失败", "error", err)
	} else if !hookResult.AllowContinue {
		return session, nil, nil
	} else if hookResult.ModifiedData != nil {
		if modifiedMsg, ok := hookResult.ModifiedData.(*platform.Message); ok {
			processedMsg.Content = modifiedMsg.Content
			message.Content = modifiedMsg.Content
		}
	}

	return session, processedMsg, nil
}

func (bot *ChatBot) gateMessage(ctx context.Context, traceID string, processedMsg *platform.ProcessedMessage, message *platform.Message, session *chat.ChatSession) (*ProcessResponse, *gateOutput) {
	isCommand, cmdResult, continueProcess := bot.processCommands(processedMsg, message, session)
	if isCommand {
		if cmdResult != "" {
			session.RecordBotReply(cmdResult, message.GroupID, message.Platform, message.ID)
			logger.WithTrace(traceID).Debugw("========== 消息处理结束 ==========")
			return &ProcessResponse{Content: cmdResult, DisableSplit: true}, nil
		}
		if !continueProcess {
			logger.WithTrace(traceID).Infow("命令处理完成，跳过后续消息处理")
			return &ProcessResponse{CommandHandled: true}, nil
		}
	}

	triggerResult := bot.triggerController.CheckTrigger(processedMsg)
	logger.WithTrace(traceID).Debugw("触发检查结果",
		"should_reply", triggerResult.ShouldReply,
		"reason", triggerResult.Reason,
		"force_reply", triggerResult.ForceReply,
	)

	if !triggerResult.ShouldReply && !triggerResult.ForceReply {
		logger.WithTrace(traceID).Debugw("触发检查未通过，不进行回复")
		return &ProcessResponse{}, nil
	}

	// 回复门控：内置纯规则判断是否回复（始终生效，无开关）
	{
		context := session.GetContextSummaryWithUnread(bot.config.Bot.QQ, bot.config.Bot.Nickname, message.UnreadCount)
		timingResult, err := bot.timingGate.Evaluate(processedMsg, context)
		if err != nil {
			logger.WithTrace(traceID).Warnw("Timing Gate 评估失败", "error", err)
		}
		if timingResult == nil || !timingResult.ShouldRespond {
			logger.WithTrace(traceID).Infow("Timing Gate 决定不回复",
				"reason", func() string {
					if timingResult != nil {
						return timingResult.Reason
					}
					return "评估失败"
				}(),
			)
			return &ProcessResponse{}, nil
		}
	}

	// 备忘录检索
	var memoContext string
	if bot.knowledgeManager != nil {
		entries, searchErr := bot.knowledgeManager.SearchSemantic(processedMsg.Content, 5)
		if searchErr != nil {
			logger.WithTrace(traceID).Warnw("[备忘录] 语义检索失败，回退到关键词搜索", "error", searchErr)
			entries, searchErr = bot.knowledgeManager.SearchByKeyword(processedMsg.Content, 5)
			if searchErr != nil {
				logger.WithTrace(traceID).Warnw("[备忘录] 关键词检索也失败", "error", searchErr)
			}
		}
		if len(entries) > 0 {
			knowledgeContext := knowledge.FormatForLLM(entries)
			if knowledgeContext != "" {
				memoContext = knowledgeContext
				logger.WithTrace(traceID).Debugw("[备忘录] 检索到相关知识条目", "count", len(entries))
			}
		} else {
			logger.WithTrace(traceID).Debugw("[备忘录] 未找到相关知识条目")
		}
	}

	// 轻量记忆检索
	memCtx := bot.buildMemoryContext(message, processedMsg)

	return nil, &gateOutput{
		memorySummary:  "",
		memoContext:    memoContext,
		profileContext: memCtx.ProfileContext,
		lightMemory:    memCtx.LightMemory,
		memoryFacts:    memCtx.MemoryFacts,
	}
}

// decideMessage 决策阶段，运行 PlanFC 统一处理所有推理
func (bot *ChatBot) decideMessage(ctx context.Context, traceID string, processedMsg *platform.ProcessedMessage, message *platform.Message, session *chat.ChatSession, gate *gateOutput) (*ProcessResponse, *decideOutput) {
	context := session.GetContextSummaryWithUnread(bot.config.Bot.QQ, bot.config.Bot.Nickname, message.UnreadCount)
	chatMessages := session.GetContextMessages(bot.config.Bot.QQ)
	contextSummary := session.CleanContextSummary()

	// 系统事件（跨群带话、后台任务结果通知等）：不注入聊天记录，让规划器/回复器只围绕事件本身，
	// 避免被群里正在进行的其他对话带偏。
	if message.IsSystemEvent {
		chatMessages = nil
		context = "（本次是程序内部发出的事件，不掺杂群聊记录）"
		contextSummary = ""
	}

	// 保存一份上下文快照，保证回复阶段与决策阶段看到相同的未读消息边界
	chatHistorySnapshot := context
	chatMessagesSnapshot := make([]llm.ChatMessage, len(chatMessages))
	copy(chatMessagesSnapshot, chatMessages)

	// 统一记忆上下文：人物画像 + 轻量记忆检索在门控阶段只算一次。
	// 画像只注入 Planner；Replyer 会按实际回复目标单独取，避免同一张画像注入两次。
	if gate != nil && gate.profileContext != "" {
		context = gate.profileContext + "\n\n" + context
	}

	// 图片自动召回（按图片描述检索历史旧事并注入上下文）已移除：
	// 用户实测收益与 token 支出不成正比；图片描述仍由 processedMsg.Content 提供。
	// 情绪注入：Planner 和 Replyer 各拿一份，口径不同。
	// Planner 需要知道档位来判断该不该开口；Replyer 只拿"此刻的底子 + 来由"，
	// 不给"请贴合这个心情"这种命令——每轮被定调，口气就钉死了。
	var emotionalContext string      // 给 Planner
	var replyEmotionalContext string // 给 Replyer
	if bot.emotionalState != nil {
		// 把语瞳的六维情绪折叠成四个说话档位
		// （跨会话延续：上次闹翻这次仍带点气，随时间衰减回平静）。
		style := bot.emotionalState.ReplyStyle()
		moodLine := fmt.Sprintf("【当前情绪】心情：%s；活力：%s；状态：%s；兴致：%s（这是你此刻的背景状态，只作参考；判断事实、该不该做事仍按实际情况，不要逐字复述）",
			moodBasePhrase(style.Mood), style.Vitality, style.State, style.Interest)
		emotionalContext = moodLine

		// 来由只说一次：取有效期内的最新一条有效记录，Planner 和 Replyer 这一轮都拿到同一份。
		// 不带群名、昵称，避免跨群时把别处的身份带出来。
		reasonText := ""
		why := ""
		if bot.emotionTimeline != nil {
			if entry, err := bot.emotionTimeline.LatestSince(emotionReasonWindow); err == nil && entry != nil {
				if entry.ID != bot.emotionalState.LastInjectedID() &&
					!entry.Minor && entry.Confidence >= emotionInjectMinConfidence && strings.TrimSpace(entry.Reason) != "" {
					feeling := "心情变好"
					if entry.Delta < 0 {
						feeling = "有点低落"
					}
					// Planner 保留情绪方向；Replyer 只写来由，不替她总结情绪。
					reasonText = fmt.Sprintf("刚才让你%s的是：%s", feeling, entry.Reason)
					why = fmt.Sprintf("（%s）%s", moodTimeWord(entry.CreatedAt), entry.Reason)
					bot.emotionalState.MarkInjected(entry.ID)
					if bot.emotionStore != nil {
						if err := bot.emotionStore.Save(bot.emotionalState); err != nil {
							logger.Sugar.Warnw("[情绪] 记录注入失败", "error", err)
						}
					}
				}
			}
		}
		if reasonText != "" {
			emotionalContext = moodLine + "\n【心情来由】" + reasonText
		} else {
			emotionalContext = moodLine
		}

		owner := processedMsg.OriginalMessage.SenderName
		if owner == "" {
			owner = processedMsg.OriginalMessage.SenderID
		}
		replyEmotionalContext = buildReplyMoodLine(style, why, owner)
	}
	// 心灵状态：常驻一行"此刻/刚刚"，不再按关键词判断。
	// 这样"在听什么""那首歌谁唱的"这类没被枚举过的问法也能直接从一行状态答出来；
	// 具体摘要/要点不常驻，需要时由模型自己调 life_status / life_recent。
	// 加一种新活动时不用改这里：只要 Watcher 给出 activity kind + title，这一行就自动带上。
	if bot.psycheProvider != nil && bot.psycheEnabled.Load() {
		if line := bot.psycheProvider.StatusContext(); line != "" {
			// 这是事实（你此刻在做什么），两边都该看到
			if emotionalContext != "" {
				emotionalContext = emotionalContext + "\n\n" + line
			} else {
				emotionalContext = line
			}
			if replyEmotionalContext != "" {
				replyEmotionalContext = replyEmotionalContext + "\n\n" + line
			} else {
				replyEmotionalContext = line
			}
		}

		// 心灵启用时给 Planner 一条轻量行为规则：需要真实经历就查工具，不要编；
		// 兴趣判断交给 scan_interest（独立人设调用），Planner 自己觉得有值得留的就主动调。
		// ⚠ 这条只给 Planner：里面全是工具名，回复器读到会把内部说法带进台词。
		guide := "【关于你自己】你有自己的生活。" +
			"被问到你正在做什么、最近做了什么时要如实回答；追问某件事具体讲了什么、查到了什么时，" +
			"用 life_status（此刻在做什么）或 life_recent（更早的经历）查真实记录，不要凭空编；" +
			"聊天里要是出现了让你感兴趣的东西，用 scan_interest 回看并记下来，不用等人开口；" +
			"有人问你最近想做成什么，用 wish_manage 看你的愿望池。"
		if emotionalContext != "" {
			emotionalContext = emotionalContext + "\n\n" + guide
		} else {
			emotionalContext = guide
		}
	}
	if gate != nil && gate.lightMemory != "" {
		context = context + "\n\n" + gate.lightMemory
		if contextSummary != "" {
			contextSummary = contextSummary + "\n\n" + gate.lightMemory
		} else {
			contextSummary = gate.lightMemory
		}
	}
	if gate != nil && gate.memoryFacts != "" {
		context = context + "\n\n" + gate.memoryFacts
		if contextSummary != "" {
			contextSummary = contextSummary + "\n\n" + gate.memoryFacts
		} else {
			contextSummary = gate.memoryFacts
		}
	}

	bctx, toolSet := bot.setupDecisionTools(ctx, message, processedMsg)

	var decisionResult *types.DecisionResult
	var toolAccumulatedContext string

	// 使用 PlanFC（Function Calling 单会话）统一处理所有推理
	loopResult, loopErr := bot.decisionMaker.PlanFC(processedMsg, context, chatMessages, contextSummary, emotionalContext, bot.toolExecutor, bctx, toolSet)
	if loopErr != nil {
		logger.WithTrace(traceID).Errorw("PlanFC 推理失败，使用默认回复", "error", loopErr)
		decisionResult = &types.DecisionResult{
			Thought:     fmt.Sprintf("（PlanFC推理失败: %v）", loopErr),
			Actions:     []string{"reply"},
			ThinkLevel:  0,
			ReplyNeeded: true,
			Confidence:  0.3,
		}
		toolAccumulatedContext = context
	} else {
		decisionResult = loopResult.Decision
		toolAccumulatedContext = loopResult.AccumulatedContext
	}

	// 最终防御：如果所有决策路径都失败，使用默认回复
	if decisionResult == nil {
		decisionResult = &types.DecisionResult{
			Thought:     "（决策失败，使用默认回复）",
			Actions:     []string{"reply"},
			ThinkLevel:  0,
			ReplyNeeded: true,
			Confidence:  0.3,
		}
	}
	// 校正回复目标：Planner 偶尔会把已读旧消息或自己的发言当成回复对象，
	// 导致回复器围绕旧话题重新开口。这里统一清空，回落到"回应触发消息"。
	sanitizeReplyTarget(decisionResult, chatMessagesSnapshot)

	bot.saveDecisionContext(message, decisionResult, toolAccumulatedContext, "")

	// 决策日志
	actionsStr := strings.Join(decisionResult.Actions, ", ")
	if actionsStr == "" {
		actionsStr = "无"
	}
	toolsUsed := []string{}
	for _, a := range decisionResult.ActionObjects {
		if a.ToolName != "" {
			toolsUsed = append(toolsUsed, a.ToolName)
		}
	}
	toolsStr := ""
	if len(toolsUsed) > 0 {
		toolsStr = "，调用工具: " + strings.Join(toolsUsed, ", ")
	}
	logger.WithTrace(traceID).Infow("[决策] "+message.GroupName+" "+decisionResult.Thought+"。选择了"+actionsStr+toolsStr,
		"actions", decisionResult.Actions,
	)

	bus.DefaultBus.Publish("decision.made", decisionResult)
	// P2 影子写入：决策落事件日志（只记结论，不记推理过程全文）。
	recordDecisionEvent(traceID, message, decisionResult)
	// 不回也要落事件：否则事后只能看到"有入站、没出站"，永远查不到她为什么没说话。
	// 只在"没调工具、也没实际做成事"时记，避免把"工具已发了表情"误记成沉默。
	if !decisionResult.ReplyNeeded && !decisionResult.ToolCallNeeded && !decisionResult.DidAction {
		recordSkipEvent(traceID, message, decisionResult)
	}

	// 黑话/新词学习
	if len(decisionResult.UnknownWords) > 0 && bot.jargonManager != nil {
		source := message.GroupID
		if source == "" {
			source = message.SenderID
		}
		bot.jargonManager.AddUnknownWords(decisionResult.UnknownWords, source, processedMsg.Content)
	}

	return nil, &decideOutput{
		decisionResult:        decisionResult,
		toolAccumulatedCtx:    toolAccumulatedContext,
		replacedQuery:         bctx.ReplacedQuery,
		chatHistory:           chatHistorySnapshot,
		chatMessages:          chatMessagesSnapshot,
		contextSummary:        session.CleanContextSummary(),
		emotionalContext:      emotionalContext,
		replyEmotionalContext: replyEmotionalContext,
		voice:                 bctx.Voice,
	}
}

// 心情来由进入对话的可信度门槛。
const emotionInjectMinConfidence = 0.5

// 心情来由的有效期。
const emotionReasonWindow = 12 * time.Hour

// moodBasePhrase 把心情档位换成"心里怎么样"的说法。
func moodBasePhrase(mood string) string {
	switch {
	case strings.Contains(mood, "不错"):
		return "心里是松的"
	case strings.Contains(mood, "低落"):
		return "心里有点沉"
	default:
		return "心里还算平"
	}
}

// moodSalientParts 从四个档位里挑出真正"有变化"的那一两个，避免把情绪写成一张标签表。
// 默认档位（情绪平稳/状态一般/兴致一般）不进句子。
func moodSalientParts(style personality.ReplyStyle) []string {
	var out []string
	if style.State != "" && style.State != "情绪平稳" && style.State != "轻松安定" {
		out = append(out, style.State)
	}
	if strings.Contains(style.Vitality, "疲惫") {
		out = append(out, "有点累")
	}
	if strings.Contains(style.Interest, "无聊") {
		out = append(out, "有点无聊")
	} else if strings.Contains(style.Interest, "兴致正高") {
		out = append(out, "兴致挺高")
	}
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

// buildReplyMoodLine 把情绪折成"一句事"给回复器当背景：此刻的底子 / 来由 / 免责。
// 最后一句是关键——把状态降级成背景，不让它变成这一轮必须有的口气。
func buildReplyMoodLine(style personality.ReplyStyle, why, owner string) string {
	if strings.TrimSpace(style.Mood) == "" {
		return ""
	}
	if owner = strings.TrimSpace(owner); owner == "" {
		owner = "对方"
	}
	head := "（这会儿）" + moodBasePhrase(style.Mood)
	if parts := moodSalientParts(style); len(parts) > 0 {
		head += "，" + strings.Join(parts, "，")
	}
	// 标明是背景，避免被当成对方的发言。
	lines := []string{"【此刻的状态 · 只是背景，不用回应这段】", head}
	if why != "" {
		lines = append(lines, why)
	}
	lines = append(lines, "", "这是这会儿的底子，不是非这样不可——"+owner+"说别的，你按自己的判断接，也别把这段念出来。")
	return strings.Join(lines, "\n")
}

// moodTimeWord 把情绪事件的时间说成人话，写在"来由"前面。
func moodTimeWord(t time.Time) string {
	if t.IsZero() {
		return "早些时候"
	}
	h := time.Since(t).Hours()
	switch {
	case h < 2:
		return "刚才"
	case h < 12:
		return "早些时候"
	case h < 48:
		return "昨天"
	default:
		return "前几天"
	}
}

// sanitizeReplyTarget 校正 Planner 选定的回复目标：只允许指向未读区里别人发的消息。
// 指向已读旧消息、自己说过的话，或已经不在上下文里的目标时清空，
// 让回复器回到默认的"回应触发消息"，避免把结束的话题或自己的发言重新拎回来。
func sanitizeReplyTarget(decision *types.DecisionResult, chatMessages []llm.ChatMessage) {
	if decision == nil || strings.TrimSpace(decision.TargetMessageID) == "" {
		return
	}

	target := strings.Trim(strings.TrimSpace(decision.TargetMessageID), "[]")
	if target == "" {
		decision.TargetMessageID = ""
		decision.Quote = false
		return
	}

	// 「下面是未读消息」之后才是本次该回应的范围；没有分隔线时整段都算未读。
	unreadStart := 0
	for i, m := range chatMessages {
		if m.Role == "system" && strings.Contains(m.Content, "未读消息") {
			unreadStart = i + 1
			break
		}
	}

	prefix := "[" + target + "]"
	for i, m := range chatMessages {
		if i < unreadStart || !strings.HasPrefix(m.Content, prefix) {
			continue
		}
		// role=assistant 是 bot 自己的发言（消息里还带 "(你)" 标注），不能当回复对象。
		if m.Role == "assistant" {
			logger.Sugar.Infow("[决策] 回复目标是自己发过的消息，已改为回复触发消息",
				"target", decision.TargetMessageID)
			decision.TargetMessageID = ""
			decision.Quote = false
		}
		return
	}

	// 目标不在未读区（已读旧消息或已滚出上下文）：不引用，回落到触发消息。
	logger.Sugar.Infow("[决策] 回复目标不在未读区，已改为回复触发消息",
		"target", decision.TargetMessageID)
	decision.TargetMessageID = ""
	decision.Quote = false
}

func (bot *ChatBot) replyMessage(ctx context.Context, traceID string, processedMsg *platform.ProcessedMessage, message *platform.Message, session *chat.ChatSession, gate *gateOutput, decide *decideOutput) (*ProcessResponse, error) {
	// 使用决策阶段构建的上下文快照，保证与 Planner 看到相同的未读消息边界
	// 如果 decide 为 nil（如重启恢复），则重新构建
	var chatHistory string
	var chatMessages []llm.ChatMessage
	if decide != nil {
		chatHistory = decide.chatHistory
		chatMessages = decide.chatMessages
	} else {
		// nil 检查必须先于解引用，否则恢复分支永远进不去（且一旦进入会 panic）。
		chatHistory = session.GetContextSummary(bot.config.Bot.QQ, bot.config.Bot.Nickname)
		chatMessages = session.GetContextMessages(bot.config.Bot.QQ)
	}

	var decisionResult *types.DecisionResult
	var toolAccumulatedContext string
	var memorySummary string
	var memoContext string
	var lightMemory string
	var memoryFacts string

	if decide != nil {
		decisionResult = decide.decisionResult
		toolAccumulatedContext = decide.toolAccumulatedCtx
	}
	if gate != nil {
		memorySummary = gate.memorySummary
		memoContext = gate.memoContext
		lightMemory = gate.lightMemory
		memoryFacts = gate.memoryFacts
	}

	// 重启后恢复上一轮工具上下文
	if decisionResult == nil {
		decisionResult, toolAccumulatedContext = bot.loadDecisionContext(message)
	}

	// 如果没有实际执行工具，清除 accumulatedContext。
	// PlanFC 成功分支只回传工具段（不含聊天记录/备忘录），回复器再用
	// extractToolResultsOnly 二次过滤，不会和 chatHistory 重复。
	if decisionResult != nil && !decisionResult.ToolCallNeeded {
		toolAccumulatedContext = ""
	}

	if decisionResult == nil {
		return &ProcessResponse{}, nil
	}
	if !decisionResult.ReplyNeeded {
		return &ProcessResponse{}, nil
	}

	// 用链接替换后的消息覆盖原始消息中的 URL（如 [url：摘要]）
	// 注意：只修改 processedMsg.Content 和 chatHistory，不修改 OriginalMessage.Content
	// 避免替换后的占位符被持久化到会话存档中
	if decide != nil && decide.replacedQuery != "" {
		originalContent := processedMsg.OriginalMessage.Content
		processedMsg.Content = decide.replacedQuery
		// 同步更新 chatHistory 和 chatMessages 中的原始消息
		chatHistory = strings.Replace(chatHistory, originalContent, decide.replacedQuery, 1)
		for i := range chatMessages {
			if chatMessages[i].Role == "user" && chatMessages[i].Content == originalContent {
				chatMessages[i].Content = decide.replacedQuery
				break
			}
		}
		logger.Sugar.Debugw("已替换原始消息中的链接",
			"original", originalContent,
			"replaced", decide.replacedQuery)
	}

	// 从 decide 或 session 获取 [对话历史摘要]，注入到回复器的参考信息中
	replyContextSummary := ""
	chatSummary := ""
	if decide != nil && decide.contextSummary != "" {
		chatSummary = decide.contextSummary
	} else if summary := session.CleanContextSummary(); summary != "" {
		chatSummary = summary
	}
	if chatSummary != "" {
		replyContextSummary = "[对话历史摘要]\n" + chatSummary
	}

	logger.WithTrace(traceID).Debugw("[回复上下文] 开始构建", "memory_summary_len", len(memorySummary), "memo_context_len", len(memoContext), "light_memory_len", len(lightMemory))

	// 记忆和知识库参考内容注入到 replyContextSummary（回复器的 user content），
	// 而不是系统提示词——让回复模型把它们当参考材料，而非指令。
	// 注意：不要拼入 toolAccumulatedContext，因为 reply_generator 的 extractToolResultsOnly
	// 会从 toolAccumulatedContext 中只提取工具执行结果，导致记忆/知识库内容丢失。
	if memorySummary != "" {
		if replyContextSummary != "" {
			replyContextSummary = memorySummary + "\n\n" + replyContextSummary
		} else {
			replyContextSummary = memorySummary
		}
	}
	if memoContext != "" {
		replyContextSummary = memoContext + "\n\n" + replyContextSummary
	}
	if lightMemory != "" {
		replyContextSummary = lightMemory + "\n\n" + replyContextSummary
	}
	if memoryFacts != "" {
		replyContextSummary = memoryFacts + "\n\n" + replyContextSummary
	}

	replyContextSummary = bot.appendGlobalMemory(processedMsg, decisionResult, replyContextSummary)

	// 注入本轮回复对象的人物画像，让回复时能"了解"对方；画像必须带姓名，
	// 否则回复器不知道这段信息说的是谁。Planner 可能回的是更早那条，所以按实际目标取。
	profileTargetID, profileTargetName := resolveReplyTarget(chatMessages, session.SpeakerMap(), decisionResult, message)
	profileContext := bot.buildProfileContext(profileTargetID, profileTargetName)
	if profileContext != "" {
		if replyContextSummary != "" {
			replyContextSummary = profileContext + "\n\n" + replyContextSummary
		} else {
			replyContextSummary = profileContext
		}
	}

	// 注入黑话词义：Planner 标记 + 自动消息扫描，统一去重
	jargonContext := bot.buildJargonContext(decisionResult, processedMsg.Content)
	if jargonContext != "" {
		if replyContextSummary != "" {
			replyContextSummary = jargonContext + "\n\n" + replyContextSummary
		} else {
			replyContextSummary = jargonContext
		}
	}

	logger.WithTrace(traceID).Debugw("[回复上下文] 构建完成", "total_len", len(replyContextSummary), "has_memory_summary", memorySummary != "", "has_memo_context", memoContext != "", "has_light_memory", lightMemory != "", "has_profile", profileContext != "", "has_jargon", jargonContext != "")

	// 规划器守门：如果规划器提供了精选参考信息（FC 模式 inject_reply_context），
	// 回复器把它作为唯一参考来源；没注入时才用本轮工具结果兜底。
	if decisionResult != nil && decisionResult.ReplyReference != "" {
		logger.WithTrace(traceID).Infow("[规划器守门] 使用精选参考信息", "len", len(decisionResult.ReplyReference))
	}

	// 视觉分析已在预处理阶段同步完成，processedMsg.Content 已包含图片描述
	// 如果 VLM 未启用，使用 [图片] 占位符，不影响回复流程

	emotionalContext := ""
	if decide != nil {
		emotionalContext = decide.replyEmotionalContext
	}
	voiceRequested := decide != nil && decide.voice != nil && decide.voice.Requested
	voiceHint := ""
	if voiceRequested && bot.voiceOutput != nil {
		maxChars := bot.voiceOutput.maxCharsForIntent(decide.voice, "")
		voiceHint = fmt.Sprintf("【语音回复】本轮以语音发送，请控制在%d字以内、一到两句。"+
			"直接输出要念给对方的台词本身。"+
			"台词必须是面向聊天对象说的话，不要写成旁白或自述（例如不要写“我要去打招呼了”）。", maxChars)
		if hint := voiceTranslateHint(decide.voice.Language, bot.voiceOutput.translator != nil); hint != "" {
			voiceHint += hint
		}
		if replyContextSummary != "" {
			replyContextSummary = voiceHint + "\n\n" + replyContextSummary
		} else {
			replyContextSummary = voiceHint
		}
	}
	replyResult := bot.replyGenerator.GenerateReply(processedMsg, chatHistory, chatMessages, decisionResult, replyContextSummary, toolAccumulatedContext, emotionalContext)
	if !replyResult.Success {
		logger.WithTrace(traceID).Errorw("回复生成失败", "error", replyResult.Error)
		return nil, replyResult.Error
	}

	// 后处理把退化复读整条丢弃时会得到空串。
	// 语音轮不能静默跳过：先换更简单的提示重试一次，仍为空就用最短台词兜底，
	// 否则会出现"语音意图在、文本为空、什么都没发出去"的整条丢失。
	if strings.TrimSpace(replyResult.Content) == "" {
		logger.WithTrace(traceID).Warnw("回复内容为空（疑似退化复读被丢弃），准备重试",
			"voice", voiceRequested)
		// 任何轮次都统一"空正文重试一次 + 最终降级回复"，不再静默跳过整条。
		// 重试必须比首次更简单：不再重复整段 voiceHint，只留"说什么"这一句，
		// 避免小模型被长指令再压一次后继续空输出。
		retrySummary := "（上一次输出为空或只是复读，已被丢弃）请直接用一句话回应，不要输出任何标记、解释或旁白。"
		if voiceRequested {
			retrySummary = "（上一次输出为空或只是复读，已被丢弃）只输出一句能直接念出来的台词，不要任何标记、解释或旁白。"
		}
		retry := bot.replyGenerator.GenerateReply(processedMsg, chatHistory, chatMessages, decisionResult, retrySummary, toolAccumulatedContext, emotionalContext)
		if retry != nil && retry.Success && strings.TrimSpace(retry.Content) != "" {
			replyResult = retry
		}
		if strings.TrimSpace(replyResult.Content) == "" {
			line := voiceFallbackLine(processedMsg.Content)
			logger.WithTrace(traceID).Infow("回复为空，使用兜底台词，避免整条丢弃", "line", line, "voice", voiceRequested)
			replyResult.Content = line
		}
	}

	if decide != nil && decide.voice != nil && decide.voice.Requested {
		// 语音轮要念出去的不能是流程说明。模型偶尔会把决策语当正文
		//（线上出现过"已按要求用语音回复，无需重复调用"被合成进语音），
		// 命中就换成能直接念的人设短句，再走正常长度限制。
		if looksLikeFlowStatement(replyResult.Content) {
			logger.WithTrace(traceID).Warnw("[语音输出] 正文是流程说明，换成能念的台词",
				"original", voiceTextPreview(replyResult.Content, 40))
			replyResult.Content = voiceFallbackLine(processedMsg.Content)
		}
		if bot.voiceOutput != nil {
			replyResult.Content = bot.voiceOutput.LimitText(replyResult.Content, decide.voice)
		}
		// 模型常自己写"(语音)"前缀；回退文字时必须去掉，真正发语音时再用统一标记。
		if cleaned := stripVoiceMarkers(replyResult.Content); cleaned != replyResult.Content {
			logger.WithTrace(traceID).Infow("[语音输出] 已去掉文字里的语音标记",
				"original_len", len([]rune(replyResult.Content)), "clean_len", len([]rune(cleaned)))
			replyResult.Content = cleaned
		}
	}
	// 出站消息过滤：检查生成的回复是否包含敏感词
	if outboundFilter := chat.DefaultMessageFilter.FilterOutbound(replyResult.Content); !outboundFilter.Allowed {
		logger.WithTrace(traceID).Warnw("出站回复被过滤", "reason", outboundFilter.Reason)
		return &ProcessResponse{}, nil
	}

	sentences := platform.SplitSentences(replyResult.Content)
	splitContent := strings.Join(sentences, "\n")
	if splitContent == "" {
		splitContent = replyResult.Content
	}

	// 语音在这里先合成：Content 始终是"要念的干净台词"，语音格式只用于记录。
	var voice *VoiceOutput
	if decide != nil && decide.voice != nil && decide.voice.Requested {
		if platformVoiceSupported() {
			// 语音在 Replyer 出文本之后同步合成；成功只发语音条，失败只发一次干净文字，
			// 不存在"先发文字再补语音"的两条消息。
			voice = bot.groupVoice(ctx, splitContent, decide.voice)
		} else {
			logger.Sugar.Warnw("[语音输出] voice_fallback",
				"scope", "group", "voice_fallback", "driver_unsupported",
				"group", message.GroupID, "fallback", "text")
		}
	}

	bus.DefaultBus.Publish("reply.generated", replyResult)

	// 将 bot 回复写入上下文（统一发送接口：聊天历史+数据库持久化）
	// 这里用 Silent 版不打 [发出] 日志：实际发送在 group_processor 分句循环逐句输出，
	// 每发一小句打一条 [发出]，避免整条与逐句重复。
	// 语音轮一律不在这里写历史：必须等适配器确认发出去之后才知道记语音格式还是降级后的原文，
	// 由 group_processor.sendReply 按真实发送结果补记（台词与记录文本在这里分开）。
	// 这一步是"发送成功前不进入上下文/历史/DB"的唯一收敛点。
	if !voiceRequested {
		session.RecordBotReplySilent(splitContent, message.GroupID, message.Platform, message.ID)
	} else {
		logger.WithTrace(traceID).Infow("[语音输出] 历史记录延后到发送结果",
			"group", message.GroupID, "synthesized", voice != nil)
	}
	// RecordBotReply 会把 LastReplyTime 推到当前时间，这会导致下次 Planner
	// 构建上下文时 readMark 比所有消息都晚，未读消息分隔线永远不会出现。
	// 这里用触发消息的时间戳覆盖回来，确保分隔线正确标记在触发消息之后。
	session.MarkReplySnapshot(message.Timestamp)
	// "已回复"指标延后到 group_processor 真正发送成功后记录：
	// 生成成功但发送失败（驱动不可用/平台拒绝）不应计入已回复。

	logger.WithTrace(traceID).Debugw("========== 消息处理结束 ==========",
		"reply_len", len([]rune(splitContent)),
	)

	// 记忆写入已由落库回调统一交给 memory.Ingest，这里不再重复触发。

	// 情绪判断：回复完成后异步跑一次小模型，输入与回复器同源的聊天记录 + 她这轮回复。
	// 判官会按 SenderID 认人，并以 Planner 实际回复的那条消息作为 [对方]。
	if bot.emotionalState != nil {
		speakers := session.SpeakerMap()
		targetID, targetName := resolveReplyTarget(chatMessages, speakers, decisionResult, message)
		transcript := renderJudgeTranscript(chatMessages, speakers, targetID, targetName, message.GroupID != "", 3000)
		bot.observeEmotion(traceID, message, emotionJudgeContext{
			Transcript: transcript,
			Scene:      buildJudgeScene(message, chatMessages),
			TargetID:   targetID,
			TargetName: targetName,
		}, processedMsg.Content, splitContent)
	}

	// 引用回复：Planner 选择引用某条消息时，把短ID解析为真实平台消息ID，随出站消息发为QQ引用段
	quoteTargetID := ""
	if decisionResult != nil && decisionResult.Quote && decisionResult.TargetMessageID != "" {
		if idMap := session.GetMessageIDMapping(); idMap != nil {
			quoteTargetID = idMap[decisionResult.TargetMessageID]
		}
	}

	if bot.psycheReplyObserver != nil && strings.TrimSpace(splitContent) != "" {
		bot.psycheReplyObserver(message.GroupID, message.IsAtMe)
	}

	return &ProcessResponse{
		Content:         splitContent,
		QuoteTargetID:   quoteTargetID,
		Voice:           voice,
		RecordAfterSend: voiceRequested,
	}, nil
}

func (bot *ChatBot) setupDecisionTools(ctx context.Context, message *platform.Message, processedMsg *platform.ProcessedMessage) (*tool.BuiltinToolContext, decision.ToolSet) {
	// 工具表按来源顺序登记（插件 → 扩展 → MCP → 内置），同名先到先得。
	// 去重规则只在 agentcore.Registry 里实现一份，三个入口共用。
	allReg := agentcore.NewRegistry()
	visReg := agentcore.NewRegistry()
	add := func(reg *agentcore.Registry, defs []config.ToolDefData, origin string) []string {
		specs := make([]agentcore.ToolSpec, 0, len(defs))
		for _, def := range defs {
			specs = append(specs, agentcore.ToolSpec{Definition: def, Origin: origin})
		}
		return reg.Add(specs...)
	}
	var dupVisible, dupAll []string

	if plugin.DefaultPluginManager != nil {
		// 使用上下文感知的方法，根据当前群聊/私聊过滤插件工具
		dupAll = append(dupAll, add(allReg,
			plugin.DefaultPluginManager.GetAllToolDefinitionsForContext(message.Platform, message.GroupID),
			agentcore.OriginPlugin)...)
		dupVisible = append(dupVisible, add(visReg,
			plugin.DefaultPluginManager.GetVisibleToolDefinitionsForContext(message.Platform, message.GroupID),
			agentcore.OriginPlugin)...)
	}
	// 扩展模块工具（如 computer_use）：按扩展注册时上报的白名单过滤可见性，
	// 没被允许的群/用户根本看不到这些工具
	if bot.extensionMgr != nil {
		for _, info := range bot.extensionMgr.ExtensionToolDefs() {
			if !extensionEntryAllowed(info, message.Platform, message.GroupID, message.SenderID) {
				continue
			}
			td := extensionToolToDefData(info)
			dupAll = append(dupAll, add(allReg, []config.ToolDefData{td}, agentcore.OriginExtension)...)
			// 延后注入工具（deferred）只进全量表，不进可见集合：
			// 不常驻占 FC token，规划器需用 tool_search 发现后才注入整组。
			if td.Visibility != "deferred" {
				dupVisible = append(dupVisible, add(visReg, []config.ToolDefData{td}, agentcore.OriginExtension)...)
			}
		}
	}
	// MCP 工具：按服务器的群白名单过滤；deferred 工具只进全量表（tool_search 发现后注入）
	if bot.mcpManager != nil {
		dupAll = append(dupAll, add(allReg, bot.mcpManager.ToolDefs(message.GroupID, false), agentcore.OriginMCP)...)
		dupVisible = append(dupVisible, add(visReg, bot.mcpManager.ToolDefs(message.GroupID, true), agentcore.OriginMCP)...)
	}
	bt := bot.toolExecutor.GetBuiltinTools()
	if bt != nil {
		visibleDefs, allDefs := bt.GetVisibleToolDefinitions(), bt.GetToolDefinitions()
		// 群聊/平台私聊里她的愿望池只读：schema 里只给 list，不出现 title/id。
		if !strings.EqualFold(strings.TrimSpace(message.Platform), "local") {
			visibleDefs = trimWishManageForChat(visibleDefs)
			allDefs = trimWishManageForChat(allDefs)
		}
		// 平台私聊：和本地私聊一样按一对一场景裁剪工具面，不给群管理工具。
		if strings.TrimSpace(message.GroupID) == "" {
			visibleDefs = filterPrivateToolDefs(visibleDefs)
			allDefs = filterPrivateToolDefs(allDefs)
		}
		dupVisible = append(dupVisible, add(visReg, visibleDefs, agentcore.OriginBuiltin)...)
		dupAll = append(dupAll, add(allReg, allDefs, agentcore.OriginBuiltin)...)
		bot.decisionMaker.SetBuiltinTools(bt)
	}
	if len(dupVisible) > 0 || len(dupAll) > 0 {
		logger.Sugar.Warnw("[决策] 同名工具被遮蔽",
			"visible", strings.Join(dupVisible, ","),
			"all", strings.Join(dupAll, ","))
	}
	decisionTools := visReg.AllDefinitions()
	allTools := allReg.AllDefinitions()
	// 工具全部按归属直接可见：不做数量裁剪，也不做域代理二次收口。
	bot.decisionMaker.SetToolDefinitions(decisionTools)
	bot.decisionMaker.SetAllToolDefinitions(allTools)

	sessionID := chat.CalculateSessionID(message)
	// 获取短ID映射表，供插件工具解析 LLM 传入的短ID
	var msgIDMapping map[string]string
	var globalImageURLs []string
	if session, ok := chat.DefaultChatManager.GetSession(sessionID); ok {
		msgIDMapping = session.GetMessageIDMapping()
		globalImageURLs = session.GetGlobalImageURLs()
	}
	bctx := &tool.BuiltinToolContext{
		SessionID:          sessionID,
		Platform:           message.Platform,
		GroupID:            message.GroupID,
		UserID:             message.SenderID,
		SenderName:         message.SenderName,
		OriginalMessage:    message.Content,
		MessageID:          message.ID,
		PlatformMessageID:  message.PlatformMessageID,
		ReplyMessageID:     message.ReplyMessageID,
		MessageIDMapping:   msgIDMapping,
		ImageURLs:          globalImageURLs,
		IsGroupChat:        message.GroupID != "",
		Ctx:                ctx,
		ReplyContextBuffer: &types.ReplyContextBuffer{},
		Voice:              &types.VoiceRequest{},
	}
	bot.toolExecutor.SetBuiltinToolContext(bctx)
	// 同时把这一份交回调用方：规划器要用它显式执行工具，不能去读执行器上的共享字段
	// （多群并发时那个字段可能已经被别的会话覆盖）。
	// 工具表同样回传：规划器按本群这份快照构建工具表，避免读到别的群写的共享工具表。
	return bctx, decision.ToolSet{Visible: decisionTools, All: allTools}
}

// recordInboundEvent 把一条已预处理的外部消息写入事件日志（影子阶段）。
// turnID 与 decision/tool/outbound 事件共用，用来把一次"触发到回复"归到同一回合。
// 只记录原始事实，不记录后续决策；写失败只告警，不影响消息处理。
func recordInboundEvent(traceID, turnID string, message *platform.Message, processedMsg *platform.ProcessedMessage) {
	if message == nil || processedMsg == nil {
		return
	}
	if turnID == "" {
		turnID = message.ID
	}
	payload, err := json.Marshal(map[string]any{
		"platform":            message.Platform,
		"group_id":            message.GroupID,
		"group_name":          message.GroupName,
		"sender_id":           message.SenderID,
		"sender_name":         message.SenderName,
		"message_id":          message.ID,
		"platform_message_id": message.PlatformMessageID,
		"turn_id":             turnID,
		"content":             processedMsg.Content,
		"is_at_me":            processedMsg.IsAtMe,
		"has_image":           processedMsg.HasImage,
	})
	if err != nil {
		return
	}
	at := time.Now()
	if message.Timestamp > 0 {
		at = time.UnixMilli(message.Timestamp)
	}
	if _, err := eventlog.Default().Append(context.Background(), eventlog.Event{
		SessionID: chat.SessionIDForMessage(message),
		Type:      "inbound_msg",
		Payload:   payload,
		CreatedAt: at,
	}); err != nil {
		logger.WithTrace(traceID).Warnw("[EventLog] 入站事件落盘失败", "error", err)
	}
}

// recordDecisionEvent 把本轮决策写入事件日志（影子阶段）。
func recordDecisionEvent(traceID string, message *platform.Message, decision *types.DecisionResult) {
	if message == nil || decision == nil {
		return
	}
	tools := make([]string, 0, len(decision.ActionObjects))
	for _, a := range decision.ActionObjects {
		if a.ToolName != "" {
			tools = append(tools, a.ToolName)
		}
	}
	payload, err := json.Marshal(map[string]any{
		"turn_id":           message.ID,
		"thought":           decision.Thought,
		"actions":           decision.Actions,
		"reply_needed":      decision.ReplyNeeded,
		"needs_action":      decision.NeedsAction,
		"did_action":        decision.DidAction,
		"tool_call_needed":  decision.ToolCallNeeded,
		"quote":             decision.Quote,
		"target_message_id": decision.TargetMessageID,
		"unknown_words":     decision.UnknownWords,
		"confidence":        decision.Confidence,
		"tools":             tools,
	})
	if err != nil {
		return
	}
	if _, err := eventlog.Default().Append(context.Background(), eventlog.Event{
		SessionID: chat.SessionIDForMessage(message),
		Type:      "decision",
		Payload:   payload,
		CreatedAt: time.Now(),
	}); err != nil {
		logger.WithTrace(traceID).Warnw("[EventLog] 决策事件落盘失败", "error", err)
	}
}

// recordSkipEvent 记录"这轮决定不开口"。
// 沉默也是回合的结果，和 outbound_msg 一样需要解释得清。
func recordSkipEvent(traceID string, message *platform.Message, decision *types.DecisionResult) {
	if message == nil || decision == nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"turn_id":    message.ID,
		"reason":     decision.Thought,
		"confidence": decision.Confidence,
		"actions":    decision.Actions,
	})
	if err != nil {
		return
	}
	if _, err := eventlog.Default().Append(context.Background(), eventlog.Event{
		SessionID: chat.SessionIDForMessage(message),
		Type:      "outbound_skip",
		Payload:   payload,
		CreatedAt: time.Now(),
	}); err != nil {
		logger.WithTrace(traceID).Warnw("[EventLog] 沉默事件落盘失败", "error", err)
	}
}

// recordOutboundEvent 把一条真正发出去的回复写入事件日志（影子阶段）。
// kind=text 走文字链路，kind=voice 走语音条；只有发送成功才会调用。
func recordOutboundEvent(originalMsg platform.Message, turnID, content, kind string) {
	if turnID == "" {
		turnID = originalMsg.ID
	}
	payload, err := json.Marshal(map[string]any{
		"platform":    originalMsg.Platform,
		"group_id":    originalMsg.GroupID,
		"turn_id":     turnID,
		"kind":        kind,
		"content":     content,
		"content_len": len([]rune(content)),
	})
	if err != nil {
		return
	}
	if _, err := eventlog.Default().Append(context.Background(), eventlog.Event{
		SessionID: chat.SessionIDForMessage(&originalMsg),
		Type:      "outbound_msg",
		Payload:   payload,
		CreatedAt: time.Now(),
	}); err != nil {
		logger.Sugar.Warnw("[EventLog] 出站事件落盘失败", "group_id", originalMsg.GroupID, "error", err)
	}
}

func (bot *ChatBot) GetCommandProcessor() *CommandProcessor {
	return bot.commandProcessor
}

// SetExtensionManager 注入扩展模块管理器（工具注入决策链与 /电脑 命令共用）
func (bot *ChatBot) SetExtensionManager(mgr ExtensionManagerProvider) {
	bot.extensionMgr = mgr
	if bot.toolExecutor != nil {
		bot.toolExecutor.SetExtensionToolProvider(mgr)
	}
}

// SetMcpManager 注入 MCP 工具管理器（工具注入决策链与工具执行共用）
func (bot *ChatBot) SetMcpManager(mgr tool.McpToolProvider) {
	bot.mcpManager = mgr
	if bot.toolExecutor != nil {
		bot.toolExecutor.SetMcpToolProvider(mgr)
	}
}

// SetPsycheProvider 注入心灵模块：聊天时注入"正在做/刚刚"，并启用 life_status 工具。
func (bot *ChatBot) SetPsycheProvider(p PsycheProvider) {
	bot.psycheProvider = p
	if bot.builtinRegistry != nil {
		bot.builtinRegistry.SetPsycheProvider(p)
	}
}

// SetPsycheReplyObserver 群聊正常回复成功后回调心灵模块，让社交/表达驱力得到满足。
func (bot *ChatBot) SetPsycheReplyObserver(fn func(groupID string, isAtMe bool)) {
	bot.psycheReplyObserver = fn
}

// GetToolExecutor 暴露工具执行器（供 /电脑 命令直接执行扩展工具）
func (bot *ChatBot) GetToolExecutor() *tool.ToolExecutor {
	return bot.toolExecutor
}

// SetPrivateForumRunner 注入论坛智能体入口。本地聊天里用户提到论坛时，
// 由论坛智能体去看帖/回帖/发帖并带回执行报告，私聊模型只负责转述。
func (bot *ChatBot) SetPrivateForumRunner(fn func(ctx context.Context, instruction string) (string, error)) {
	bot.privateForumRunner = fn
}

// WebPageText 供心灵模块自动阅读网页：复用内置 web_search 的抓取链路，返回正文纯文本。
func (bot *ChatBot) WebPageText(rawURL string) (string, error) {
	if bot.toolExecutor == nil || bot.toolExecutor.GetBuiltinTools() == nil {
		return "", fmt.Errorf("内置工具未初始化")
	}
	return bot.toolExecutor.GetBuiltinTools().WebPageText(rawURL)
}

// SetPsycheEnabled 心灵启用/停用时动态注册生活工具。
// 停用后 life_status / life_recent / scan_interest 直接从工具表移除，模型看不到它们，避免白调用。
func (bot *ChatBot) SetPsycheEnabled(enabled bool) {
	bot.psycheEnabled.Store(enabled)
	if bot.toolExecutor == nil || bot.toolExecutor.GetBuiltinTools() == nil {
		return
	}
	reg := bot.toolExecutor.GetBuiltinTools()
	if enabled {
		reg.RegisterPsycheTools()
	} else {
		reg.UnregisterPsycheTools()
	}
}

// WebSearch 供心灵模块自己搜感兴趣的内容。
func (bot *ChatBot) WebSearch(ctx context.Context, query string) (string, error) {
	if bot.toolExecutor == nil || bot.toolExecutor.GetBuiltinTools() == nil {
		return "", fmt.Errorf("内置工具未初始化")
	}
	return bot.toolExecutor.GetBuiltinTools().WebSearch(ctx, query)
}

// CloseTools 优雅释放内置工具占用的长驻资源（常驻无头浏览器等），主程序退出时调用。
func (bot *ChatBot) CloseTools() {
	if bot.toolExecutor != nil && bot.toolExecutor.GetBuiltinTools() != nil {
		bot.toolExecutor.GetBuiltinTools().Close()
	}
}

// GetJargonManager 返回黑话管理器，供 WebUI 仪表盘查询黑话列表
func (bot *ChatBot) GetJargonManager() *jargon.JargonManager {
	return bot.jargonManager
}

// EmotionalState 暴露六维情绪状态，供心灵侧只读（自主思考/主动发言参考当前心情）。
func (bot *ChatBot) EmotionalState() *personality.EmotionalState {
	return bot.emotionalState
}

// EmotionSnapshot 返回语瞳当前情绪快照，供 WebUI 仪表盘展示。
// 无情绪状态时返回 nil，前端应优雅降级。
func (bot *ChatBot) EmotionSnapshot() map[string]any {
	if bot.emotionalState == nil {
		return nil
	}
	h, energy, excitement, calmness, boredom, curiosity := bot.emotionalState.GetDimensions()
	reason, confidence, updatedAt := bot.emotionalState.LastReason()
	lastNoted, sinceInject, minor := bot.emotionalState.Meta()
	snap := map[string]any{
		"mood":            bot.emotionalState.MoodLabel(),
		"direction":       bot.emotionalState.MoodDirection(),
		"happiness":       h,
		"energy":          energy,
		"calmness":        calmness,
		"excitement":      excitement,
		"curiosity":       curiosity,
		"boredom":         boredom,
		"reason":          reason,
		"confidence":      confidence,
		"updated_at":      updatedAt.Format("2006-01-02 15:04:05"),
		"last_noted_mood": lastNoted,
		"since_inject":    sinceInject,
		"minor":           minor,
	}

	recent := make([]map[string]any, 0, 5)
	if bot.emotionTimeline != nil {
		if entries, err := bot.emotionTimeline.Recent(5); err == nil {
			for _, e := range entries {
				recent = append(recent, map[string]any{
					"time":      e.CreatedAt.Format("01-02 15:04"),
					"mood":      e.Mood,
					"delta":     e.Delta,
					"reason":    e.Reason,
					"initiator": e.Initiator,
					"kind":      e.Kind,
					"minor":     e.Minor,
				})
			}
		}
	}
	snap["recent"] = recent
	return snap
}

func (bot *ChatBot) ReloadConfig() {
	bot.config = &config.AppConfig
	bot.triggerController.ReloadConfig()
}

// InjectPlannerContext 向 Planner 会话注入上下文通知（纯内存，不落盘）
// 用于扩展模块异步完成任务后通知 Planner
func (bot *ChatBot) InjectPlannerContext(sessionID, content string) {
	if bot.decisionMaker == nil {
		return
	}
	bot.decisionMaker.InjectContextNotification(sessionID, content)
}

// InjectPlannerTask 向 Planner 会话注入"待执行任务"（纯内存，不落盘、不写聊天记录）。
// 用于跨群带话等：任务只出现在规划器上下文顶部一次，读取即清除。
func (bot *ChatBot) InjectPlannerTask(sessionID, content string) {
	if bot.decisionMaker == nil {
		return
	}
	bot.decisionMaker.InjectContextTask(sessionID, content)
}

// lookupReplyTargetName 在会话历史中查找 ReplySenderID 对应的发送者名字
func (bot *ChatBot) lookupReplyTargetName(session *chat.ChatSession, botQQ, botName, replySenderID string) string {
	if replySenderID == "" {
		return ""
	}

	// 如果 replySenderID 就是 bot 自己的 QQ，直接返回 bot 名字
	// 这处理了 session 为空（重启后）或 bot 消息不在 session 中的情况
	if botQQ != "" && replySenderID == botQQ {
		return botName
	}

	for _, m := range session.Context.RecentMessages {
		if m.OriginalMessage.SenderID == replySenderID {
			name := m.OriginalMessage.SenderName
			if name == "" {
				name = m.OriginalMessage.SenderID
			}
			return name
		}
	}

	// 会话历史中找不到，从数据库 user_info 表兜底查找
	info, err := storage.GetUserInfo("qq", replySenderID)
	if err == nil && info != nil && info.Name != "" {
		return info.Name
	}

	return ""
}

// fillMissingReplyContent 兜底填充回复消息中被回复的原文
// 当适配器发送的 [回复: ] 内容为空时，从会话历史中查找被回复消息的原文
// 输入: "[回复 月白清风：]，说：{昵称}，这是你吗" (空回复内容)
// 输出: "[回复 月白清风：[图片]，说：{昵称}，这是你吗" (填充后)
func (bot *ChatBot) fillMissingReplyContent(traceID string, content string, session *chat.ChatSession, replySenderID, targetName string) string {
	// 匹配 [回复 XXXX：] 或 [回复 XXXX：] 后跟 "，说："
	// 当回复内容为空时，格式为 "[回复 月白清风：]" 或 "[回复 月白清风：]，说：..."
	emptyPattern := "[回复 " + targetName + "：]"
	if targetName == "" || !strings.Contains(content, emptyPattern) {
		return content
	}

	// 从会话历史中查找最近一条来自 replySenderID 的消息
	var originalContent string
	msgs := session.Context.RecentMessages
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.OriginalMessage.SenderID == replySenderID {
			originalContent = m.OriginalMessage.Content
			break
		}
	}

	if originalContent == "" {
		return content
	}

	// 截断过长的原文（最多 80 个字符，避免上下文过长；保留价格/数字所在的更长片段）
	shortContent := originalContent
	if len([]rune(shortContent)) > 80 {
		shortContent = string([]rune(shortContent)[:80]) + "..."
	}

	// 替换 "[回复 XXXX：]" 为 "[回复 XXXX：原文]"
	replacement := "[回复 " + targetName + "：" + shortContent + "]"
	result := strings.Replace(content, emptyPattern, replacement, 1)

	logger.WithTrace(traceID).Debugw("填充被回复消息原文",
		"target", targetName,
		"original", shortContent,
	)

	return result
}

func (bot *ChatBot) SetKnowledgeManager(km *knowledge.Manager) {
	bot.knowledgeManager = km
}

// SetDownloadErrorCallback 设置异步下载失败回调，将回调传播到下载管理器
func (bot *ChatBot) SetDownloadErrorCallback(cb download.DownloadErrorCallback) {
	if bot.toolExecutor != nil && bot.toolExecutor.GetBuiltinTools() != nil {
		bot.toolExecutor.GetBuiltinTools().SetDownloadErrorCallback(cb)
	}
}

// GetBrowserAgentState 返回浏览器代理完整状态（供 WebUI 展示）
func (bot *ChatBot) GetBrowserAgentState() map[string]any {
	if bot == nil || bot.toolExecutor == nil || bot.toolExecutor.GetBuiltinTools() == nil {
		return map[string]any{"enabled": false, "status": "idle", "steps": []any{}, "screenshot": nil}
	}
	st := bot.toolExecutor.GetBuiltinTools().GetBrowserAgentState()
	b, err := json.Marshal(st)
	if err != nil {
		return map[string]any{"enabled": false, "status": "idle", "steps": []any{}, "screenshot": nil}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return map[string]any{"enabled": false, "status": "idle", "steps": []any{}, "screenshot": nil}
	}
	return m
}

// SetDownloadSuccessCallback 设置异步下载成功回调，将回调传播到下载管理器
func (bot *ChatBot) SetDownloadSuccessCallback(cb download.DownloadSuccessCallback) {
	if bot.toolExecutor != nil && bot.toolExecutor.GetBuiltinTools() != nil {
		bot.toolExecutor.GetBuiltinTools().SetDownloadSuccessCallback(cb)
	}
}

// saveDecisionContext 持久化决策上下文，用于重启后恢复
func (bot *ChatBot) saveDecisionContext(message *platform.Message, decisionResult *types.DecisionResult, toolContext, memorySummary string) {
	if decisionResult == nil {
		return
	}

	db := storage.GetDB()
	if db == nil {
		return
	}

	sessionID := chat.CalculateSessionID(message)
	actionsJSON := ""
	if len(decisionResult.Actions) > 0 {
		data, err := json.Marshal(decisionResult.Actions)
		if err != nil {
			logger.Sugar.Warnw("[决策上下文] 序列化动作失败", "error", err)
		} else {
			actionsJSON = string(data)
		}
	}
	thinkLevel := decisionResult.ThinkLevel

	_, err := db.Exec(`
		INSERT INTO decision_context (session_id, decision_action, think_level, tool_context, memory_summary, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			decision_action = excluded.decision_action,
			think_level = excluded.think_level,
			tool_context = excluded.tool_context,
			memory_summary = excluded.memory_summary,
			updated_at = excluded.updated_at`,
		sessionID,
		actionsJSON,
		thinkLevel,
		toolContext,
		memorySummary,
		time.Now().UTC().Format("2006-01-02 15:04:05"),
	)
	if err != nil {
		logger.Sugar.Warnw("[决策上下文] 保存失败", "error", err)
	}
}

// loadDecisionContext 从数据库恢复决策上下文
func (bot *ChatBot) loadDecisionContext(message *platform.Message) (*types.DecisionResult, string) {
	db := storage.GetDB()
	if db == nil {
		return nil, ""
	}

	sessionID := chat.CalculateSessionID(message)

	var (
		actionJSON    string
		thinkLevel    int
		toolContext   string
		memorySummary string
		updatedAt     string
	)

	err := db.QueryRow(`
		SELECT decision_action, think_level, tool_context, memory_summary, updated_at
		FROM decision_context WHERE session_id = ?`, sessionID,
	).Scan(&actionJSON, &thinkLevel, &toolContext, &memorySummary, &updatedAt)
	if err != nil {
		return nil, ""
	}

	// 只恢复 10 分钟内的上下文
	t, parseErr := time.Parse("2006-01-02 15:04:05", updatedAt)
	if parseErr != nil || time.Since(t) > 10*time.Minute {
		return nil, ""
	}

	var actions []string
	if actionJSON != "" {
		if err := json.Unmarshal([]byte(actionJSON), &actions); err != nil {
			logger.Sugar.Warnw("[决策上下文] 反序列化动作失败", "error", err, "json", actionJSON)
		}
	}

	result := &types.DecisionResult{
		Actions:    actions,
		ThinkLevel: thinkLevel,
	}
	for _, a := range actions {
		if a == "reply" {
			result.ReplyNeeded = true
			break
		}
	}
	// think_level>=1 → 需要重新触发工具调用
	if thinkLevel >= 1 {
		result.ToolCallNeeded = true
	}

	logger.Sugar.Infow("[决策上下文] 已恢复",
		"actions", actions, "think_level", thinkLevel,
		"elapsed", time.Since(t).Round(time.Second).String(),
	)

	return result, toolContext
}

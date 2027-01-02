package persona

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/devmode"
	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
)

const failureReply = "刚才有点走神，你再说一遍好吗？"

// turnPersonaValue 当前回合的人格标识。
// 回合内的工具调用（绘画、截图）与表情包推送都按它决定发言者，
// 避免所有产出统一落到默认人格月华名下。
var turnPersonaValue atomic.Value

// currentTurnSender 当前回合的发言者显示名；不在回合内时为空（沿用默认人格）。
func currentTurnSender() string {
	persona, _ := turnPersonaValue.Load().(string)
	if persona == "" {
		return ""
	}
	return fastAckSender(persona)
}

// Start 启动 Go 原生月华智能体
func Start() error {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	if running.Load() {
		return nil
	}
	// 路由状态：上一轮被明确点名的人格，供无点名时优先沿用。
	loadRouteState()

	// 角色实例：系统提示词由两侧人格文件各自的装配函数提供
	dialogueRole = newDialogueRole()

	initConversationCache(func(messages []PostMessage) {
		dialogueRole.coverContext(messages)
	})

	// 记忆轮转只载入队列；整理由 Tick 的 memory_nap（小憩）体系独占执行。
	startMemoryRotation()

	life.Init()
	// Tick 间隔是空闲阈值的唯一口径：生活侧按它把 15 分钟空闲换算成 Tick 数。
	life.SetTickInterval(tickInterval)
	// 这两处是链内运行时注入，不是装配点：入参依赖人格回合的实时状态
	// （最近对话轮次、事件回合出口），装配层拿不到这些上下文，
	// 故不随 init() 一起上移到 app。
	life.SetDialogueRoundsProvider(recentAffectionRounds)
	life.SetEventTurnHook(EnqueueLifeEventTurn)
	life.SetDiaryHook(EnqueueLifeDiaryTurn)
	go func() {
		if err := emotion.Init(context.Background()); err != nil {
			logger.Warn(lunarCoreModule, "[情绪] 启动初始化未完成，将在生活事件中重试: %v", err)
		}
	}()

	tickSchedulerInstance = buildTickScheduler()

	agentReady.Store(true)
	stopCh = make(chan struct{})
	running.Store(true)
	loopWG.Add(1)
	go runLoop()
	return nil
}

// Stop 停止循环
func Stop() {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	if !running.Load() {
		return
	}
	close(stopCh)
	loopWG.Wait()
	// 先停调度器：取消并等待正在执行的小憩步骤退出，避免整理结果写进已停止的运行时状态。
	if tickSchedulerInstance != nil {
		tickSchedulerInstance.Stop()
		tickSchedulerInstance = nil
	}
	stopMemoryRotation()
	running.Store(false)
	agentReady.Store(false)
}

// IsReady 报告智能体是否已就绪
func IsReady() bool {
	return agentReady.Load()
}

func buildTickScheduler() *tickScheduler {
	scheduler := newTickScheduler()
	lifeSystem := newLifeSystem()
	scheduler.Register(newNapSystem(lifeSystem.step))
	scheduler.Register(dialogueSystem{})
	scheduler.Register(lifeSystem)
	return scheduler
}

func runLoop() {
	defer loopWG.Done()
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			// 开发者模式：暂停人格思维 Tick 调度，仅保留非人格核心能力。
			if devmode.Enabled() {
				continue
			}
			scheduler := tickSchedulerInstance
			if scheduler != nil {
				scheduler.Tick()
			}
		}
	}
}

// pullContext 拉取统一未读队列
func pullContext() []PostMessage {
	messages := TakeUnreadContext()
	if len(messages) == 0 {
		DialogueBridging.NotifyAgentIdle()
		return nil
	}
	// 进入上下文前统一资源化：图片→缩影链接；动图/视频/音频/URL 链接→句柄文本；
	// 文件→句柄；聊天里出现的 BV 号→标准观看流程→@V 句柄。
	// 资源在接入阶段已完成下载、校验与句柄绑定，解析留到 fetch_resources。
	return ResourcesConversionHandle(messages)
}

// runDialogueTurn 人格回合一次完整回合
func runDialogueTurn(incoming []PostMessage) {
	if devmode.Enabled() {
		clearTurnContext()
		endIdleSession()
		return
	}
	// 日记任务单独走临时上下文回合：不写历史、不广播、不接话。
	diaries, rest := splitLifeDiaryMessages(incoming)
	for _, message := range diaries {
		runLifeDiaryTurn(message)
	}
	if len(rest) == 0 {
		return
	}
	incoming = rest
	// 桌宠触发的运行时事件（提醒 / 点击互动）拆成独立回合：固定由月华直接面对用户，
	// 不和同批的真实用户消息（例如 @琉璃）混在一起被带偏路由。
	pets, nonPets := splitPetDirectMessages(incoming)
	if len(pets) > 0 {
		if len(nonPets) > 0 {
			runDialogueTurn(pets)
			incoming = nonPets
		} else {
			incoming = pets
		}
	}
	if hasPetInteractionMessage(incoming) {
		// 月华完成这一轮应答后释放点击互动名额；任何提前返回分支也会经过这里。
		defer finishPetInteraction()
	}
	// 空闲会话只在本批全部来自空闲唤醒/人格转发时继续；真实消息一到就交还主导权。
	idleTurn := isIdleBatch(incoming)
	inboundSeq := realInboundSeq.Load()
	if !idleTurn {
		endIdleSession()
	}
	forwarded := false
	defer func() {
		if idleTurn && !forwarded {
			endIdleSession()
		}
	}()
	// 本轮推理开始：由回合本身上报「思考中」，前端不再从消息内容反推。
	agentstatus.Push(agentstatus.Thinking)
	// 回合结束主动收尾；若最后一步已切到「发消息」，Clear 不会覆盖它（消息由心跳短时收尾）。
	defer agentstatus.Clear(agentstatus.Thinking)
	// 对话者即将推理：先终止外部桌面智能体（桌面操纵），避免它继续操作桌面干扰本轮响应
	stopDesktopActor()

	stateMu.Lock()
	fastAckSent = false
	finalResponse = ""
	stateMu.Unlock()
	defer func() {
		stateMu.Lock()
		fastAckSent = false
		stateMu.Unlock()
	}()
	defer func() {
		// 兜底清空本回合缓冲：任何提前返回的分支都不能把消息留在队列里
		clearTurnContext()
		persistConversation()
		// 本轮已回应完毕：立即推进 QQ 桥接队列，不必等空闲 Tick。
		// 观影一轮尚未结束时 Tick 几乎不会空闲，排队消息会一直等到整轮结束。
		notifyIdleHook()
	}()

	for _, message := range incoming {
		writeMessage(message)
	}

	// 双人格共享一份历史：路由只决定本轮归属的智能体标识、系统提示词、工具清单与心情，
	// 历史数组与当前时间全部沿用同一份实现；对话者记忆索引按本轮对话者取。
	persona := RoutePersona(incoming)
	turnPersonaValue.Store(persona)
	defer turnPersonaValue.Store("")
	// 后台正在整理记忆时模型被占用，这一轮会等较久：有用户侧消息进来就先回一句旁白。
	maybeSendRotationFastAck(persona, !idleTurn)
	partner := lastConversationPartner(incoming)
	if partner == "" && isIdleBatch(incoming) {
		// 空闲会话没有真实发言人：屋里只有另一个人格，记忆索引按对方统计。
		partner = peerSpeaker(persona)
	}
	setTurnPartner(partner)
	defer setTurnPartner("")
	dialogueRole.applyPersona(personaConfig(persona))
	// 生活事件决策卡：只在本回合把 life_choose_action 动态工具暴露给行动者。
	dialogueRole.beginLifeDecision(lifeDecisionFromMessages(incoming))
	defer dialogueRole.clearLifeDecision()
	// 运行时消息一轮只生成一次：同一回合内的多次工具调用复用同一份时间/心情/
	// 对话者索引，子序列严格延长上一轮，工具轮才能从快照末尾续算。
	runtimeMessages := []PostMessage{buildRuntimeGlobalMessage(persona)}
	if idleTurn {
		// 没有事件时，再按概率给一次「接着上一轮聊」的提示，否则自然留白。
		if !hasLifeEventMessage(incoming) && !isEventSession() {
			if topic := life.MaybeTopicContinuation(time.Now(), persona, partner); topic != nil {
				runtimeMessages = append(runtimeMessages, PostMessage{
					Role:        RoleUser,
					Source:      lifeTopicSource,
					ContextOnly: true,
					Content:     topic.ContextText(),
				})
			}
		}
	}
	dialogueRole.RuntimeMessages = runtimeMessages

	// 纯追加模型：运行时消息（含对话者记忆索引与生活事件）也按轮写进唯一历史，
	// 下一轮原样重放，保证新提示词严格延长上一轮已生成的 token 序列。
	// 它们只进模型上下文，不进入持久化与记忆归档。
	if dialogueRole.AppendOnly {
		for _, message := range dialogueRole.RuntimeMessages {
			dialogueRole.writeContext(contextOnlyMessage(message))
		}
		dialogueRole.RuntimeMessages = nil
	}

	// 本回合消息进入唯一历史数组：谁回答都写同一份，不存在两套上下文。
	drainTurnContextToHistory()

	cache := &ChatCache{}
	dialogueRole.generateDialogue(cache)
	stateMu.Lock()
	finalText := finalResponse
	failure := lastFailure
	stateMu.Unlock()

	// 模型整回合都没有调用 life_choose_action 时，按回复文本兜底落账，避免事件卡在未决状态；
	// 本回合模型调用失败或没有回复时释放派发，留待下一次生活 Tick 原样重发。
	dialogueRole.resolvePendingLifeDecision(persona, finalText, failure)

	if strings.TrimSpace(finalText) == "" {
		if failure != "" {
			emitPersonaText(persona, "text", failureReply, false)
			logger.Warn(lunarCoreModule, "[人格回合] 本轮应答失败: %s", failure)
			return
		}
		emitPersonaText(persona, "text", randomDefaultMessage(persona), false)
		return
	}

	parsed := parseContent(finalText)
	validMessage := make([]string, 0, len(parsed.TextChunks))
	for _, chunk := range parsed.TextChunks {
		if display := personaReplyBody(persona, chunk.Display); display != "" {
			validMessage = append(validMessage, display)
		}
	}
	cleaned := strings.TrimSpace(strings.Join(validMessage, "\n"))
	if cleaned == "" {
		if len(parsed.ActionBlocks) > 0 {
			// 只有动作与旁白、没有台词：模型其实演完了这一轮，只是没开口。
			// 补一句语气词接住它，不能当成「没有输出」去发兜底整句。
			logger.Info(lunarCoreModule, "[人格回合] 本轮只有动作没有台词，补语气词收尾")
			emitPersonaText(persona, "text", personaFiller(persona), false)
			return
		}
		logger.Error(lunarCoreModule, "[人格回合] 清洗后的文本为空")
		emitPersonaText(persona, "text", randomDefaultMessage(persona), false)
		return
	}
	replyText := personaReplyBody(persona, strings.TrimSpace(parsed.DisplayText))
	if replyText == "" {
		replyText = cleaned
	}

	// 动作由前端引擎根据推送消息自行匹配；人格回合只负责表情包
	if len(parsed.ActionBlocks) > 0 {
		if sticker := queryStickerMatched(cleaned); sticker != "" {
			pushAssistantImage([]string{sticker}, true, fastAckSender(persona))
		}
	} else if len([]rune(cleaned)) <= 36 && randomFloat(0, 1) < 0.15 {
		if sticker := queryStickerMatched(cleaned); sticker != "" {
			pushAssistantImage([]string{sticker}, true, fastAckSender(persona))
		}
	}

	// 思考只存在于引擎内部（TUI 实况另走 agentbase 的实况通道），
	// 这里只把代码块等正文派生内容送给前端，绝不推送思考块。
	pushProcessBlocks(persona, parsed.CodeBlocks)
	emitPersonaText(persona, "text", replyText, false)
	notifyLunarSpeech(persona, replyText)
	// 空闲会话：把这一轮交给对方。对方能看到刚才那句发言，也能接着用工具。
	// 生成期间若有真实消息到达，就让出主导权，本轮的终稿不再转给对方。
	if idleTurn && realInboundSeq.Load() == inboundSeq && forwardToPeer(persona, replyText) {
		forwarded = true
	}
}

// pushProcessBlocks 推送代码块等正文派生内容。
//
// 思考内容不在此列：思考只在引擎内部与 TUI 实况里存在，不进前端、不进聊天记录、
// 不进任何智能体上下文。auto=true 保证这些块既不消费 QQ 的 @ / 引用回执，
// 也不会提前置位「已回应」把排队请求顶上 currentTarget；终稿才负责收尾。
//
// 代码块是当前人格产出的一部分，发送者必须跟随本轮人格：Sender 为空会被前端
// 当作默认人格月华，琉璃的代码块就会顶着月华的名字单独成条。
func pushProcessBlocks(persona string, codeBlocks []string) {
	sender := fastAckSender(persona)
	for _, code := range codeBlocks {
		pushAssistantContextFrom(sender, "text", code, "", true)
	}
}

// randomDefaultMessage 模型完全空输出时的兜底整句（按人格区分口吻）
func randomDefaultMessage(persona string) string {
	if persona == PersonaCrystal {
		return []string{"琉璃在呢", "怎么了？", "你说，我听着"}[randomFloor(0, 2)]
	}
	return []string{"月华在哦", "怎么了吗?", "详细说说?"}[randomFloor(0, 2)]
}

// personaFiller 当前人格的语气词：模型只演了动作、没有台词时用它收尾。
//
// 语气词不是兜底整句：这一轮的表达已经由动作完成，缺的只是「开口」这一下。
func personaFiller(persona string) string {
	if persona == PersonaCrystal {
		return []string{"唔", "嗯", "……嗯"}[randomFloor(0, 2)]
	}
	return []string{"嗯", "唔", "嗯……"}[randomFloor(0, 2)]
}

// ==== 队列入口 ====

// EnqueueMessage 将消息按到达顺序追加到统一未读队列。
//
// 用户消息在这里就分配稳定 ID、写入近期记忆并立即广播给前端：
// 前端不必等下一轮 Tick 才能看到自己的发言，也能按 ID 去重。
// 回合开始时仍按同一 ID 记录，写入侧会去重，同一条消息不会落两份。
func EnqueueMessage(messages ...PostMessage) {
	accepted := make([]PostMessage, 0, len(messages))
	unreadMu.Lock()
	for _, message := range messages {
		if message.Role == RoleUser {
			if message.ID == "" {
				message.ID = newID()
			}
			// 内部调度消息（空闲唤醒 / 人格转发 / 生活事件节拍 / 桌面提醒）只进模型上下文：
			// 不写近期记忆、不广播给前端；生活事件场景气泡单独以事件角色展示并写入历史。
			if isInternalSource(message.Source) {
				if message.Source != lifeEventBubbleSource {
					message.ContextOnly = true
				}
			} else {
				message.Content = normalizeUserContent(message.Content)
			}
			// 同一 ID 已在队列或本回合缓冲里就不再重复入队（重投/重连的幂等保护）
			if containsMessageID(unreadContext, message.ID) || containsMessageID(turnContext, message.ID) {
				continue
			}
			// 点击互动一轮应答只触发一次：月华回应前重复点击不再入队。
			if message.Source == petInteractionSource {
				if !petInteractionGate() {
					logDroppedPetInteraction()
					continue
				}
			}
		}
		if message.Timestamp <= 0 {
			// 到达即记发言时间，避免排队到回合开始才统一打点。
			message.Timestamp = time.Now().Unix()
		}
		accepted = append(accepted, message)
	}
	unreadContext = append(unreadContext, accepted...)
	unreadMu.Unlock()

	// 真实消息到达即视为对空闲会话的打断：正在生成的那一轮不再转给对方。
	for _, message := range accepted {
		if message.Role == RoleUser && !isInternalSource(message.Source) {
			realInboundSeq.Add(1)
			break
		}
	}
	// 若此刻记忆小憩正独占模型，先推一句旁白接住用户；对话回合会在小憩结束后再运行。
	maybeSendRotationFastAckForIncoming(accepted)

	for _, message := range accepted {
		if message.Role != RoleUser || isInternalSource(message.Source) {
			continue
		}
		displayContent, pending := admitBilibiliContentForDisplay(message.Content)
		record := buildUserRecordWithID(message.ID, displayContent)
		if record == nil {
			continue
		}
		record.Pending = pending
		if message.Audio != "" {
			record.Audio = message.Audio
			record.Categories = appendCategory(record.Categories, "voice")
		}
		appendUserRecord(record)
		PushMessageFunc("user_message", record)
	}
}

// appendCategory 追加一个分类标签（已存在时不重复）。
func appendCategory(categories []string, category string) []string {
	for _, existing := range categories {
		if existing == category {
			return categories
		}
	}
	return append(categories, category)
}

// containsMessageID 判断集合中是否已有同一 ID 的消息
func containsMessageID(messages []PostMessage, id string) bool {
	if id == "" {
		return false
	}
	for _, message := range messages {
		if message.ID == id {
			return true
		}
	}
	return false
}

// clearTurnContext 清空本回合消息缓冲
func clearTurnContext() {
	unreadMu.Lock()
	turnContext = nil
	unreadMu.Unlock()
}

// EnqueueAudioObject 将音频多模态对象包装为 audio 信封并追加到队列。
// 接入阶段统一完成落盘、校验与转写，这里只做协议搬运。
func EnqueueAudioObject(object mediaobject.Object, source string) {
	refURL := strings.TrimSpace(object.URL)
	if refURL == "" && strings.TrimSpace(object.Data) != "" {
		format := strings.TrimSpace(object.Format)
		if format == "" {
			format = "wav"
		}
		refURL = "data:audio/" + format + ";base64," + object.Data
	}
	mediaSource := strings.TrimSpace(object.Source)
	if mediaSource == "" {
		mediaSource = mediaobject.SourceQQPrivate
	}
	EnqueueMessage(PostMessage{
		Role: RoleUser,
		Content: []ContentItem{{
			Type: ContentAudio,
			Audio: &mediaobject.AudioPayload{
				Ref:        mediaobject.Ref{Source: mediaSource, URL: refURL, MIME: object.MIME, Name: object.Name},
				DurationMS: object.DurationMS,
			},
		}},
		Source: source,
	})
}

// TakeUnreadContext 拉取并清空统一未读队列
func TakeUnreadContext() []PostMessage {
	unreadMu.Lock()
	defer unreadMu.Unlock()
	if len(unreadContext) == 0 {
		return nil
	}
	messages := append([]PostMessage{}, unreadContext...)
	unreadContext = make([]PostMessage, 0)
	return messages
}

// UnreadCount 返回未读队列长度
func UnreadCount() int {
	unreadMu.Lock()
	defer unreadMu.Unlock()
	return len(unreadContext)
}

// ResetForDeveloperMode 开启开发者模式（纯 AI 服务器运行）时丢弃待处理人格消息并结束空闲会话，
// 避免关闭开发者模式后旧消息与旧会话被重新触发。
func ResetForDeveloperMode() {
	unreadMu.Lock()
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	endIdleSession()
	if step := lifeStepInstance.Load(); step != nil {
		step.cancelCurrent()
	}
}

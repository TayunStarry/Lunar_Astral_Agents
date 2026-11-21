package processor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/chat"
	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/webui"
)

const (
	privateStateIdle      = "idle"
	privateStateRunning   = "running"
	privateStateWaiting   = "waiting"
	privateStateCancelled = "cancelled"
	privateStateCompleted = "completed"
)

var (
	errPrivateQueueFull = fmt.Errorf("本地聊天队列已满，请稍后再发")
	errPrivateWaitLimit = fmt.Errorf("连续等待已达上限")
)

// privateChatResult 单条请求的返回结果。
type privateChatResult struct {
	Reply         string
	SessionID     string
	TurnID        string
	Status        string
	Attachments   []webui.LocalChatAttachment
	ToolTrace     []webui.LocalChatToolTrace
	Source        string
	CallerContext map[string]any
	ActionHint    string
	CreatedAt     int64 // 助手消息发出时间（毫秒）
	Err           error
}

// privateChatStatus 当前私聊会话状态，供前端轮询等待/运行状态。
type privateChatStatus struct {
	State         string
	TurnID        string
	WaitReason    string
	WaitRemaining int
	WaitUntil     int64
	WaitCount     int
}

// privateChatInput 一次入站消息。
type privateChatInput struct {
	Content      string
	ModelContent string
	// UserText 用户真实输入（不含附件识别/转写文本），供记忆写入使用。
	UserText string
	// AttachmentText 附件识别/转写文本，写入记忆时必须单独标记、不得当作用户原话。
	AttachmentText  string
	ClientMsgID     string
	Source          string
	CallerContext   map[string]any
	ActionHint      string
	Attachments     []webui.LocalChatAttachment
	Message         platform.Message
	mergedClientIDs []string // 队满合并进来的 client_msg_id，随本轮一起去重
	done            chan privateChatResult
}

func (in *privateChatInput) modelContent() string {
	if in == nil {
		return ""
	}
	if strings.TrimSpace(in.ModelContent) != "" {
		return in.ModelContent
	}
	return in.Content
}

// privateTurnRunner 执行一轮私聊 turn。
type privateTurnRunner func(ctx context.Context, session *privateChatSession, batch []*privateChatInput) (string, error)

// privateChatSession 单用户私聊会话 worker：串行 turn、steer、wait 与队列。
type privateChatSession struct {
	cfg        config.LocalChatConfig
	chat       *chat.ChatSession
	runTurn    privateTurnRunner
	debounce   time.Duration
	turnTimout time.Duration

	mu              sync.Mutex
	state           string
	queue           []*privateChatInput
	steer           []*privateChatInput
	wake            []*privateChatInput
	turnInputs      []*privateChatInput
	turnAttachments []webui.LocalChatAttachment
	turnToolTrace   []webui.LocalChatToolTrace
	pinnedNotes     []string
	turnID          string
	turnStopReason  string // 本轮 RunTurn 的结束原因，turn_end 在投递之后才写
	turnCancel      context.CancelFunc
	steerCount      int
	waitCount       int
	waitUntil       time.Time
	waitReason      string
	turnReplyAt     time.Time // 本轮助手消息的发出时间（语音成功时取音频落盘完成时刻）
	wakeCh          chan struct{}
	closed          bool
	cancelEmitted   bool // Cancel 已即时发出 turn_cancelled，finishTurn 不重复发
	seen            map[string]privateChatResult
	pendingIDs      map[string]bool
	// discoveredTools 本轮会话已经按需发现的工具；下一轮继续可见，避免每轮重新搜索。
	discoveredTools map[string]bool
	discoveredOrder []string
	lastQueued      int
	lastSteered     int
	events          func(webui.LocalChatEvent)
}

func newPrivateChatSession(cfg config.LocalChatConfig, chatSession *chat.ChatSession, runner privateTurnRunner) *privateChatSession {
	debounce := time.Duration(cfg.DebounceMS) * time.Millisecond
	turnTimeout := time.Duration(cfg.TurnTimeoutSec) * time.Second
	if turnTimeout <= 0 {
		turnTimeout = 300 * time.Second
	}
	s := &privateChatSession{
		cfg:             cfg,
		chat:            chatSession,
		runTurn:         runner,
		debounce:        debounce,
		turnTimout:      turnTimeout,
		state:           privateStateIdle,
		wakeCh:          make(chan struct{}, 1),
		seen:            make(map[string]privateChatResult),
		pendingIDs:      make(map[string]bool),
		discoveredTools: make(map[string]bool),
	}
	go s.worker()
	return s
}

func (s *privateChatSession) sessionID() string {
	if s.chat == nil {
		return chat.LocalSessionPrefix + s.cfg.UserID
	}
	return s.chat.SessionID
}

// MarkToolsDiscovered 记录按需发现的工具；只保留最近 12 个，避免可见集合无限增长。
func (s *privateChatSession) MarkToolsDiscovered(names []string) {
	if s == nil || len(names) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || s.discoveredTools[name] {
			continue
		}
		s.discoveredTools[name] = true
		s.discoveredOrder = append(s.discoveredOrder, name)
		for len(s.discoveredOrder) > 12 {
			oldest := s.discoveredOrder[0]
			s.discoveredOrder = s.discoveredOrder[1:]
			delete(s.discoveredTools, oldest)
		}
	}
}

// SetDiscoveredTools 切换场景组时替换已发现工具，避免多个组的工具越积越多。
func (s *privateChatSession) SetDiscoveredTools(names []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discoveredTools = make(map[string]bool, len(names))
	s.discoveredOrder = s.discoveredOrder[:0]
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || s.discoveredTools[name] {
			continue
		}
		s.discoveredTools[name] = true
		s.discoveredOrder = append(s.discoveredOrder, name)
	}
}

func (s *privateChatSession) DiscoveredTools() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.discoveredOrder))
	out = append(out, s.discoveredOrder...)
	return out
}

func (s *privateChatSession) signal() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// SetEventEmitter 设置 SSE 事件出口；nil 表示不推送。
func (s *privateChatSession) SetEventEmitter(emit func(webui.LocalChatEvent)) {
	s.mu.Lock()
	s.events = emit
	s.mu.Unlock()
}

func (s *privateChatSession) emit(event webui.LocalChatEvent) {
	s.mu.Lock()
	emit := s.events
	sessionID := s.sessionID()
	s.mu.Unlock()
	if emit == nil {
		return
	}
	if event.SessionID == "" {
		event.SessionID = sessionID
	}
	emit(event)
}

// Submit 提交一条用户消息并按当前状态决定新起一轮、steer 或唤醒等待。
func (s *privateChatSession) Submit(ctx context.Context, input *privateChatInput) privateChatResult {
	if input.done == nil {
		input.done = make(chan privateChatResult, 1)
	}

	s.mu.Lock()
	if id := strings.TrimSpace(input.ClientMsgID); id != "" {
		if cached, ok := s.seen[id]; ok {
			s.mu.Unlock()
			logger.Sugar.Infow("[本地私聊] 消息幂等命中",
				"client_msg_id", id, "turn_id", cached.TurnID, "status", cached.Status,
				"preview", types.Truncate(input.Content, 80))
			return cached
		}
		if s.pendingIDs[id] {
			s.mu.Unlock()
			logger.Sugar.Warnw("[本地私聊] 重复消息正在处理",
				"client_msg_id", id, "preview", types.Truncate(input.Content, 80))
			return privateChatResult{SessionID: s.sessionID(), Err: fmt.Errorf("同一条消息正在处理中，请勿重复发送")}
		}
		s.pendingIDs[id] = true
	}
	switch s.state {
	case privateStateRunning:
		// interrupt：至少打断当前回合，新消息排队进入下一轮。
		if s.cfg.DispatchMode == "interrupt" && !isSystemInput(input) {
			if s.turnCancel != nil {
				s.turnCancel()
				logger.Sugar.Infow("[本地私聊] dispatch_mode=interrupt，打断当前回合",
					"turn_id", s.turnID, "client_msg_id", input.ClientMsgID)
			}
		}
		// M7：系统通知不是用户消息，不能走 steer（steer 语义是"用户插话改变当前回合"）。
		// 它只排队等当前回合结束，队列满时由调用方记 Warn 并重试/标记未送达。
		if s.cfg.DispatchMode == "steer" && s.steerCount < s.cfg.MaxSteerPerTurn && !isSystemInput(input) {
			s.steer = append(s.steer, input)
			s.steerCount++
			s.lastSteered = s.steerCount
			steerCount := s.steerCount
			clientMsgID := input.ClientMsgID
			preview := types.Truncate(input.Content, 80)
			s.mu.Unlock()
			logger.Sugar.Infow("[本地私聊] steer 接收",
				"client_msg_id", clientMsgID, "steer_count", steerCount,
				"max_steer_per_turn", s.cfg.MaxSteerPerTurn,
				"preview", preview)
			return s.waitInput(ctx, input)
		}
		if len(s.queue) >= s.cfg.MaxQueue {
			// 队满不直接报错：按文档合并到下一轮；合并额度也满才拒绝。
			if s.mergeIntoQueueLocked(input) {
				queueLen := len(s.queue)
				preview := types.Truncate(input.Content, 60)
				clientMsgID := input.ClientMsgID
				s.mu.Unlock()
				logger.Sugar.Warnw("[本地私聊] 队列已满，消息合并到下一轮",
					"state", privateStateRunning, "queue_len", queueLen,
					"max_queue", s.cfg.MaxQueue, "client_msg_id", clientMsgID,
					"preview", preview)
				return privateChatResult{SessionID: s.sessionID(), Status: "queued"}
			}
			if id := strings.TrimSpace(input.ClientMsgID); id != "" {
				delete(s.pendingIDs, id)
			}
			queueLen := len(s.queue)
			clientMsgID := input.ClientMsgID
			s.mu.Unlock()
			logger.Sugar.Warnw("[本地私聊] 队列已满且合并额度用尽",
				"state", privateStateRunning, "queue_len", queueLen,
				"max_queue", s.cfg.MaxQueue, "client_msg_id", clientMsgID)
			return privateChatResult{SessionID: s.sessionID(), Err: errPrivateQueueFull, Status: "rejected"}
		}
		s.queue = append(s.queue, input)
		queueLen := len(s.queue)
		preview := types.Truncate(input.Content, 80)
		clientMsgID := input.ClientMsgID
		s.mu.Unlock()
		logger.Sugar.Infow("[本地私聊] 消息入队",
			"state", privateStateRunning, "queue_len", queueLen,
			"max_queue", s.cfg.MaxQueue, "client_msg_id", clientMsgID,
			"preview", preview)
		return s.waitInput(ctx, input)
	case privateStateWaiting:
		if len(s.queue) >= s.cfg.MaxQueue && s.mergeIntoQueueLocked(input) {
			queueLen := len(s.queue)
			clientMsgID := input.ClientMsgID
			s.mu.Unlock()
			logger.Sugar.Warnw("[本地私聊] 等待中队列已满，消息合并到下一轮",
				"queue_len", queueLen, "max_queue", s.cfg.MaxQueue,
				"client_msg_id", clientMsgID)
			return privateChatResult{SessionID: s.sessionID(), Status: "queued"}
		}
		s.wake = append(s.wake, input)
		wakeLen := len(s.wake)
		preview := types.Truncate(input.Content, 80)
		clientMsgID := input.ClientMsgID
		s.mu.Unlock()
		logger.Sugar.Infow("[本地私聊] 用户消息唤醒等待",
			"client_msg_id", clientMsgID, "wake_len", wakeLen,
			"preview", preview)
		s.signal()
		return s.waitInput(ctx, input)
	default:
		if len(s.queue) >= s.cfg.MaxQueue {
			if s.mergeIntoQueueLocked(input) {
				state := s.state
				queueLen := len(s.queue)
				s.mu.Unlock()
				logger.Sugar.Warnw("[本地私聊] 队列已满，消息合并到下一轮",
					"state", state, "queue_len", queueLen,
					"max_queue", s.cfg.MaxQueue, "client_msg_id", input.ClientMsgID)
				return privateChatResult{SessionID: s.sessionID(), Status: "queued"}
			}
			if id := strings.TrimSpace(input.ClientMsgID); id != "" {
				delete(s.pendingIDs, id)
			}
			state := s.state
			queueLen := len(s.queue)
			s.mu.Unlock()
			logger.Sugar.Warnw("[本地私聊] 队列已满且合并额度用尽",
				"state", state, "queue_len", queueLen,
				"max_queue", s.cfg.MaxQueue, "client_msg_id", input.ClientMsgID)
			return privateChatResult{SessionID: s.sessionID(), Err: errPrivateQueueFull, Status: "rejected"}
		}
		s.queue = append(s.queue, input)
		s.lastQueued = len(s.queue)
		state := s.state
		queueLen := len(s.queue)
		preview := types.Truncate(input.Content, 80)
		clientMsgID := input.ClientMsgID
		s.mu.Unlock()
		logger.Sugar.Infow("[本地私聊] 消息入队",
			"state", state, "queue_len", queueLen,
			"max_queue", s.cfg.MaxQueue, "client_msg_id", clientMsgID,
			"preview", preview)
		s.signal()
		return s.waitInput(ctx, input)
	}
}

// mergeIntoQueueLocked 把新消息并入队尾那一条，实现"队满合并到下一轮"。
// 合并额度（条数/字节数）也耗尽时返回 false，由调用方明确拒绝。
func (s *privateChatSession) mergeIntoQueueLocked(input *privateChatInput) bool {
	if input == nil || len(s.queue) == 0 {
		return false
	}
	last := s.queue[len(s.queue)-1]
	if last == nil {
		return false
	}
	const (
		maxMergedPerTurn = 3
		maxMergedChars   = 4000
	)
	if len(last.mergedClientIDs) >= maxMergedPerTurn {
		return false
	}
	mergedModel := last.modelContent()
	if strings.TrimSpace(input.modelContent()) != "" {
		if strings.TrimSpace(mergedModel) == "" {
			mergedModel = input.modelContent()
		} else {
			mergedModel += "\n" + input.modelContent()
		}
	}
	if len([]rune(mergedModel)) > maxMergedChars {
		return false
	}
	last.ModelContent = mergedModel
	if strings.TrimSpace(input.Content) != "" {
		if strings.TrimSpace(last.Content) == "" {
			last.Content = input.Content
		} else {
			last.Content = strings.TrimSpace(last.Content + "\n" + input.Content)
		}
	}
	if text := strings.TrimSpace(input.UserText); text != "" {
		if strings.TrimSpace(last.UserText) == "" {
			last.UserText = text
		} else {
			last.UserText += "\n" + text
		}
	}
	if text := strings.TrimSpace(input.AttachmentText); text != "" {
		if strings.TrimSpace(last.AttachmentText) == "" {
			last.AttachmentText = text
		} else {
			last.AttachmentText += "\n" + text
		}
	}
	if strings.TrimSpace(input.Message.Content) != "" {
		if strings.TrimSpace(last.Message.Content) == "" {
			last.Message.Content = input.Message.Content
		} else {
			last.Message.Content = strings.TrimSpace(last.Message.Content + "\n" + input.Message.Content)
		}
	}
	last.Attachments = append(last.Attachments, input.Attachments...)
	if id := strings.TrimSpace(input.ClientMsgID); id != "" {
		last.mergedClientIDs = append(last.mergedClientIDs, id)
	}
	return true
}

// isSystemInput 判断这条输入是不是系统通知（Source=system）。
// 系统通知不走 steer：它不是用户指令，也不应该打断/改写正在进行的回合。
func isSystemInput(in *privateChatInput) bool {
	return in != nil && strings.EqualFold(strings.TrimSpace(in.Source), "system")
}

func (s *privateChatSession) waitInput(ctx context.Context, input *privateChatInput) privateChatResult {
	select {
	case result := <-input.done:
		return result
	case <-ctx.Done():
		return privateChatResult{SessionID: s.sessionID(), Err: ctx.Err()}
	}
}

func (s *privateChatSession) worker() {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if s.state != privateStateIdle || len(s.queue) == 0 {
			s.mu.Unlock()
			<-s.wakeCh
			continue
		}
		first := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()

		if s.debounce > 0 {
			time.Sleep(s.debounce)
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			// 首条已经从队列弹出，必须带着它结束，否则该请求永远等不到结果。
			s.finishTurn("", "", privateStateCancelled, fmt.Errorf("本地聊天已关闭"), []*privateChatInput{first})
			return
		}
		batch := append([]*privateChatInput{first}, s.queue...)
		s.queue = nil
		s.state = privateStateRunning
		s.turnID = platform.GenerateMessageID()
		s.turnInputs = append([]*privateChatInput{}, batch...)
		s.turnAttachments = nil
		s.turnToolTrace = nil
		s.turnReplyAt = time.Time{}
		s.steer = nil
		s.wake = nil
		s.steerCount = 0
		s.waitCount = 0
		s.cancelEmitted = false
		turnID := s.turnID
		// turnCancel 必须与 state=running 在同一把锁内赋值，
		// 否则 Cancel 可能读到 running 却拿到 nil，却仍然返回成功。
		ctx, cancel := context.WithTimeout(context.Background(), s.turnTimout)
		s.turnCancel = cancel
		s.mu.Unlock()
		s.emit(webui.LocalChatEvent{Type: "turn_started", TurnID: turnID, State: privateStateRunning})

		reply, err := s.safeRunTurn(ctx, batch)
		cancel()
		status := privateStateCompleted
		if err != nil {
			status = privateStateCancelled
		}
		s.finishTurn(turnID, reply, status, err, batch)
	}
}

func (s *privateChatSession) safeRunTurn(ctx context.Context, batch []*privateChatInput) (reply string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("私聊 turn 崩溃: %v", recovered)
		}
	}()
	if s.runTurn == nil {
		return "", fmt.Errorf("私聊 turn runner 未初始化")
	}
	return s.runTurn(ctx, s, batch)
}

func (s *privateChatSession) finishTurn(turnID, reply, status string, err error, batch []*privateChatInput) {
	s.mu.Lock()
	cancelledEmitted := s.cancelEmitted
	turnReason := s.turnStopReason
	s.turnStopReason = ""
	inputs := append([]*privateChatInput{}, s.turnInputs...)
	if len(inputs) == 0 {
		inputs = batch
	}
	// P2 影子写入：私聊出站也记一笔；只有真正有回复且正常完成时才算发出。
	if strings.TrimSpace(reply) != "" && status == privateStateCompleted {
		base := platform.Message{ID: turnID, Platform: "local"}
		if len(inputs) > 0 && inputs[0] != nil {
			base.SenderID = inputs[0].Message.SenderID
			base.SenderName = inputs[0].Message.SenderName
		}
		recordOutboundEvent(base, turnID, reply, "text")
	}
	replyAt := s.turnReplyAt
	createdAt := int64(0)
	if !replyAt.IsZero() {
		createdAt = replyAt.UnixMilli()
	}
	result := privateChatResult{
		Reply:       reply,
		SessionID:   s.sessionID(),
		TurnID:      turnID,
		Status:      status,
		Attachments: append([]webui.LocalChatAttachment{}, s.turnAttachments...),
		ToolTrace:   append([]webui.LocalChatToolTrace{}, s.turnToolTrace...),
		CreatedAt:   createdAt,
		Err:         err,
	}
	for _, input := range inputs {
		if input == nil {
			continue
		}
		if result.Source == "" {
			result.Source = input.Source
		}
		if result.ActionHint == "" {
			result.ActionHint = input.ActionHint
		}
		if result.CallerContext == nil && len(input.CallerContext) > 0 {
			result.CallerContext = input.CallerContext
		}
	}
	for _, input := range inputs {
		if input == nil {
			continue
		}
		ids := make([]string, 0, 1+len(input.mergedClientIDs))
		if id := strings.TrimSpace(input.ClientMsgID); id != "" {
			ids = append(ids, id)
		}
		ids = append(ids, input.mergedClientIDs...)
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			delete(s.pendingIDs, id)
			// M10：取消/超时结果不进入幂等缓存，允许同一 client_msg_id 重发后重新处理。
			if status == privateStateCancelled {
				continue
			}
			if len(s.seen) >= 256 {
				s.seen = make(map[string]privateChatResult)
			}
			s.seen[id] = result
		}
	}
	// 未消费的 steer 与未处理的 wake 输入退回下一轮队列。
	requeue := append([]*privateChatInput{}, s.steer...)
	requeue = append(requeue, s.wake...)
	s.steer = nil
	s.wake = nil
	if len(requeue) > 0 {
		s.queue = append(requeue, s.queue...)
		logger.Sugar.Infow("[本地私聊] 未消费输入退回队列",
			"requeue", len(requeue), "queue_len", len(s.queue), "turn_id", turnID)
	}
	s.cancelEmitted = false
	s.turnInputs = nil
	s.turnAttachments = nil
	s.turnToolTrace = nil
	s.turnReplyAt = time.Time{}
	s.turnCancel = nil
	s.waitUntil = time.Time{}
	s.waitReason = ""
	s.state = privateStateIdle
	s.turnID = ""
	s.steerCount = 0
	s.waitCount = 0
	s.mu.Unlock()

	for _, input := range inputs {
		if input == nil || input.done == nil {
			continue
		}
		select {
		case input.done <- result:
		default:
		}
	}
	if strings.TrimSpace(result.Reply) != "" {
		s.emit(webui.LocalChatEvent{
			Type:          "reply",
			TurnID:        result.TurnID,
			Reply:         result.Reply,
			CreatedAt:     result.CreatedAt,
			Attachments:   result.Attachments,
			ToolTrace:     result.ToolTrace,
			Source:        result.Source,
			CallerContext: result.CallerContext,
			ActionHint:    result.ActionHint,
		})
	}
	eventType := "turn_completed"
	if status == privateStateCancelled {
		eventType = "turn_cancelled"
	}
	errorText := ""
	if err != nil {
		errorText = err.Error()
	}
	// Cancel 已经即时发过 turn_cancelled，这里不再重复；其它路径正常收尾。
	if !(status == privateStateCancelled && cancelledEmitted) {
		s.emit(webui.LocalChatEvent{
			Type:   eventType,
			TurnID: result.TurnID,
			State:  status,
			Error:  errorText,
		})
	}
	// 回合边界最后写：此时 outbound_msg / SSE 回复都已经落完。
	if turnReason == "" {
		turnReason = agentcore.StopCompleted
	}
	if err != nil {
		turnReason = agentcore.StopError
	} else if status == privateStateCancelled {
		turnReason = agentcore.StopAborted
	}
	var eventMsg *platform.Message
	if len(inputs) > 0 && inputs[0] != nil {
		eventMsg = &inputs[0].Message
	}
	tool.RecordTurnEndEvent(eventMsg, turnID, turnReason)

	s.emit(webui.LocalChatEvent{Type: "status", State: privateStateIdle})
	s.signal()
}

// PinExplicitMemory 把用户明确要求"记住/记下"的内容钉在会话上下文里。
// 摘要压缩会丢掉早期原文，钉住的内容单独保存，保证压缩后仍能回答。
func (s *privateChatSession) PinExplicitMemory(content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	// 只钉"祈使句"：以记住/记下开头，或明确出现"记住这个/记住："。
	// 避免把"你还记得…吗""我最开始让你记住的数字"这类问句/回指也钉进去。
	prefixes := []string{"记住", "记下", "请记住", "请记下", "帮我记住", "帮我记下", "别忘了", "记好"}
	imperatives := []string{"记住这个", "记住：", "记住,", "记住，", "记下这个", "记下：", "记下，"}
	matched := false
	for _, prefix := range prefixes {
		if strings.HasPrefix(content, prefix) {
			matched = true
			break
		}
	}
	if !matched {
		for _, marker := range imperatives {
			if strings.Contains(content, marker) {
				matched = true
				break
			}
		}
	}
	if !matched {
		return
	}
	if len([]rune(content)) > 160 {
		content = string([]rune(content)[:160]) + "…"
	}
	s.mu.Lock()
	for _, note := range s.pinnedNotes {
		if note == content {
			s.mu.Unlock()
			return
		}
	}
	s.pinnedNotes = append(s.pinnedNotes, content)
	if len(s.pinnedNotes) > 8 {
		s.pinnedNotes = s.pinnedNotes[len(s.pinnedNotes)-8:]
	}
	count := len(s.pinnedNotes)
	s.mu.Unlock()
	logger.Sugar.Infow("[本地私聊] 钉住显式记忆", "count", count, "preview", types.Truncate(content, 120))
}

// PinnedNotes 返回钉住的显式记忆副本。
func (s *privateChatSession) PinnedNotes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.pinnedNotes...)
}

// AddAttachment 记录本轮要随助手回复一起交付给前端的附件（表情/图片/语音）。
func (s *privateChatSession) AddAttachment(att webui.LocalChatAttachment) {
	if strings.TrimSpace(att.URL) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.turnAttachments {
		if existing.Kind == att.Kind && existing.URL == att.URL {
			return
		}
	}
	s.turnAttachments = append(s.turnAttachments, att)
}

// EmitVoiceChunk 一段语音落盘后立即推 SSE，前端可以按序追加气泡。
// createdAt 是该段音频真正落盘就绪的时刻，前端气泡时间以此为准。
func (s *privateChatSession) EmitVoiceChunk(index, total int, att webui.LocalChatAttachment, durationMs int64, messageText string, createdAt int64) {
	s.mu.Lock()
	emit := s.events
	turnID := s.turnID
	s.mu.Unlock()
	if emit == nil || strings.TrimSpace(att.URL) == "" {
		return
	}
	emit(webui.LocalChatEvent{
		Type:            "voice_chunk",
		TurnID:          turnID,
		Reply:           messageText,
		CreatedAt:       createdAt,
		VoiceIndex:      index,
		VoiceTotal:      total,
		VoiceMediaID:    att.MediaID,
		VoiceDurationMs: durationMs,
		Attachments:     []webui.LocalChatAttachment{att},
	})
}

// setTurnReplyAt 记录本轮助手消息的发出时间，供 reply 事件与前端气泡使用。
func (s *privateChatSession) setTurnReplyAt(at time.Time) {
	if s == nil || at.IsZero() {
		return
	}
	s.mu.Lock()
	s.turnReplyAt = at
	s.mu.Unlock()
}

// TurnAttachments 返回本轮已收集的附件副本。
func (s *privateChatSession) TurnAttachments() []webui.LocalChatAttachment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]webui.LocalChatAttachment{}, s.turnAttachments...)
}

// AddToolTrace 记录本轮一次工具调用，供前端折叠展示。
func (s *privateChatSession) AddToolTrace(trace webui.LocalChatToolTrace) {
	if strings.TrimSpace(trace.Name) == "" {
		return
	}
	s.mu.Lock()
	s.turnToolTrace = append(s.turnToolTrace, trace)
	s.mu.Unlock()
}

// TakeSteer 在安全边界取走等待注入的插话，并登记为本轮输入。
func (s *privateChatSession) TakeSteer() []*privateChatInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steer) == 0 {
		return nil
	}
	inputs := s.steer
	s.steer = nil
	s.turnInputs = append(s.turnInputs, inputs...)
	return inputs
}

// Wait 主动等待：返回唤醒原因与期间收到的用户消息。
func (s *privateChatSession) Wait(ctx context.Context, seconds int, reason string) (string, []*privateChatInput, string, error) {
	if seconds <= 0 {
		seconds = s.cfg.WaitDefaultSeconds
	}
	if s.cfg.WaitMaxSeconds > 0 && seconds > s.cfg.WaitMaxSeconds {
		seconds = s.cfg.WaitMaxSeconds
	}

	s.mu.Lock()
	if s.waitCount >= s.cfg.MaxWaitCount {
		s.mu.Unlock()
		logger.Sugar.Warnw("[本地私聊] 连续等待已达上限",
			"wait_count", s.waitCount, "max_wait_count", s.cfg.MaxWaitCount,
			"reason", reason, "turn_id", s.turnID)
		return "", nil, "", errPrivateWaitLimit
	}
	s.waitCount++
	// M1：进入 Wait 时已经有待注入的 steer，直接交回本轮，不进入等待。
	if len(s.steer) > 0 {
		inputs := s.steer
		s.steer = nil
		s.turnInputs = append(s.turnInputs, inputs...)
		s.mu.Unlock()
		logger.Sugar.Infow("[本地私聊] 等待前发现待注入插话，立即返回",
			"turn_id", s.turnID, "wake_inputs", len(inputs))
		return "steer", inputs, "", nil
	}
	s.state = privateStateWaiting
	s.waitUntil = time.Now().Add(time.Duration(seconds) * time.Second)
	s.waitReason = reason
	turnID := s.turnID
	waitUntil := s.waitUntil
	waitCount := s.waitCount
	s.mu.Unlock()
	waitStarted := time.Now()
	logger.Sugar.Infow("[本地私聊] 等待开始",
		"seconds", seconds, "reason", reason, "wait_count", waitCount,
		"max_wait_count", s.cfg.MaxWaitCount, "turn_id", turnID)
	s.emit(webui.LocalChatEvent{
		Type:          "waiting",
		TurnID:        turnID,
		State:         privateStateWaiting,
		WaitReason:    reason,
		WaitRemaining: seconds,
		WaitUntil:     waitUntil.UnixMilli(),
	})

	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			inputs := s.wake
			s.wake = nil
			s.turnInputs = append(s.turnInputs, inputs...)
			s.state = privateStateRunning
			s.waitUntil = time.Time{}
			s.waitReason = ""
			s.mu.Unlock()
			logger.Sugar.Warnw("[本地私聊] 等待被取消",
				"turn_id", turnID, "elapsed_ms", time.Since(waitStarted).Milliseconds(),
				"pending_inputs", len(inputs))
			return "", nil, "", ctx.Err()
		case <-timer.C:
			s.mu.Lock()
			if len(s.steer) > 0 {
				inputs := s.steer
				s.steer = nil
				s.turnInputs = append(s.turnInputs, inputs...)
				s.state = privateStateRunning
				s.waitUntil = time.Time{}
				s.waitReason = ""
				s.mu.Unlock()
				logger.Sugar.Infow("[本地私聊] 等待结束",
					"turn_id", turnID, "wake_reason", "steer",
					"elapsed_ms", time.Since(waitStarted).Milliseconds(),
					"wake_inputs", len(inputs))
				s.emit(webui.LocalChatEvent{Type: "wait_wake", TurnID: turnID, State: privateStateRunning, WaitReason: "steer"})
				return "steer", inputs, "", nil
			}
			if len(s.wake) > 0 {
				inputs := s.wake
				s.wake = nil
				s.turnInputs = append(s.turnInputs, inputs...)
				s.state = privateStateRunning
				s.waitUntil = time.Time{}
				s.waitReason = ""
				s.mu.Unlock()
				logger.Sugar.Infow("[本地私聊] 等待结束",
					"turn_id", turnID, "wake_reason", "user",
					"elapsed_ms", time.Since(waitStarted).Milliseconds(),
					"wake_inputs", len(inputs))
				s.emit(webui.LocalChatEvent{Type: "wait_wake", TurnID: turnID, State: privateStateRunning, WaitReason: reason})
				return "user", inputs, "", nil
			}
			s.state = privateStateRunning
			s.waitUntil = time.Time{}
			s.waitReason = ""
			s.mu.Unlock()
			logger.Sugar.Infow("[本地私聊] 等待结束",
				"turn_id", turnID, "wake_reason", "timeout",
				"elapsed_ms", time.Since(waitStarted).Milliseconds())
			s.emit(webui.LocalChatEvent{Type: "wait_wake", TurnID: turnID, State: privateStateRunning, WaitReason: "timeout"})
			return "timeout", nil, "", nil
		case <-s.wakeCh:
			s.mu.Lock()
			// M1：select 中同样要先检查 steer，避免 await 期间到达的插话被漏掉。
			if len(s.steer) > 0 {
				inputs := s.steer
				s.steer = nil
				s.turnInputs = append(s.turnInputs, inputs...)
				s.state = privateStateRunning
				s.waitUntil = time.Time{}
				s.waitReason = ""
				s.mu.Unlock()
				logger.Sugar.Infow("[本地私聊] 等待结束",
					"turn_id", turnID, "wake_reason", "steer",
					"elapsed_ms", time.Since(waitStarted).Milliseconds(),
					"wake_inputs", len(inputs))
				s.emit(webui.LocalChatEvent{Type: "wait_wake", TurnID: turnID, State: privateStateRunning, WaitReason: "steer"})
				return "steer", inputs, "", nil
			}
			inputs := s.wake
			if len(inputs) == 0 {
				s.mu.Unlock()
				continue
			}
			s.wake = nil
			s.turnInputs = append(s.turnInputs, inputs...)
			s.state = privateStateRunning
			s.waitUntil = time.Time{}
			s.waitReason = ""
			s.mu.Unlock()
			logger.Sugar.Infow("[本地私聊] 等待结束",
				"turn_id", turnID, "wake_reason", "user",
				"elapsed_ms", time.Since(waitStarted).Milliseconds(),
				"wake_inputs", len(inputs))
			s.emit(webui.LocalChatEvent{Type: "wait_wake", TurnID: turnID, State: privateStateRunning, WaitReason: reason})
			return "user", inputs, "", nil
		}
	}
}

// WakeExternal 已删除：本地私聊没有可靠的外部事件触发源。
// 需要主动投递时请走 Submit(Source="system")，由正常 turn 流程处理。

// ResetWaitCount 非 wait 工具成功后重置连续等待计数。
func (s *privateChatSession) ResetWaitCount() {
	s.mu.Lock()
	s.waitCount = 0
	s.mu.Unlock()
}

// State 返回当前状态，供测试与状态展示。
func (s *privateChatSession) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// WaitCount 返回当前 turn 的连续等待次数。
func (s *privateChatSession) WaitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitCount
}

// SteerCount 返回当前 turn 已接收的插话数量。
func (s *privateChatSession) SteerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.steerCount
}

// Status 返回当前会话状态。
func (s *privateChatSession) Status() privateChatStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := privateChatStatus{
		State:     s.state,
		TurnID:    s.turnID,
		WaitCount: s.waitCount,
	}
	if s.state == privateStateWaiting && !s.waitUntil.IsZero() {
		remaining := int(time.Until(s.waitUntil).Seconds())
		if remaining < 0 {
			remaining = 0
		}
		status.WaitRemaining = remaining
		status.WaitUntil = s.waitUntil.UnixMilli()
		status.WaitReason = s.waitReason
	}
	return status
}

// Cancel 取消当前运行或等待中的 turn：立即推送 turn_cancelled，不等模型请求返回。
func (s *privateChatSession) Cancel() error {
	s.mu.Lock()
	state := s.state
	cancel := s.turnCancel
	turnID := s.turnID
	if state != privateStateRunning && state != privateStateWaiting {
		s.mu.Unlock()
		return fmt.Errorf("当前没有进行中的回合")
	}
	if cancel == nil {
		s.mu.Unlock()
		return fmt.Errorf("当前回合尚未进入可取消状态，请稍后再试")
	}
	s.cancelEmitted = true
	s.mu.Unlock()
	logger.Sugar.Infow("[本地私聊] 收到取消请求", "state", state, "turn_id", turnID)
	cancel()
	s.emit(webui.LocalChatEvent{
		Type:   "turn_cancelled",
		TurnID: turnID,
		State:  privateStateCancelled,
		Error:  "用户取消",
	})
	return nil
}

// Clear 清空本地私聊上下文；只在空闲且无排队消息时允许。
func (s *privateChatSession) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != privateStateIdle {
		return fmt.Errorf("当前回合还在进行，稍后再清空")
	}
	if len(s.queue) > 0 {
		return fmt.Errorf("还有排队消息，稍后再清空")
	}
	s.chat.ClearLocalHistory()
	s.seen = make(map[string]privateChatResult)
	s.pendingIDs = make(map[string]bool)
	s.pinnedNotes = nil
	s.steerCount = 0
	s.waitCount = 0
	s.waitUntil = time.Time{}
	s.waitReason = ""
	logger.Sugar.Infow("[本地私聊] 历史已清空", "session_id", s.sessionID())
	return nil
}

// Close 停止 worker；仅用于测试或退出。
func (s *privateChatSession) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.signal()
}

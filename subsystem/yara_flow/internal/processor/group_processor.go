package processor

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"YaraFlow/internal/bus"
	"YaraFlow/internal/chat"
	"YaraFlow/internal/clock"
	"YaraFlow/internal/hook"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/metrics"
	"YaraFlow/internal/outbound"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin"
)

// GroupProcessor 群级消息处理控制器
// 核心设计：每个 groupID 拥有独立的串行处理 goroutine，不同群完全并行
//   - 每个 groupID 拥有独立的串行处理 goroutine，不同群完全并行
//   - 一个群同时只跑一轮 Planner：处理/回复期间到达的消息全部缓存，不做触发判断
//   - 本轮 Planner 结束后，把缓存的一整批当作一批处理：
//     先逐条判断触发，命中则跑一轮完整 Pipeline，聊天记录带上整批新消息（触发时刻取整批最后一条）
type GroupProcessor struct {
	mu       sync.Mutex
	groups   map[string]*groupRuntime // groupID -> 运行时
	chatBot  *ChatBot
	driver   platform.PlatformDriver
	observer func(platform.Message) // 入站观察者：供心灵模块零成本提取链接，不阻塞消息处理
	// 统一时钟：接上之后，群运行时淘汰不再自己起 ticker。
	clockHub        *clock.Hub
	clockDispatcher clock.Dispatcher
	cleanupOnce     sync.Once
	cleanupCh       chan struct{}
	// resumeTask 群里说"继续"时把本群最近没做完的办公任务重新排队；返回任务号（0=没有）。
	resumeTask func(groupID string) (int64, error)
}

// SetTaskResumer 注入办公任务续做入口（由 main 接到心灵模块）。
func (gp *GroupProcessor) SetTaskResumer(fn func(groupID string) (int64, error)) {
	gp.resumeTask = fn
}

// SetMessageObserver 设置入站消息观察者（可为空）。
func (gp *GroupProcessor) SetMessageObserver(fn func(platform.Message)) {
	gp.observer = fn
}

// groupRuntime 单个群的处理运行时
// processing 使用 atomic.Bool 保护，供 runGroupLoop 写入、cleanupLoop/Stats 读取
type groupRuntime struct {
	groupID    string
	msgCh      chan platform.Message // 入站消息通道（带缓冲）
	processing atomic.Bool           // 是否正在处理回复流程（原子操作，多 goroutine 安全访问）
	pending    []platform.Message    // 待处理消息缓存
	lastActive time.Time             // 最后活跃时间（用于淘汰）
	done       chan struct{}         // 通知 goroutine 退出
}

// reAtSegment 匹配消息里的 @ 段（NapCat 常见格式 [@昵称]），判断指令前先摘掉。
var reAtSegment = regexp.MustCompile(`\[@[^\]]*\]`)

const (
	msgChSize       = 256              // 每个群的消息通道缓冲
	maxPending      = 200              // 每个群最大待处理消息数
	cleanupInterval = 30 * time.Minute // 淘汰检查间隔
	groupTTL        = 2 * time.Hour    // 群运行时无消息超时
)

// NewGroupProcessor 创建群级消息处理控制器
func NewGroupProcessor(chatBot *ChatBot, driver platform.PlatformDriver) *GroupProcessor {
	gp := &GroupProcessor{
		groups:  make(map[string]*groupRuntime),
		chatBot: chatBot,
		driver:  driver,
	}
	// 设置异步下载失败回调：下载失败时注入合成事件触发规划器
	chatBot.SetDownloadErrorCallback(func(groupID string, userID string, url string, errMsg string) {
		if groupID == "" {
			gp.InjectPrivateSystemEvent(userID, fmt.Sprintf(
				"[系统] 文件下载失败\n链接：%s\n原因：%s", url, errMsg))
			return
		}
		// 注入系统通知到聊天记录，让 LLM 下次回复时知道下载失败
		injectGroupNotification(groupID, fmt.Sprintf("文件下载失败：%s", errMsg))
		// 注入合成事件触发规划器，此事件不写入数据库
		gp.InjectSystemEvent(groupID, fmt.Sprintf(
			"[系统] 文件下载失败\n链接：%s\n原因：%s", url, errMsg))
	})
	// 设置异步下载成功回调：文件已由 sendFileFn 直接发送，
	// 注入系统通知到聊天记录，让 LLM 下次回复时能看到下载结果
	chatBot.SetDownloadSuccessCallback(func(groupID string, userID string, url string, fileName string) {
		if groupID == "" {
			gp.InjectPrivateSystemEvent(userID, fmt.Sprintf("%s 已下载完成并发送到私聊", fileName))
			return
		}
		injectGroupNotification(groupID, fmt.Sprintf("%s 已下载完成并发送到群聊", fileName))
	})
	// 群运行时淘汰由 main 在注入统一时钟之后再启动，见 StartCleanup。
	return gp
}

// Submit 提交消息到对应群的处理队列
func (gp *GroupProcessor) Submit(msg platform.Message) {
	// 先喂给观察者（零成本、内部非阻塞），再进正常消息队列。
	if gp.observer != nil {
		gp.observer(msg)
	}
	groupID := msg.GroupID
	if groupID == "" {
		groupID = "private_" + msg.SenderID
	}

	rt := gp.getOrCreateRuntime(groupID)

	select {
	case rt.msgCh <- msg:
	default:
		logger.Sugar.Warnw("[GroupProcessor] 群消息通道已满，丢弃消息",
			"group_id", groupID, "content_len", len(msg.Content))
	}
}

// InjectSystemEvent 注入系统内部合成事件到群消息队列
// 用于异步操作（如下载失败）的结果通知，触发规划器处理但不持久化到数据库
func (gp *GroupProcessor) InjectSystemEvent(groupID string, content string) {
	msg := platform.Message{
		ID:            fmt.Sprintf("sys_%d", time.Now().UnixNano()),
		Platform:      "system",
		GroupID:       groupID,
		Content:       content,
		Timestamp:     platform.NowMilliseconds(),
		IsSystemEvent: true,
	}
	gp.Submit(msg)
	logger.Sugar.Infow("[GroupProcessor] 注入系统事件",
		"group_id", groupID, "content", content)
}

// InjectPrivateSystemEvent 注入私聊系统事件：GroupID 留空，出口按 SenderID 发给对方。
func (gp *GroupProcessor) InjectPrivateSystemEvent(userID string, content string) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	platformName := "qq"
	if gp.driver != nil && gp.driver.Name() != "" {
		platformName = gp.driver.Name()
	}
	msg := platform.Message{
		ID:            fmt.Sprintf("sys_%d", time.Now().UnixNano()),
		Platform:      platformName,
		SenderID:      userID,
		Content:       content,
		Timestamp:     platform.NowMilliseconds(),
		IsSystemEvent: true,
	}
	gp.Submit(msg)
	logger.Sugar.Infow("[GroupProcessor] 注入私聊系统事件",
		"user_id", userID, "content", content)
}

// InjectDirectReply 注入一条"直达回复器"的系统事件：跳过 Planner，直接让回复模型说话。
// 办公任务结果、已知要通知的结论用它，省一轮决策；消息同样不落库、不写历史。
func (gp *GroupProcessor) InjectDirectReply(groupID string, content string) {
	msg := platform.Message{
		ID:            fmt.Sprintf("sys_%d", time.Now().UnixNano()),
		Platform:      "system",
		GroupID:       groupID,
		Content:       content,
		Timestamp:     platform.NowMilliseconds(),
		IsSystemEvent: true,
		DirectReply:   true,
	}
	gp.Submit(msg)
	logger.Sugar.Infow("[GroupProcessor] 注入直达回复事件",
		"group_id", groupID, "content", content)
}

// injectCrossGroupTask 跨群带话：把任务作为一条"待执行任务"注入目标群，让目标群
// 走一轮完整决策并在该群说话。任务只使用一次，且不进入目标群聊天记录。
//   - InjectPlannerTask：任务拼到目标群规划器 system prompt 顶部（纯内存、不落库、不写历史），
//     读取即清除（每次只出现一次）。
//   - InjectSystemEvent：触发目标群真正跑一轮完整 Pipeline；其消息是系统事件，
//     preProcessMessage 已对系统事件跳过 SetContext（不写历史）、不刷 info 日志（静默触发）。
//     唤醒消息内容直接是任务本身，避免"假信号"误导。
func (gp *GroupProcessor) injectCrossGroupTask(targetGroupID string, task string) {
	if targetGroupID == "" || task == "" {
		logger.Sugar.Warnw("[GroupProcessor] 跨群带话参数无效",
			"target_group_id", targetGroupID, "task", task)
		return
	}
	gp.chatBot.InjectPlannerTask(targetGroupID, task)
	gp.InjectSystemEvent(targetGroupID, task)
	logger.Sugar.Infow("[GroupProcessor] 已注入跨群带话任务",
		"target_group_id", targetGroupID, "task_len", len([]rune(task)))
}

// RelayToGroup 公开封装跨群带话，供工具回调接入。
func (gp *GroupProcessor) RelayToGroup(targetGroupID, task string) {
	gp.injectCrossGroupTask(targetGroupID, task)
}

// autonomousSession 取主动消息所属的会话并同步 bot 身份。
// 主动发言和普通回复必须写进同一份聊天历史，否则下一轮 Planner 看不到她刚说过的话。
func (gp *GroupProcessor) autonomousSession(groupID string) (*chat.ChatSession, string) {
	senderID := "lunar"
	botName := ""
	if gp.chatBot != nil && gp.chatBot.config != nil {
		if qq := strings.TrimSpace(gp.chatBot.config.Bot.QQ); qq != "" {
			senderID = qq
		}
		botName = gp.chatBot.config.Bot.Nickname
	}
	msg := platform.Message{SenderID: senderID, GroupID: groupID}
	sessionID := chat.CalculateSessionID(&msg)
	session := chat.DefaultChatManager.GetOrCreateSession(sessionID, senderID, groupID)
	session.SetBotIdentity(senderID, botName)
	return session, senderID
}

// notifySelfMessage 把刚发出去的话回灌给心灵观察者：
// 让她在“群里最近在聊”里看到「你：...」，知道这句话自己已经说过了。
func (gp *GroupProcessor) notifySelfMessage(groupID, content string) {
	if gp.observer == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	botQQ, botName := "", ""
	if gp.chatBot != nil {
		botQQ = strings.TrimSpace(gp.chatBot.config.Bot.QQ)
		botName = strings.TrimSpace(gp.chatBot.config.Bot.Nickname)
	}
	gp.observer(platform.Message{
		ID:         fmt.Sprintf("self_%d", time.Now().UnixNano()),
		SenderID:   botQQ,
		SenderName: botName,
		GroupID:    groupID,
		Content:    content,
		Timestamp:  platform.NowMilliseconds(),
		FromBot:    true,
	})
}

// AutonomousSpeak 让心灵模块在指定会话主动说一句。
// 不走 Planner、不消耗决策 token；仍经过 Hook、内容过滤与分句发送。
// 会等该群当前这一轮处理结束（最多 60 秒），避免和正常回复交错。
func (gp *GroupProcessor) AutonomousSpeak(groupID, content string) error {
	groupID = strings.TrimSpace(groupID)
	content = strings.TrimSpace(content)
	if groupID == "" || content == "" {
		return fmt.Errorf("主动发言参数为空")
	}
	if gp.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}

	rt := gp.getOrCreateRuntime(groupID)
	deadline := time.Now().Add(60 * time.Second)
	for rt.processing.Load() {
		if time.Now().After(deadline) {
			return fmt.Errorf("群正在处理消息，稍后再试")
		}
		time.Sleep(200 * time.Millisecond)
	}

	session, senderID := gp.autonomousSession(groupID)
	msg := platform.Message{
		ID:        fmt.Sprintf("psy_%d", time.Now().UnixNano()),
		SenderID:  senderID,
		GroupID:   groupID,
		Timestamp: platform.NowMilliseconds(),
	}
	// 统一发送：先按普通回复的路径写入聊天历史并落库，再交给 sendReply 分句发出。
	sentenceText := strings.Join(platform.SplitSentences(content), "\n")
	if sentenceText == "" {
		sentenceText = content
	}
	session.RecordBotReplySilent(sentenceText, groupID, gp.driver.Name())
	gp.sendReply(msg, &ProcessResponse{Content: content})
	logger.Sugar.Infow("[心灵] 已在群里主动发言", "group_id", groupID, "content_len", len([]rune(content)))
	return nil
}

// AutonomousSendFile 让心灵模块把沙箱里的文件发到指定会话。
// 走统一发送服务：发完后在聊天历史里留一条"已发送到群聊"，和插件/下载回调一致。
func (gp *GroupProcessor) AutonomousSendFile(groupID, filePath, fileName string) error {
	groupID = strings.TrimSpace(groupID)
	filePath = strings.TrimSpace(filePath)
	if groupID == "" || filePath == "" {
		return fmt.Errorf("发送文件参数为空")
	}
	if gp.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	session, _ := gp.autonomousSession(groupID)
	return session.SendService(gp.driver).SendFile(filePath, fileName, groupID)
}

// HandlePluginNotification 处理插件后台任务的异步结果通报（engine.signal → 宿主 outbound）。
// 分层与异步下载（ADR-003）保持一致，因为每次消息触发都是一个全新的 Planner：
//   - 成功：产物已由插件直接发到群里（用户看得到），只写一条知悉通知，不唤醒、不强制 bot 开口；
//   - 失败：除知悉外再注入一条合成事件，主动唤醒一轮完整规划，让 bot 用自己的语气解释原因。
//
// 注意不能只依赖"下一条消息读到知悉通知"——群聊里下一条可能是别人聊别的事，
// 甚至很久没人说话，失败需要主动开口，所以必须走 InjectSystemEvent。
func (gp *GroupProcessor) HandlePluginNotification(n plugin.PluginNotification) {
	// 只处理有明确群归属的通报：没有 groupId 时无从定位会话，也无从唤醒
	if n.GroupID == "" {
		logger.Sugar.Warnw("[Plugin] 异步结果通报缺少 groupId，已忽略",
			"plugin", n.PluginID, "tool", n.Tool)
		return
	}
	injectGroupNotification(n.GroupID, n.Text)
	if !n.OK {
		logger.Sugar.Infow("[Plugin] 后台任务失败，唤醒一轮规划告知用户",
			"plugin", n.PluginID, "tool", n.Tool, "group_id", n.GroupID)
		gp.InjectSystemEvent(n.GroupID, fmt.Sprintf(
			"[系统] 你之前发起的一件事（%s）失败了：%s\n"+
				"它没有任何结果产出，群里也没有发出任何东西。请用你自己的语气在群里跟对方说一句："+
				"这次没做成、大概是因为什么，别装作已经完成。",
			n.Tool, n.Text))
		return
	}
	logger.Sugar.Infow("[Plugin] 后台任务完成，已记知悉通知",
		"plugin", n.PluginID, "tool", n.Tool, "group_id", n.GroupID)
}

// isResumeCommand 判断群消息是不是一句明确的"继续"指令（不是语义猜测）。
func isResumeCommand(content string) bool {
	s := reAtSegment.ReplaceAllString(content, " ")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "，。！？!?~～,.、 ")
	for _, at := range []string{"@", "＠"} {
		if i := strings.LastIndex(s, at); i >= 0 {
			s = strings.TrimSpace(s[i+len(at):])
		}
	}
	switch s {
	case "继续", "继续吧", "继续做", "继续做吧", "接着做", "接着做吧",
		"继续弄", "接着弄", "把剩下的做完", "把剩下的做完吧", "继续做完":
		return true
	}
	return false
}

// tryResumeCommand 处理"继续"指令：有没做完的办公任务就重新排队并回一句；
// 没有就必须返回 nil，交回正常流程，不能替她凭空接话。
func (gp *GroupProcessor) tryResumeCommand(msg platform.Message) *ProcessResponse {
	if gp.resumeTask == nil || !isResumeCommand(msg.Content) {
		return nil
	}
	id, err := gp.resumeTask(msg.GroupID)
	if err != nil || id == 0 {
		return nil
	}
	// 把"继续"写进会话历史，下一轮 Planner 能看到是委托人让她接着做的。
	gp.chatBot.PreProcessOnly(msg)
	// 说人话：任务号是内部记录，不往群里报（群里只关心"接着做、做完回来说"）。
	text := "好，我接着把刚才没做完的部分做完，做完回来告诉你们。"
	if session, _ := gp.autonomousSession(msg.GroupID); session != nil && gp.driver != nil {
		session.RecordBotReplySilent(text, msg.GroupID, gp.driver.Name())
	}
	logger.Sugar.Infow("[GroupProcessor] 群里说继续，已重新排队办公任务",
		"group_id", msg.GroupID, "id", id)
	return &ProcessResponse{Content: text}
}

// getOrCreateRuntime 获取或创建群运行时
func (gp *GroupProcessor) getOrCreateRuntime(groupID string) *groupRuntime {
	gp.mu.Lock()
	defer gp.mu.Unlock()

	if rt, ok := gp.groups[groupID]; ok {
		rt.lastActive = time.Now()
		return rt
	}

	rt := &groupRuntime{
		groupID:    groupID,
		msgCh:      make(chan platform.Message, msgChSize),
		pending:    make([]platform.Message, 0, 16),
		lastActive: time.Now(),
		done:       make(chan struct{}),
	}
	gp.groups[groupID] = rt

	go gp.runGroupLoop(rt)

	logger.Sugar.Debugw("[群处理] 创建群运行时", "group_id", groupID)
	return rt
}

// runGroupLoop 群级消息处理主循环
// 这是每个群唯一的处理 goroutine，所有状态访问都在这里串行进行
func (gp *GroupProcessor) runGroupLoop(rt *groupRuntime) {
	defer func() {
		if r := recover(); r != nil {
			logger.Sugar.Errorw("[PANIC] 群处理主循环崩溃，已恢复",
				"group_id", rt.groupID, "panic", r)
			// 重置处理状态，避免该群永久停摆
			rt.processing.Store(false)
		}
	}()

	for {
		select {
		case msg, ok := <-rt.msgCh:
			if !ok {
				return
			}
			// 缓存消息
			if len(rt.pending) >= maxPending {
				rt.pending = rt.pending[1:]
			}
			rt.pending = append(rt.pending, msg)

			if rt.processing.Load() {
				// 正在处理中：消息只缓存，不判断是否触发，等本轮 Planner 结束后再判断
				logger.Sugar.Debugw("[群处理] 群正在处理中，消息已缓存",
					"group_id", rt.groupID, "pending_count", len(rt.pending))
				continue
			}

			// 空闲：逐条判断缓存的后续消息
			gp.drainCachedMessages(rt)

		case <-rt.done:
			return
		}
	}
}

// drainCachedMessages 处理缓存的一整批消息
// 设计：一个群同时只跑一轮 Planner。
//   - 本轮 Planner 结束后，把缓存的一整批当作一批：
//     批内前置消息先预处理写入会话历史，并逐条判断是否命中触发；
//     只要有一条命中，就跑一轮完整 Pipeline（Planner），触发消息取整批最后一条，
//     聊天记录因此带上整批新消息（触发时刻=最后一条时间戳，批内消息都在已读边界之后视为未读）
//   - 本轮处理期间新到达的消息继续缓存，作为下一批再判断
func (gp *GroupProcessor) drainCachedMessages(rt *groupRuntime) {
	rt.processing.Store(true)
	defer func() {
		if r := recover(); r != nil {
			logger.Sugar.Errorw("[PANIC] 群消息处理崩溃",
				"group_id", rt.groupID, "panic", r)
		}
		rt.processing.Store(false)
	}()

	// 先把通道中已缓冲的消息并入缓存，凑成完整一批
	rt.collectChannel()

	for len(rt.pending) > 0 {
		batch := rt.pending
		rt.pending = nil

		// 批内除最后一条外的消息：只预处理写入历史，并检查是否 @ 或提及机器人
		batchTriggered := false
		batchQuestion := false
		for i := 0; i < len(batch)-1; i++ {
			processedMsg := gp.chatBot.PreProcessOnly(batch[i])
			if processedMsg == nil {
				continue
			}
			if hasQuestionMark(processedMsg.Content) {
				batchQuestion = true
			}
			if tr := gp.chatBot.triggerController.CheckForcedTrigger(processedMsg); tr.ShouldReply || tr.ForceReply {
				batchTriggered = true
			}
		}

		// 最后一条作为触发消息跑完整 Pipeline：
		// 触发时刻取整批最后一条，批内消息都在已读边界之后，Planner 能看到整批上下文
		triggerMsg := batch[len(batch)-1]
		triggerMsg.UnreadCount = len(batch)
		triggerMsg.BatchQuestion = batchQuestion || hasQuestionMark(triggerMsg.Content)
		if batchTriggered {
			// 批内前面的消息命中过触发，强制本轮跑一轮 Planner
			triggerMsg.BatchMentioned = true
		}

		var resp *ProcessResponse
		var err error
		if triggerMsg.DirectReply {
			resp, err = gp.chatBot.DirectReply(triggerMsg)
		} else if resumed := gp.tryResumeCommand(triggerMsg); resumed != nil {
			// 群里明确说"继续"：直接把本群没做完的办公任务重新排队，不经过 Planner。
			resp = resumed
		} else {
			resp, err = gp.chatBot.ProcessMessage(triggerMsg)
		}
		if err != nil {
			logger.Sugar.Errorw("[GroupProcessor] 消息处理失败",
				"group_id", rt.groupID, "error", err)
		} else if resp != nil && resp.Content != "" {
			gp.sendReply(triggerMsg, resp)
		}

		// 本轮处理期间新到达的消息继续缓存，作为下一批
		rt.collectChannel()
	}
}

// collectChannel 把消息通道中已缓冲的消息并入 pending 缓存（非阻塞）
// 处理期间新消息堆积在 msgCh 通道中，空闲/批处理间隙用这里收拢成完整一批
func (rt *groupRuntime) collectChannel() {
	for {
		select {
		case msg, ok := <-rt.msgCh:
			if !ok {
				return
			}
			if len(rt.pending) >= maxPending {
				rt.pending = rt.pending[1:]
			}
			rt.pending = append(rt.pending, msg)
		default:
			return
		}
	}
}

// atNickPattern 全文匹配所有 @昵称（支持多@）：
//   - 昵称从 @ 后到空格/，/。/＠ 为止（昵称本身不含空格，@ 是分隔符）
//   - 顺带吞掉 @昵称 后面的一个可选空格，避免显示成多余空格（如 "@语瞳 6638" → "6638"）
var atNickPattern = regexp.MustCompile(`[@＠][^@＠\s,，。]+[ \t\x{3000}]?`)

// atAllVariants "@所有人" 的识别词表（中英、全半角统一由匹配逻辑处理）：
//   - 匹配时精确到"变体词"本身，昵称需与词表完全一致才会被判为@全体（避免误判如 @所有人形）
//   - 返回为 true 时，该段从文本移除并置 m.IsAtAll=true，真正的@全体成员由适配器渲染
func atAllVariants(nick string) bool {
	nick = strings.ToLower(nick)
	switch nick {
	case "all", "everyone",
		"所有人", "全体成员", "全部人", "全体群友", "全体群员", "全体人":
		return true
	default:
		return false
	}
}

// applyAutoAt 把回复文本中出现的 @昵称 / @所有人 逐个转为平台真@（多@支持）：
//   - 能反查到QQ的 "@昵称"：原位置上替换为真@占位符 \x02<QQ>\x03（STX/ETX包裹），
//     由适配器在对应位置还原为 Napcat 真@段，从而保留 @ 在句中的原始顺序；
//   - "@所有人" 变体（@所有人/全体成员/all 等）：原位置替换为 \x02all\x03，同样原位还原为"@全体成员"段；
//   - 反查不到QQ的 @昵称：保持原文不动（不加真@，避免发错@）
func applyAutoAt(m *platform.Message) {
	if m == nil || m.Content == "" {
		return
	}
	m.Content = atNickPattern.ReplaceAllStringFunc(m.Content, func(matched string) string {
		// 提取昵称：去掉首部 @、尾部可选空格
		nick := matched
		nick = strings.TrimPrefix(nick, "@")
		nick = strings.TrimPrefix(nick, "＠")
		nick = strings.TrimRight(nick, " \t\u3000")
		if nick == "" {
			return matched
		}
		// 先判断是否为"@所有人"变体：命中则用 all 占位符原位标记，不当作普通昵称反查
		if atAllVariants(nick) {
			return inlineAtToken("all")
		}
		qq := platform.LookupUser(m.GroupID, nick)
		if qq == "" {
			// 反查不到 QQ：保留原文不转真@，也不吞多余空格
			return matched
		}
		return inlineAtToken(qq)
	})
}

// inlineAtToken 构造真@占位符并补一个尾随空格。
// QQ 的标准 @ 格式是"@昵称 + 空格"，正则匹配 @昵称 时会把紧跟的一个空格也吞掉，
// 这里统一补回，避免解析后 @ 与后面的正文粘连（不指望 LLM 自己写空格）。
func inlineAtToken(id string) string {
	return atInlineTokenStart + id + atInlineTokenEnd + " "
}

// atInlineTokenStart / atInlineTokenEnd 是真@占位符的包裹字符（STX/ETX，ASCII 控制符），
// 中间填入目标 QQ 号或 "all"，随下行文本在原位置传送到适配器，由适配器原位还原为真@段。
const (
	atInlineTokenStart = "\x02"
	atInlineTokenEnd   = "\x03"
)

// privateReplyTarget 群聊返回空；私聊返回对方 QQ 号，供出口按 user_id 投递。
func privateReplyTarget(msg platform.Message) string {
	if strings.TrimSpace(msg.GroupID) != "" {
		return ""
	}
	return strings.TrimSpace(msg.SenderID)
}

// sendReply 发送回复消息（含 Hook 和事件总线通知）
func (gp *GroupProcessor) sendReply(originalMsg platform.Message, resp *ProcessResponse) {
	if gp.driver == nil {
		return
	}
	// 所有平台发送都走同一个出口；后面加出口守卫时只改这一处。
	exit := outbound.New(gp.driver)

	// 语音分支：驱动实现了 VoiceSender 才发语音条；否则记日志后走原有文字链路。
	voiceAttempted := resp.Voice != nil && resp.Voice.Path != ""
	// OneBot 语音消息段没有引用/@ 能力。Planner 明确要求引用，或正文里写了真 @ / @昵称时，
	// 直接发语音会把引用和 @ 丢掉；这类情况降级为文字，保证和文本分支语义一致。
	if voiceAttempted && (resp.QuoteTargetID != "" ||
		strings.Contains(resp.Content, atInlineTokenStart) ||
		atNickPattern.MatchString(resp.Content)) {
		logger.Sugar.Infow("[语音输出] 语音段无法携带引用/@，本轮降级文字",
			"group", originalMsg.GroupID, "quote", resp.QuoteTargetID)
		voiceAttempted = false
	}
	// 语音轮的历史记录必须等发送结果出来后再写；普通文字轮仍由 chat_bot 提前记录。
	recordAfterSend := voiceAttempted || resp.RecordAfterSend
	if voiceAttempted {
		if _, ok := gp.driver.(platform.VoiceSender); ok {
			result, err := exit.SendVoiceTo(originalMsg.GroupID, originalMsg.SenderID, resp.Voice.Path)
			voiceDelivered := err == nil && result.Status != platform.VoiceSendFailed
			if voiceDelivered {
				if result.Status == platform.VoiceSendUnknown {
					logger.Sugar.Warnw("[语音输出] 语音回执超时，按已发送处理",
						"group", originalMsg.GroupID, "path", resp.Voice.Path)
				}
				logger.Sugar.Infow("[语音输出] 已发送语音条",
					"group", originalMsg.GroupID, "sender", originalMsg.SenderID, "language", resp.Voice.Language,
					"format", resp.Voice.Format, "path", resp.Voice.Path,
					"message_text", resp.Voice.MessageText)
				// 语音真的发出去了：历史/落库/上下文统一记语音格式，而不是原文台词。
				recordText := strings.TrimSpace(resp.Voice.MessageText)
				if recordText == "" {
					recordText = stripVoiceMarkers(resp.Content)
				}
				gp.recordVoiceReply(originalMsg, recordText)
				gp.notifySelfMessage(originalMsg.GroupID, recordText)
				metrics.RecordMessageReplied()
				recordOutboundEvent(originalMsg, originalMsg.ID, recordText, "voice")
				return
			}
			if err != nil {
				logger.Sugar.Warnw("[语音输出] voice_fallback",
					"scope", "group", "voice_fallback", "driver_send_failed", "error", err)
			} else {
				// 适配器明确回执失败：用 NapCat 的原始原因记录，随后走文字降级。
				logger.Sugar.Warnw("[语音输出] voice_fallback",
					"scope", "group", "voice_fallback", "adapter_rejected", "wording", result.Wording)
			}
		} else {
			logger.Sugar.Warnw("[语音输出] voice_fallback",
				"scope", "group", "voice_fallback", "driver_unsupported",
				"group", originalMsg.GroupID, "fallback", "text")
		}
	}

	// 语音没发出去时回退文字：只发干净正文，不把模型写的"(语音)"标记发给用户。
	if voiceAttempted {
		if cleaned := stripVoiceMarkers(resp.Content); cleaned != resp.Content {
			logger.Sugar.Infow("[语音输出] 回退文字已去掉语音标记",
				"group", originalMsg.GroupID,
				"original_len", len([]rune(resp.Content)), "clean_len", len([]rune(cleaned)))
			resp.Content = cleaned
		}
	}

	// 发送"正在输入"状态，让用户感知到机器人正在处理
	if err := gp.driver.SendTypingStatus(originalMsg.GroupID, originalMsg.SenderID); err != nil {
		logger.Sugar.Debugw("[GroupProcessor] 发送打字状态失败", "error", err)
	}

	textSent := false
	if resp.DisableSplit {
		replyMsg := platform.Message{
			ID:            fmt.Sprintf("%d", originalMsg.Timestamp),
			SenderID:      "lunar",
			GroupID:       originalMsg.GroupID,
			ToUserID:      privateReplyTarget(originalMsg),
			Content:       resp.Content,
			Timestamp:     originalMsg.Timestamp,
			QuoteTargetID: resp.QuoteTargetID,
		}
		applyAutoAt(&replyMsg)

		if hookResult, _ := hook.DefaultHookManager.Trigger(hook.HookSendServiceAfterBuildMsg, &replyMsg, nil); !hookResult.AllowContinue {
			logger.Info("回复消息在构建后被Hook拦截")
			return
		}
		if hookResult, _ := hook.DefaultHookManager.Trigger(hook.HookSendServiceBeforeSend, &replyMsg, nil); !hookResult.AllowContinue {
			logger.Info("回复消息在发送前被Hook拦截")
			return
		}

		if err := exit.Send(replyMsg); err != nil {
			logger.Sugar.Errorw("发送回复失败", "error", err)
		} else {
			textSent = true
			bus.DefaultBus.Publish("reply.sent", &replyMsg)
			hook.DefaultHookManager.Trigger(hook.HookSendServiceAfterSend, &replyMsg, nil)
		}
	} else {
		sentences := platform.SplitSentences(resp.Content)
		if len(sentences) == 0 {
			sentences = []string{resp.Content}
		}

		for i, sentence := range sentences {
			if sentence == "" {
				continue
			}

			replyMsg := platform.Message{
				ID:        fmt.Sprintf("%d", originalMsg.Timestamp),
				SenderID:  "lunar",
				GroupID:   originalMsg.GroupID,
				ToUserID:  privateReplyTarget(originalMsg),
				Content:   sentence,
				Timestamp: originalMsg.Timestamp,
			}
			// 引用回复只挂到整条回复的第一小句上，后续分句不重复引用
			if i == 0 {
				replyMsg.QuoteTargetID = resp.QuoteTargetID
			}
			applyAutoAt(&replyMsg)

			if hookResult, _ := hook.DefaultHookManager.Trigger(hook.HookSendServiceAfterBuildMsg, &replyMsg, nil); !hookResult.AllowContinue {
				return
			}
			if hookResult, _ := hook.DefaultHookManager.Trigger(hook.HookSendServiceBeforeSend, &replyMsg, nil); !hookResult.AllowContinue {
				return
			}

			if err := exit.Send(replyMsg); err != nil {
				logger.Sugar.Errorw("发送回复失败", "error", err)
			} else {
				textSent = true
				// 每发一小句打一条 [发出]，带序号（i+1/total）方便看出逐句进度
				sentencePreview := sentence
				if len([]rune(sentencePreview)) > 50 {
					sentencePreview = string([]rune(sentencePreview)[:50]) + "..."
				}
				logger.Sugar.Infow(fmt.Sprintf("[发出] 已将消息 '"+sentencePreview+"' 发往平台'%s'（%d/%d）", gp.driver.Name(), i+1, len(sentences)),
					"group_id", originalMsg.GroupID, "platform", gp.driver.Name(),
					"content_len", len([]rune(sentence)),
				)
				bus.DefaultBus.Publish("reply.sent", &replyMsg)
				hook.DefaultHookManager.Trigger(hook.HookSendServiceAfterSend, &replyMsg, nil)
			}

			if i < len(sentences)-1 {
				// 偶尔加入长停顿（约15%概率），模拟真人说到一半思考或被打断
				if rand.Intn(100) < 15 {
					time.Sleep(platform.SplitDelay(3000, 6000))
				} else {
					time.Sleep(platform.SplitDelay(800, 3500))
				}
			}
		}
	}

	// 语音轮降级成文字：只有文字确实发出去了才补记原文，
	// 避免"没发出去却已经进了上下文/历史"。
	if recordAfterSend && textSent {
		gp.recordVoiceReply(originalMsg, stripVoiceMarkers(resp.Content))
	}
	// 只有至少一小句真的发出去才计"已回复"；全部被 Hook/驱动拒绝时不计。
	if textSent {
		gp.notifySelfMessage(originalMsg.GroupID, resp.Content)
		metrics.RecordMessageReplied()
		recordOutboundEvent(originalMsg, originalMsg.ID, resp.Content, "text")
	}
}

// recordVoiceReply 在语音路径确定最终结果后补记历史与数据库：
// 语音条成功 -> 记统一语音格式（如 "[语音：哥哥好呀]"）；
// 降级文字 -> 记去掉"(语音)"标记的干净原文。
// 与 chat_bot 的普通文字记录同源，保证会话上下文、历史接口与落库看到的是同一份文本。
func (gp *GroupProcessor) recordVoiceReply(originalMsg platform.Message, content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	sessionID := chat.CalculateSessionID(&originalMsg)
	session, ok := chat.DefaultChatManager.GetSession(sessionID)
	if !ok {
		session = chat.DefaultChatManager.GetOrCreateSession(sessionID, originalMsg.SenderID, originalMsg.GroupID)
	}
	session.RecordBotReplySilent(content, originalMsg.GroupID, originalMsg.Platform, originalMsg.ID)
	// 已读边界以"触发这条回复的消息时间戳"为准：TTS 合成 + 发送可能耗时数十秒，
	// 期间到达的新消息不能被当成已读吞掉（否则未读分隔线会前移，漏掉真正的新消息）。
	session.MarkReplySnapshot(originalMsg.Timestamp)
}

// StartCleanup 启动群运行时淘汰。淘汰只走统一时钟，不再保留自带 ticker。
// 必须在 SetClock 之后调用。
func (gp *GroupProcessor) StartCleanup() {
	gp.cleanupOnce.Do(func() {
		if gp.clockHub == nil || gp.clockDispatcher == nil {
			logger.Sugar.Errorw("[群处理] 未接上统一时钟，群运行时淘汰不会启动")
			return
		}
		if err := gp.clockDispatcher.Register(clock.Schedule{
			ID:     "group.gc",
			Scope:  "group",
			Class:  clock.Maintenance,
			Every:  cleanupInterval,
			Reason: "group_gc",
		}); err != nil {
			logger.Sugar.Errorw("[群处理] 淘汰注册到统一时钟失败，群运行时淘汰不会启动", "error", err)
			return
		}
		gp.cleanupCh = make(chan struct{}, 1)
		gp.clockHub.Subscribe("group.gc", func(clock.Tick) {
			select {
			case gp.cleanupCh <- struct{}{}:
			default:
			}
		})
		go func() {
			for range gp.cleanupCh {
				gp.cleanupInactive()
			}
		}()
		logger.Sugar.Infow("[群处理] 淘汰检查已交给统一时钟", "interval", cleanupInterval.String())
	})
}

func (gp *GroupProcessor) cleanupInactive() {
	defer func() {
		if r := recover(); r != nil {
			logger.Sugar.Errorw("[PANIC] 群运行时淘汰崩溃，已恢复", "panic", r)
		}
	}()

	gp.mu.Lock()
	now := time.Now()
	for groupID, rt := range gp.groups {
		if now.Sub(rt.lastActive) > groupTTL && !rt.processing.Load() {
			close(rt.done)
			delete(gp.groups, groupID)
			logger.Sugar.Debugw("[群处理] 淘汰不活跃群运行时", "group_id", groupID)
		}
	}
	gp.mu.Unlock()
}

// Stats 返回当前活跃群数量与队列深度
func (gp *GroupProcessor) Stats() map[string]any {
	gp.mu.Lock()
	defer gp.mu.Unlock()

	activeCount := 0
	processingCount := 0
	totalPending := 0
	for _, rt := range gp.groups {
		activeCount++
		if rt.processing.Load() {
			processingCount++
		}
		totalPending += len(rt.pending)
		totalPending += len(rt.msgCh) // 通道中未读取的消息
	}

	return map[string]any{
		"total_groups":  len(gp.groups),
		"processing":    processingCount,
		"active_groups": activeCount,
		"queue_depth":   totalPending,
	}
}

// QueueDepth 返回所有群待处理消息总数（含通道与 pending 缓存）
func (gp *GroupProcessor) QueueDepth() int {
	gp.mu.Lock()
	defer gp.mu.Unlock()

	total := 0
	for _, rt := range gp.groups {
		total += len(rt.pending)
		total += len(rt.msgCh)
	}
	return total
}

// injectGroupNotification 往某群的会话上下文写一条系统通知（知悉用，不持久化）。
// 下一轮 Planner 构造上下文时能看到它；不唤醒、不强制 bot 开口。
// 异步下载完成/失败、插件后台任务完成，都经这里让 LLM 后续能知道状态。
func injectGroupNotification(groupID string, content string) {
	if groupID == "" {
		return
	}
	sessionID := chat.CalculateSessionIDWithInfo(&chat.SessionInfo{
		Platform: "lunar",
		GroupID:  groupID,
	})
	if session, ok := chat.DefaultChatManager.GetSession(sessionID); ok {
		session.RecordSystemNotification(content, groupID)
	}
}

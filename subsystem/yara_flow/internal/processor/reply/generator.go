package reply

import (
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/monitor"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

type ReplyGenerator struct {
	config      *config.Config
	llmProvider llm.LLMProvider
}

// weekdayCN 把星期转成中文，和规划器提示词里的写法保持一致。
func weekdayCN(d time.Weekday) string {
	switch d {
	case time.Sunday:
		return "星期日"
	case time.Monday:
		return "星期一"
	case time.Tuesday:
		return "星期二"
	case time.Wednesday:
		return "星期三"
	case time.Thursday:
		return "星期四"
	case time.Friday:
		return "星期五"
	case time.Saturday:
		return "星期六"
	}
	return ""
}

func NewReplyGenerator(cfg *config.Config, llm llm.LLMProvider) *ReplyGenerator {
	return &ReplyGenerator{
		config:      cfg,
		llmProvider: llm,
	}
}

type ReplyResult struct {
	Success bool
	Content string
	Error   error
}

func (rg *ReplyGenerator) GenerateReply(
	processedMsg *platform.ProcessedMessage,
	chatHistory string,
	chatMessages []llm.ChatMessage,
	decision *types.DecisionResult,
	contextSummary string,
	toolContext string,
	emotionalContext string,
) *ReplyResult {
	logger.Info("开始生成回复")

	if rg.llmProvider == nil {
		return &ReplyResult{
			Success: false,
			Content: "",
			Error:   fmt.Errorf("LLM provider 未初始化"),
		}
	}

	senderName := processedMsg.OriginalMessage.SenderName
	if senderName == "" {
		senderName = processedMsg.OriginalMessage.SenderID
	}
	isGroup := processedMsg.OriginalMessage.GroupID != ""

	// 场景描述（带上当前群名，让回复器知道自己在哪个群说话）
	// 用回复器专用版本：不带 search_messages 这类工具指引
	sceneDesc := config.BuildReplySceneDescription(isGroup, senderName, rg.config.Bot.Nickname, processedMsg.OriginalMessage.GroupName)

	// 当前时间（星期用中文，和规划器那侧一致；回复里也常被拿来判断周末/工作日）
	now := time.Now()
	timePrefix := fmt.Sprintf("当前时间：%s（%s）",
		now.Format("2006-01-02 15:04:05"),
		weekdayCN(now.Weekday()))

	// 参考信息只保留一个来源：Planner 用 inject_reply_context 给的精选结论优先；
	// 只有它没注入时，才把本轮成功的工具结果当兜底。两者不再同时塞进提示词。
	// 历史原因：515dfeac 起工具累积上下文会自动传给回复器，17b52e6e 又加了 inject_reply_context，
	// 结果同一次工具调用在提示词里出现两遍；这里按"精选优先、原始兜底"收敛成单通道。
	var toolResults string
	if decision == nil || decision.ReplyReference == "" {
		if toolContext != "" {
			toolResults = truncateRunes(rg.extractToolResultsOnly(toolContext), 900)
		}
	}

	// 风格
	style := config.SelectReplyStyle()

	// system prompt（仅人设，历史摘要放到时间场景之后的独立 user 消息）
	systemContent := rg.buildReplySystemPrompt()

	// 构建消息列表：system prompt + 时间场景 + 历史摘要 + 聊天记录（结构化） + 结尾指令
	messages := []llm.ChatMessage{
		{Role: "system", Content: systemContent},
	}

	// 时间 + 场景
	messages = append(messages, llm.ChatMessage{
		Role:    "user",
		Content: timePrefix + "\n" + sceneDesc,
	})

	// 对话历史摘要（聚合自带上 [对话历史摘要] 标签，紧跟时间场景、位于聊天记录之前）
	if contextSummary != "" {
		messages = append(messages, llm.ChatMessage{
			Role:    "user",
			Content: contextSummary,
		})
	}

	// 情绪上下文：语瞳当前心情档位（贴合回复语气，来自人格模块而非聊天记录）。
	// 放在聊天记录之前、与规划器所见一致，让回复文本自然体现当下状态。
	if emotionalContext != "" {
		messages = append(messages, llm.ChatMessage{
			Role:    "user",
			Content: emotionalContext,
		})
	}

	// 聊天记录与 Planner 使用同一份快照：当前消息保留在列表里（有自己的 mN），
	// 不再把末尾触发消息摘出来单独重复，避免两边视图和编号错位。
	messages = append(messages, chatMessages...)

	// 结尾：参考信息 + 决策想法 + 人设 + 回复指导 + "现在，你说："
	finalUserContent := rg.buildFinalUserContent(processedMsg, decision, toolResults, style, chatMessages)
	messages = append(messages, llm.ChatMessage{
		Role:    "user",
		Content: finalUserContent,
	})

	logger.Sugar.Debugw("[主回复模型用户消息]", "content", finalUserContent)

	// 非流式调用，一次 LLM 请求完成回复生成
	chatResp, err := rg.llmProvider.ChatEx(messages)
	if err != nil {
		logger.Sugar.Errorw("LLM调用失败", "error", err)
		return &ReplyResult{
			Success: false,
			Content: "",
			Error:   err,
		}
	}

	response := chatResp.Content
	modelName := chatResp.Model
	if modelName == "" {
		modelName = "未知模型"
	}

	reply := rg.processReply(response)
	replyPreview := logger.TruncateContent(reply, 200)
	rawPreview := logger.TruncateContent(response, 200)
	logger.Sugar.Infow("[回复] 模型: ["+modelName+"] 生成内容: "+replyPreview,
		"raw_preview", rawPreview,
		"finish_reason", chatResp.FinishReason,
		"prompt_tokens", chatResp.PromptTokens,
		"completion_tokens", chatResp.CompletionTokens,
		"tokens_per_second", fmt.Sprintf("%.1f token/s", chatResp.TokensPerSecond),
		"raw_content_len", len(response),
		"reply_len", len(reply),
	)

	// 输出被上限截断：回复可能停在半句，或思考型模型把预算全花在 reasoning 上。
	// OpenAI 兼容体系统一叫 length，Anthropic 叫 max_tokens。
	if chatResp.FinishReason == "length" || chatResp.FinishReason == "max_tokens" {
		logger.Sugar.Warnw("[回复] 输出被上限截断",
			"model", modelName,
			"finish_reason", chatResp.FinishReason,
			"completion_tokens", chatResp.CompletionTokens,
			"raw_content_len", len(response),
			"reply_len", len(reply),
		)
	}

	previewMeta := map[string]string{
		"model":           "replyer",
		"msg_id":          processedMsg.OriginalMessage.ID,
		"context_summary": contextSummary,
	}

	// 保存回复器 Prompt 预览 + 更新阶段状态
	sessID := ""
	if processedMsg.OriginalMessage.GroupID != "" {
		sessID = processedMsg.OriginalMessage.GroupID
	} else {
		sessID = processedMsg.OriginalMessage.SenderID
	}
	sessName := processedMsg.OriginalMessage.SenderName
	if sessID != processedMsg.OriginalMessage.SenderID {
		sessName = sessID
	}
	monitor.UpdateStage(sessID, sessName, "replyer", "回复器生成回复文本", "", "reply")

	promptMsgs := make([]monitor.PromptMessage, len(messages))
	for i, m := range messages {
		promptMsgs[i] = monitor.PromptMessage{Role: m.Role, Content: m.Content}
	}
	monitor.SaveDetailedPreview(sessID, monitor.CategoryReplyer, promptMsgs, response, previewMeta, &monitor.TokenUsage{
		PromptTokens:     chatResp.PromptTokens,
		CompletionTokens: chatResp.CompletionTokens,
	})

	// 持久化处理追踪，记录阶段时间线
	monitor.SaveProcessingTrace(monitor.ProcessingTrace{
		MsgID:      processedMsg.OriginalMessage.ID,
		Category:   "replyer",
		Time:       time.Now().Format("2006-01-02 15:04:05"),
		SessID:     sessID,
		StageState: "done",
		Stages: []monitor.StageEntry{
			{Stage: "replyer", Detail: "回复器完成回复生成", AgentState: "reply", Timestamp: time.Now().UnixMilli()},
		},
	})

	return &ReplyResult{
		Success: true,
		Content: reply,
		Error:   nil,
	}
}

// buildReplySystemPrompt 构建回复器的系统提示词，仅注入人设。
// 历史摘要由调用方作为独立 user 消息置于时间场景之后、聊天记录之前。
func (rg *ReplyGenerator) buildReplySystemPrompt() string {
	return config.RenderBaseIdentity()
}

// buildReplyGuide 构建回复指导，放在 user message 末尾紧贴生成点。
// 具体口径在 internal/expression 里，和心灵主动发言共用同一份——
// 长度/emoji/语气/不许复述上下文不能两个模块各写一套。
func (rg *ReplyGenerator) buildReplyGuide(style string, hasReference bool, isPrivate bool) string {
	// 长度上限来自配置：后处理会按 max_reply_len 分句/截断，提前告诉模型才能避免写到一半被硬切。
	maxLen := 500
	if rg.config != nil && rg.config.Bot.MaxReplyLen > 0 {
		maxLen = rg.config.Bot.MaxReplyLen
	}
	scene := expression.SceneReply
	if isPrivate {
		scene = expression.ScenePrivate
	}
	return expression.Guide(expression.GuideOptions{
		Scene:        scene,
		Style:        style,
		MaxLen:       maxLen,
		MaxEmoji:     -1, // 回复器保持现有口径，不额外加数量限制
		HasReference: hasReference,
	})
}

// buildReplyThought 构建"现在你要接的是哪件事"：只给事实——谁说了什么，或者要办的是哪件事。
// 不再把 Planner 的回复理由当台词下发：理由一旦念给回复器听，它就只是在复述别人的判断，
// 说出来的是"执行结论"而不是自己想到的话。Planner 指定的 TargetMessageID 仍然用来定位目标消息。
func (rg *ReplyGenerator) buildReplyThought(decision *types.DecisionResult, processedMsg *platform.ProcessedMessage, chatMessages []llm.ChatMessage) string {
	if decision == nil {
		return ""
	}

	isSystemTask := processedMsg.OriginalMessage.IsSystemEvent

	// 默认用触发消息的发送者；正文不再抄一遍——它已经在聊天记录里，抄一遍既会重复，
	// 又容易被截断成半句话（价格、数字就是这样丢的）。
	senderName := processedMsg.OriginalMessage.SenderName
	if senderName == "" {
		senderName = processedMsg.OriginalMessage.SenderID
	}
	msgContent := processedMsg.Content

	// 规划器说要做事、但本轮没真的调用工具：回复器不许替它宣称"已完成"。
	honesty := ""
	if decision.NeedsAction && !decision.DidAction {
		honesty = "\n（还没真的动手，别声称已完成；可以说“我这就去弄”，别编结果。）"
	}

	// 系统事件（跨群派活等）：这是你要去办的一件事，不是"某人现在说的一句话"，
	// 别当成别人的发言去回应，去把它办了（该说话就说话）。
	if isSystemTask {
		return fmt.Sprintf("现在有一件事需要你在群里办：%s\n（办这件事，别当群友发言去回应）%s", msgContent, honesty)
	}

	// 规划器点名了要回的那条：把"哪一条"明确告诉回复器。
	// 必须把正文一起交出去：只给编号时，模型得在几十行记录里自己定位，最容易把
	// "[回复 X：…，说：]" 里的旧引用当成"要接的那句"整段抄出去（11-03 18:38 那两条
	// 一模一样的回复就是抄了引用段）。正文先剥掉引用段，只留对方真正说的那句话。
	if decision.TargetMessageID != "" {
		if foundSender, foundContent := rg.findMessageByID(decision.TargetMessageID, chatMessages); foundSender != "" {
			if body := stripQuotePrefix(foundContent); body != "" {
				return fmt.Sprintf("你想回复的是 %s 在 %s 说的那句：%s\n（接这句，别原样念回去；旧引用不算。）这轮只接这一条。%s",
					foundSender, decision.TargetMessageID, body, honesty)
			}
		}
	}

	// 没点名目标：当前消息就在聊天记录最后一条，带自己的 mN。正文同样要交出去。
	if id, sender, body := lastChatMessage(chatMessages); id != "" {
		if body = stripQuotePrefix(body); body != "" {
			return fmt.Sprintf("现在你要接的是 %s（%s刚说的）：%s\n（接这句，别原样念回去；旧引用不算。）%s",
				id, sender, body, honesty)
		}
		return fmt.Sprintf("现在你要接的是 %s（%s刚说的，见上面的聊天记录）。%s", id, sender, honesty)
	}
	return fmt.Sprintf("现在你要接的是最后一条：%s刚说的（见上面的聊天记录）。%s", senderName, honesty)
}

// lastChatMessage 从聊天记录最后一条里取出 [mN] 短ID、发送者和正文，供回复器按编号引用当前消息。
func lastChatMessage(chatMessages []llm.ChatMessage) (id, senderName, body string) {
	for i := len(chatMessages) - 1; i >= 0; i-- {
		if chatMessages[i].Role == "system" {
			continue
		}
		if cid, csender, cbody := parseChatLine(chatMessages[i].Content); cid != "" {
			return cid, csender, cbody
		}
	}
	return "", "", ""
}

// ParseChatLine 解析聊天记录行 "[mN] 15:04:05, 发送者: 消息内容"，供其他模块复用。
func ParseChatLine(line string) (id, senderName, body string) {
	return parseChatLine(line)
}

// LastChatLine 返回最后一条可解析聊天记录的短 ID、发送者和正文。
func LastChatLine(chatMessages []llm.ChatMessage) (id, senderName, body string) {
	return lastChatMessage(chatMessages)
}

// parseChatLine 解析聊天记录行 "[mN] 15:04:05, 发送者: 消息内容"，
// 返回短ID、发送者和正文；不是这种格式时返回空ID。
func parseChatLine(line string) (id, senderName, body string) {
	content := strings.TrimSpace(line)
	if !strings.HasPrefix(content, "[") {
		return "", "", ""
	}
	end := strings.Index(content, "]")
	if end < 0 {
		return "", "", ""
	}
	id = content[1:end]
	// 兼容 "[m16, 回复m3]" 这种带回复标记的编号
	if cut := strings.IndexAny(id, ", "); cut >= 0 {
		id = id[:cut]
	}
	if !strings.HasPrefix(id, "m") {
		return "", "", ""
	}
	rest := strings.TrimSpace(content[end+1:])
	if idx := strings.Index(rest, ", "); idx != -1 {
		rest = rest[idx+2:]
	}
	if idx := strings.Index(rest, ": "); idx != -1 {
		return id, rest[:idx], rest[idx+2:]
	}
	return id, "", rest
}

// stripQuotePrefix 逐层剥掉开头的引用段 "[回复 X：…，说：]"：
// 引用段往往比对方真正说的那句还长，排在正文前面，弱模型会把它当成"要接的那句"整段抄出去。
// 只剥前缀、不动正文中间的内容；剥完为空（整条都是引用）时退回原文，避免产出空正文。
func stripQuotePrefix(text string) string {
	original := strings.TrimSpace(text)
	s := original
	for strings.HasPrefix(s, "[回复") {
		depth, end := 0, -1
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 { // 括号不配对，别再剥
			break
		}
		s = strings.TrimSpace(s[end+1:])
	}
	if s == "" {
		return original
	}
	// 聊天记录里引用段后面常跟「，说：」，属于格式残留，不是正文。
	s = strings.TrimSpace(s)
	for _, prefix := range []string{"，说：", ", 说：", "：", ":"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
			break
		}
	}
	if s == "" {
		return original
	}
	return s
}

// findMessageByID 在聊天消息列表中按短ID（如 "m3"）查找目标消息，返回发送者名字和纯文本内容。
// 聊天消息格式为 "[m3] 15:04:05, 发送者: 消息内容"，短ID前缀如 "[m3]"。
func (rg *ReplyGenerator) findMessageByID(targetID string, chatMessages []llm.ChatMessage) (senderName string, content string) {
	for _, msg := range chatMessages {
		if cid, csender, cbody := parseChatLine(msg.Content); cid != "" && cid == targetID {
			return csender, cbody
		}
	}
	return "", ""
}

// selfAppearanceKeywords 触发"附带外貌描述"的话题关键词。
// 只匹配明确在问瞳瞳自己长相/形象的表达，不包含"图片/照片"这种泛化的词，
// 否则别人转发任意图片都会把外貌描述塞进人设。
var selfAppearanceKeywords = []string{
	"长相", "外貌", "长什么样", "长啥样", "自拍", "头像", "立绘", "自画像",
	"你的照片", "你的图片", "你的脸", "你的头发", "你的样子",
	"是你吗", "是不是你", "像你", "你本人", "这是你", "这就是你",
	"画你", "发色", "瞳色",
}

// shouldIncludeSelfAppearance 判断当前回复是否需要外貌描述：
// 1) 本轮 Planner 调过 describe_image 的 check_self（判断是不是自己）；
// 2) 当前消息在聊长相、自拍、图片、认人等话题。
func shouldIncludeSelfAppearance(msg *platform.ProcessedMessage, decision *types.DecisionResult) bool {
	if decision != nil && decision.SelfCheckUsed {
		return true
	}
	if msg == nil {
		return false
	}
	content := msg.Content
	for _, kw := range selfAppearanceKeywords {
		if strings.Contains(content, kw) {
			return true
		}
	}
	return false
}

// buildFinalUserContent 构建最终用户消息内容。
// 顺序：参考信息 → 你要接的事 → 外貌（只在聊到长相时） → 回复指导 → 现在，你说：
// 人设正文已经进 system，这里不再重复，免得身份被当成最后一条待办。
func (rg *ReplyGenerator) buildFinalUserContent(processedMsg *platform.ProcessedMessage, decision *types.DecisionResult, toolResults string, style string, chatMessages []llm.ChatMessage) string {

	// 构建回复指导（风格 + 一句要求）；有没有参考信息决定要不要提"参考信息"那句
	hasReference := toolResults != "" || (decision != nil && decision.ReplyReference != "")
	replyGuide := rg.buildReplyGuide(style, hasReference, processedMsg != nil && processedMsg.OriginalMessage.GroupID == "")

	// 消息起点（现在你要接的是哪件事）
	decisionThought := rg.buildReplyThought(decision, processedMsg, chatMessages)

	var parts []string

	// 参考信息只取一个来源：Planner 精选（ReplyReference）优先，原始工具结果只在没精选时兜底。
	var refInfo []string
	if decision != nil && decision.ReplyReference != "" {
		refInfo = append(refInfo, decision.ReplyReference)
	} else if toolResults != "" {
		refInfo = append(refInfo, toolResults)
	}
	if len(refInfo) > 0 {
		parts = append(parts, "【参考信息】\n"+strings.Join(refInfo, "\n\n"))
	}

	// 决策想法（只保留事实，不含 Planner 的理由）
	if decisionThought != "" {
		parts = append(parts, decisionThought)
	}

	// 外貌描述：只在聊到长相/自拍/图片，或本轮判断过"是不是自己"时才带
	if shouldIncludeSelfAppearance(processedMsg, decision) {
		if appearance := config.RenderSelfAppearance(); appearance != "" {
			parts = append(parts, appearance)
		}
	}

	// 回复指导
	if replyGuide != "" {
		parts = append(parts, replyGuide)
	}

	// 底部回复引导
	parts = append(parts, "现在，你说：")

	return strings.Join(parts, "\n\n")
}

// extractToolResultsOnly 从累积上下文中提取成功的工具执行结果，过滤失败和基础上下文
func (rg *ReplyGenerator) extractToolResultsOnly(accumulatedCtx string) string {
	if accumulatedCtx == "" {
		return ""
	}

	// 按 "—— 第" 分割，提取工具结果段
	// FC 累积上下文格式：基础上下文 + "\n—— 第N轮工具执行结果 ——\n结果内容"
	lines := strings.Split(accumulatedCtx, "\n")
	var resultLines []string
	inToolSection := false
	currentToolResult := strings.Builder{}

	for _, line := range lines {
		// 检测工具结果段开始
		if strings.Contains(line, "—— 第") && strings.Contains(line, "轮") && strings.Contains(line, "工具执行结果") {
			// 保存上一个工具段（如果有效）
			if currentToolResult.Len() > 0 {
				resultLines = append(resultLines, currentToolResult.String())
				currentToolResult.Reset()
			}
			inToolSection = true
			currentToolResult.WriteString(line)
			currentToolResult.WriteString("\n")
			continue
		}
		// 跳过非工具段内容（基础上下文）
		if !inToolSection {
			continue
		}
		// 收集工具段内容
		currentToolResult.WriteString(line)
		currentToolResult.WriteString("\n")
	}

	// 保存最后一个工具段
	if currentToolResult.Len() > 0 {
		resultLines = append(resultLines, currentToolResult.String())
	}

	// 失败的工具也要告诉回复器：以前整段过滤掉，回复器不知道工具挂了，
	// 就会照着"本来想查到的东西"编一句成功。错误细节不铺开，只留工具名和第一行原因。
	var failedResults []string
	for _, section := range resultLines {
		failedResults = append(failedResults, compactToolFailures(section)...)
	}

	// 过滤掉失败的工具结果（只统计成功查到的信息）
	var validResults []string
	for _, section := range resultLines {
		// 跳过包含失败标记的工具结果（如 "[失败]"、"[失败]:" 等格式）
		// 注意：实际格式是 "- tool_name [失败]: error"，不是 "失败:"，所以用 "[失败]" 匹配
		if strings.Contains(section, "[失败]") || strings.Contains(section, "错误:") {
			continue
		}
		// send_voice 的结果只是"语音已就绪/长度上限"这类投递方式说明，不是可引用的
		// 查到的信息；回灌给回复器只会被当成台词或指令（线上出现过它被念出来）。
		section = dropToolResultLines(section, "send_voice")
		if section == "" {
			continue
		}
		validResults = append(validResults, section)
	}

	if len(validResults) == 0 && len(failedResults) == 0 {
		return ""
	}
	var b strings.Builder
	if len(failedResults) > 0 {
		b.WriteString("没成功的工具（不要把它们当成查到的结果，也不要声称已经办成；必要时如实说没查到）：\n")
		b.WriteString(strings.Join(failedResults, "\n"))
		b.WriteString("\n\n")
	}
	if len(validResults) > 0 {
		b.WriteString("查到的信息：\n")
		b.WriteString(strings.Join(validResults, "\n"))
	}
	return strings.TrimSpace(b.String())
}

// compactToolFailures 从一段工具结果里摘出失败项，只留工具名和第一行原因。
func compactToolFailures(section string) []string {
	var out []string
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "——") {
			continue
		}
		if !strings.Contains(line, "[失败]") && !strings.Contains(line, "错误:") {
			continue
		}
		line = strings.TrimPrefix(line, "· ")
		out = append(out, "- "+truncateRunes(line, 120))
	}
	return out
}

// dropToolResultLines 删掉工具结果段内指定工具的行（格式 `· 工具名: 内容`）；
// 删完只剩段标题时返回空串，让调用方整段丢弃。
func dropToolResultLines(section, toolName string) string {
	prefix := "· " + toolName + ":"
	var kept []string
	contentLines := 0
	for _, line := range strings.Split(strings.TrimSpace(section), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			continue
		}
		if strings.TrimSpace(line) != "" && strings.HasPrefix(strings.TrimSpace(line), "· ") {
			contentLines++
		}
		kept = append(kept, line)
	}
	// contentLines 只数段标题之外的行：为 0 说明这个工具是段内唯一结果，整段丢弃。
	if contentLines == 0 {
		return ""
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// ProcessReply 对外暴露回复后处理，供私聊内核直接使用同一套清洗规则。
func (rg *ReplyGenerator) ProcessReply(response string) string {
	return rg.processReply(response)
}

// processReply 后处理 LLM 回复：与心灵主动发言共用 expression.Clean。
func (rg *ReplyGenerator) processReply(response string) string {
	maxLen := 500
	nickname := ""
	if rg.config != nil {
		if rg.config.Bot.MaxReplyLen > 0 {
			maxLen = rg.config.Bot.MaxReplyLen
		}
		nickname = rg.config.Bot.Nickname
	}

	reply, degenerate := expression.Clean(response, expression.CleanOptions{
		MaxLen:       maxLen,
		MaxSentences: expression.DefaultMaxSentences,
		Nickname:     nickname,
	})
	if degenerate {
		logger.Sugar.Warnw("[回复] 检测到退化复读输出，丢弃本次回复",
			"raw_len", len([]rune(response)), "preview", logger.TruncateContent(response, 80))
		return ""
	}
	return reply
}

// truncateRunes 按字符数截断文本，保留首尾：结尾常放结论、价格和单位，不能只砍尾。
func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	const sep = "…"
	cap := maxLen - len([]rune(sep))
	if cap <= 0 {
		return string(runes[:maxLen])
	}
	head := cap / 2
	tail := cap - head
	return string(runes[:head]) + sep + string(runes[len(runes)-tail:])
}

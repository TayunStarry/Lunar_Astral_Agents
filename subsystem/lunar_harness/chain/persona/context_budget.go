package persona

// context_budget.go 人格上下文的容量治理。
//
// 治理顺序固定，成本从低到高：
//  1. 清除人格上下文里的工具回执（工具调用与结果只服务于当时那一轮，不必长期占窗口）；
//  2. 如果仍然紧张，提前把最早的一段历史交给轮转管线压缩并写入远期记忆；
//  3. 如果紧张的原因是一条超长的用户消息，就单独处理它：优先把完整原文存成文本
//     文件并登记资源句柄，窗口里只留开头 + 句柄；存文件失败时退化为「开头 + 结尾，
//     中间省略」。
//
// 预算按字符近似 token（中文约 1 字 1 token）。系统提示词计入压力判断，
// 但不属于可裁剪对象；工具声明的开销另占一部分上下文，所以正文预算留了余量。

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

// contextArchiveTextHook 把一条超长正文写入文本文件并返回资源句柄。
// 测试替换为确定性桩；生产默认写进 documents/对话原文/ 并交给资源库登记。
var contextArchiveTextHook = archiveTextToDocuments

// prepareContext 在写入新消息或发起模型请求前治理一次窗口。
//
// incoming 为即将写入的新消息；从 run 调用时传 nil，表示只治理已有历史。
func (builder *ModelBuilder) prepareContext(incoming *PostMessage) {
	limit := builder.ContextLimit
	if limit <= 0 {
		limit = maxCacheMessages
	}
	if !builder.contextPressure(limit, incoming) {
		return
	}

	// 1. 工具回执：新用户消息到来（或请求前治理）时，上一轮已经结束，可以整段清掉；
	// 工具循环内部写入时（incoming 不是用户消息），只清最后一次用户消息之前的回执，
	// 当前这一轮的调用与结果必须原样保留。
	activeTurn := incoming == nil || incoming.Role != RoleUser
	if dropped := builder.dropToolReceipts(activeTurn); dropped > 0 {
		logger.Info(lunarCoreModule, "[上下文] 已清除 %d 条工具回执", dropped)
	}
	if !builder.contextPressure(limit, incoming) {
		return
	}

	// 2. 超长用户消息：一条消息就撑满窗口时，先把它压缩成「开头 + 句柄」。
	if shrunk := builder.shrinkOversizedUserMessages(incoming); shrunk > 0 {
		logger.Info(lunarCoreModule, "[上下文] 已压缩 %d 条超长用户消息", shrunk)
	}
	if !builder.contextPressure(limit, incoming) {
		return
	}

	// 3. 仍然紧张：提前把最早的历史交给轮转管线，腾出预算。
	for attempt := 0; attempt < 8; attempt++ {
		cut := builder.windowCutForBudget(limit, incoming)
		if cut <= 0 {
			break
		}
		discarded := archiveableMessages(builder.Messages[:cut])
		builder.Messages = append([]PostMessage{}, builder.Messages[cut:]...)
		if builder.ArchiveDiscarded && len(discarded) > 0 {
			stampArchivedTimes(discarded)
			enqueueRotation(discarded)
			dropCachedBefore(builder.Messages)
		}
		logger.Info(lunarCoreModule, "[上下文] 预算紧张，提前轮转 %d 条历史", len(discarded))
		if !builder.contextPressure(limit, incoming) {
			return
		}
	}
	logger.Warn(lunarCoreModule, "[上下文] 已尽量压缩，窗口仍然偏大（%d 条 / %d 字）",
		len(builder.Messages), builder.contextRunes())
}

// contextPressure 判断窗口是否濒临或已经超出可用长度。
func (builder *ModelBuilder) contextPressure(limit int, incoming *PostMessage) bool {
	if len(builder.Messages) >= limit {
		return true
	}
	total := builder.contextRunes()
	if incoming != nil {
		total += messageRunes(*incoming)
	}
	return total >= builder.contextSoftRunes()
}

// contextRunes 当前窗口正文的近似长度（系统提示词、顶部摘要、历史与运行时状态）。
func (builder *ModelBuilder) contextRunes() int {
	total := len([]rune(builder.SystemPrompt)) + len([]rune(builder.rotationSummaryText()))
	for _, message := range builder.Messages {
		total += messageRunes(message)
	}
	for _, message := range builder.RuntimeMessages {
		total += messageRunes(message)
	}
	return total
}

// contextSoftRunes 触发治理的软阈值。
func (builder *ModelBuilder) contextSoftRunes() int {
	return builder.contextRuneBudget() * contextRuneSoftPercent / 100
}

// contextRuneBudget 可用字符预算；0 时取默认值。
func (builder *ModelBuilder) contextRuneBudget() int {
	if builder.ContextRuneBudget > 0 {
		return builder.ContextRuneBudget
	}
	return contextRuneBudget
}

// contextKeepRunes 一次治理后希望保留的正文长度。
func (builder *ModelBuilder) contextKeepRunes() int {
	return builder.contextRuneBudget() * contextKeepPercent / 100
}

// dropToolReceipts 清除工具回执，返回移除的消息条数。
//
// activeTurn 为 true 时保留最后一次用户消息之后的调用与结果（当前轮仍在用）；
// 为 false 时连上一轮工具栏一起清掉。
func (builder *ModelBuilder) dropToolReceipts(activeTurn bool) int {
	boundary := len(builder.Messages)
	if activeTurn {
		for i := len(builder.Messages) - 1; i >= 0; i-- {
			if builder.Messages[i].Role == RoleUser {
				boundary = i
				break
			}
		}
	}
	out := make([]PostMessage, 0, len(builder.Messages))
	dropped := 0
	for index, message := range builder.Messages {
		if index > boundary {
			out = append(out, message)
			continue
		}
		if message.Role == RoleTool {
			dropped++
			continue
		}
		if message.Role == RoleAssistant && len(message.ToolCalls) > 0 {
			// 调用消息的正文可能仍有价值，只去掉调用本身。
			message.ToolCalls = nil
			if strings.TrimSpace(messageText(message)) == "" {
				dropped++
				continue
			}
		}
		out = append(out, message)
	}
	builder.Messages = out
	return dropped
}

// shrinkOversizedUserMessages 把超长用户消息压成「开头 + 句柄」或「开头 + 结尾」。
func (builder *ModelBuilder) shrinkOversizedUserMessages(incoming *PostMessage) int {
	shrunk := 0
	for index := range builder.Messages {
		message := &builder.Messages[index]
		if !shrinkableUserMessage(*message) {
			continue
		}
		if shrinkUserMessage(message) {
			shrunk++
		}
	}
	if incoming != nil && shrinkableUserMessage(*incoming) && shrinkUserMessage(incoming) {
		shrunk++
	}
	return shrunk
}

// shrinkableUserMessage 只处理文本形态、非运行时、超过单条阈值的用户消息。
func shrinkableUserMessage(message PostMessage) bool {
	if message.Role != RoleUser || message.ContextOnly {
		return false
	}
	return len([]rune(userMessageText(message))) > userMessageOversizeRunes
}

// userMessageText 取用户消息里的纯文本部分（多模态消息忽略图片句柄）。
func userMessageText(message PostMessage) string {
	if text, ok := message.Content.(string); ok {
		return text
	}
	parts := make([]string, 0)
	for _, item := range asItems(message.Content) {
		if item.Type == ContentText && strings.TrimSpace(item.Text) != "" {
			parts = append(parts, item.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// shrinkUserMessage 优先把完整原文存档并保留句柄，存文件失败时退化为头尾截断。
func shrinkUserMessage(message *PostMessage) bool {
	text := userMessageText(*message)
	runes := []rune(text)
	if len(runes) <= userMessageOversizeRunes {
		return false
	}
	head := strings.TrimSpace(string(runes[:oversizedHeadRunes]))
	handle, err := contextArchiveTextHook(text, message.Timestamp)
	if err == nil && strings.TrimSpace(handle) != "" {
		replaceUserMessageText(message, fmt.Sprintf("%s\n\n……（中间省略；完整原文已存档为 %s，需要时可读取该文件）", head, handle))
		logger.Info(lunarCoreModule, "[上下文] 超长消息（%d 字）已存档为 %s", len(runes), handle)
		return true
	}
	logger.Warn(lunarCoreModule, "[上下文] 超长消息存档失败，退化为头尾保留: %v", err)
	replaceUserMessageText(message, truncateHeadTail(text, oversizedHeadRunes, oversizedTailRunes))
	return true
}

// replaceUserMessageText 只替换文本部分；多模态消息里的图片项原样保留。
func replaceUserMessageText(message *PostMessage, text string) {
	if _, ok := message.Content.(string); ok {
		message.Content = text
		return
	}
	items := asItems(message.Content)
	out := make([]ContentItem, 0, len(items)+1)
	inserted := false
	for _, item := range items {
		if item.Type != ContentText {
			out = append(out, item)
			continue
		}
		if inserted {
			continue
		}
		item.Text = text
		out = append(out, item)
		inserted = true
	}
	if !inserted {
		out = append([]ContentItem{{Type: ContentText, Text: text}}, out...)
	}
	message.Content = out
}

// truncateHeadTail 保留开头与结尾，中间以省略号代替。
func truncateHeadTail(text string, head, tail int) string {
	runes := []rune(text)
	if len(runes) <= head+tail {
		return text
	}
	return strings.TrimSpace(string(runes[:head])) + "\n……（中间省略）……\n" + strings.TrimSpace(string(runes[len(runes)-tail:]))
}

// windowCutForBudget 计算为了回到预算内需要移除的历史前缀长度。
func (builder *ModelBuilder) windowCutForBudget(limit int, incoming *PostMessage) int {
	keepCount := limit - archiveBatch(limit)
	if keepCount < 1 {
		keepCount = 1
	}
	remaining := 0
	for _, message := range builder.Messages {
		remaining += messageRunes(message)
	}
	if incoming != nil {
		remaining += messageRunes(*incoming)
	}
	cut := -1
	for index := 0; index <= len(builder.Messages); index++ {
		if index > 0 {
			remaining -= messageRunes(builder.Messages[index-1])
		}
		if remaining <= builder.contextKeepRunes() && len(builder.Messages)-index <= keepCount {
			cut = index
			break
		}
	}
	if cut < 0 {
		cut = len(builder.Messages) - keepCount
		if cut < 1 {
			cut = 1
		}
	}
	if cut >= len(builder.Messages) {
		cut = len(builder.Messages) - 1
	}
	if cut <= 0 {
		return 0
	}
	aligned := trimWindow(builder.Messages, cut)
	if aligned <= 0 || aligned >= len(builder.Messages) {
		return cut
	}
	return aligned
}

// messageRunes 单条消息的近似长度：正文、工具参数与句柄都算在内。
func messageRunes(message PostMessage) int {
	total := 0
	if text, ok := message.Content.(string); ok {
		total += len([]rune(text))
	}
	for _, item := range asItems(message.Content) {
		total += len([]rune(item.Text)) + len([]rune(item.ResourceHandle))
	}
	for _, call := range message.ToolCalls {
		total += len([]rune(call.Function.Name)) + len([]rune(call.Function.Arguments))
	}
	return total
}

// archiveTextToDocuments 把完整原文写进内容仓库的 documents/对话原文/ 下。
//
// 文件名取内容哈希，重复写同一段文字会稳定命中同一个实体与句柄；
// 写入走 persistence，资源库会自动登记句柄。
func archiveTextToDocuments(content string, timestamp int64) (string, error) {
	if strings.TrimSpace(config.LocalDir) == "" {
		return "", fmt.Errorf("本地数据目录不可用")
	}
	sum := sha256.Sum256([]byte(content))
	day := time.Unix(timestamp, 0)
	if timestamp <= 0 {
		day = time.Now()
	}
	rel := filepath.ToSlash(filepath.Join("documents", "对话原文", day.Format("20060102"), hex.EncodeToString(sum[:6])+".txt"))
	saved, err := persistence.SaveFileEx(rel, persistence.SaveOptions{Overwrite: true}, strings.NewReader(content))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(saved.Handle) == "" {
		return "", fmt.Errorf("文本已写入但未取得资源句柄")
	}
	return saved.Handle, nil
}

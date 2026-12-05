package persona

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// writeMessage 写入消息（文本或多模态内容）
//
// Source 为宿主侧来源标记：愿望到期触发的上下文只进入模型上下文，
// 不写入前端可见的对话缓存，避免「系统内部提醒」以用户气泡出现在聊天界面。
//
// 消息只进入本回合缓冲 turnContext，不回填统一未读队列：
// 未读队列在 pullContext 时已整体取走，回填会让提前返回的分支（如点名琉璃）
// 在下个 Tick 再次处理同一批消息，形成自启动式的重复应答。
func writeMessage(message PostMessage) {
	message.Content = normalizeIncomingContent(message.Content)
	if message.Role == RoleUser {
		if message.ID == "" {
			message.ID = newID()
		}
		// 空闲唤醒与人格转发只是调度状态：不写前端记录，也不参与用户发言统计。
		if !isInternalSource(message.Source) {
			// 入队时可能已经写入过同一 ID 的记录（含即时广播），这里按 ID 去重
			appendUserRecord(buildUserRecordWithID(message.ID, message.Content))
			rememberUserUtterance(message.Content)
		}
	}
	unreadMu.Lock()
	turnContext = append(turnContext, message)
	unreadMu.Unlock()
}

// normalizeIncomingContent 把宿主下发的消息内容统一归一为「字符串」或「[]ContentItem」
//
// 各入口原始类型并不一致：QQ 桥接是 []map[string]any，HTTP 入口是 []any，
// 内部构造是 []ContentItem。这里统一成内容项数组，后续的图片赋签、媒体入库、
// 窗口降级才有共同的操作对象。
func normalizeIncomingContent(content any) any {
	if content == nil {
		return ""
	}
	if text, ok := content.(string); ok {
		return text
	}
	if object, ok := content.(map[string]any); ok {
		if kind, _ := object["type"].(string); kind == ContentText {
			if text, ok := object["text"].(string); ok {
				return text
			}
		}
	}
	if items := asItems(content); len(items) > 0 {
		return items
	}
	return content
}

// updatePreviousMemories 用本轮用户消息构建三段 RAG。
func updatePreviousMemories(persona string) {
	unreadMu.Lock()
	pending := append([]PostMessage(nil), turnContext...)
	unreadMu.Unlock()
	userMessages := make([]string, 0)
	for _, message := range pending {
		if message.Role != RoleUser || isInternalSource(message.Source) {
			continue
		}
		text := strings.TrimSpace(messageText(message))
		if text == "" || isDueWishNotice(text) {
			continue
		}
		userMessages = append(userMessages, text)
	}
	// RAG 上下文：唯一检索入口，按本轮应答人格与用户消息召回三段记忆。
	applyRag(persona, userMessages)
}

// persistPendingMemories 把本轮被挤出近期窗口的消息写入记忆库。
//
// 在回合末调用：淘汰发生时同一轮就落库，不再等下一轮开始。
func persistPendingMemories() {
	if memorizerRole == nil {
		return
	}
	memorizerRole.persistUnreadRecords()
}

// normalizeToolImage 把工具返回的图片统一转换为视觉读取引用
//
// 工具（截图者等）天然产出 base64 data URI，尺寸可能大于视觉上限；直接放进
// 上下文会被出站闸门拦截。这里先入库拿句柄，再按人格回合形态（视觉读取端点）
// 生成引用，模型看到的永远是受约束的副本。
func normalizeToolImage(image string) string {
	if image == "" {
		return ""
	}
	if isFileReadReference(image) {
		return image
	}
	admitted := admitImageDataURI(image, imageNameFor(image, resource.KindImage, ""), resource.KindImage)
	if admitted == nil || admitted.Handle == "" || admitted.BlobPath == "" {
		logger.Warn(lunarCoreModule, "[工具调用] 工具图片入库失败，已丢弃该图")
		return ""
	}
	return visionReference(admitted.Handle, admitted.BlobPath)
}

// joinAckParts 按固定顺序（开场 → 动作 → 收尾）丢掉空段，用连接词拼接，再偶尔补一个句尾语气。
// 不做乱序：三段各司其职，位置固定后每次拼装都可预期，读起来也不会前言不搭后语。
func joinAckParts(parts []string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	lastRune := func(value string) rune {
		runes := []rune(value)
		return runes[len(runes)-1]
	}
	joiner := func(current string) string {
		if strings.ContainsRune("，。！？～、", lastRune(current)) {
			return ""
		}
		return pickAckText([]string{"，", "，", "，", "，", "～", " ", ""})
	}
	text := kept[0]
	for _, part := range kept[1:] {
		text += joiner(text) + part
	}
	// 结尾已带语气词（哈/啦/呀…）就不再补，避免拼出「稍等哈哈」这种重复
	if !strings.ContainsRune("，。！？～、哈啦呀呢哦嘛吧", lastRune(text)) {
		text += pickAckText([]string{"", "", "", "", "", "～", "。", "哈"})
	}
	return text
}

// pickAckText 从候选集中随机取一条，空集合返回空串
func pickAckText(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[randomFloor(0, len(items)-1)]
}

// synthesizeSpeechImpl 语音合成实现（没有任何 TTS 消费方时返回空串）
func synthesizeSpeechImpl(text string) string {
	if !ttsConsumerOnline() {
		return ""
	}
	audio, err := synthesizeText(PersonaLunar, text)
	if err != nil {
		logger.Warn(lunarCoreModule, "TTS合成失败: %v", err)
		return ""
	}
	return audio
}

package tool

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/config"
	"YaraFlow/internal/emoji"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/outbound"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/webui"
)

// emojiCommonEmotions 表情包只从日常口语里的常见情绪里挑。
// 候选收敛的用意：标签匹配是按情绪词做的，放任模型自造「破防」「绷不住」这类冷门词，
// 很容易命中同样冷门的 VLM 标签，最后发出去一张群里没人这么用的表情。
var emojiCommonEmotions = []string{
	"开心", "笑", "无语", "生气", "委屈", "难过", "害羞",
	"惊讶", "疑惑", "敷衍", "赞同", "安慰", "撒娇", "无奈",
}

func (r *BuiltinToolRegistry) registerSendEmoji() {
	r.addTool("send_emoji", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "send_emoji",
			Description: "发送表情包。只在情绪明确、和当前话题贴合时用；它是补充语气，不能代替文字回复。\n" +
				"emotion 用常见的日常情绪词（如开心、无语、生气、委屈），不要自造冷门词。\n" +
				"一轮最多发一张，不要连着发；对方只是发了表情、或你自己情绪不明显时，不发。",
			Parameters: []config.ToolParamData{
				{
					Name:        "emotion",
					Type:        "string",
					Description: "想表达的情绪，从常见日常情绪里选一个，如开心、无语、生气、委屈、害羞、惊讶",
					Required:    true,
					Enum:        emojiCommonEmotions,
				},
				{
					Name:        "context_hint",
					Type:        "string",
					Description: "语境提示，帮助更精准匹配表情包，如'回应'、'吐槽'、'疑问'",
					Required:    false,
				},
			},
			Visibility: "visible",
			ToolType:   "core",
		},
		Handler: r.handleSendEmoji,
	})
}

func (r *BuiltinToolRegistry) handleSendEmoji(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	if emoji.DefaultEmojiManager == nil {
		logger.Sugar.Warn("[send_emoji] 表情包管理器未初始化")
		return "表情包系统未就绪", nil
	}
	emotion, _ := args["emotion"].(string)
	contextHint, _ := args["context_hint"].(string)
	emotion = strings.TrimSpace(emotion)
	contextHint = strings.TrimSpace(contextHint)

	// 不给情绪就不发：以前这里会随机补一张，结果"没匹配到"反而发出去一张更不搭的表情。
	if emotion == "" && contextHint == "" {
		return "要说明想表达的情绪才发表情。", nil
	}

	var targetEmoji *emoji.EmojiInfo
	if contextHint != "" {
		targetEmoji = emoji.DefaultEmojiManager.GetEmojiByEmotionAndContext(emotion, contextHint)
	} else {
		targetEmoji = emoji.DefaultEmojiManager.GetEmojiByEmotion(emotion)
	}

	// 没有贴合表情就不发。随机兜底会把"没匹配到"变成"发了一张不相干的图"，
	// 这也正是冷门表情流到群里的主要通道；宁可这次不发，也不硬凑。
	if targetEmoji == nil {
		logger.Sugar.Infow("[send_emoji] 没有匹配到合适的表情，跳过发送",
			"emotion", emotion, "context", contextHint)
		return fmt.Sprintf("表情库里没有贴合「%s」的表情，这次先不发。", emotion), nil
	}

	tag := strings.Join(targetEmoji.Emotions, ",")
	if tag == "" {
		tag = "表情包"
	}
	if _, ok := localChatScope(ctx); ok {
		if ctx.LocalEmojiSink != nil {
			ctx.LocalEmojiSink(targetEmoji.Hash, tag)
		}
		logger.Sugar.Infow("[send_emoji] 本地私聊已准备表情",
			"emotion", emotion, "context", contextHint, "hash", targetEmoji.Hash[:8])
		return fmt.Sprintf("已准备表情包 [%s]，会随本轮回复呈现给用户。", tag), nil
	}
	if platform.DefaultPlatformDriver == nil {
		logger.Sugar.Warn("[send_emoji] 平台驱动器未初始化")
		return "平台驱动器未就绪", nil
	}

	data, err := os.ReadFile(targetEmoji.FullPath)
	if err != nil {
		logger.Sugar.Warnw("[send_emoji] 读取文件失败", "error", err)
		return fmt.Sprintf("读取表情文件失败: %v", err), nil
	}

	base64Data := base64.StdEncoding.EncodeToString(data)
	if err := outbound.New(platform.DefaultPlatformDriver).SendImageTo(ctx.GroupID, ctx.UserID, []string{base64Data}, 1); err != nil {
		logger.Sugar.Warnw("[send_emoji] 发送失败", "error", err)
		return fmt.Sprintf("发送表情包失败: %v", err), nil
	}

	// 用短情绪标签构建 [表情包：标签] 格式，而非 VLM 长描述
	emojiTag := fmt.Sprintf("[表情包：%s]", tag)
	logger.Sugar.Infow("[消息发送] 已将表情包 '"+emojiTag+"' 发往平台'"+platform.DefaultPlatformDriver.Name()+"'",
		"group_id", ctx.GroupID,
		"emotion", emotion, "context", contextHint,
		"hash", targetEmoji.Hash[:8])

	// 记录到聊天历史并持久化（统一发送接口：日志+聊天历史+数据库）
	msgID := platform.GenerateMessageID()
	botQQ := ""
	if session, ok := chat.DefaultChatManager.GetSession(ctx.SessionID); ok {
		// 用静默版记录到历史/持久化：真正的发送日志已在上方输出，避免再打一条误导性的 [发出]。
		// 平台取实际发送的 driver（不能用硬编码 lunar，否则会出现"发往 lunar"的假日志）。
		session.RecordBotReplySilent(emojiTag, ctx.GroupID, platform.DefaultPlatformDriver.Name())
		botQQ, _ = session.GetBotIdentity()
	}

	// 推送到消息监控 SSE 流
	webui.PushMessageStatus(webui.MessageStatusEvent{
		Type:     "emoji_sent",
		MsgID:    msgID,
		Content:  emojiTag,
		GroupID:  ctx.GroupID,
		SenderID: botQQ,
	})

	return fmt.Sprintf("已发送表情包 [%s]", tag), nil
}

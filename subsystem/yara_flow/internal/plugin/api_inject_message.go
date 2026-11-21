package plugin

import (
	"fmt"
	"strings"

	"github.com/dop251/goja"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// ─── MessageInjector ───

type MessageInjector struct {
	ctx *InjectorContext
}

func NewMessageInjector(ctx *InjectorContext) *MessageInjector {
	return &MessageInjector{ctx: ctx}
}

func (mi *MessageInjector) APIName() string { return "send" }

func (mi *MessageInjector) Inject() error {
	hasText := mi.ctx.manifest.HasPermission("send.text")
	hasImage := mi.ctx.manifest.HasPermission("send.image")
	hasEmoji := mi.ctx.manifest.HasPermission("send.emoji")
	hasHybrid := mi.ctx.manifest.HasPermission("send.hybrid")
	if !hasText && !hasImage && !hasEmoji && !hasHybrid {
		return nil
	}

	sendAPI := make(map[string]any)

	if hasText {
		sendAPI["text"] = mi.createSendText()
	}
	if hasImage {
		sendAPI["image"] = mi.createSendImage()
	}
	if hasEmoji {
		sendAPI["emoji"] = mi.createSendEmoji()
	}
	if hasHybrid {
		sendAPI["hybrid"] = mi.createSendHybrid()
	}

	sendObj := mi.ctx.sandbox.Get("yara_send")
	if sendObj != nil && !goja.IsUndefined(sendObj) {
		if obj, ok := sendObj.Export().(map[string]any); ok {
			for k, v := range sendAPI {
				obj[k] = v
			}
			mi.ctx.mergeIntoYara("send", obj)
		}
	} else {
		mi.ctx.mergeIntoYara("send", sendAPI)
	}
	return nil
}

func (mi *MessageInjector) createSendText() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(mi.ctx.sandbox.Runtime().NewTypeError("send.text(groupID, content) requires 2 arguments"))
		}
		groupID := call.Arguments[0].String()
		content := call.Arguments[1].String()

		msg := platform.Message{
			ID:        platform.GenerateMessageID(),
			SenderID:  "lunar",
			GroupID:   groupID,
			Content:   content,
			Timestamp: platform.NowMilliseconds(),
		}

		if mi.ctx.sendMessageFn != nil {
			if err := mi.ctx.sendMessageFn(msg); err != nil {
				logger.Sugar.Warnw("[Plugin] send.text failed", "id", mi.ctx.pluginID, "error", err)
				return mi.ctx.sandbox.Runtime().ToValue(false)
			}
			// 记录到聊天历史并持久化（统一发送接口：日志+聊天历史+数据库）
			if session := mi.ctx.GetSession(); session != nil {
				session.RecordBotReply(content, groupID, "lunar")
			}
		}

		return mi.ctx.sandbox.Runtime().ToValue(true)
	}
}

func (mi *MessageInjector) createSendImage() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(mi.ctx.sandbox.Runtime().NewTypeError("send.image(groupID, imageData) requires 2 arguments"))
		}
		groupID := call.Arguments[0].String()
		imageData := call.Arguments[1].String()

		msg := platform.Message{
			ID:       platform.GenerateMessageID(),
			SenderID: "lunar",
			GroupID:  groupID,
			// 图片消息不带文本占位符，避免把 "[图片]" 当文本发出去；
			// 聊天历史由统一发图识图闸口记录（先识图再发出）
			Content:  "",
			HasImage: true,
			Images: []platform.ImageInfo{
				{
					URL:  imageData,
					Type: platform.ImageTypeNormal,
				},
			},
			Timestamp: platform.NowMilliseconds(),
		}

		if mi.ctx.sendMessageFn != nil {
			if err := mi.ctx.sendMessageFn(msg); err != nil {
				logger.Sugar.Warnw("[Plugin] send.image failed", "id", mi.ctx.pluginID, "error", err)
				return mi.ctx.sandbox.Runtime().ToValue(false)
			}
			// 图片内容的聊天历史记录由统一发图识图闸口完成（先识图再发出），这里不再重复记录
		}

		return mi.ctx.sandbox.Runtime().ToValue(true)
	}
}

// createSendEmoji 发送表情包消息
// JS: send.emoji(groupID, emojiData)
func (mi *MessageInjector) createSendEmoji() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(mi.ctx.sandbox.Runtime().NewTypeError("send.emoji(groupID, emojiData) requires 2 arguments"))
		}
		groupID := call.Arguments[0].String()
		emojiData := call.Arguments[1]

		content := fmt.Sprintf("[表情包: %v]", emojiData.Export())

		msg := platform.Message{
			ID:        platform.GenerateMessageID(),
			SenderID:  "lunar",
			GroupID:   groupID,
			Content:   content,
			Timestamp: platform.NowMilliseconds(),
		}

		if mi.ctx.sendMessageFn != nil {
			if err := mi.ctx.sendMessageFn(msg); err != nil {
				logger.Sugar.Warnw("[Plugin] send.emoji failed", "id", mi.ctx.pluginID, "error", err)
				return mi.ctx.sandbox.Runtime().ToValue(false)
			}
			// 记录到聊天历史，让智能体知道自己发了什么
			if session := mi.ctx.GetSession(); session != nil {
				session.RecordBotReply(content, groupID, "lunar")
			}
		}

		return mi.ctx.sandbox.Runtime().ToValue(true)
	}
}

// createSendHybrid 发送图文混合消息
// JS: send.hybrid(groupID, [{ type: "text", content: "..." }, { type: "image", content: "base64..." }])
func (mi *MessageInjector) createSendHybrid() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(mi.ctx.sandbox.Runtime().NewTypeError("send.hybrid(groupID, segments) requires 2 arguments"))
		}
		groupID := call.Arguments[0].String()

		segmentsRaw := call.Arguments[1].Export()
		segmentsList, ok := segmentsRaw.([]any)
		if !ok {
			panic(mi.ctx.sandbox.Runtime().NewTypeError("send.hybrid: segments must be an array"))
		}

		var contentParts []string
		var images []platform.ImageInfo
		for _, segRaw := range segmentsList {
			segMap, ok := segRaw.(map[string]any)
			if !ok {
				continue
			}
			segType, _ := segMap["type"].(string)
			segContent, _ := segMap["content"].(string)

			switch segType {
			case "text":
				contentParts = append(contentParts, segContent)
			case "image":
				images = append(images, platform.ImageInfo{
					URL:  segContent,
					Type: platform.ImageTypeNormal,
				})
			default:
				contentParts = append(contentParts, fmt.Sprintf("[%s]", segType))
			}
		}

		msg := platform.Message{
			ID:        platform.GenerateMessageID(),
			SenderID:  "lunar",
			GroupID:   groupID,
			Content:   strings.Join(contentParts, ""),
			HasImage:  len(images) > 0,
			Images:    images,
			Timestamp: platform.NowMilliseconds(),
		}

		if mi.ctx.sendMessageFn != nil {
			if err := mi.ctx.sendMessageFn(msg); err != nil {
				logger.Sugar.Warnw("[Plugin] send.hybrid failed", "id", mi.ctx.pluginID, "error", err)
				return mi.ctx.sandbox.Runtime().ToValue(false)
			}
			// 记录到聊天历史，让智能体知道自己发了什么
			if session := mi.ctx.GetSession(); session != nil {
				session.RecordBotReply(msg.Content, groupID, "lunar")
			}
		}

		return mi.ctx.sandbox.Runtime().ToValue(true)
	}
}

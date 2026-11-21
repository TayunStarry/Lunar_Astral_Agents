package tool

import (
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/eventlog"
	"YaraFlow/internal/platform"
)

// RecordToolCallEvent 记录模型发起的一次工具调用。
// arguments 保留模型产出的原始 JSON 字符串。
// turnID 是一次触发到回复结束的边界，step 是回合内的第几轮。
func RecordToolCallEvent(msg *platform.Message, turnID, callID, name, arguments string, step int) {
	if msg == nil {
		return
	}
	eventlog.RecordToolCall(chat.SessionIDForMessage(msg), turnIDOrMessage(turnID, msg), callID, name, arguments, step)
}

// RecordStepStartEvent 记录回合内的一步（一次 LLM 请求）开始。
func RecordStepStartEvent(msg *platform.Message, turnID string, step int) {
	if msg == nil {
		return
	}
	eventlog.StepStart(chat.SessionIDForMessage(msg), turnIDOrMessage(turnID, msg), step)
}

// RecordStepEndEvent 记录一步结束。
func RecordStepEndEvent(msg *platform.Message, turnID string, step int) {
	if msg == nil {
		return
	}
	eventlog.StepEnd(chat.SessionIDForMessage(msg), turnIDOrMessage(turnID, msg), step)
}

// RecordTurnStartEvent 记录一个回合开始。
// 回合（turn）是"一次触发到回复结束"的边界；turn_id 与入站/决策/工具事件共用。
func RecordTurnStartEvent(msg *platform.Message, turnID string) {
	if msg == nil {
		return
	}
	eventlog.TurnStart(chat.SessionIDForMessage(msg), turnIDOrMessage(turnID, msg))
}

// RecordTurnEndEvent 记录回合结束及原因（completed / max_steps / error / aborted）。
func RecordTurnEndEvent(msg *platform.Message, turnID, reason string) {
	if msg == nil {
		return
	}
	eventlog.TurnEnd(chat.SessionIDForMessage(msg), turnIDOrMessage(turnID, msg), reason)
}

// turnIDOrMessage 回合 ID 缺省时回落到触发消息 ID。
func turnIDOrMessage(turnID string, msg *platform.Message) string {
	if turnID != "" {
		return turnID
	}
	return msg.ID
}

// RecordToolResultEvent 记录工具结果；超长正文与 spill 由 eventlog 统一处理。
func RecordToolResultEvent(msg *platform.Message, turnID, callID, name string, ok bool, content string, startedAt time.Time, step int) {
	if msg == nil {
		return
	}
	eventlog.RecordToolResult(chat.SessionIDForMessage(msg), turnIDOrMessage(turnID, msg), callID, name, ok, content, startedAt, step)
}

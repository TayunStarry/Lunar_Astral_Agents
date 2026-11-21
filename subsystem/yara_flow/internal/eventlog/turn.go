package eventlog

import (
	"context"
	"encoding/json"
	"time"

	"YaraFlow/internal/logger"
)

// 回合/步骤事件统一在这里构造，群聊、私聊、办公共用同一套 payload。
// sessionID 由调用方算好：群聊/私聊走 chat.SessionIDForMessage，办公用 office:<task_id>。

// TurnStart 记录一个回合开始。
func TurnStart(sessionID, turnID string) {
	appendTurnEvent(sessionID, "turn_start", map[string]any{"turn_id": turnID})
}

// TurnEnd 记录回合结束及原因（completed / max_steps / max_tools / guard / blocked / error / aborted）。
func TurnEnd(sessionID, turnID, reason string) {
	appendTurnEvent(sessionID, "turn_end", map[string]any{
		"turn_id": turnID,
		"reason":  reason,
	})
}

// StepStart 记录回合内的一步（一次 LLM 请求）开始。
func StepStart(sessionID, turnID string, step int) {
	appendTurnEvent(sessionID, "step_start", map[string]any{
		"turn_id": turnID,
		"step":    step,
	})
}

// StepEnd 记录一步结束。
func StepEnd(sessionID, turnID string, step int) {
	appendTurnEvent(sessionID, "step_end", map[string]any{
		"turn_id": turnID,
		"step":    step,
	})
}

func appendTurnEvent(sessionID, typ string, fields map[string]any) {
	appendEvent(sessionID, typ, fields)
}

// appendEvent 统一的事件追加：session 为空直接丢弃，落盘失败只记日志。
func appendEvent(sessionID, typ string, fields map[string]any) {
	if sessionID == "" {
		return
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return
	}
	if _, err := Default().Append(context.Background(), Event{
		SessionID: sessionID,
		Type:      typ,
		Payload:   payload,
		CreatedAt: time.Now(),
	}); err != nil {
		logger.Sugar.Warnw("[EventLog] 回合事件落盘失败", "type", typ, "error", err)
	}
}

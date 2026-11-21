package eventlog

import (
	"encoding/json"
	"sort"
	"time"
)

// Conversation 是一个 session 的只读投影：把事件按 turn 折叠成"谁说了什么、
// 决定了什么、调了什么工具、最后发出了什么"。
//
// 它只读事件，不回写、不参与生产决策；当前用于排障与后续统一回合的投影对比。
type Conversation struct {
	SessionID string `json:"session_id"`
	Turns     []Turn `json:"turns"`
}

// Turn 一次"触发到回复"的回合。
type Turn struct {
	TurnID   string            `json:"turn_id"`
	Inbound  []InboundMessage  `json:"inbound,omitempty"`
	Decision *DecisionRecord   `json:"decision,omitempty"`
	Tools    []ToolExchange    `json:"tools,omitempty"`
	Outbound []OutboundMessage `json:"outbound,omitempty"`
	// Skip 本轮明确决定不开口；有它时通常没有 Outbound。
	Skip *SkipRecord `json:"skip,omitempty"`
	// StartedAt / EndedAt 回合边界（turn_start / turn_end）。
	StartedAt time.Time `json:"started_at,omitempty"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
	// EndReason 见 agentcore.Stop*：completed / max_steps / max_tools / error / aborted。
	EndReason string `json:"end_reason,omitempty"`
	// Steps 回合内的步边界（step_start / step_end），一步 = 一次 LLM 请求。
	Steps []StepRecord `json:"steps,omitempty"`
}

// StepRecord 回合内的一步。
type StepRecord struct {
	Step      int       `json:"step"`
	StartedAt time.Time `json:"started_at,omitempty"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
}

// SkipRecord 一次"想清楚但决定不说话"。
type SkipRecord struct {
	Reason     string    `json:"reason"`
	Confidence float64   `json:"confidence,omitempty"`
	At         time.Time `json:"at"`
}

// InboundMessage 入站消息。
type InboundMessage struct {
	Platform   string    `json:"platform"`
	GroupID    string    `json:"group_id,omitempty"`
	SenderID   string    `json:"sender_id"`
	SenderName string    `json:"sender_name,omitempty"`
	Content    string    `json:"content"`
	MessageID  string    `json:"message_id,omitempty"`
	IsAtMe     bool      `json:"is_at_me,omitempty"`
	HasImage   bool      `json:"has_image,omitempty"`
	At         time.Time `json:"at"`
}

// DecisionRecord 本轮决策结论。
type DecisionRecord struct {
	Thought         string    `json:"thought"`
	Actions         []string  `json:"actions,omitempty"`
	ReplyNeeded     bool      `json:"reply_needed"`
	NeedsAction     bool      `json:"needs_action"`
	ToolCallNeeded  bool      `json:"tool_call_needed"`
	Quote           bool      `json:"quote,omitempty"`
	TargetMessageID string    `json:"target_message_id,omitempty"`
	Tools           []string  `json:"tools,omitempty"`
	Confidence      float64   `json:"confidence,omitempty"`
	At              time.Time `json:"at"`
}

// ToolCall 模型发起的一次工具调用。
type ToolCall struct {
	CallID    string    `json:"call_id"`
	Name      string    `json:"name"`
	Arguments string    `json:"arguments"`
	Step      int       `json:"step"`
	At        time.Time `json:"at"`
}

// ToolResult 工具执行结果。
type ToolResult struct {
	CallID     string    `json:"call_id"`
	Name       string    `json:"name"`
	OK         bool      `json:"ok"`
	Content    string    `json:"content"`
	ContentLen int       `json:"content_len"`
	Truncated  bool      `json:"truncated,omitempty"`
	SpillID    string    `json:"spill_id,omitempty"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	Step       int       `json:"step"`
	At         time.Time `json:"at"`
}

// ToolExchange 调用与结果的配对；结果先到或调用缺失时另一半为空。
type ToolExchange struct {
	Call   *ToolCall   `json:"call,omitempty"`
	Result *ToolResult `json:"result,omitempty"`
}

// OutboundMessage 真正发出去的回复。
type OutboundMessage struct {
	Kind    string    `json:"kind"`
	Content string    `json:"content"`
	At      time.Time `json:"at"`
}

// ProjectConversation 把按 seq 升序的事件折叠成按 turn 分组的会话。
// 未知事件类型会被忽略，便于事件类型继续演进。
func ProjectConversation(sessionID string, events []Event) Conversation {
	ordered := append([]Event(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Seq < ordered[j].Seq })

	conv := Conversation{SessionID: sessionID}
	byTurn := make(map[string]*Turn)
	order := make([]string, 0, len(ordered))
	turnFor := func(id string) *Turn {
		if id == "" {
			return nil
		}
		if t, ok := byTurn[id]; ok {
			return t
		}
		t := &Turn{TurnID: id}
		byTurn[id] = t
		order = append(order, id)
		return t
	}

	for _, ev := range ordered {
		switch ev.Type {
		case "turn_start":
			var p struct {
				TurnID string `json:"turn_id"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			if t := turnFor(p.TurnID); t != nil {
				t.StartedAt = ev.CreatedAt
			}

		case "turn_end":
			var p struct {
				TurnID string `json:"turn_id"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil {
				continue
			}
			if t.EndReason == "" {
				t.EndReason = p.Reason
				t.EndedAt = ev.CreatedAt
			}

		case "step_start":
			var p struct {
				TurnID string `json:"turn_id"`
				Step   int    `json:"step"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			if t := turnFor(p.TurnID); t != nil {
				t.Steps = append(t.Steps, StepRecord{Step: p.Step, StartedAt: ev.CreatedAt})
			}

		case "step_end":
			var p struct {
				TurnID string `json:"turn_id"`
				Step   int    `json:"step"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil {
				continue
			}
			for i := len(t.Steps) - 1; i >= 0; i-- {
				if t.Steps[i].Step == p.Step && t.Steps[i].EndedAt.IsZero() {
					t.Steps[i].EndedAt = ev.CreatedAt
					break
				}
			}

		case "inbound_msg":
			var p struct {
				TurnID     string `json:"turn_id"`
				Platform   string `json:"platform"`
				GroupID    string `json:"group_id"`
				SenderID   string `json:"sender_id"`
				SenderName string `json:"sender_name"`
				Content    string `json:"content"`
				MessageID  string `json:"message_id"`
				IsAtMe     bool   `json:"is_at_me"`
				HasImage   bool   `json:"has_image"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil {
				continue
			}
			t.Inbound = append(t.Inbound, InboundMessage{
				Platform: p.Platform, GroupID: p.GroupID, SenderID: p.SenderID,
				SenderName: p.SenderName, Content: p.Content, MessageID: p.MessageID,
				IsAtMe: p.IsAtMe, HasImage: p.HasImage, At: ev.CreatedAt,
			})

		case "decision":
			var p struct {
				TurnID          string   `json:"turn_id"`
				Thought         string   `json:"thought"`
				Actions         []string `json:"actions"`
				ReplyNeeded     bool     `json:"reply_needed"`
				NeedsAction     bool     `json:"needs_action"`
				ToolCallNeeded  bool     `json:"tool_call_needed"`
				Quote           bool     `json:"quote"`
				TargetMessageID string   `json:"target_message_id"`
				Tools           []string `json:"tools"`
				Confidence      float64  `json:"confidence"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil || t.Decision != nil {
				continue
			}
			t.Decision = &DecisionRecord{
				Thought: p.Thought, Actions: p.Actions, ReplyNeeded: p.ReplyNeeded,
				NeedsAction: p.NeedsAction, ToolCallNeeded: p.ToolCallNeeded,
				Quote: p.Quote, TargetMessageID: p.TargetMessageID,
				Tools: p.Tools, Confidence: p.Confidence, At: ev.CreatedAt,
			}

		case "tool_call":
			var p struct {
				TurnID    string `json:"turn_id"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Step      int    `json:"step"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil {
				continue
			}
			t.Tools = append(t.Tools, ToolExchange{Call: &ToolCall{
				CallID: p.CallID, Name: p.Name, Arguments: p.Arguments, Step: p.Step, At: ev.CreatedAt,
			}})

		case "tool_result":
			var p struct {
				TurnID     string `json:"turn_id"`
				CallID     string `json:"call_id"`
				Name       string `json:"name"`
				OK         bool   `json:"ok"`
				Content    string `json:"content"`
				ContentLen int    `json:"content_len"`
				Truncated  bool   `json:"truncated"`
				SpillID    string `json:"spill_id"`
				DurationMs int64  `json:"duration_ms"`
				Step       int    `json:"step"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil {
				continue
			}
			result := &ToolResult{
				CallID: p.CallID, Name: p.Name, OK: p.OK, Content: p.Content,
				ContentLen: p.ContentLen, Truncated: p.Truncated, SpillID: p.SpillID,
				DurationMs: p.DurationMs, Step: p.Step, At: ev.CreatedAt,
			}
			paired := false
			for i := range t.Tools {
				if t.Tools[i].Call != nil && t.Tools[i].Call.CallID == p.CallID && t.Tools[i].Result == nil {
					t.Tools[i].Result = result
					paired = true
					break
				}
			}
			if !paired {
				t.Tools = append(t.Tools, ToolExchange{Result: result})
			}

		case "outbound_skip":
			var p struct {
				TurnID     string  `json:"turn_id"`
				Reason     string  `json:"reason"`
				Confidence float64 `json:"confidence"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil || t.Skip != nil {
				continue
			}
			t.Skip = &SkipRecord{Reason: p.Reason, Confidence: p.Confidence, At: ev.CreatedAt}

		case "outbound_msg":
			var p struct {
				TurnID  string `json:"turn_id"`
				Kind    string `json:"kind"`
				Content string `json:"content"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			t := turnFor(p.TurnID)
			if t == nil {
				continue
			}
			t.Outbound = append(t.Outbound, OutboundMessage{Kind: p.Kind, Content: p.Content, At: ev.CreatedAt})
		}
	}

	conv.Turns = make([]Turn, 0, len(order))
	for _, id := range order {
		conv.Turns = append(conv.Turns, *byTurn[id])
	}
	return conv
}

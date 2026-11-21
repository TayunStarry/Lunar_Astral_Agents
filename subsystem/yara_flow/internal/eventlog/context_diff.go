package eventlog

import (
	"strings"
	"time"
)

// ContextEntry 是"模型能看见的一条历史消息"的只读快照。
//
// 事件投影和现有会话历史都先落到这个形状，再在同一把尺子上比较；
// 它只描述角色、正文和来源 ID，不带任何裁剪策略。
type ContextEntry struct {
	Role      string    `json:"role"` // user / assistant
	Content   string    `json:"content"`
	MessageID string    `json:"message_id,omitempty"` // 入站消息的本地 ID；出站通常为空
	At        time.Time `json:"at"`
}

// ContextMismatch 同一 message_id 在两条路径里的正文不一致。
type ContextMismatch struct {
	MessageID string `json:"message_id"`
	Legacy    string `json:"legacy"`
	Projected string `json:"projected"`
}

// ContextWindow 两条路径各自覆盖的时间范围；diff 只在这个窗口内解释差异。
type ContextWindow struct {
	LegacyFrom    time.Time `json:"legacy_from"`
	LegacyTo      time.Time `json:"legacy_to"`
	ProjectedFrom time.Time `json:"projected_from"`
	ProjectedTo   time.Time `json:"projected_to"`
}

// ContextDiff 是"现有会话历史 vs 事件投影"的只读对账结果。
//
// 影子阶段只回答"差在哪、差多少"，不参与生产决策；差异本身是可解释的：
//   - Matched：按 message_id 或角色+正文对上了
//   - Mismatched：同一个 message_id，但正文不同（通常是加工/裁剪策略差异）
//   - OnlyLegacy：会话里有、事件里没有（事件日志上线前的历史，或漏记）
//   - OnlyProjected：事件里有、会话里没有（被压缩淘汰，或会话还没落）
type ContextDiff struct {
	SessionID          string            `json:"session_id"`
	LegacyCount        int               `json:"legacy_count"`
	ProjectedCount     int               `json:"projected_count"`
	Matched            int               `json:"matched"`
	Mismatched         int               `json:"mismatched"`
	OnlyLegacyCount    int               `json:"only_legacy_count"`
	OnlyProjectedCount int               `json:"only_projected_count"`
	OnlyLegacy         []ContextEntry    `json:"only_legacy,omitempty"`
	OnlyProjected      []ContextEntry    `json:"only_projected,omitempty"`
	Mismatches         []ContextMismatch `json:"mismatches,omitempty"`
	Window             ContextWindow     `json:"window"`
	Truncated          bool              `json:"truncated,omitempty"`
}

const (
	// contextDiffPreview 单侧差异最多回放多少条，避免一次把整段历史倒出来。
	contextDiffPreview = 50
	// contextDiffContentRunes 单条正文预览上限；完整正文仍在事件日志/会话里。
	contextDiffContentRunes = 200
)

// ProjectContext 把事件日志投影成"模型能看见的历史消息"。
//
// 只取会进入上下文的入站/出站消息；tick、决策、工具交换不属于聊天历史，
// 它们的回放由 ProjectConversation 负责。
func ProjectContext(sessionID string, events []Event) []ContextEntry {
	conv := ProjectConversation(sessionID, events)
	out := make([]ContextEntry, 0, len(conv.Turns))
	for _, t := range conv.Turns {
		for _, in := range t.Inbound {
			out = append(out, ContextEntry{
				Role: "user", Content: in.Content, MessageID: in.MessageID, At: in.At,
			})
		}
		for _, ob := range t.Outbound {
			out = append(out, ContextEntry{
				Role: "assistant", Content: ob.Content, At: ob.At,
			})
		}
	}
	return out
}

// DiffContext 对账两条路径。
//
// 事件日志是从接入当天才开始写的，而会话里还留着接入前的历史；
// 因此先按会话窗口裁剪投影，否则"事件少一段"每天都会被算成差异，永远解释不完。
func DiffContext(sessionID string, legacy []ContextEntry, events []Event) ContextDiff {
	projected := ProjectContext(sessionID, events)

	diff := ContextDiff{SessionID: sessionID}
	if len(legacy) > 0 {
		var from, to time.Time
		for _, e := range legacy {
			if !validContextTime(e.At) {
				continue
			}
			if from.IsZero() || e.At.Before(from) {
				from = e.At
			}
			if to.IsZero() || e.At.After(to) {
				to = e.At
			}
		}
		diff.Window.LegacyFrom = from
		diff.Window.LegacyTo = to
		if !from.IsZero() {
			clipped := projected[:0]
			for _, p := range projected {
				if !validContextTime(p.At) || !p.At.Before(from) {
					clipped = append(clipped, p)
				}
			}
			projected = clipped
		}
	}
	for _, p := range projected {
		if !validContextTime(p.At) {
			continue
		}
		if diff.Window.ProjectedFrom.IsZero() || p.At.Before(diff.Window.ProjectedFrom) {
			diff.Window.ProjectedFrom = p.At
		}
		if p.At.After(diff.Window.ProjectedTo) {
			diff.Window.ProjectedTo = p.At
		}
	}
	diff.LegacyCount = len(legacy)
	diff.ProjectedCount = len(projected)

	usedLegacy := make([]bool, len(legacy))
	usedProjected := make([]bool, len(projected))

	// 第一轮：按 message_id 精确配对；同一条消息即使正文被加工过也要先认出来，
	// 否则会同时出现在 only_legacy 和 only_projected 里，看着像丢消息。
	byID := make(map[string]int, len(legacy))
	for i, e := range legacy {
		if e.MessageID != "" {
			if _, dup := byID[e.MessageID]; !dup {
				byID[e.MessageID] = i
			}
		}
	}
	for j, p := range projected {
		if p.MessageID == "" {
			continue
		}
		i, ok := byID[p.MessageID]
		if !ok || usedLegacy[i] {
			continue
		}
		usedLegacy[i], usedProjected[j] = true, true
		if normalizeContextContent(legacy[i].Content) == normalizeContextContent(p.Content) {
			diff.Matched++
			continue
		}
		diff.Mismatched++
		diff.Mismatches = append(diff.Mismatches, ContextMismatch{
			MessageID: p.MessageID,
			Legacy:    previewContextContent(legacy[i].Content),
			Projected: previewContextContent(p.Content),
		})
	}

	// 第二轮：出站消息没有 message_id，按"角色 + 正文"配对；
	// 队列保证同文多条时按出现顺序一对一，不会一条配两次。
	queues := make(map[string][]int, len(legacy))
	for i, e := range legacy {
		if usedLegacy[i] {
			continue
		}
		k := contextKey(e)
		queues[k] = append(queues[k], i)
	}
	for j, p := range projected {
		if usedProjected[j] {
			continue
		}
		k := contextKey(p)
		q := queues[k]
		if len(q) == 0 {
			continue
		}
		i := q[0]
		queues[k] = q[1:]
		usedLegacy[i], usedProjected[j] = true, true
		diff.Matched++
	}

	for i, e := range legacy {
		if usedLegacy[i] {
			continue
		}
		diff.OnlyLegacyCount++
		if len(diff.OnlyLegacy) < contextDiffPreview {
			diff.OnlyLegacy = append(diff.OnlyLegacy, previewEntry(e))
		}
	}
	for j, p := range projected {
		if usedProjected[j] {
			continue
		}
		diff.OnlyProjectedCount++
		if len(diff.OnlyProjected) < contextDiffPreview {
			diff.OnlyProjected = append(diff.OnlyProjected, previewEntry(p))
		}
	}
	if len(diff.Mismatches) > contextDiffPreview {
		diff.Mismatches = diff.Mismatches[:contextDiffPreview]
	}
	diff.Truncated = diff.OnlyLegacyCount > len(diff.OnlyLegacy) ||
		diff.OnlyProjectedCount > len(diff.OnlyProjected) ||
		diff.Mismatched > len(diff.Mismatches)

	return diff
}

func contextKey(e ContextEntry) string {
	return e.Role + "\x00" + normalizeContextContent(e.Content)
}

// validContextTime 过滤 1970 这类"没带时间"的消息，避免把窗口拉到无穷早。
func validContextTime(t time.Time) bool {
	return !t.IsZero() && t.Year() >= 2000
}

// normalizeContextContent 只抹平空白差异。
// 不做前缀/短 ID 剥离：正文被改写本身就是需要看到的差异，不能在这里吞掉。
func normalizeContextContent(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func previewEntry(e ContextEntry) ContextEntry {
	e.Content = previewContextContent(e.Content)
	return e
}

func previewContextContent(s string) string {
	r := []rune(s)
	if len(r) <= contextDiffContentRunes {
		return s
	}
	return string(r[:contextDiffContentRunes]) + "…"
}

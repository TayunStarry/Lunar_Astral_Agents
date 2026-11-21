package types

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FlexInt 可以接受 JSON 中的字符串或数字，兼容 LLM 输出"0"和0两种格式
type FlexInt int

func (fi *FlexInt) UnmarshalJSON(data []byte) error {
	var num int
	if err := json.Unmarshal(data, &num); err == nil {
		*fi = FlexInt(num)
		return nil
	}
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		str = strings.TrimSpace(str)
		n, err := strconv.Atoi(str)
		if err != nil {
			return fmt.Errorf("FlexInt: 无法将 %q 转为数字", str)
		}
		*fi = FlexInt(n)
		return nil
	}
	return fmt.Errorf("FlexInt: 期望数字或字符串，收到 %s", string(data))
}

func (fi FlexInt) MarshalJSON() ([]byte, error) {
	return json.Marshal(int(fi))
}

// DecisionResult 规划器决策结果
type DecisionResult struct {
	Thought           string
	ActionObjects     []ActionObject
	Actions           []string
	ThinkLevel        int
	TargetMessageID   string
	UnknownWords      []string
	Question          string
	Quote             bool
	SearchMemory      bool
	Confidence        float64
	ReasoningStep     int
	ReasoningTrace    []string
	RuleStyleOverride string
	ReplyNeeded       bool
	NeedsAction       bool // 对方这次是否要求做实事（写文件/整理/操作）
	DidAction         bool // 本轮是否真的调用工具并完成；没调用过工具一律为 false
	ToolCallNeeded    bool
	PauseExecution    bool
	ReplyReference    string // 规划器为回复器精选的参考信息，替代原始工具结果
	SelfCheckUsed     bool   // 本次规划是否调用过 describe_image 的 check_self（判断是不是自己）
}

// ActionObject 单个动作的JSON块
type ActionObject struct {
	Kind            string                 `json:"kind"`
	ThinkLevel      FlexInt                `json:"think_level,omitempty"`
	TargetMessageID string                 `json:"target_message_id,omitempty"`
	UnknownWords    []string               `json:"unknown_words,omitempty"`
	Question        string                 `json:"question,omitempty"`
	Quote           bool                   `json:"quote,omitempty"`
	Name            string                 `json:"name,omitempty"`
	Emotion         string                 `json:"emotion,omitempty"`
	ContextHint     string                 `json:"context,omitempty"`
	ToolName        string                 `json:"tool_name,omitempty"`
	ToolArgs        map[string]any `json:"tool_args,omitempty"`
	Reason          string                 `json:"reason,omitempty"`
	ReplyReference  string                 `json:"reply_reference,omitempty"` // 回复器参考信息，规划器精选
}

// RoundRecord 单轮推理记录
type RoundRecord struct {
	Round      int
	Phase      string
	Action     string
	ToolName   string
	ToolResult string
	Thought    string
}

// LoopResult 多轮推理循环的最终结果
type LoopResult struct {
	Decision           *DecisionResult
	AccumulatedContext string
	Signal             LoopSignal
	Trace              []RoundRecord
}

// LoopSignal 循环控制信号
type LoopSignal int

const (
	SignalReply LoopSignal = iota
)

// ReplyContextEntry 单次 inject_reply_context 调用注入的信息
type ReplyContextEntry struct {
	KeyPoints  string `json:"key_points"`
	References string `json:"references"`
	ToneHint   string `json:"tone_hint"`
}

// VoiceRequest 本轮 Planner 通过 send_voice 声明的语音输出意图。
// 工具只记录意图并立即返回，真正的合成在回复文本生成之后。
type VoiceRequest struct {
	Requested bool
	Voice     string // 音色名；空 = 按 language 选默认
	Language  string // auto/zh/ja/en
	Speed     float64
	Emotion   string
	// TriggeredAt send_voice 被调用的时刻，用于统计“工具调用 → 首段出音”。
	TriggeredAt time.Time
}

// ReplyContextBuffer 累积 Planner 通过 inject_reply_context 注入的上下文
type ReplyContextBuffer struct {
	Entries []ReplyContextEntry
}

// MaxReplyContextEntries 回复参考信息的条数上限。
// 规划器可能反复调用 inject_reply_context（小模型尤其容易刷同一条），
// 条目无限增长会把回复器的提示词撑爆，并让它把同一句话重复说好几遍。
const MaxReplyContextEntries = 8

// Append 追加一条注入信息。
// 返回 added=false 时 reason 说明原因（重复/超上限），调用方据此回给模型，避免它继续刷。
func (b *ReplyContextBuffer) Append(entry ReplyContextEntry) (added bool, reason string) {
	entry.KeyPoints = strings.TrimSpace(entry.KeyPoints)
	entry.References = strings.TrimSpace(entry.References)
	if entry.KeyPoints == "" && entry.References == "" {
		return false, "没有可注入的内容"
	}
	for _, e := range b.Entries {
		if strings.TrimSpace(e.KeyPoints) == entry.KeyPoints &&
			strings.TrimSpace(e.References) == entry.References {
			return false, "这条信息之前已经注入过，未重复添加"
		}
	}
	if len(b.Entries) >= MaxReplyContextEntries {
		return false, fmt.Sprintf("参考信息已达 %d 条上限，未再添加", MaxReplyContextEntries)
	}
	b.Entries = append(b.Entries, entry)
	return true, ""
}

// IsEmpty 是否没有任何注入
func (b *ReplyContextBuffer) IsEmpty() bool {
	return len(b.Entries) == 0
}

// FormatForReplyer 将所有注入信息格式化为 Replyer 提示词中的参考信息块
func (b *ReplyContextBuffer) FormatForReplyer() string {
	if b.IsEmpty() {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("参考信息：\n")

	for i, entry := range b.Entries {
		if i > 0 {
			sb.WriteString("\n")
		}
		if entry.KeyPoints != "" {
			sb.WriteString(fmt.Sprintf("要点：%s\n", entry.KeyPoints))
		}
		if entry.References != "" {
			sb.WriteString(fmt.Sprintf("参考：%s\n", entry.References))
		}
	}

	return sb.String()
}

// ToolResult 工具执行结果
// 工具执行状态。Success 是历史字段，语义太粗（"任务已启动/被跳过/音色不可用"
// 也曾被当成成功），Status 用来区分"真的做完了"与"只是没报错"。
const (
	ToolStatusStarted = "started" // 异步任务已启动，尚未完成
	ToolStatusSkipped = "skipped" // 已被忽略/前置条件不满足，实际未执行
	ToolStatusDone    = "done"    // 真正执行完成
	ToolStatusFailed  = "failed"  // 执行失败
)

type ToolResult struct {
	Success        bool
	Status         string // 为空时按 Success 推断，兼容旧路径
	ToolName       string
	Result         string
	Error          string
	PauseExecution bool
}

// EffectiveStatus 返回归一后的状态；未显式设置 Status 的旧路径按 Success 推断。
func (tr ToolResult) EffectiveStatus() string {
	if tr.Status != "" {
		return tr.Status
	}
	if tr.Success {
		return ToolStatusDone
	}
	return ToolStatusFailed
}

// IsDone 只有真正完成才算"做成了事"；started/skipped 都不算。
func (tr ToolResult) IsDone() bool {
	return tr.EffectiveStatus() == ToolStatusDone
}

// BuildSummary 构建工具结果摘要
func (tr ToolResult) BuildSummary() string {
	content := tr.Result
	if content == "" {
		content = tr.Error
	}
	if content == "" {
		if tr.Success {
			content = "执行成功"
		} else {
			content = "执行失败"
		}
	}
	content = TruncateToolContent(content, 200)

	// 失败的结果标记一下，但保持简洁
	if !tr.Success {
		return fmt.Sprintf("· %s【失败】: %s", tr.ToolName, content)
	}
	return fmt.Sprintf("· %s: %s", tr.ToolName, content)
}

// TruncateToolContent 截断工具结果展示文本
func TruncateToolContent(text string, maxLen int) string {
	text = strings.ReplaceAll(text, "\ufffd", "")
	text = strings.ReplaceAll(text, "\u200b", "")
	text = strings.ReplaceAll(text, "\u2002", " ")
	text = strings.ReplaceAll(text, "\u2003", " ")
	text = strings.ReplaceAll(text, "\u00a0", " ")
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= maxLen {
		return string(runes)
	}
	return string(runes[:maxLen-1]) + "…"
}

// BuildToolResultsSummary 将多个工具结果格式化为参考信息块
func BuildToolResultsSummary(results []ToolResult, reasoning string) string {
	var successResults []ToolResult
	for _, r := range results {
		if r.Success && r.Result != "" {
			successResults = append(successResults, r)
		}
	}
	if len(successResults) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString("查到的信息：\n")
	if reasoning != "" {
		builder.WriteString(fmt.Sprintf("思路：%s\n", TruncateToolContent(reasoning, 200)))
	}
	for _, r := range successResults {
		builder.WriteString(r.BuildSummary())
		builder.WriteString("\n")
	}
	return builder.String()
}

// FormatToolResult 格式化工具结果为字符串
func FormatToolResult(result any) string {
	switch v := result.(type) {
	case string:
		return v
	case map[string]any:
		var parts []string
		for key, val := range v {
			parts = append(parts, fmt.Sprintf("%s: %v", key, val))
		}
		return strings.Join(parts, ", ")
	default:
		return fmt.Sprintf("%v", result)
	}
}

// Truncate 截断文本到指定长度
func Truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}

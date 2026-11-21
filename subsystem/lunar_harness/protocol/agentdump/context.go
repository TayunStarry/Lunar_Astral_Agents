package agentdump

// context.go 按智能体导出完整上下文的 Markdown（TUI「数据导出」的智能体项）。
//
// 数据只来自 protocol/agentbase 的调用快照：请求 messages → 回复 → 工具调用与结果。
// 这里不做任何模型请求组装，也不从链里取私有结构，只负责排版：
//   - 每轮只列出「相对上一轮新增的请求消息」，避免把同一份长上下文重复 20 遍；
//    若上下文被重建（前缀不连续），则完整列出并标注；
//   - 回复、工具调用、工具结果按发生顺序排列，并标出角色与轮次；
//   - 多模态不内联二进制：data URI 交给调用方落盘，再通过 MediaResolver 换成可访问地址。

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// MediaResolver 把内联媒体保存为可访问地址（URL 或本地引用路径）。
type MediaResolver func(mime string, data []byte) string

// ExportAgentContextMD 把指定智能体的调用快照渲染为 Markdown，calls 为记录条数。
func ExportAgentContextMD(agentID string, resolve MediaResolver) (string, int, error) {
	id := strings.TrimSpace(agentID)
	if id == "" {
		return "", 0, fmt.Errorf("缺少智能体标识")
	}
	name := agentinfo.Name(id)
	snap := agentbase.ContextSnapshotFor(id, name)
	if len(snap.Calls) == 0 {
		return "", 0, fmt.Errorf("%s（%s）还没有模型调用记录", name, id)
	}
	return renderAgentContextMD(id, name, snap, resolve), len(snap.Calls), nil
}

// renderAgentContextMD 把快照排版为 Markdown（与取数分离，便于测试）。
func renderAgentContextMD(id, name string, snap agentbase.ContextSnapshot, resolve MediaResolver) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s（%s）· 智能体上下文\n\n", name, id)
	fmt.Fprintf(&out, "- 生成时间：%s\n", time.Now().Format("2006-01-02 15:04:05"))
	out.WriteString("- 数据来源：protocol/agentbase 模型调用快照（请求消息 → 回复 → 工具调用与结果）\n")
	fmt.Fprintf(&out, "- 调用轮次：保留 %d 次（进程内累计 %d 次，环形淘汰 %d 次，上限 %d 次）\n",
		len(snap.Calls), snap.Created, snap.Dropped, snap.Cap)
	out.WriteString("- 说明：仅含本进程内的调用；多模态二进制已转为可访问地址，不内联 base64。\n\n")

	// renderedToolResults 记录已经作为独立小节展示过的工具结果，
	// 下一轮请求里同 ID 的 tool 消息不再重复展开。
	renderedToolResults := map[string]bool{}
	var previous []contextMessage
	for _, call := range snap.Calls {
		writeContextCall(&out, call, previous, renderedToolResults, resolve)
		for _, result := range call.ToolResults {
			renderedToolResults[result.CallID] = true
		}
		previous = decodeContextMessages(call.Messages)
	}
	return out.String()
}

// writeContextCall 渲染一次模型调用的全部内容。
func writeContextCall(out *strings.Builder, call agentbase.ContextCall,
	previous []contextMessage, skipToolResults map[string]bool, resolve MediaResolver) {
	fmt.Fprintf(out, "## 第 %d 轮 · %s", call.Round, call.StartedAt.Format("2006-01-02 15:04:05"))
	if call.Elapsed > 0 {
		fmt.Fprintf(out, " · 耗时 %s", call.Elapsed.Round(time.Millisecond))
	}
	out.WriteString("\n\n")

	if call.Error != "" {
		fmt.Fprintf(out, "> 调用失败：%s\n\n", singleLine(call.Error))
	}
	if call.Usage != nil {
		fmt.Fprintf(out, "- 用量：prompt %d / completion %d token\n\n", call.Usage.Prompt, call.Usage.Completion)
	}
	if call.MessagesNote != "" {
		fmt.Fprintf(out, "> 请求快照说明：%s\n\n", call.MessagesNote)
	}

	messages := decodeContextMessages(call.Messages)
	if len(messages) > 0 {
		start := commonMessagePrefix(previous, messages)
		if start > 0 && start < len(previous) {
			out.WriteString("> 本轮上下文已重建（与上一轮不共享完整前缀），以下列出完整请求。\n\n")
			start = 0
		}
		for _, message := range messages[start:] {
			if message.Role == "tool" && skipToolResults[message.ToolCallID] {
				continue
			}
			writeContextMessage(out, call.Round, message, resolve)
		}
		if start == len(messages) && len(previous) > 0 {
			out.WriteString("_（本轮请求与上一轮相同，没有新增消息）_\n\n")
		}
	}

	writeContextReply(out, call)

	for _, result := range call.ToolResults {
		fmt.Fprintf(out, "### 工具结果 · 第 %d 轮 · `%s`（调用 ID `%s`）\n\n", call.Round, result.Name, result.CallID)
		if result.Done {
			out.WriteString("> 工具声明任务已达成，循环结束。\n\n")
		}
		if result.Error != "" {
			fmt.Fprintf(out, "> 执行失败：%s\n\n", singleLine(result.Error))
		}
		if strings.TrimSpace(result.Content) == "" {
			out.WriteString("_（工具没有返回文本）_\n\n")
			continue
		}
		out.WriteString(codeFence(result.Content, "text"))
		out.WriteString("\n")
	}
}

// writeContextReply 渲染本轮助手回复（思考 / 正文 / 工具调用）。
func writeContextReply(out *strings.Builder, call agentbase.ContextCall) {
	fmt.Fprintf(out, "### 回复 · 第 %d 轮 · assistant\n\n", call.Round)
	empty := true
	if strings.TrimSpace(call.Reasoning) != "" {
		empty = false
		out.WriteString("#### 思考\n\n")
		out.WriteString(codeFence(call.Reasoning, "text"))
		out.WriteString("\n")
	}
	if strings.TrimSpace(call.Content) != "" {
		empty = false
		out.WriteString("#### 正文\n\n")
		out.WriteString(codeFence(call.Content, "text"))
		out.WriteString("\n")
	}
	if len(call.ToolCalls) > 0 {
		empty = false
		out.WriteString("#### 工具调用\n\n")
		for _, toolCall := range call.ToolCalls {
			fmt.Fprintf(out, "- `%s`（调用 ID `%s`）\n\n", toolCall.Function.Name, toolCall.ID)
			out.WriteString(codeFence(prettyJSON(toolCall.Function.Arguments), "json"))
			out.WriteString("\n")
		}
	}
	if empty {
		out.WriteString("_（本轮没有正文、思考或工具调用）_\n\n")
	}
}

// ==== 消息解析与比较 ====

// contextMessage 请求消息的最小结构（只取导出需要的字段）。
type contextMessage struct {
	// Role 角色
	Role string `json:"role"`
	// Content 内容（字符串或片段数组）
	Content any `json:"content"`
	// ToolCalls 助手消息中的工具调用
	ToolCalls []agentbase.ToolCall `json:"tool_calls,omitempty"`
	// ToolCallID 工具结果对应的调用 ID
	ToolCallID string `json:"tool_call_id,omitempty"`
	// Name 工具名（部分实现会带）
	Name string `json:"name,omitempty"`
}

// decodeContextMessages 解析请求消息快照。
func decodeContextMessages(raw []byte) []contextMessage {
	if len(raw) == 0 {
		return nil
	}
	var messages []contextMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil
	}
	return messages
}

// commonMessagePrefix 返回两组消息的公共前缀长度。
func commonMessagePrefix(previous, current []contextMessage) int {
	limit := len(previous)
	if len(current) < limit {
		limit = len(current)
	}
	for i := 0; i < limit; i++ {
		if messageFingerprint(previous[i]) != messageFingerprint(current[i]) {
			return i
		}
	}
	return limit
}

// messageFingerprint 生成消息的稳定指纹（用于前缀比较）。
func messageFingerprint(message contextMessage) string {
	raw, err := json.Marshal(message)
	if err != nil {
		return fmt.Sprintf("%#v", message)
	}
	return string(raw)
}

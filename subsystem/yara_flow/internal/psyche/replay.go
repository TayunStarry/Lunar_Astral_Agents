package psyche

import (
	"fmt"
	"strings"

	"YaraFlow/internal/harness"
	"YaraFlow/internal/llm"
)

// 续段回放：把会话日志里前几段的"模型调用 + 工具结果"重建成消息历史。
//
// 以前续段只给一段文字交接（"上次做到哪、还欠什么"），模型不信任这段叙述，
// 于是从头再读一遍文件：#94 的 6 段就是这么来的。会话日志本身就是历史，
// 压缩后继续；这里做最小版本——把前几段的动作与结果带进新一段，
// 但截断每条工具输出，避免历史把上下文又撑爆。
//
// 只取最近的 maxSteps 步、总字符不超过 maxChars；更早的内容如果有压缩摘要，
// 用摘要顶上。数据来源是本任务自己的 session-<id>.jsonl，已经由 harness.Session 读回内存。
func replayMessages(events []harness.Event, beforeRun, maxSteps, maxChars int) []llm.ChatMessage {
	if beforeRun <= 1 || len(events) == 0 {
		return nil
	}
	type stepKey struct{ run, step int }
	var order []stepKey
	names := map[stepKey][]string{}
	contents := map[stepKey]string{}
	results := map[stepKey][]map[string]any{}
	summary := ""

	for _, ev := range events {
		if ev.Run <= 0 || ev.Run >= beforeRun {
			continue
		}
		data, _ := ev.Data.(map[string]any)
		switch ev.Type {
		case "compaction/summary":
			// 压缩摘要覆盖它之前的记录，保留一条就够。
			if s, _ := data["summary"].(string); strings.TrimSpace(s) != "" {
				summary = strings.TrimSpace(s)
				order = nil
				names = map[stepKey][]string{}
				contents = map[stepKey]string{}
				results = map[stepKey][]map[string]any{}
			}
		case "assistant/message":
			k := stepKey{ev.Run, ev.Step}
			if _, ok := names[k]; !ok {
				order = append(order, k)
			}
			if c, _ := data["content"].(string); strings.TrimSpace(c) != "" {
				contents[k] = c
			}
			switch v := data["tool_calls"].(type) {
			case []string:
				names[k] = append(names[k], v...)
			case []any:
				for _, it := range v {
					if s, ok := it.(string); ok && s != "" {
						names[k] = append(names[k], s)
					}
				}
			}
		case "tool/result":
			k := stepKey{ev.Run, ev.Step}
			results[k] = append(results[k], data)
		}
	}

	// 从后往前取最近的步，直到步数或字符预算用完。
	var picked []stepKey
	chars := 0
	for i := len(order) - 1; i >= 0 && len(picked) < maxSteps; i-- {
		k := order[i]
		n := 0
		for _, r := range results[k] {
			n += len(truncateRunes(observationText(r), 500))
		}
		if len(picked) > 0 && chars+n > maxChars {
			break
		}
		picked = append(picked, k)
		chars += n
	}
	// 反转回时间顺序。
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}

	var out []llm.ChatMessage
	if summary != "" {
		out = append(out, llm.ChatMessage{
			Role:    "user",
			Content: "（前几段的压缩摘要，作为背景，不要复述）\n" + truncateRunes(summary, 900),
		})
	}
	for _, k := range picked {
		rs := results[k]
		toolNames := names[k]
		if len(rs) == 0 {
			// 只有一段纯文字：作为 assistant 的历史发言保留。
			if c := strings.TrimSpace(contents[k]); c != "" {
				out = append(out, llm.ChatMessage{Role: "assistant", Content: truncateRunes(c, 300)})
			}
			continue
		}
		calls := make([]llm.ToolCall, 0, len(rs))
		for i, r := range rs {
			name := ""
			if s, ok := r["tool"].(string); ok {
				name = strings.TrimSpace(s)
			}
			if name == "" && i < len(toolNames) {
				name = toolNames[i]
			}
			if name == "" {
				name = "tool"
			}
			args := ""
			if s, ok := r["args"].(string); ok {
				args = s
			}
			calls = append(calls, llm.ToolCall{
				ID:   fmt.Sprintf("h%d_%d_%d", k.run, k.step, i),
				Type: "function",
				Function: llm.ToolCallFunction{
					Name:      name,
					Arguments: normalizeToolArgs(args),
				},
			})
		}
		out = append(out, llm.NewAssistantToolCalls(truncateRunes(contents[k], 300), calls))
		for i, r := range rs {
			out = append(out, llm.NewToolMessage(calls[i].ID, calls[i].Function.Name, truncateRunes(observationText(r), 500)))
		}
	}
	return out
}

// observationText 取出一条 tool/result 里可回放的正文。
func observationText(r map[string]any) string {
	if s, ok := r["output"].(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	if ok, _ := r["ok"].(bool); !ok {
		return "（这一步失败了，没有输出）"
	}
	return "（空）"
}

// normalizeToolArgs 保证回放的参数是合法 JSON 对象：空串补 {}，
// 截断过或损坏的参数退回 {}，避免提供方因为历史里的坏参数直接拒绝整个请求。
func normalizeToolArgs(args string) string {
	args = strings.TrimSpace(args)
	if args == "" {
		return "{}"
	}
	if !strings.HasPrefix(args, "{") || !strings.HasSuffix(args, "}") {
		return "{}"
	}
	return args
}

package logbuf

// transcript_md.go 推理实况的 Markdown 导出。
//
// 与 BuildTranscriptJSON 共用同一份轮次快照，只改变排版：
// JSON 版仍供开发者调试快照使用，数据导出页的「推理实况」改用本文件。
// 每轮按「思考 → 正文 → 工具调用」排列，并如实标注进行中与尾部截断。

import (
	"fmt"
	"strings"
	"time"
)

// BuildTranscriptMD 把实况轮次渲染为 Markdown，返回文本与轮次数。
func BuildTranscriptMD() (string, int) {
	dump := BuildTranscript()
	meta := dump.Meta

	var out strings.Builder
	out.WriteString("# 推理实况（模型调用轮次）\n\n")
	fmt.Fprintf(&out, "- 生成时间：%s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&out, "- 数据来源：%s\n", meta.Source)
	fmt.Fprintf(&out, "- 轮次：保留 %d 轮（上限 %d，进程内累计 %d 轮，已淘汰 %d）；单轮文本上限 %d 字符\n",
		meta.TurnCount, meta.HistoryCap, meta.Created, meta.Dropped, meta.TextCap)
	if meta.ModelCalls.Calls > 0 {
		fmt.Fprintf(&out, "- 模型调用：进程内累计 %d 次，输入 %d / 输出 %d token\n",
			meta.ModelCalls.Calls, meta.ModelCalls.PromptTokens, meta.ModelCalls.CompletionTokens)
	}
	if meta.HasActive {
		out.WriteString("- 说明：最后一轮仍在进行中，导出的是当时已收到的文本\n")
	}
	out.WriteString("\n")

	if len(dump.Turns) == 0 {
		out.WriteString("_（当前没有可导出的轮次）_\n")
		return out.String(), 0
	}

	for index, turn := range dump.Turns {
		fmt.Fprintf(&out, "## 第 %d 轮 · %s · %s", index+1, turn.Role, turn.StartedAt)
		switch {
		case turn.Active:
			out.WriteString(" · 进行中")
		case turn.DurationMS > 0:
			fmt.Fprintf(&out, " · 耗时 %s", (time.Duration(turn.DurationMS) * time.Millisecond).Round(time.Millisecond))
		}
		out.WriteString("\n\n")
		if turn.Truncated {
			out.WriteString("> 该轮思考或输出超过单轮文本上限，仅保留了尾部。\n\n")
		}

		empty := true
		if strings.TrimSpace(turn.Thinking) != "" {
			empty = false
			out.WriteString("### 思考\n\n")
			out.WriteString(markdownFence(turn.Thinking, "text"))
			out.WriteString("\n")
		}
		if strings.TrimSpace(turn.Content) != "" {
			empty = false
			out.WriteString("### 正文\n\n")
			out.WriteString(markdownFence(turn.Content, "text"))
			out.WriteString("\n")
		}
		if len(turn.Tools) > 0 {
			empty = false
			out.WriteString("### 工具调用\n\n")
			for _, call := range turn.Tools {
				fmt.Fprintf(&out, "- `%s`\n", call)
			}
			out.WriteString("\n")
		}
		if empty {
			out.WriteString("_（本轮没有输出文本或工具调用）_\n\n")
		}
	}
	return out.String(), len(dump.Turns)
}

// markdownFence 用足够长的围栏包裹文本，避免内容里的反引号破坏排版。
func markdownFence(text, language string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + language + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

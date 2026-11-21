package harness

import (
	"fmt"
	"strings"

	"YaraFlow/internal/llm"
)

// SummaryMarker 是摘要块的固定开头。多层压缩靠它区分"摘要"和普通消息：
// 块未到上限时新摘要接在旧块后面，块到上限时才把最老的摘要一起合并。
const SummaryMarker = "[早先工作的摘要]"

// maxSummaryBlocks 是最多保留几块摘要；再多就把它们合并成一块，防止上下文越压越大。
const maxSummaryBlocks = 3

// IsSummaryMessage 判断一条消息是不是压缩产生的摘要块。
func IsSummaryMessage(m llm.ChatMessage) bool {
	return m.Role == "user" && strings.HasPrefix(strings.TrimSpace(m.Content), SummaryMarker)
}

// CountSummaryBlocks 数一条消息列表里有几块摘要。
func CountSummaryBlocks(msgs []llm.ChatMessage) int {
	n := 0
	for _, m := range msgs {
		if IsSummaryMessage(m) {
			n++
		}
	}
	return n
}

// EstimateMessageTokens 粗估一条消息占用的 token。
// 用于按"保留 16% 原文"的口径决定压缩区间；不需要精确，只要相对稳定。
func EstimateMessageTokens(m llm.ChatMessage) int {
	text := []rune(strings.TrimSpace(m.Content))
	n := len(text)*2/3 + 8
	for _, c := range m.ToolCalls {
		n += 30 + len([]rune(c.Function.Arguments))*2/3
	}
	return n
}

// PlanCompactionByTokens 按"从最新往回保留 retainTokens 原文"的规则找压缩区间。
// 压缩阈值按窗口比例、保留尾部约 16%；这里把"保留多少"换成了 token 数，
// 不再用固定消息条数——固定的 keepRecent 在长任务里要么压太少、要么把最近的工作也压掉。
func PlanCompactionByTokens(msgs []llm.ChatMessage, retainTokens int) (start, end int, ok bool) {
	if retainTokens <= 0 || len(msgs) < 6 {
		return 0, 0, false
	}
	sum := 0
	keep := 0
	for i := len(msgs) - 1; i >= 2; i-- {
		sum += EstimateMessageTokens(msgs[i])
		keep++
		if sum >= retainTokens {
			break
		}
	}
	if sum < retainTokens {
		// 整段历史还没达到要保留的尾部预算，没有压缩的必要。
		return 0, 0, false
	}
	return PlanCompaction(msgs, keep)
}

// PlanCompaction 找出可以安全替换掉的历史区间 [start,end)。
// 开头 system/user 永远保留；摘要块不超过 maxSummaryBlocks 时只压块之后的原始消息，
// 新摘要接在已有块后面；块到上限时从第一块开始压，把旧摘要一起并成一块。
// 区间边界不会切断 assistant tool_calls 和它对应的 tool 结果。
func PlanCompaction(msgs []llm.ChatMessage, keepRecent int) (start, end int, ok bool) {
	if keepRecent < 0 {
		keepRecent = 0
	}
	if len(msgs) < 2+keepRecent+4 {
		return 0, 0, false
	}
	start = 2
	blocks := 0
	for start < len(msgs) && IsSummaryMessage(msgs[start]) {
		start++
		blocks++
	}
	if blocks >= maxSummaryBlocks {
		start = 2
	}
	end = len(msgs) - keepRecent
	if end <= start {
		return 0, 0, false
	}
	// 边界前面若是 assistant(tool_calls)，说明它的 tool 结果在区间外，
	// 往前退，直到边界落在 tool 结果或普通消息之后。
	for end > start {
		prev := msgs[end-1]
		if prev.Role == "assistant" && len(prev.ToolCalls) > 0 {
			end--
			continue
		}
		break
	}
	if end-start < 4 {
		return 0, 0, false
	}
	return start, end, true
}

// MessageDigest 把一段历史压成给摘要模型看的纯文本：
// 保留每个工具调用名和结果开头，避免把整段原文再喂一遍。
// 摘要块本身已经是压缩过的事实，截得比普通消息宽松，避免多层压缩把细节一层层磨掉。
func MessageDigest(msgs []llm.ChatMessage, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 3000
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString("[")
		b.WriteString(m.Role)
		b.WriteString("] ")
		if len(m.ToolCalls) > 0 {
			var names []string
			for _, c := range m.ToolCalls {
				names = append(names, c.Function.Name)
			}
			b.WriteString("调用 ")
			b.WriteString(strings.Join(names, ","))
			b.WriteString(" ")
		}
		text := strings.TrimSpace(m.Content)
		if text != "" {
			limit := 400
			if IsSummaryMessage(m) {
				limit = 900
			}
			if m.Role == "tool" {
				// 工具结果的报错常在末尾（PowerShell 前缀很长），留多一点尾巴才能保住失败原因。
				limit = 600
			}
			b.WriteString(clipRunes(text, limit))
		}
		b.WriteString("\n")
		if b.Len() > maxChars*3 {
			break
		}
	}
	out := b.String()
	return clipRunes(out, maxChars)
}

// CompactionPrompt 是让摘要模型产出交接摘要的系统提示。
// 这段摘要会作为下一段唯一的"记忆"，所以必须留下可用的事实：
// 失败过的命令/报错、读过哪些文件的哪些行、已经确认的结论。
// 之前只写"200 字以内、不要写工具名"，模型就把报错和已读行号全丢了，
// 下一段只能从头重读、重试同一条命令（#94/#97 每段都在重来）。
const CompactionPrompt = `你在把一段工作记录压成交接检查点，下一段会拿着它直接接着做。只输出中文，不要代码块，不要解释。
有就写、没有就跳过，按这五项分条：
1. 目标与验收标准；
2. 已经确认的事实与结论（写清文件名和行号）；
3. 已经写出的文件（完整路径）；
4. 试过但不成功的做法：保留命令关键字和报错原文片段，写"不要再试"；
5. 还没做完的、下一步从哪一行/哪个命令开始。
逐字保留：文件路径与行号、关键代码行/签名、精确报错串、带理由的决定。
可以丢：冗长的日志正文、重复读到的同一段内容、已经走通的过程（只留教训）。
不要编造记录里没有的内容，不要写寒暄，500 字以内。`

// CompactionMessage 构造给摘要模型的用户消息。
func CompactionMessage(digest string) string {
	return "把下面这段工作记录压成交接摘要：\n" + digest
}

// CompactionEvent 是写进会话日志的压缩记录。
func CompactionEvent(removed, blocks int, summary string) map[string]any {
	return map[string]any{
		"removed": removed,
		"blocks":  blocks,
		"summary": clipRunes(strings.TrimSpace(summary), 400),
		"note":    fmt.Sprintf("已把 %d 条旧记录压成摘要（现有 %d 块）", removed, blocks),
	}
}

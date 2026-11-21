package psyche

import (
	"fmt"
	"sort"
	"strings"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/harness"
	"YaraFlow/internal/llm"
)

// 观测遮蔽 + 可取回。
//
//   - 最近 obsKeepRounds 轮工具输出保留全文；
//   - 更早的 tool 消息只换成一行占位（带步骤号），assistant 的推理与 tool_calls 原样保留；
//   - 原文按步骤号留在 observationStore 里，需要时用 recall_step 取回片段。
const (
	obsSingleLimit = 64 * 1024  // 单条观测上限（字符）：完整输出留在仓里，供 recall_step 取回
	obsTotalLimit  = 512 * 1024 // 单任务观测总量上限
	// 上下文里保留全文的最近工具轮数。
	// 按轮数保留：6 轮≈一段任务的长度，再早的输出改由 recall_step 按需取回。
	obsKeepRounds  = 6
	obsRecallLines = 24   // recall_step 没带 query/行号时默认给多少行
	obsRecallMax   = 2000 // recall_step 单次返回上限（字符）
	// 单条观测进入上下文的上限：触发后只留头尾。
	// read_file 单次最多返回 8000 字，门槛放在 6KB 才能真的剪到它；
	// 原文仍在仓里，recall_step 能按 query/行区间取回。
	obsInlineThreshold = 6 * 1024
	obsInlineHead      = 3 * 1024
	obsInlineTail      = 1024
)

// clampInlineObservation 把一条过大的工具输出收紧成"开头 + 省略标记 + 结尾"，
// 避免单个巨大结果（编译日志、网页正文）直接挤占当前这轮上下文。
// 完整原文仍按步骤号存在 observationStore 里，标记里写明怎么取回；
// 如果已经落盘（spillPath），同时给出文件路径，让模型可以 read_file 分页看。
func clampInlineObservation(text string, step int, spillPath ...string) string {
	runes := []rune(text)
	if len(runes) <= obsInlineThreshold {
		return text
	}
	omitted := len(runes) - obsInlineHead - obsInlineTail
	ref := fmt.Sprintf("完整输出存在步骤 #%d，需要时用 recall_step {\"step\":%d} 按 query 或行区间取回", step, step)
	if len(spillPath) > 0 && strings.TrimSpace(spillPath[0]) != "" {
		ref += "；也落盘在 " + spillPath[0] + "，可以用 read_file 分页读"
	}
	marker := fmt.Sprintf("\n\n…（中间 %d 字省略；%s）\n\n", omitted, ref)
	out, _ := agentcore.TruncateObservation(text, obsInlineHead+obsInlineTail,
		float64(obsInlineHead)/float64(obsInlineHead+obsInlineTail), marker)
	return out
}

// spillObservation 把一条超长输出落到任务沙箱的 tmp/obs/ 下，返回可 read_file 的相对路径。
// 落盘的实现走 harness.LocalSpillStore；失败就返回空，
// 模型仍可用 recall_step 取回。
func spillObservation(box *Sandbox, taskID int64, step int, tool, text string) string {
	if box == nil || step <= 0 {
		return ""
	}
	body := truncateRunes(text, obsSingleLimit)
	if len([]rune(body)) <= obsInlineThreshold {
		return ""
	}
	root, err := box.Resolve("tmp/obs")
	if err != nil {
		return ""
	}
	store := harness.LocalSpillStore{Root: root, LocatorPrefix: "tmp/obs"}
	ref, err := store.SaveText(fmt.Sprintf("%d", taskID), fmt.Sprintf("%03d-%s", step, tool), "obs", body)
	if err != nil {
		return ""
	}
	return ref.Locator
}

// observation 一步工具输出的全文。
type observation struct {
	Step int
	Tool string
	Args string
	Text string
	Kind string // ""/tool = 工具输出；summary = 压缩摘要
}

// observationStore 任务内观测仓库：按步骤号保存工具输出，超出总预算就丢最旧的。
type observationStore struct {
	items  []*observation
	byStep map[int]*observation
	total  int
}

func newObservationStore() *observationStore {
	return &observationStore{byStep: map[int]*observation{}}
}

// put 保存一步工具输出，返回真正存下来的文本（可能被单条上限截断）。
// 输出为空时不存，返回 false，避免占位行指向一个空记录。
func (s *observationStore) put(step int, tool, args, out string) (string, bool) {
	if s == nil || strings.TrimSpace(out) == "" {
		return "", false
	}
	text := truncateRunes(out, obsSingleLimit)
	item := &observation{Step: step, Tool: tool, Args: truncateRunes(args, 200), Text: text}
	if old, ok := s.byStep[step]; ok {
		s.total -= len(old.Text)
		for i, it := range s.items {
			if it == old {
				s.items = append(s.items[:i], s.items[i+1:]...)
				break
			}
		}
	}
	s.items = append(s.items, item)
	s.byStep[step] = item
	s.total += len(item.Text)
	// 超出总量预算：从最旧的开始丢；被丢掉的步骤 recall_step 会明确说没有。
	for s.total > obsTotalLimit && len(s.items) > 1 {
		old := s.items[0]
		s.items = s.items[1:]
		delete(s.byStep, old.Step)
		s.total -= len(old.Text)
	}
	return text, true
}

func (s *observationStore) get(step int) (*observation, bool) {
	if s == nil {
		return nil, false
	}
	item, ok := s.byStep[step]
	return item, ok
}

// putSummary 把一条压缩摘要放进观测仓：不新增工具，recall_step 只给 query
// 就能跨步骤和旧摘要一起搜回来。
func (s *observationStore) putSummary(summary string) {
	text := truncateRunes(strings.TrimSpace(summary), 2000)
	if s == nil || text == "" {
		return
	}
	s.items = append(s.items, &observation{Tool: "摘要", Text: text, Kind: "summary"})
	s.total += len(text)
	for s.total > obsTotalLimit && len(s.items) > 1 {
		old := s.items[0]
		s.items = s.items[1:]
		delete(s.byStep, old.Step)
		s.total -= len(old.Text)
	}
}

// recall 取回某一步原始输出的片段：query 命中行（前后各一行上下文）、
// start_line/end_line 行区间，或默认开头若干行。只给片段，不倒整段回去。
// 不知道步骤号时：给 query 就跨步骤搜，什么都不给就列出现有步骤。
func (s *observationStore) recall(args string) (string, bool) {
	step := toolArgInt(args, "step")
	query := toolArgString(args, "query")
	if step <= 0 {
		if query != "" {
			return s.search(query)
		}
		return s.list()
	}
	item, ok := s.get(step)
	if !ok {
		return fmt.Sprintf("没有步骤 #%d 的观测记录（可能没保存输出，或者被更早的步骤挤掉了）；需要内容就重新用工具取一次。", step), false
	}
	lines := strings.Split(item.Text, "\n")
	head := fmt.Sprintf("步骤 #%d %s，共 %d 行 / %s", item.Step, item.Tool, len(lines), humanSize(int64(len(item.Text))))

	if query != "" {
		return head + "\n" + recallByQuery(lines, query), true
	}
	start, end := toolArgInt(args, "start_line"), toolArgInt(args, "end_line")
	if start > 0 || end > 0 {
		return head + "\n" + recallByRange(lines, start, end), true
	}
	// 没给范围：只给开头一段，并告诉她怎么缩小。
	n := obsRecallLines
	if len(lines) < n {
		n = len(lines)
	}
	body := recallByRange(lines, 1, n)
	if len(lines) > n {
		body += fmt.Sprintf("\n…（只给了开头 %d 行；要别的片段加 query，或指定 start_line/end_line）", n)
	}
	return head + "\n" + body, true
}

// list 列出现有观测的步骤号与工具名：模型只记得"大概做过"时先看这里。
func (s *observationStore) list() (string, bool) {
	if len(s.items) == 0 {
		return "还没有存下任何工具输出（前面的观测没入仓，或者都被总预算挤掉了）。", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "已经存了 %d 条记录（工具输出 / 旧摘要；要看正文就给 step，或只给 query 跨步骤搜）：\n", len(s.items))
	const show = 10
	for i, n := len(s.items)-1, 0; i >= 0 && n < show; i, n = i-1, n+1 {
		it := s.items[i]
		first := firstLine(it.Text)
		if first == "" {
			first = "（空）"
		}
		if it.Kind == "summary" {
			fmt.Fprintf(&b, "旧摘要 %s · %s\n", humanSize(int64(len(it.Text))), truncateRunes(first, 60))
			continue
		}
		fmt.Fprintf(&b, "#%d %s %s · %s\n", it.Step, it.Tool, humanSize(int64(len(it.Text))), truncateRunes(first, 60))
	}
	if len(s.items) > show {
		fmt.Fprintf(&b, "…（只列最近 %d 步；更早的用 query 搜）", show)
	}
	return strings.TrimSpace(b.String()), true
}

// search 跨步骤搜已存观测，按命中次数取前几步，每步只给命中的几行。
func (s *observationStore) search(query string) (string, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return s.list()
	}
	type scored struct {
		item *observation
		hits int
	}
	var hits []scored
	for _, it := range s.items {
		if n := strings.Count(strings.ToLower(it.Text), q); n > 0 {
			hits = append(hits, scored{item: it, hits: n})
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("已存的 %d 步输出里都没有“%s”。换个词，或者直接用工具重新取一次。", len(s.items), cleanText(query, 40)), false
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].hits != hits[j].hits {
			return hits[i].hits > hits[j].hits
		}
		return hits[i].item.Step > hits[j].item.Step
	})
	var b strings.Builder
	shown := 0
	fmt.Fprintf(&b, "跨步骤命中 %d 步，按相关度取前 %d 步：\n", len(hits), min(len(hits), 3))
	for _, h := range hits {
		if shown >= 3 {
			break
		}
		shown++
		if h.item.Kind == "summary" {
			fmt.Fprintf(&b, "\n[旧摘要，%s]\n", humanSize(int64(len(h.item.Text))))
		} else {
			fmt.Fprintf(&b, "\n[步骤 #%d %s，%s]\n", h.item.Step, h.item.Tool, humanSize(int64(len(h.item.Text))))
		}
		b.WriteString(recallSnippet(h.item.Text, q, 3))
	}
	return truncateRunes(b.String(), obsRecallMax), true
}

// recallSnippet 返回最多 maxLines 行命中的内容（带行号），用于跨步骤搜索。
func recallSnippet(text, lowerQuery string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	var b strings.Builder
	shown := 0
	for i, line := range strings.Split(text, "\n") {
		if !strings.Contains(strings.ToLower(line), lowerQuery) {
			continue
		}
		fmt.Fprintf(&b, "%d: %s\n", i+1, truncateRunes(line, 160))
		shown++
		if shown >= maxLines {
			break
		}
	}
	if shown == 0 {
		return "（这一步只有命中计数，没有可直接显示的行）\n"
	}
	return b.String()
}

// recallByQuery 返回命中的行，前后各带一行上下文，最多 10 处。
func recallByQuery(lines []string, query string) string {
	lower := strings.ToLower(query)
	hits := 0
	used := map[int]bool{}
	var builder []string
	for i, line := range lines {
		if !strings.Contains(strings.ToLower(line), lower) {
			continue
		}
		if hits >= 10 {
			builder = append(builder, "…（命中太多，只列前 10 处；换个更具体的关键词）")
			break
		}
		hits++
		for j := i - 1; j <= i+1; j++ {
			if j < 0 || j >= len(lines) || used[j] {
				continue
			}
			used[j] = true
			builder = append(builder, fmt.Sprintf("%d: %s", j+1, lines[j]))
		}
		builder = append(builder, "---")
	}
	if hits == 0 {
		return fmt.Sprintf("这一步的输出里没有“%s”。可以换关键词，或用 start_line/end_line 直接看区间。", cleanText(query, 40))
	}
	return truncateRunes("命中 "+fmt.Sprint(hits)+" 处：\n"+strings.Join(builder, "\n"), obsRecallMax)
}

// recallByRange 返回 [start,end] 行区间（1 起，含两端），最多 60 行。
func recallByRange(lines []string, start, end int) string {
	if start <= 0 {
		start = 1
	}
	if end <= 0 || end > len(lines) {
		end = len(lines)
	}
	if start > len(lines) {
		return fmt.Sprintf("这一步只有 %d 行，没有第 %d 行。", len(lines), start)
	}
	if end-start+1 > 60 {
		end = start + 59
	}
	var builder []string
	for i := start - 1; i < end; i++ {
		builder = append(builder, fmt.Sprintf("%d: %s", i+1, lines[i]))
	}
	return truncateRunes(strings.Join(builder, "\n"), obsRecallMax)
}

// maskObservations 把上下文里的早期工具观测折叠成一行占位，其余消息原样保留。
// steps 是 tool_call_id → 步骤号；store 用来确认原文还能取回（取不回的就不遮蔽，宁可多占点上下文）。
//
// 两条约束：
//   - read_file 的结果不折叠：它刚读进来的工作材料，折掉只会逼模型整份重读，反而更贵；
//   - 已经折叠过的占位不重复计数，避免同一批观测被反复“裁剪”却没有任何净收益。
//
// 第二个返回值是这次真正折叠了几条；0 表示上下文没有可裁的旧观测。
func maskObservations(msgs []llm.ChatMessage, keepRounds int, steps map[string]int, store *observationStore) ([]llm.ChatMessage, int) {
	return maskObservationsEx(msgs, keepRounds, steps, store, false)
}

// maskObservationsForOverflow 爆窗兜底用：连 read_file 的旧输出也一起折叠。
// 常规压缩保留 read_file 是为了少重读；但窗口已经装不下时，不折它就没救了，
// 原文仍在观测仓里，模型可以用 recall_step 按步骤号取回。
func maskObservationsForOverflow(msgs []llm.ChatMessage, keepRounds int, steps map[string]int, store *observationStore) ([]llm.ChatMessage, int) {
	return maskObservationsEx(msgs, keepRounds, steps, store, true)
}

func maskObservationsEx(msgs []llm.ChatMessage, keepRounds int, steps map[string]int, store *observationStore, foldReadFile bool) ([]llm.ChatMessage, int) {
	if len(msgs) <= 2 || keepRounds <= 0 {
		return msgs, 0
	}
	var starts []int
	for i, m := range msgs {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			starts = append(starts, i)
		}
	}
	if len(starts) <= keepRounds {
		return msgs, 0
	}
	cut := starts[len(starts)-keepRounds]
	out := make([]llm.ChatMessage, len(msgs))
	copy(out, msgs)
	masked := 0
	for i := 2; i < cut; i++ {
		if out[i].Role != "tool" {
			continue
		}
		if out[i].Name == "read_file" && !foldReadFile {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(out[i].Content), "（步骤 #") {
			continue
		}
		step, ok := steps[out[i].ToolCallID]
		if !ok {
			continue
		}
		item, ok := store.get(step)
		if !ok {
			continue
		}
		out[i].Content = fmt.Sprintf("（步骤 #%d %s 的输出已折叠，约 %s；需要时用 recall_step {\"step\":%d} 取回）",
			step, out[i].Name, humanSize(int64(len(item.Text))), step)
		masked++
	}
	if masked == 0 {
		return msgs, 0
	}
	return out, masked
}

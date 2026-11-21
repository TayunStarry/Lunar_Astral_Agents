package psyche

import (
	"os"
	"strings"
	"testing"

	"YaraFlow/internal/llm"
)

func TestObservationStoreRecall(t *testing.T) {
	store := newObservationStore()
	text := "1: package main\n2: \n3: func main() {\n4: \tprintln(\"hi\")\n5: }"
	if _, ok := store.put(12, "read_file", `{"path":"main.go"}`, text); !ok {
		t.Fatal("非空输出应该入仓")
	}

	out, ok := store.recall(`{"step":12,"query":"println"}`)
	if !ok {
		t.Fatalf("按 query 取回失败: %s", out)
	}
	if !strings.Contains(out, "步骤 #12") || !strings.Contains(out, "println") {
		t.Fatalf("取回内容不对: %q", out)
	}

	out, ok = store.recall(`{"step":12,"start_line":3,"end_line":5}`)
	if !ok || !strings.Contains(out, "3: func main()") || !strings.Contains(out, "5: }") {
		t.Fatalf("按行区间取回不对: %q", out)
	}

	out, ok = store.recall(`{"step":12}`)
	if !ok || !strings.Contains(out, "1: package main") {
		t.Fatalf("默认应给开头片段: %q", out)
	}

	// 没记录的步骤：明确说没有，不要假装取到了。
	miss, ok := store.recall(`{"step":99}`)
	if ok {
		t.Fatalf("不存在的步骤不该返回成功: %q", miss)
	}
	if !strings.Contains(miss, "没有步骤 #99") {
		t.Fatalf("缺失步骤的提示不清楚: %q", miss)
	}
}

func TestClampInlineObservationKeepsHeadAndTail(t *testing.T) {
	small := strings.Repeat("a", obsInlineThreshold)
	if got := clampInlineObservation(small, 3); got != small {
		t.Fatal("没超过上限的输出不该被改动")
	}

	big := "HEAD-" + strings.Repeat("m", obsInlineThreshold+100) + "-TAIL"
	got := clampInlineObservation(big, 7)
	if len([]rune(got)) >= len([]rune(big)) {
		t.Fatalf("过大输出应该被收紧: 原 %d 现 %d", len([]rune(big)), len([]rune(got)))
	}
	// 首尾都要留着：结尾往往才是结论/错误信息。
	if !strings.HasPrefix(got, "HEAD-") || !strings.HasSuffix(got, "-TAIL") {
		t.Fatalf("首尾应保留: %q", got[:40]+"..."+got[len(got)-40:])
	}
	if !strings.Contains(got, "步骤 #7") || !strings.Contains(got, "recall_step") {
		t.Fatalf("省略标记要说明怎么取回: %q", got)
	}
}

func TestSpillObservationWritesReadableFile(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	big := "HEAD-" + strings.Repeat("m", obsInlineThreshold+100) + "-TAIL"
	rel := spillObservation(box, 7, 3, "run_project_check", big)
	if rel == "" || !strings.HasPrefix(rel, "tmp/obs/") {
		t.Fatalf("超长输出应落盘: %q", rel)
	}
	abs, err := box.Resolve(rel)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("落盘文件应可读: %v", err)
	}
	if !strings.HasPrefix(string(data), "HEAD-") || !strings.HasSuffix(string(data), "-TAIL") {
		t.Fatalf("落盘内容应完整保留首尾，got %d 字节", len(data))
	}
	inline := clampInlineObservation(big, 3, rel)
	if !strings.Contains(inline, rel) || !strings.Contains(inline, "read_file") {
		t.Fatalf("省略标记应给出落盘路径和读法: %q", inline)
	}
	// 没超过阈值的输出不落盘，避免 tmp 里堆满小文件。
	if rel := spillObservation(box, 7, 4, "read_file", strings.Repeat("a", 100)); rel != "" {
		t.Fatalf("短输出不该落盘: %q", rel)
	}
}

func TestObservationStoreCapsTotal(t *testing.T) {
	store := newObservationStore()
	chunk := strings.Repeat("x", obsSingleLimit)
	for i := 1; i <= 40; i++ {
		store.put(i, "read_file", "{}", chunk)
	}
	if store.total > obsTotalLimit {
		t.Fatalf("总量超预算: %d > %d", store.total, obsTotalLimit)
	}
	if _, ok := store.get(1); ok {
		t.Fatal("最旧的观测应该被挤掉")
	}
	if _, ok := store.get(40); !ok {
		t.Fatal("最新的观测必须留着")
	}
}

func TestObservationRecallAcrossSteps(t *testing.T) {
	store := newObservationStore()
	store.put(3, "read_file", `{"path":"a.go"}`, "package main\nfunc Add() {}")
	store.put(7, "read_file", `{"path":"b.go"}`, "package util\nfunc AddTwice() {}\n// Add 的封装")

	// 不给 step、只给 query：跨步骤搜，命中两步。
	out, ok := store.recall(`{"query":"Add"}`)
	if !ok {
		t.Fatalf("跨步骤搜索失败: %s", out)
	}
	if !strings.Contains(out, "步骤 #3") || !strings.Contains(out, "步骤 #7") {
		t.Fatalf("应命中两步: %q", out)
	}

	// 什么都没给：列出现有步骤，而不是报错。
	list, ok := store.recall(`{}`)
	if !ok || !strings.Contains(list, "#3") || !strings.Contains(list, "#7") {
		t.Fatalf("应列出已有步骤: %q", list)
	}

	// 搜不到：明说没有，不假装取到。
	miss, ok := store.recall(`{"query":"不存在的词"}`)
	if ok || !strings.Contains(miss, "都没有") {
		t.Fatalf("搜不到时应明确说明: ok=%v %q", ok, miss)
	}
}

func TestMaskObservationsKeepsRecentAndMasksOld(t *testing.T) {
	msgs := []llm.ChatMessage{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "task"},
	}
	store := newObservationStore()
	steps := map[string]int{}
	// 8 轮工具往返，每轮 assistant(tool_calls) + tool。
	for i := 1; i <= 8; i++ {
		id := "call" + string(rune('0'+i))
		text := strings.Repeat("line"+string(rune('0'+i))+"\n", 30) + "END" + string(rune('0'+i))
		msgs = append(msgs,
			llm.NewAssistantToolCalls("step "+string(rune('0'+i)), []llm.ToolCall{{ID: id, Function: llm.ToolCallFunction{Name: "search_text"}}}),
			llm.NewToolMessage(id, "search_text", text),
		)
		store.put(i, "search_text", "{}", text)
		steps[id] = i
	}

	got, masked := maskObservations(msgs, 2, steps, store)
	if masked == 0 {
		t.Fatal("应该折叠早期观测")
	}
	// 消息不能整轮删除：动作和推理都还在，只是早期观测被换成占位。
	if len(got) != len(msgs) {
		t.Fatalf("消息数不该变，原 %d 现 %d", len(msgs), len(got))
	}
	if got[0].Role != "system" || got[1].Role != "user" {
		t.Fatalf("system/user 必须保留: %+v", got[:2])
	}
	// 早期观测：折叠成带步骤号的占位。
	if !strings.Contains(got[3].Content, "已折叠") || !strings.Contains(got[3].Content, "步骤 #1") {
		t.Fatalf("早期观测没被折叠: %q", got[3].Content)
	}
	if !strings.Contains(got[3].Content, "recall_step") {
		t.Fatalf("占位里要告诉怎么取回: %q", got[3].Content)
	}
	// 早期动作（assistant 推理 + tool_calls）原样保留。
	if len(got[2].ToolCalls) != 1 || got[2].Content != "step 1" {
		t.Fatalf("动作/推理不该被折叠: %+v", got[2])
	}
	// 最近两轮：全文保留。
	last := got[len(got)-1]
	if !strings.Contains(last.Content, "END8") {
		t.Fatalf("最近的观测应保留全文: %q", last.Content)
	}
	recent := got[len(got)-3]
	if !strings.Contains(recent.Content, "END7") {
		t.Fatalf("最近一轮的观测应保留全文: %q", recent.Content)
	}
}

func TestMaskObservationsSkipsUnknownSteps(t *testing.T) {
	msgs := []llm.ChatMessage{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "task"},
	}
	for i := 0; i < 4; i++ {
		id := "dup" + string(rune('0'+i))
		msgs = append(msgs,
			llm.NewAssistantToolCalls("", []llm.ToolCall{{ID: id, Function: llm.ToolCallFunction{Name: "list_files"}}}),
			llm.NewToolMessage(id, "list_files", "这个查询已经做过一次，结果在上面……"),
		)
	}
	// 跳过的重复调用不建观测记录：这些短消息保留原文，不遮蔽。
	got, masked := maskObservations(msgs, 1, map[string]int{}, newObservationStore())
	if masked != 0 {
		t.Fatalf("没有观测记录时不该有折叠，got %d", masked)
	}
	if strings.Contains(got[3].Content, "已折叠") {
		t.Fatalf("没有观测记录的短输出不该被遮蔽: %q", got[3].Content)
	}
}

// read 工具读进来的原文不折叠；折掉只会逼模型整份重读。
func TestMaskObservationsKeepsReadFileResults(t *testing.T) {
	msgs := []llm.ChatMessage{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "task"},
	}
	store := newObservationStore()
	steps := map[string]int{}
	for i := 1; i <= 6; i++ {
		id := "read" + string(rune('0'+i))
		text := "原文第" + string(rune('0'+i)) + "段"
		msgs = append(msgs,
			llm.NewAssistantToolCalls("", []llm.ToolCall{{ID: id, Function: llm.ToolCallFunction{Name: "read_file"}}}),
			llm.NewToolMessage(id, "read_file", text),
		)
		store.put(i, "read_file", "{}", text)
		steps[id] = i
	}

	got, masked := maskObservations(msgs, 1, steps, store)
	if masked != 0 {
		t.Fatalf("read_file 不应该被折叠，masked=%d", masked)
	}
	if strings.Contains(got[3].Content, "已折叠") {
		t.Fatalf("read_file 的原文不该被折叠: %q", got[3].Content)
	}
}

// 压缩摘要也要能通过 recall_step 的 query 搜回来（不新增工具，省一轮工具定义）。
func TestObservationStoreSearchesSummaries(t *testing.T) {
	store := newObservationStore()
	if _, ok := store.put(3, "read_file", `{"path":"a.md"}`, "文件里写着部署脚本在 scripts/deploy.sh"); !ok {
		t.Fatal("工具输出应入仓")
	}
	store.putSummary("早先整理过部署步骤：先 go build，再把 binary 上传到服务器。")

	out, ok := store.recall(`{"query":"部署"}`)
	if !ok {
		t.Fatalf("按关键词应能搜到摘要: %s", out)
	}
	if !strings.Contains(out, "旧摘要") {
		t.Fatalf("命中摘要时应标出来源: %q", out)
	}

	list, _ := store.recall(`{}`)
	if !strings.Contains(list, "旧摘要") {
		t.Fatalf("不带参数时应能列出旧摘要: %q", list)
	}
}

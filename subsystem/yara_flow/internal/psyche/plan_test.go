package psyche

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"YaraFlow/internal/llm"
)

func TestMarkOpenDoneWhenOutputsPresent(t *testing.T) {
	p := TaskPlan{Items: []PlanItem{
		{Text: "翻群聊记录，收集原话", Status: "pending"},
		{Text: "写入 life/notes/a.md", Status: "doing"},
		{Text: "已经卡住的一步", Status: "blocked"},
	}}
	if n := p.MarkOpenDone("交付物已产出"); n != 2 {
		t.Fatalf("应只收口未完成的两项，got %d", n)
	}
	if len(p.OpenItems()) != 1 {
		t.Fatalf("blocked 项不应被改成 done: %+v", p.Items)
	}
	if p.Items[0].Note != "交付物已产出" {
		t.Fatalf("收口项应带说明: %+v", p.Items[0])
	}
}

func TestPlanProjectFieldNormalize(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	newPlan := TaskPlan{Project: "new", Deliverables: []string{"src/a.js"}}
	if err := newPlan.Normalize(TaskOriginChat, box, false); err != nil {
		t.Fatal(err)
	}
	if newPlan.Project != "new" || len(newPlan.Deliverables) != 1 {
		t.Fatalf("new 项目应保留并允许项目内路径: %+v", newPlan)
	}
	reuse := TaskPlan{Project: "life/projects/tool-1", Deliverables: []string{"src/b.js"}}
	if err := reuse.Normalize(TaskOriginChat, box, false); err != nil {
		t.Fatal(err)
	}
	if reuse.Project != "life/projects/tool-1" {
		t.Fatalf("已有项目目录应保留: %+v", reuse)
	}
	// 越界路径不能当项目目录。
	bad := TaskPlan{Project: "../etc", Deliverables: []string{"src/c.js"}}
	if err := bad.Normalize(TaskOriginChat, box, false); err != nil {
		t.Fatal(err)
	}
	if bad.Project != "" {
		t.Fatalf("非法项目路径应清空: %+v", bad)
	}
}

func TestPlanDropsToolNamesAsSteps(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	plan := TaskPlan{
		Deliverables: []string{"life/notes/a.md"},
		Steps:        []string{"list_files", "outline_file", "写 life/notes/a.md"},
		Items: []PlanItem{
			{Text: "list_files", Status: "pending"},
			{Text: "写 life/notes/a.md", Status: "pending"},
		},
	}
	if err := plan.Normalize(TaskOriginPsyche, box, false); err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 1 || plan.Steps[0] != "写 life/notes/a.md" {
		t.Fatalf("工具名步骤应被丢掉，got %+v", plan.Steps)
	}
	if len(plan.Items) != 1 || plan.Items[0].Text != "写 life/notes/a.md" {
		t.Fatalf("工具名计划项应被丢掉，got %+v", plan.Items)
	}
}

func TestPlanKeepsManyDeliverables(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	var outs []string
	for i := 1; i <= 12; i++ {
		outs = append(outs, fmt.Sprintf("src/f%02d.js", i))
	}
	plan := TaskPlan{Deliverables: outs}
	if err := plan.Normalize(TaskOriginChat, box, false, true); err != nil {
		t.Fatalf("项目计划不该报错: %v", err)
	}
	if len(plan.Deliverables) != 12 {
		t.Fatalf("项目交付物应保留 12 个，实际 %d", len(plan.Deliverables))
	}
	// 普通任务一次也可能要 10 个文件，不能还卡在 8 个。
	plain := TaskPlan{}
	for i := 1; i <= 12; i++ {
		plain.Deliverables = append(plain.Deliverables, fmt.Sprintf("life/notes/f%02d.md", i))
	}
	if err := plain.Normalize(TaskOriginPsyche, box, false); err != nil {
		t.Fatal(err)
	}
	if len(plain.Deliverables) != 12 {
		t.Fatalf("普通任务应保留 12 个，实际 %d", len(plain.Deliverables))
	}
}

type planFakeLLM struct {
	round int
}

func (f *planFakeLLM) Chat([]llm.ChatMessage) (string, error) { return "", nil }

func (f *planFakeLLM) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: `{"title":"计划","summary":"ok"}`}, nil
}

func (f *planFakeLLM) ChatWithTools([]llm.ChatMessage, []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	f.round++
	if f.round == 1 {
		return &llm.ToolCallResponse{
			Content: "先看看房间",
			ToolCalls: []llm.ToolCall{{
				ID: "c1", Type: "function",
				Function: llm.ToolCallFunction{Name: "list_files", Arguments: `{}`},
			}},
			PromptTokens: 100, CompletionTokens: 20,
		}, nil
	}
	return &llm.ToolCallResponse{
		Content:      `{"deliverables":["life/notes/out.md","life/projects/tool/"],"inputs":["life/notes/source.md"],"steps":["看房间","写文件"],"done_when":["两个交付物都存在"]}`,
		PromptTokens: 200, CompletionTokens: 40,
	}, nil
}

func TestPlanTaskUsesReadOnlyReconThenPlan(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/source.md", "# 源\n内容", false); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}
	brief := TaskBrief{Objective: "把源整理成两个交付物", Mode: TaskModeWrite}
	plan, tokens, steps, err := r.planTask(context.Background(), box, brief, TaskOriginPsyche, &planFakeLLM{}, 60000, "", false)
	if err != nil {
		t.Fatalf("规划失败: %v", err)
	}
	if tokens != 360 {
		t.Fatalf("规划 token 统计不对: %d", tokens)
	}
	if len(steps) == 0 || !strings.Contains(steps[0], "看了当前目录") {
		t.Fatalf("规划阶段应留下只读步骤: %+v", steps)
	}
	if len(plan.Deliverables) != 2 || plan.Deliverables[1] != "life/projects/tool/" {
		t.Fatalf("计划交付物不对: %+v", plan)
	}
	if len(plan.Inputs) != 1 || plan.Inputs[0] != "life/notes/source.md" {
		t.Fatalf("计划输入不对: %+v", plan.Inputs)
	}
}

// 规划只给步骤不给文件时，项目里的段落不能直接判 plan_failed：
// 至少把 PROGRESS.md 当交付物，让这一段能读现状并留下进度（#93 就死在这里）。
type emptyDeliverablesLLM struct{}

func (f *emptyDeliverablesLLM) Chat([]llm.ChatMessage) (string, error) { return "", nil }

func (f *emptyDeliverablesLLM) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: `{"project":"","deliverables":[],"steps":[]}`}, nil
}

func (f *emptyDeliverablesLLM) ChatWithTools([]llm.ChatMessage, []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	return &llm.ToolCallResponse{Content: `{"project":"","deliverables":[],"steps":["读项目里的 PROGRESS.md 确认现状","按现状推进一小步","更新 PROGRESS.md"]}`}, nil
}

func TestPlanTaskFallsBackToProgressWhenScoped(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/projects/demo/PROGRESS.md", "# 进度\n", false); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}
	brief := TaskBrief{Objective: "续做 demo 项目", Mode: TaskModeAuto, ProjectDir: "life/projects/demo"}
	plan, _, _, err := r.planTask(context.Background(), box, brief, TaskOriginPsyche, &emptyDeliverablesLLM{}, 60000, "", false)
	if err != nil {
		t.Fatalf("项目里没给交付物时不该直接失败: %v", err)
	}
	found := false
	for _, d := range plan.Deliverables {
		if d == "PROGRESS.md" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应把 PROGRESS.md 收成交付物: %+v", plan.Deliverables)
	}
}

func TestPlanNormalizeMultipleOutputs(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/source.md", "# 源\n内容", false); err != nil {
		t.Fatal(err)
	}
	p := TaskPlan{
		Deliverables: []string{"life/notes/out.md", "life/projects/tool/", "life/downloads/x.zip", "office/tmp/y.txt", "life/notes/out.md"},
		Inputs:       []string{"life/notes/source.md", "life/notes/missing.md"},
		Steps:        []string{"看房间", "写两个文件"},
		DoneWhen:     []string{"两个交付物都存在"},
	}
	if err := p.Normalize(TaskOriginPsyche, box, false); err != nil {
		t.Fatal(err)
	}
	if len(p.Deliverables) != 2 || p.Deliverables[0] != "life/notes/out.md" || p.Deliverables[1] != "life/projects/tool/" {
		t.Fatalf("多交付物清洗不对: %+v", p.Deliverables)
	}
	if len(p.Inputs) != 1 || p.Inputs[0] != "life/notes/source.md" {
		t.Fatalf("输入清洗不对: %+v", p.Inputs)
	}
	if len(p.Steps) != 2 || len(p.DoneWhen) != 1 {
		t.Fatalf("步骤/标准没保留: %+v", p)
	}
}

func TestPlanApplyTodosStatuses(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	p := TaskPlan{
		Deliverables: []string{"life/notes/out.md"},
		Steps:        []string{"看房间", "写文件", "跑一遍"},
	}
	if err := p.Normalize(TaskOriginPsyche, box, false); err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 3 || p.Items[0].Status != "pending" {
		t.Fatalf("步骤应转成 pending 计划项: %+v", p.Items)
	}
	// 整表替换：第 2/3 步完成，第 1 步卡住；旧状态不再残留。
	msg, ok := p.ApplyTodos(`{"todos":[{"content":"看房间","status":"blocked"},{"content":"写文件","status":"completed"},{"content":"跑一遍","status":"completed"}]}`)
	if !ok {
		t.Fatalf("整表替换失败: %s", msg)
	}
	if !strings.Contains(msg, "1 卡住") || !strings.Contains(msg, "2 已完成") {
		t.Fatalf("返回应带 counts: %s", msg)
	}
	if open := p.OpenItems(); len(open) != 1 || open[0] != "看房间" {
		t.Fatalf("未完成项只该剩被卡住的第 1 步: %+v", open)
	}
}

func TestReconcileArtifactsMarksProducedStepsDone(t *testing.T) {
	p := TaskPlan{Items: []PlanItem{
		{Text: "写 DELIVERABLES.md：本次交付文件清单", Status: "pending"},
		{Text: "修复 src/emotion_weight_prototype.js 的映射逻辑", Status: "pending"},
		{Text: "跑通 src/test_emotion_weight.js", Status: "pending"},
		{Text: "看房间", Status: "blocked"},
	}}
	arts := []string{
		"life/projects/情感分析Bot-6/DELIVERABLES.md",
		"life/projects/情感分析Bot-6/src/emotion_weight_prototype.js",
	}
	// 分段续跑时模型没回头标状态：已经落盘的文件对应的步骤不该再算"没做完"。
	if n := p.ReconcileArtifacts(arts); n != 2 {
		t.Fatalf("应按产物对账 2 项，got %d", n)
	}
	open := p.OpenItems()
	if len(open) != 2 || !strings.Contains(open[0], "test_emotion_weight.js") || open[1] != "看房间" {
		t.Fatalf("只该剩没产出的测试步骤和被卡住的步骤: %+v", open)
	}
	if p.Items[0].Note != "已产出" {
		t.Fatalf("对账项应留一句说明: %+v", p.Items[0])
	}
}

func TestPlanNormalizeRequiresDeliverable(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	p := TaskPlan{Steps: []string{"看一眼"}}
	if err := p.Normalize(TaskOriginPsyche, box, false); err == nil {
		t.Fatal("没有交付物的计划不该通过")
	}
}

func TestPlanDropsDeliverablePhrases(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	p := TaskPlan{Deliverables: []string{"10个实际项目文件", "life/notes/a.md"}, Steps: []string{"写 a.md"}}
	if err := p.Normalize(TaskOriginPsyche, box, false); err != nil {
		t.Fatalf("有真实交付物时不该报错: %v", err)
	}
	if len(p.Deliverables) != 1 || p.Deliverables[0] != "life/notes/a.md" {
		t.Fatalf("需求描述不该当成交付物: %+v", p.Deliverables)
	}
}

func TestParseTaskPlanFromText(t *testing.T) {
	raw := "```json\n{\"deliverables\":[\"life/notes/a.md\",\"life/notes/b.js\"],\"inputs\":[],\"steps\":[\"看\",\"写\"],\"done_when\":[\"能跑通\"]}\n```"
	p := ParseTaskPlan(raw)
	if len(p.Deliverables) != 2 || len(p.Steps) != 2 || len(p.DoneWhen) != 1 {
		t.Fatalf("计划解析失败: %+v", p)
	}
}

func TestApplyPlanExpandsOutputs(t *testing.T) {
	b := TaskBrief{Objective: "做一个工具", Mode: TaskModeWrite}
	b.ApplyPlan(TaskPlan{Deliverables: []string{"life/notes/a.md", "life/notes/b.js"}, DoneWhen: []string{"都能打开"}})
	if b.Deliverable != "life/notes/a.md" || len(b.Outputs) != 2 || b.Mode != TaskModeWrite {
		t.Fatalf("计划没合并进工单: %+v", b)
	}
}

func TestGuardAllowsMultipleOutputsAndProjectDir(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	brief := TaskBrief{
		Objective: "做一个小工具",
		Mode:      TaskModeWrite,
		Outputs:   []string{"life/notes/a.md", "life/projects/tool/"},
	}
	call := func(path string) bool {
		tc := llm.ToolCall{Function: llm.ToolCallFunction{
			Name: "write_file", Arguments: `{"path":"` + path + `","content":"x"}`,
		}}
		_, ok := guardToolCall(tc, box, brief, false, nil)
		return ok
	}
	if !call("life/notes/a.md") {
		t.Fatal("计划里的文件应该允许写")
	}
	if !call("life/projects/tool/main.go") {
		t.Fatal("项目目录下的文件应该允许写")
	}
	if !call("life/notes/另一个版本.md") {
		t.Fatal("沙箱里的计划外文件不再按任务拦")
	}
	if !call("office/tmp/scratch.txt") {
		t.Fatal("临时目录应该允许")
	}
}

func TestGuardRequiresReadBeforeEditingExistingFile(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/existing.md", "旧内容", false); err != nil {
		t.Fatal(err)
	}
	brief := TaskBrief{Objective: "改文档", Mode: TaskModeWrite, Outputs: []string{"life/notes/existing.md"}}
	edit := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "edit_file", Arguments: `{"path":"life/notes/existing.md","old_text":"旧","new_text":"新"}`,
	}}
	if _, ok := guardToolCall(edit, box, brief, false, nil); ok {
		t.Fatal("没读过原文就改已有文件，应该拦住")
	}
	if _, ok := guardToolCall(edit, box, brief, false, nil, map[string]bool{"life/notes/existing.md": true}); !ok {
		t.Fatal("读过原文后应该允许 edit_file")
	}

	write := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":"life/notes/existing.md","content":"整份覆盖"}`,
	}}
	if _, ok := guardToolCall(write, box, brief, false, nil); ok {
		t.Fatal("没读过原文就整份覆盖已有文件，应该拦住")
	}
	if _, ok := guardToolCall(write, box, brief, false, map[string]bool{"life/notes/existing.md": true}); !ok {
		t.Fatal("自己刚写过/读过的文件应该允许继续改")
	}

	newFile := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":"life/notes/new.md","content":"新文件"}`,
	}}
	if _, ok := guardToolCall(newFile, box, brief, false, nil); !ok {
		t.Fatal("沙箱里的新文件不再按交付物清单拦")
	}
}

func TestBriefRenderListsAllOutputs(t *testing.T) {
	b := TaskBrief{Objective: "做工具", Outputs: []string{"life/notes/a.md", "life/projects/tool/"}}
	got := b.Render()
	if !strings.Contains(got, "life/notes/a.md") || !strings.Contains(got, "life/projects/tool/") {
		t.Fatalf("工单应列出全部交付物:\n%s", got)
	}
}

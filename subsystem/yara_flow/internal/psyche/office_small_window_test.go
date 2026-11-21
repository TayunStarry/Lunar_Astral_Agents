package psyche

import (
	"context"
	"errors"
	"testing"

	"YaraFlow/internal/llm"
)

// 计划里声明了项目、交付物又写成完整项目路径时，应先换算成项目内相对路径，
// 不能因为一个前缀就把整份计划判成非法。
func TestStripProjectPrefixInPlan(t *testing.T) {
	plan := TaskPlan{
		Project: "life/projects/情感分析Bot-6",
		Deliverables: []string{
			"life/projects/情感分析Bot-6/src/api_handler.js",
			"src/api_client.js",
			"life/notes/别的项目.md",
		},
	}
	stripProjectPrefixInPlan(&plan)

	want := []string{"src/api_handler.js", "src/api_client.js"}
	if len(plan.Deliverables) != len(want) {
		t.Fatalf("交付物=%v，期望 %v", plan.Deliverables, want)
	}
	for i := range want {
		if plan.Deliverables[i] != want[i] {
			t.Fatalf("交付物[%d]=%q，期望 %q", i, plan.Deliverables[i], want[i])
		}
	}
}

// 新建项目（project=new）没有可换算的真实目录，不能误删交付物。
func TestStripProjectPrefixKeepsNewProjectDeliverables(t *testing.T) {
	plan := TaskPlan{Project: "new", Deliverables: []string{"src/main.js"}}
	stripProjectPrefixInPlan(&plan)
	if len(plan.Deliverables) != 1 || plan.Deliverables[0] != "src/main.js" {
		t.Fatalf("new 项目的交付物被改动了：%v", plan.Deliverables)
	}
}

// 8k 窗口下压缩线必须落在窗口内，且输出预留不能等于整个窗口。
func TestCompactionThresholdsSmallWindow(t *testing.T) {
	old := llm.GlobalLLMConfig
	defer func() { llm.GlobalLLMConfig = old }()
	llm.GlobalLLMConfig = llm.LLMConfig{YaraFlow: llm.YaraFlowConfig{
		APIProviders: []llm.APIProvider{{Name: "LocalLLM", ClientType: "local"}},
		LocalModels: llm.LocalModelsConfig{
			CtxSize:    8192,
			EnginePath: "models/llama.cpp/llama-server.exe",
			ModelsDir:  "models",
			PresetFile: "models/models.auto.ini",
			Port:       8080,
		},
		Models: map[string]any{
			"gemma-local": map[string]any{
				"api_provider":     "LocalLLM",
				"model_identifier": "gemma-local",
				"name":             "gemma-local",
				"model_path":       "models/gemma.gguf",
				"mmproj_path":      "models/mmproj.gguf",
				"model_type":       "multimodal",
			},
		},
		ModelTaskConfig: llm.ModelTaskConfig{Office: llm.TaskConfig{
			ModelList: []string{"gemma-local"},
			MaxTokens: 8192,
		}},
	}}

	threshold, retain := compactionThresholds()
	if threshold <= 0 || threshold >= 8192 {
		t.Fatalf("8k 窗口的压缩线应在窗口内，实际 %d", threshold)
	}
	if retain <= 0 || retain >= threshold {
		t.Fatalf("尾部保留=%d 应小于压缩线=%d", retain, threshold)
	}
}

// 小窗口只投放核心工具；给了参考链接才把下载/浏览器加回来。
func TestCompactOfficeTools(t *testing.T) {
	all := officeToolDefinitions()
	brief := TaskBrief{Mode: TaskModeWrite, Objective: "写一个文件"}
	got := compactOfficeTools(all, brief, false)
	if len(got) >= len(all) {
		t.Fatalf("小窗口工具面没有精简：%d/%d", len(got), len(all))
	}
	has := func(name string) bool {
		for _, d := range got {
			if d.Function.Name == name {
				return true
			}
		}
		return false
	}
	for _, name := range []string{"read_file", "write_file", "submit_result"} {
		if !has(name) {
			t.Fatalf("核心工具 %s 被裁掉了", name)
		}
	}
	if has("download_file") {
		t.Fatal("没有参考链接时不该投放 download_file")
	}

	brief.ReferenceURL = "https://example.com/a.zip"
	got = compactOfficeTools(all, brief, false)
	if !has("download_file") || !has("browse") {
		t.Fatal("给了参考链接时应投放下载/浏览器工具")
	}
}

// 真正爆窗时先折叠旧工具输出再跑一次，而不是把整条任务直接判失败。
func TestOfficeOverflowRetryFoldsOldObservations(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	overflow := errors.New("API error: request (8263 tokens) exceeds the available context size (8192 tokens)")
	p := &scriptedProvider{steps: []scriptedStep{
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "write_file", Arguments: `{"path":"a.txt","content":"x"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "read_file", Arguments: `{"path":"a.txt"}`}}}},
		{err: overflow},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "submit_result", Arguments: `{"title":"做完","summary":"写好了","verdict":"done","artifacts":["a.txt"]}`}}}},
	}}
	r := NewWorkRunner(p, box)
	task, err := r.Run(context.Background(), "写 a.txt 再读回来", &RunOptions{
		Brief: &TaskBrief{
			Objective:   "写 a.txt 再读回来",
			Mode:        TaskModeWrite,
			Deliverable: "a.txt",
			Outputs:     []string{"a.txt"},
		},
		MaxRounds:    10,
		MaxToolCalls: 20,
		BudgetTokens: 60000,
	})
	if err != nil {
		t.Fatalf("爆窗后应折叠重试而不是直接失败: %v", err)
	}
	if task == nil || task.Verdict != "done" {
		t.Fatalf("重试后应拿到 done，实际 %+v", task)
	}
	if p.calls < 4 {
		t.Fatalf("爆窗后应重新调用模型，实际调用 %d 次", p.calls)
	}
}

// 常见的爆窗文案都要认得，避免只认 llama-server 一种。
func TestIsContextOverflowError(t *testing.T) {
	cases := []string{
		"request (8263 tokens) exceeds the available context size (8192 tokens)",
		"{\"type\":\"exceed_context_size_error\"}",
		"maximum context length is 8192 tokens",
		"too many tokens in request",
		"模型 gemma 的上下文窗口 8192 装不下本次请求（约 8263 token）",
	}
	for _, c := range cases {
		if !isContextOverflowError(errors.New(c)) {
			t.Fatalf("应识别为上下文超限：%s", c)
		}
	}
	if isContextOverflowError(errors.New("invalid api key")) {
		t.Fatal("普通错误不应被当成上下文超限")
	}
	if isContextOverflowError(nil) {
		t.Fatal("nil 不应被当成上下文超限")
	}
}

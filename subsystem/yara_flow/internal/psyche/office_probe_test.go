package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"YaraFlow/internal/llm"
)

// 真实办公链路探针：设置 YARAFLOW_OFFICE_PROBE=1 才跑。
// 它加载真实模型配置（local_data/lunar_config.json 的 office 池），
// 用临时家目录跑一条最小写任务，把每一次请求的提示词、工具 schema、
// 模型原始回复、工具参数、工具返回和结果卡都落盘到 data/office_probe/。
//
//	$env:YARAFLOW_OFFICE_PROBE="1"
//	go test -tags sqlite_fts5 ./internal/psyche -run TestOfficeProbe -count=1 -v -timeout 30m
func TestOfficeProbe(t *testing.T) {
	if os.Getenv("YARAFLOW_OFFICE_PROBE") != "1" {
		t.Skip("真实办公探针：设置 YARAFLOW_OFFICE_PROBE=1 才运行")
	}

	repoRoot := findRepoRoot(t)
	appWorkDir := filepath.Dir(repoRoot)
	restoreLLM := loadRealLLMConfig(t, repoRoot, appWorkDir)
	defer restoreLLM()

	if !llm.HasTaskModels("office") {
		t.Skip("配置里没有 office 模型池")
	}
	inner := llm.NewRandomModelProvider("office")
	if inner == nil {
		t.Skip("office provider 初始化失败")
	}

	probeDir := filepath.Join(repoRoot, "data", "office_probe")
	if err := os.MkdirAll(probeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := &recordingToolProvider{inner: inner, outDir: probeDir}

	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	runner := NewWorkRunner(rec, box)

	brief := TaskBrief{
		Objective:   "在当前工作目录写一个文件 dsh_probe.txt，三行分别是 dsh-probe / tool-args-ok / done。写完用 read_file 读回来确认，然后调用 present 登记 dsh_probe.txt，最后用 submit_result 提交，verdict=done。",
		Mode:        TaskModeWrite,
		Deliverable: "dsh_probe.txt",
		Outputs:     []string{"dsh_probe.txt"},
		DoneWhen:    []string{"dsh_probe.txt 存在且包含 dsh-probe", "read_file 读回确认过"},
	}

	start := time.Now()
	task, err := runner.Run(context.Background(), brief.Objective, &RunOptions{
		Workdir:      "probe",
		BudgetTokens: 60000,
		Origin:       TaskOriginPsyche,
		Brief:        &brief,
		MaxRounds:    12,
		MaxToolCalls: 30,
		OnStep: func(s StepRecord) {
			raw, _ := json.Marshal(s)
			t.Logf("[STEP] %s", truncateRunes(string(raw), 1200))
		},
	})
	if err != nil {
		t.Fatalf("办公探针运行失败: %v", err)
	}
	raw, _ := json.MarshalIndent(task, "", "  ")
	t.Logf("===== 最终结果卡（用时 %s）=====\n%s", time.Since(start).Round(time.Second), truncateRunes(string(raw), 4000))
	t.Logf("探针明细已写入: %s", probeDir)
}

// recordingToolProvider 记录办公循环每一次模型请求与原始回复。
type recordingToolProvider struct {
	inner  *llm.RandomModelProvider
	outDir string
	seq    int
}

func (p *recordingToolProvider) Chat(messages []llm.ChatMessage) (string, error) {
	return p.inner.Chat(messages)
}

func (p *recordingToolProvider) ChatEx(messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	return p.inner.ChatEx(messages)
}

func (p *recordingToolProvider) ChatWithTools(messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.seq++
	resp, err := p.inner.ChatWithTools(messages, tools)
	p.dump(p.seq, messages, tools, resp, err)
	return resp, err
}

func (p *recordingToolProvider) ChatWithToolsCtx(ctx context.Context, messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.seq++
	resp, err := p.inner.ChatWithToolsCtx(ctx, messages, tools)
	p.dump(p.seq, messages, tools, resp, err)
	return resp, err
}

func (p *recordingToolProvider) dump(seq int, messages []llm.ChatMessage, tools []llm.ToolDefinition, resp *llm.ToolCallResponse, err error) {
	type dumpCall struct {
		Seq      int                   `json:"seq"`
		Messages []llm.ChatMessage     `json:"messages"`
		Tools    []llm.ToolDefinition  `json:"tools"`
		Response *llm.ToolCallResponse `json:"response,omitempty"`
		Error    string                `json:"error,omitempty"`
	}
	d := dumpCall{Seq: seq, Messages: messages, Tools: tools, Response: resp}
	if err != nil {
		d.Error = err.Error()
	}
	raw, _ := json.MarshalIndent(d, "", "  ")
	path := filepath.Join(p.outDir, fmt.Sprintf("call-%02d.json", seq))
	if werr := os.WriteFile(path, raw, 0o644); werr != nil {
		fmt.Printf("[probe] 写文件失败 %s: %v\n", path, werr)
	}

	// 控制台摘要：只打关键规模与原始回复，完整内容见文件。
	systemChars, toolsChars := 0, 0
	if len(messages) > 0 && messages[0].Role == "system" {
		systemChars = len([]rune(messages[0].Content))
	}
	if b, e := json.Marshal(tools); e == nil {
		toolsChars = len(b)
	}
	fmt.Printf("\n===== CALL %02d =====\n", seq)
	fmt.Printf("messages=%d system_chars=%d tools=%d tools_chars=%d\n", len(messages), systemChars, len(tools), toolsChars)
	if len(messages) > 0 && messages[0].Role == "system" {
		fmt.Printf("--- system head ---\n%s\n", truncateRunes(messages[0].Content, 1200))
	}
	if resp != nil {
		fmt.Printf("usage prompt=%d completion=%d cache_hit=%d finish=%s\n",
			resp.PromptTokens, resp.CompletionTokens, resp.PromptCacheHitTokens, resp.FinishReason)
		if resp.ReasoningContent != "" {
			fmt.Printf("--- reasoning ---\n%s\n", truncateRunes(resp.ReasoningContent, 800))
		}
		if resp.Content != "" {
			fmt.Printf("--- content ---\n%s\n", truncateRunes(resp.Content, 800))
		}
		for i, tc := range resp.ToolCalls {
			fmt.Printf("--- tool_call %d: %s ---\n%s\n", i+1, tc.Function.Name, tc.Function.Arguments)
		}
	}
	if err != nil {
		fmt.Printf("--- error ---\n%s\n", err)
	}
}

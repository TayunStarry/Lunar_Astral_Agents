package agentbase_test

// tool_loop_integration_test.go 真实模型下的工具调用闭环：不替换模型入口，
// 走「引擎 → 流式解析 → 工具执行 → 结果回填 → 下一轮」的完整链路。
//
// 覆盖：一轮里的多次工具调用、流式参数拼装是否完整、可恢复失败后的重试、
// 以及最终答复是否真的带上了工具结果。需要设置 HT_TOOL_LOOP=1（会装载 12B 模型）。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/engine/selenode/transport"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// toolLoopRepoRoot 向上找到仓库根（含 AGENTS.md 的目录）。
func toolLoopRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("未找到仓库根目录")
		}
		dir = parent
	}
}

// toolLoopSchema 构造一个只含单个字符串参数的工具定义。
func toolLoopSchema(name, desc, argName string) agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        name,
			Description: desc,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					argName: map[string]any{"type": "string", "description": "参数值"},
				},
				"required": []string{argName},
			},
		},
	}
}

// TestRealToolLoop 真实模型驱动的多轮工具闭环。
func TestRealToolLoop(t *testing.T) {
	if os.Getenv("HT_TOOL_LOOP") != "1" {
		t.Skip("未设置 HT_TOOL_LOOP=1")
	}
	root := toolLoopRepoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer runtime.Shutdown()
	transport.Install()
	defer transport.Uninstall()

	type call struct {
		name string
		arg  string
	}
	var (
		calls   []call
		failOne int // flaky 前两次失败，第三次成功，逼出「失败 → 重试」
	)

	execute := func(_ context.Context, c agentbase.ToolCall) (string, bool, error) {
		// 流式参数必须拼装成合法 JSON，否则这里会直接报错。
		var args struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(c.Function.Arguments), &args); err != nil {
			return "", false, fmt.Errorf("工具参数不是合法 JSON: %q (%v)", c.Function.Arguments, err)
		}
		calls = append(calls, call{name: c.Function.Name, arg: args.Value})
		switch c.Function.Name {
		case "flaky_lookup":
			if failOne < 2 {
				failOne++
				// 可恢复失败：作为工具结果回填（返回 error 会直接中止循环）。
				return fmt.Sprintf("查询失败：临时故障（第 %d 次），请重试。", failOne), false, nil
			}
			return "查询成功：" + args.Value, false, nil
		case "echo_note":
			return "已记录：" + args.Value, false, nil
		}
		return "", false, fmt.Errorf("未知工具: %s", c.Function.Name)
	}

	temperature := 0.2
	// 先验单轮契约：真实请求里模型必须直接给出 tool_calls（不进流式监管），
	// 这样闭环失败时能分清是引擎侧没产出调用，还是 Go 侧的回填/续轮有问题。
	for _, model := range []string{"primary_reasoning", "light_reasoning"} {
		probe, _ := json.Marshal(map[string]any{
			"messages": []map[string]string{
				{"role": "system", "content": "调用工具获取信息，不要凭猜测回答。"},
				{"role": "user", "content": "查询「月亮」的资料。"},
			},
			"tools": []map[string]any{{
				"type": "function",
				"function": map[string]any{
					"name":        "flaky_lookup",
					"description": "按关键词查询资料，可能临时失败",
					"parameters": map[string]any{
						"type":       "object",
						"properties": map[string]any{"value": map[string]any{"type": "string"}},
						"required":   []string{"value"},
					},
				},
			}},
			"tool_choice": "auto",
			"max_tokens":  256,
			"temperature": 0.2,
			"thinking":    false,
		})
		raw, err := runtime.Chat(model, string(probe), nil)
		if err != nil {
			t.Fatalf("%s 单轮工具请求失败: %v", model, err)
		}
		var out struct {
			Text      string `json:"text"`
			ToolCalls []struct {
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("%s 单轮结果不是合法 JSON: %v", model, err)
		}
		if len(out.ToolCalls) == 0 {
			t.Fatalf("%s 单轮没有产出 tool_calls（text=%q）", model, out.Text)
		}
		t.Logf("单轮契约 %s：tool=%s args=%s", model, out.ToolCalls[0].Function.Name,
			out.ToolCalls[0].Function.Arguments)
	}
	agent := agentbase.NewAgent(agentbase.AgentConfig{Label: "工具闭环", MaxRounds: 8, MaxToolResultRunes: -1})
	// 每轮必须给生成上限：引擎默认不截断，若模型在多轮里迟迟不产出 EOG，
	// 单轮会一直生成到上下文上限。512 token 足够覆盖一次工具调用加简短说明。
	extra := agentbase.NoThinkingExtra()
	extra["max_tokens"] = 512
	result, err := agent.RunToolLoop(context.Background(), agentbase.ToolLoopRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: "调用工具获取信息，不要凭猜测回答。"},
			{Role: "user", Content: "先调用 flaky_lookup 查询「月亮」，失败就重试；" +
				"再用 echo_note 记录「甲」和「乙」；最后用一句话总结。"},
		},
		Tools: []agentbase.ToolDefinition{
			toolLoopSchema("flaky_lookup", "按关键词查询资料，可能临时失败", "value"),
			toolLoopSchema("echo_note", "记录一条笔记", "value"),
		},
		Stream: agentbase.StreamRequest{
			Role:        "工具闭环",
			Model:       "primary_reasoning",
			Temperature: &temperature,
			Silent:      true,
			Extra:       extra,
		},
		Execute: execute,
		MaxRounds: 8,
	})
	if err != nil {
		t.Fatalf("工具闭环失败（执行到 %d 次调用）: %v", len(calls), err)
	}

	// 1) 多轮 + 多调用：flaky 至少 3 次（2 次失败 + 1 次成功），echo 两次。
	flaky, echo := 0, 0
	for _, c := range calls {
		switch c.name {
		case "flaky_lookup":
			flaky++
		case "echo_note":
			echo++
		}
	}
	if flaky < 3 {
		t.Fatalf("失败后没有重试到成功：flaky 只调用 %d 次（%v）", flaky, calls)
	}
	if echo < 2 {
		t.Fatalf("同一轮的多工具调用缺失：echo 只调用 %d 次（%v）", echo, calls)
	}
	if result.Rounds < 3 {
		t.Fatalf("轮次过少（%d），没有形成真实的多轮闭环", result.Rounds)
	}

	// 2) 失败必须回填给模型，成功结果必须进入最终答复。
	final := strings.TrimSpace(result.Reply.Text)
	if final == "" {
		final = strings.TrimSpace(agentbase.StringOf(result.Reply.Message.Content))
	}
	if final == "" {
		t.Fatalf("最终答复为空")
	}
	if !strings.Contains(final, "成功") && !strings.Contains(final, "月亮") {
		t.Fatalf("最终答复没有体现工具结果：%q", final)
	}
	for _, marker := range []string{"<|tool_call", "<tool_call|", "<tool_response|", "<unused", "<channel|", "<|channel"} {
		if strings.Contains(final, marker) {
			t.Fatalf("最终答复含未剥离的工具/通道标记 %q: %s", marker, final)
		}
	}
	t.Logf("闭环完成：%d 轮 / %d 次调用，末轮答复=%q", result.Rounds, result.ToolCalls, strings.TrimSpace(final))
	t.Logf("调用序列：%v", calls)
}

package MemoryConsolidator

// agent.go 记忆整合：把一组高度相似的聊天记录整合成一条新的聊天记录，或判定整组无可整理正文。
//
// 模型调用、推理实况、循环监管与失败上报统一走 protocol/agentbase；
// 调用方（生活链）只拿整合结果，不自行构造请求或解析模型输出。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// base 智能体基座：拥有自己的 ID、实况角色名与调用超时。
var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     modelRole,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Consolidate 把一组高度相似的聊天记录整合成一条，或返回舍弃决定。
//
// 结果必须由模型通过工具调用提交：mergeToolName 提交合并正文，
// discardToolName 表示整组没有可整理的明确正文。
// 模型报错、超时、未调用工具或参数不可用都返回错误，由调用方保留原记录不动作。
func Consolidate(ctx context.Context, req Request) (result Result, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	contents := make([]string, 0, len(req.Contents))
	for _, content := range req.Contents {
		if trimmed := strings.TrimSpace(content); trimmed != "" {
			contents = append(contents, trimmed)
		}
	}
	if len(contents) < 2 {
		return Result{}, fmt.Errorf("待整合的记录不足两条")
	}
	system := taskPrompt
	if persona := strings.TrimSpace(agentbase.PromptText(promptRole)); persona != "" {
		system = persona + "\n\n## 本次任务\n\n" + taskPrompt
	}
	temperature := 0.3
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: system},
			{Role: "user", Content: userPrompt(contents)},
		},
		Tools:       toolDefinitions(),
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
		// 与记忆融合、标签生成一致：显式关闭思考，避免推理模型把输出耗在 reasoning 上，
		// 导致还没开始输出正文就结束（空正文会被 Accept 判为失败）。
		Extra: agentbase.NoThinkingExtra(),
	}, agentbase.RetryOptions{
		MaxAttempts:  consolidationAttempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		// 传输成功但没按工具提交、或工具参数不可用，同样交给基座重试。
		Accept: func(reply agentbase.Reply) error {
			_, err := decisionFromReply(reply)
			return err
		},
	})
	if err != nil {
		return Result{}, err
	}
	return decisionFromReply(reply)
}

// decisionFromReply 从工具调用里解析整合结果。
//
// 只接受 mergeToolName 与 discardToolName；未调用工具、调用未知工具或参数不可用都返回错误。
func decisionFromReply(reply agentbase.Reply) (Result, error) {
	for _, call := range reply.ToolCalls {
		switch call.Function.Name {
		case mergeToolName:
			var args struct {
				Content string `json:"content"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
				return Result{}, fmt.Errorf("合并工具参数不是合法 JSON: %w", err)
			}
			content := strings.TrimSpace(args.Content)
			if !hasSubstantiveText(content) {
				return Result{}, fmt.Errorf("合并工具没有提交明确正文")
			}
			return Result{Content: content}, nil
		case discardToolName:
			var args struct {
				Reason string `json:"reason"`
			}
			raw := strings.TrimSpace(call.Function.Arguments)
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &args); err != nil {
					return Result{}, fmt.Errorf("舍弃工具参数不是合法 JSON: %w", err)
				}
			}
			return Result{Discard: true, Reason: strings.TrimSpace(args.Reason)}, nil
		}
	}
	if len(reply.ToolCalls) > 0 {
		return Result{}, fmt.Errorf("模型调用了未知工具 %q", reply.ToolCalls[0].Function.Name)
	}
	return Result{}, fmt.Errorf("模型未调用整合工具")
}

// hasSubstantiveText 判断正文是否还有明确内容（去掉空白、标点与符号后不为空）。
func hasSubstantiveText(text string) bool {
	for _, r := range text {
		if !unicode.IsSpace(r) && !unicode.IsPunct(r) && !unicode.IsSymbol(r) {
			return true
		}
	}
	return false
}

// userPrompt 把待整合的记录编号后交给模型。
func userPrompt(contents []string) string {
	var builder strings.Builder
	builder.WriteString("待整合的聊天记录：\n")
	for index, content := range contents {
		fmt.Fprintf(&builder, "%d. %s\n", index+1, content)
	}
	return builder.String()
}

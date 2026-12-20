package SearchPlanner

// agent.go 搜索者-规划：把自然语言需求一步决策为「管线 + 检索词 + 参数 + 把握」。
// 模型调用、推理实况与循环监管统一走 protocol/agentbase。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// Plan 调用规划模型产出结构化决策；调用或工具参数失败时返回检索管线兜底决策。
// 返回值中的 error 表示模型/工具失败（调用方据此记日志），决策本身仍可用。
func Plan(ctx context.Context, instruction string) (decision Decision, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fallback := Decision{Pipeline: PipelineSearch, Query: instruction}

	// 宿主层确定性规则（PR08v2）：搜索判定完全属于宿主层，高置信度时不经过模型。
	rule := classifySearchIntent(instruction, "")
	if !shouldReviewWithModel(rule) {
		decision := rulePlan(instruction)
		if rule.Confidence < routeConfidenceMin {
			decision.Pipeline = PipelineSearch
			if strings.TrimSpace(decision.Query) == "" {
				decision.Query = instruction
			}
		}
		recordLastPlan(instruction, decision)
		return decision, nil
	}

	// 规则置信度不足时：完全在宿主层内由主模型规划复核；模型层不再提供任何搜索/路由能力。
	system := loadPrompt(promptName)
	if system == "" {
		return fallback, fmt.Errorf("读取规划提示词失败")
	}
	system = renderPrompt(system, "{pipelines}", routeCandidates())
	reply, callErr := chat(ctx, []chatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: instruction},
	})
	if callErr != nil {
		return fallback, fmt.Errorf("路由模型调用失败，按检索管线处理: %w", callErr)
	}
	call, callErr := decisionCall(reply)
	if callErr != nil {
		return fallback, fmt.Errorf("路由模型未按工具提交决策，按检索管线处理: %w", callErr)
	}
	decision, parseErr := decisionFromToolCall(call)
	if parseErr != nil {
		return fallback, fmt.Errorf("路由工具参数校验失败，按检索管线处理: %w", parseErr)
	}
	// 只有依赖检索词的管线才用原始指令兜底；天气等管线空 query 属正常
	if strings.TrimSpace(decision.Query) == "" && pipelineNeedsQuery(decision.Pipeline) {
		decision.Query = instruction
	}
	recordLastPlan(instruction, decision)
	return decision, nil
}

// chat 规划模型单次工具调用：回落主模型，默认请求模型名由引擎解析。
func chat(ctx context.Context, messages []chatMessage) (agentbase.Reply, error) {
	req := agentbase.StreamRequest{
		Agent:       AgentID,
		Role:        modelRole,
		Messages:    messages,
		Tools:       []agentbase.ToolDefinition{decisionTool()},
		ToolChoice:  "required",
		ReportTools: true,
		Timeout:     120 * time.Second,
	}
	temperature, topP, repeatPenalty := 0.2, 0.9, 1.05
	req.Temperature = &temperature
	req.TopP = &topP
	req.RepeatPenalty = &repeatPenalty
	reply, err := agentbase.StreamWithRetry(ctx, req, agentbase.RetryOptions{
		MaxAttempts: loopRetries + 1,
		RetryLoop:   true,
		OnRetry: func(attempt int, err error) {
			logger.Warn("CrystalAstral", "模型输出陷入重复，已中断并重试（%d/%d）", attempt, loopRetries)
		},
	})
	if err != nil {
		return agentbase.Reply{}, err
	}
	// 思考内容不参与判定：只有正文或工具调用才算有效响应。
	if len(reply.ToolCalls) == 0 && strings.TrimSpace(reply.Text) == "" {
		return reply, fmt.Errorf("模型 API 返回空响应")
	}
	return reply, nil
}

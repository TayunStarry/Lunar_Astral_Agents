package SearchPlanner

// agent.go 搜索者-规划：把自然语言需求一步决策为「管线 + 检索词 + 参数 + 把握」。
// 模型调用、推理实况与循环监管统一走 protocol/agentbase。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// Plan 调用规划模型产出结构化决策；调用或工具参数失败时返回检索管线兜底决策。
// 返回值中的 error 表示模型/工具失败（调用方据此记日志），决策本身仍可用。
func Plan(ctx context.Context, instruction string) (decision Decision, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fallback := Decision{Pipeline: PipelineSearch, Query: instruction}

	// 先验路由工具优先：规则/轻量模型完成天气与网页检索判定，无需卸载主模型。
	if agentbase.NativePriorInvokeEnabled() {
		if decision, ok := priorPlan(ctx, instruction); ok {
			recordLastPlan(instruction, decision)
			return decision, nil
		}
	}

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

// priorPlan 通过先验路由工具判定搜索管线；输出不可用/非法时返回 false 交由模型规划兜底。
func priorPlan(ctx context.Context, instruction string) (Decision, bool) {
	payload, err := json.Marshal(map[string]any{
		"task":  "search_route",
		"input": map[string]any{"text": instruction},
		"params": map[string]any{
			"instruction": instruction,
			// 规则高置信度直接返回；弱关键词再让 model 复核。
			"use_model": true,
		},
	})
	if err != nil {
		return Decision{}, false
	}
	raw, err := agentbase.PriorInvoke(ctx, string(payload))
	if err != nil {
		logger.SubWarn("CrystalAstral", "SearchPlanner", "先验路由工具判定失败，回落模型规划: %v", err)
		return Decision{}, false
	}
	var out struct {
		Result struct {
			Pipeline   string  `json:"pipeline"`
			Query      string  `json:"query"`
			City       string  `json:"city"`
			Confidence float64 `json:"confidence"`
			Source     string  `json:"source"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		logger.SubWarn("CrystalAstral", "SearchPlanner", "先验路由响应解析失败，回落模型规划: %v", err)
		return Decision{}, false
	}
	pipeline := strings.ToLower(strings.TrimSpace(out.Result.Pipeline))
	if !knownPipeline(pipeline) {
		return Decision{}, false
	}
	// 把握不足时与模型规划保持同一语义：回落联网检索。
	conf := out.Result.Confidence
	if conf <= 0 || conf > 1 {
		conf = 0.8
	}
	if conf < routeConfidenceMin {
		pipeline = PipelineSearch
	}
	query := strings.TrimSpace(out.Result.Query)
	if query == "" {
		query = instruction
	}
	decision := Decision{Pipeline: pipeline, Query: query, Confidence: &conf}
	if city := strings.TrimSpace(out.Result.City); city != "" {
		decision.Args = map[string]any{"city": city}
	}
	return decision, true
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

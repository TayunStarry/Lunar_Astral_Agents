package LifePlanner

// agent.go 生活规划：为一次生活事件设计带分支的情境模板。
//
// 智能体只产出结构化事件模板（通过 submit_life_event 工具提交），
// 不写人格对话台词、不固定先手后手或每步剧情；月华与琉璃在运行时
// 根据自己的状态与意愿选择行动，生活引擎负责结算后果并推进分支。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     RoleName,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Plan 根据主题与当前时段设计一张带分支的生活事件模板。
func Plan(ctx context.Context, req Request) (EventTemplate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.Theme = strings.TrimSpace(req.Theme)
	if req.Theme == "" {
		return EventTemplate{}, fmt.Errorf("生活主题为空")
	}
	period := normalizePeriod(req.Period)
	if period == "" {
		return EventTemplate{}, fmt.Errorf("昼夜时段无效: %q", req.Period)
	}
	req.Period = period

	system, err := prompts.Read(promptFile)
	if err != nil {
		return EventTemplate{}, fmt.Errorf("读取生活规划提示词失败: %w", err)
	}
	user := buildUserPrompt(req)

	var parsed EventTemplate
	var parseErr error
	temperature := 0.9
	_, err = base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: user},
		},
		Tools:       []agentbase.ToolDefinition{submitSchema()},
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		Accept: func(reply agentbase.Reply) error {
			tpl, err := templateFromReply(reply)
			if err != nil {
				parseErr = err
				return err
			}
			tpl.Normalize()
			if tpl.Period == "" {
				tpl.Period = period
			}
			if err := tpl.Validate(period); err != nil {
				parseErr = err
				return err
			}
			parsed = tpl
			parseErr = nil
			return nil
		},
	})
	if err != nil {
		if parseErr != nil {
			logger.Warn(Module, "[生活规划] 分支事件模板不可用: %v", parseErr)
		}
		return EventTemplate{}, err
	}
	if parsed.Title == "" {
		return EventTemplate{}, fmt.Errorf("生活规划未返回有效分支事件模板: %v", parseErr)
	}
	logger.Info(Module, "[生活规划] 已设计分支事件「%s」，%d 个节点（%s）", parsed.Title, len(parsed.Nodes), req.Period)
	return parsed, nil
}

func buildUserPrompt(req Request) string {
	var builder strings.Builder
	builder.WriteString("## 本次生活事件模板设计\n\n")
	builder.WriteString("- 主题：")
	builder.WriteString(req.Theme)
	builder.WriteString("\n- 日期：")
	builder.WriteString(req.Date)
	if req.Weekday != "" {
		builder.WriteString("（")
		builder.WriteString(req.Weekday)
		builder.WriteString("）")
	}
	if req.Clock != "" {
		builder.WriteString("\n- 当前时刻：")
		builder.WriteString(req.Clock)
	}
	builder.WriteString("\n- 当前时段：")
	if req.Period == PeriodNight {
		builder.WriteString("夜晚（模板 period 只能是 night 或 any；不得写 day）")
	} else {
		builder.WriteString("白天（模板 period 只能是 day 或 any；不得写 night）")
	}
	if len(req.RecentTitles) > 0 {
		builder.WriteString("\n- 最近已经发生过的事件（避免重复）：")
		builder.WriteString(strings.Join(req.RecentTitles, "、"))
	}
	builder.WriteString("\n\n请设计一个情境自然、分支有真实后果、能让人自行决定怎么做的带分支事件模板，并通过 ")
	builder.WriteString(submitToolName)
	builder.WriteString(" 提交。不要写台词，不要写死任何角色名，不要固定谁先行动或每步必须发生什么。")
	return builder.String()
}

func templateFromReply(reply agentbase.Reply) (EventTemplate, error) {
	if len(reply.ToolCalls) == 0 {
		return EventTemplate{}, fmt.Errorf("模型未调用 %s", submitToolName)
	}
	for _, call := range reply.ToolCalls {
		if call.Function.Name != submitToolName {
			continue
		}
		var tpl EventTemplate
		if err := json.Unmarshal([]byte(call.Function.Arguments), &tpl); err != nil {
			return EventTemplate{}, fmt.Errorf("事件模板 JSON 解析失败: %w", err)
		}
		return tpl, nil
	}
	return EventTemplate{}, fmt.Errorf("模型未调用 %s", submitToolName)
}

func submitSchema() agentbase.ToolDefinition {
	stringProp := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	effectsMapSchema := func(description string, limit int) map[string]any {
		valueSchema := map[string]any{"type": "integer", "minimum": -limit, "maximum": limit}
		return map[string]any{
			"type":                 "object",
			"description":          description,
			"additionalProperties": false,
			"properties": map[string]any{
				"self":    valueSchema,
				"other":   valueSchema,
				"lunar":   valueSchema,
				"crystal": valueSchema,
			},
		}
	}
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name: submitToolName,
			Description: "提交完整的生活事件分支模板：情境节点 + 可选行动 + 行动后果（已执行操作/已发生事件）+ 类型化数值效果。" +
				"禁止写台词、禁止写死月华或琉璃、禁止固定先后手或固定每步剧情。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"theme":    stringProp("主题"),
					"title":    stringProp("事件标题"),
					"period":   map[string]any{"type": "string", "enum": []string{PeriodDay, PeriodNight, PeriodAny}, "description": "事件时段；不得与当前昼夜冲突"},
					"location": stringProp("主要地点，具体明确"),
					"premise":  stringProp("开场情境：客观发生了什么、现场有什么，行动者中性，不写台词，不写死角色名"),
					"start":    stringProp("起始节点 id，必须是决策节点"),
					"nodes": map[string]any{
						"type":        "array",
						"minItems":    MinNodes,
						"maxItems":    MaxNodes,
						"description": "情境节点列表（5-12 个）；必须无环、所有节点从 start 可达、所有路径最终抵达结束节点，至少 3 个决策节点与 2 个结束节点",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":        stringProp("节点 id，模板内唯一，如 arrival / inspect_result / ending"),
								"situation": stringProp("当前情境：客观可见的场景、物品与变化；行动者中性，不写台词、不写死角色名，能兼容所有进入该节点的分支"),
								"terminal":  map[string]any{"type": "boolean", "description": "true 表示结束节点，此时不应有 options"},
								"options": map[string]any{
									"type":        "array",
									"minItems":    MinOptions,
									"maxItems":    MaxOptions,
									"description": "决策节点可采取的行动（2-4 个），按行动者自己的意愿自由选择；结束节点留空",
									"items": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"id":    stringProp("选项 id，同一节点内唯一"),
											"label": stringProp("行动名称：行动者视角的中性短句，不写角色名、不写台词"),
											"guard": map[string]any{
												"type":        "object",
												"description": "可选前置条件；花费星月币时必须声明 min_coins",
												"properties": map[string]any{
													"min_coins":        map[string]any{"type": "integer", "minimum": 0, "maximum": MaxGuardCoins},
													"min_satiety_self": map[string]any{"type": "integer", "minimum": 0, "maximum": MaxSatiety},
												},
												"additionalProperties": false,
											},
											"next":      stringProp("选择该行动后进入的节点 id"),
											"operation": stringProp("已执行操作：行动者中性的客观操作事实，用于账本"),
											"event":     stringProp("已发生事件：该行动带来的客观结果/世界变化，行动者中性，用于账本与场景气泡"),
											"effects": map[string]any{
												"type":                 "object",
												"description":          "类型化数值效果；mood/satiety 的键只能是 self（行动者）/other（对方）/lunar/crystal，动作至少有一个非零效果",
												"additionalProperties": false,
												"properties": map[string]any{
													"mood":    effectsMapSchema("心情值变化，绝对值不超过 12", MaxOptionMood),
													"satiety": effectsMapSchema("饱食度变化，绝对值不超过 25", MaxOptionSatiety),
													"coins":   map[string]any{"type": "integer", "minimum": -MaxOptionCoins, "maximum": MaxOptionCoins, "description": "星月币变化；负数消费必须有 guard.min_coins"},
												},
											},
										},
										"required":             []string{"id", "label", "next", "operation", "event", "effects"},
										"additionalProperties": false,
									},
								},
							},
							"required":             []string{"id", "situation"},
							"additionalProperties": false,
						},
					},
				},
				"required":             []string{"theme", "title", "period", "location", "premise", "start", "nodes"},
				"additionalProperties": false,
			},
		},
	}
}

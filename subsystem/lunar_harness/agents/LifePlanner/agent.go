package LifePlanner

// agent.go 生活规划：为每次生活事件做深度设计。
//
// 智能体只产出结构化事件方案（通过 submit_life_event 工具提交），
// 不直接对用户说话、不派发执行器；事件由生活链按步骤推进，
// 每一步再交给月华与琉璃的对话回合自然展开。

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

// Plan 根据主题与当前时段设计一个完整生活事件。
func Plan(ctx context.Context, req Request) (EventPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.Theme = strings.TrimSpace(req.Theme)
	if req.Theme == "" {
		return EventPlan{}, fmt.Errorf("生活主题为空")
	}
	period := normalizePeriod(req.Period)
	if period == "" {
		return EventPlan{}, fmt.Errorf("昼夜时段无效: %q", req.Period)
	}
	req.Period = period

	system, err := prompts.Read(promptFile)
	if err != nil {
		return EventPlan{}, fmt.Errorf("读取生活规划提示词失败: %w", err)
	}
	user := buildUserPrompt(req)

	var parsed EventPlan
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
			plan, err := planFromReply(reply)
			if err != nil {
				parseErr = err
				return err
			}
			plan.Normalize()
			if err := plan.Validate(period); err != nil {
				parseErr = err
				return err
			}
			parsed = plan
			parseErr = nil
			return nil
		},
	})
	if err != nil {
		if parseErr != nil {
			logger.Warn(Module, "[生活规划] 事件方案不可用: %v", parseErr)
		}
		return EventPlan{}, err
	}
	if parsed.Title == "" {
		return EventPlan{}, fmt.Errorf("生活规划未返回有效方案: %v", parseErr)
	}
	logger.Info(Module, "[生活规划] 已设计事件「%s」，共 %d 步（%s）", parsed.Title, len(parsed.Steps), req.Period)
	return parsed, nil
}

func buildUserPrompt(req Request) string {
	var builder strings.Builder
	builder.WriteString("## 本次生活事件设计\n\n")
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
		builder.WriteString("夜晚（步骤 time_of_day 只能是 night 或 any；不得写 day）")
	} else {
		builder.WriteString("白天（步骤 time_of_day 只能是 day 或 any；不得写 night）")
	}
	if len(req.RecentTitles) > 0 {
		builder.WriteString("\n- 最近已经发生过的事件（避免重复）：")
		builder.WriteString(strings.Join(req.RecentTitles, "、"))
	}
	builder.WriteString("\n\n请设计一个完整、有起伏、逻辑自洽的生活事件，并通过 ")
	builder.WriteString(submitToolName)
	builder.WriteString(" 提交。")
	return builder.String()
}

func planFromReply(reply agentbase.Reply) (EventPlan, error) {
	if len(reply.ToolCalls) == 0 {
		return EventPlan{}, fmt.Errorf("模型未调用 %s", submitToolName)
	}
	for _, call := range reply.ToolCalls {
		if call.Function.Name != submitToolName {
			continue
		}
		var plan EventPlan
		if err := json.Unmarshal([]byte(call.Function.Arguments), &plan); err != nil {
			return EventPlan{}, fmt.Errorf("事件方案 JSON 解析失败: %w", err)
		}
		return plan, nil
	}
	return EventPlan{}, fmt.Errorf("模型未调用 %s", submitToolName)
}

func submitSchema() agentbase.ToolDefinition {
	stringProp := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	charactersProp := map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string", "enum": []string{CharacterLunar, CharacterCrystal}},
		"description": "参与人物，只能取「月华」「琉璃」",
	}
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        submitToolName,
			Description: "提交完整的生活事件设计（开始、经过、结尾、地点、人物、收获、付出、4-16 个步骤，每步固定 6 个轮次节拍）。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"theme":      stringProp("主题"),
					"title":      stringProp("事件标题"),
					"outline":    stringProp("完整事件纲要：按时间顺序交代开始、经过、结尾、地点、人物、收获与付出，供日记使用"),
					"start":      stringProp("开始：事件如何开始"),
					"process":    stringProp("经过：事件的主要发展"),
					"ending":     stringProp("结尾：事件如何收束"),
					"location":   stringProp("地点：事件发生的主要场所"),
					"characters": charactersProp,
					"reward":     stringProp("收获：事件带来的收获"),
					"cost":       stringProp("付出：事件付出的时间、精力或代价"),
					"steps": map[string]any{
						"type":        "array",
						"minItems":    MinSteps,
						"maxItems":    MaxSteps,
						"description": "事件步骤，4-16 步，按时间顺序推进；第一步为开始，最后一步为结尾",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"stage": map[string]any{"type": "string", "description": "阶段：开始 / 经过 / 结尾"},
								"title": stringProp("步骤标题"),
								"time_of_day": map[string]any{
									"type":        "string",
									"enum":        []string{PeriodDay, PeriodNight, PeriodAny},
									"description": "该步骤所属时段：室内或昼夜皆可的活动优先用 any；只能在白天用 day，只能在夜晚用 night；不得与当前时段冲突",
								},
								"location":   stringProp("具体地点"),
								"characters": charactersProp,
								"plot":       stringProp("具体剧情发展：这一阶段发生了什么、人物如何反应"),
								"action":     stringProp("具体行为内容：人物在这一步实际做了什么"),
								"incident":   stringProp("随机插曲：让事件有起伏的小意外或小发现"),
								"mood_effects": map[string]any{
									"type":        "array",
									"minItems":    1,
									"description": "本步骤带来的心情变化，必须与剧情方向一致",
									"items": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"character": map[string]any{"type": "string", "enum": []string{CharacterLunar, CharacterCrystal}},
											"mood":      map[string]any{"type": "string", "description": "情绪标签，只能取基础情绪词表（开心、愤怒、伤心、好奇、无聊、失望、厌倦、担忧、恐慌、满足、遗憾、焦急、期待）"},
											"strength":  map[string]any{"type": "number", "description": "推动强度，0.05-0.5；正向情绪用正向词表，负向情绪用负向词表"},
											"reason":    stringProp("情节上的原因"),
										},
										"required":             []string{"character", "mood", "strength", "reason"},
										"additionalProperties": false,
									},
								},
								"beats": map[string]any{
									"type":        "array",
									"minItems":    MinBeats,
									"maxItems":    MaxBeats,
									"description": "本步骤内的轮次节拍，固定 6 个：先手发言、后手接应、先手回应、后手回应、先手补充、后手补充",
									"items": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"focus":     map[string]any{"type": "string", "enum": []string{"先手", "后手"}, "description": "本轮发言侧重：奇数拍为先手、偶数拍为后手（实际人名由开场者决定，不要写死月华/琉璃）"},
											"goal":      stringProp("本轮对话要达成的推进，具体到要提出、确认、反驳或决定什么"),
											"detail":    stringProp("本轮可抓住的具体细节、动作、道具或感官（不要抽象概括）"),
											"turn":      stringProp("本轮的小转折、阻碍或插曲，不能只是顺着附和"),
											"end_state": stringProp("本轮结束时应落到的状态，让人能接下一轮"),
										},
										"required":             []string{"focus", "goal", "detail", "turn", "end_state"},
										"additionalProperties": false,
									},
								},
							},
							"required": []string{
								"stage", "title", "time_of_day", "location", "characters",
								"plot", "action", "incident", "mood_effects", "beats",
							},
							"additionalProperties": false,
						},
					},
				},
				"required": []string{
					"theme", "title", "outline", "start", "process", "ending",
					"location", "characters", "reward", "cost", "steps",
				},
				"additionalProperties": false,
			},
		},
	}
}

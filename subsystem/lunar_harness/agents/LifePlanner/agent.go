package LifePlanner

// agent.go 生活规划：产出一条「归属某人 + 想做什么」的设想。
//
// 模型必须通过工具提交，正文不予采纳；返回结果在本地再校验一次，
// 避免模型给出不存在的能力或归属错配。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// base 智能体基座：拥有自己的 ID、实况角色名与调用超时。
var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     RoleName,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Plan 产出一条生活规划设想。
func Plan(ctx context.Context, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(req.Abilities) == 0 {
		return Result{}, fmt.Errorf("没有可规划的能力")
	}
	system, err := prompts.Read(promptFile)
	if err != nil {
		return Result{}, fmt.Errorf("读取生活规划提示词失败: %w", err)
	}
	temperature := 0.7
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: buildUserPrompt(req)},
		},
		Tools:       toolDefinitions(req.Abilities),
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
		Extra:       agentbase.NoThinkingExtra(),
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		Accept: func(reply agentbase.Reply) error {
			_, err := resultFromReply(reply, req.Abilities)
			return err
		},
	})
	if err != nil {
		logger.Warn(RoleName, "规划调用失败: %v", err)
		return Result{}, err
	}
	return resultFromReply(reply, req.Abilities)
}

// buildUserPrompt 组装当前时间、两个人格的设定与心情、近期愿望与可选能力。
//
// 规划正文由「另一个人格」说出：归属哪一方，就用另一方的人设与心情写这句话。
func buildUserPrompt(req Request) string {
	var builder strings.Builder
	builder.WriteString("当前时间：")
	if req.Now.IsZero() {
		builder.WriteString("未知")
	} else {
		builder.WriteString(req.Now.Format("2006-01-02 15:04"))
	}
	builder.WriteString("\n月华的心情：")
	builder.WriteString(moodOf(req.Moods, "lunar"))
	builder.WriteString("\n琉璃的心情：")
	builder.WriteString(moodOf(req.Moods, "crystal"))

	builder.WriteString("\n\n谁去做什么，决定谁来开口：\n")
	builder.WriteString("- owner 填 crystal：这件事由琉璃去做，这句话由月华来说（用月华的设定与心情），正文必须以「琉璃，」开头。\n")
	builder.WriteString("- owner 填 lunar：这件事由月华去做，这句话由琉璃来说（用琉璃的设定与心情），正文必须以「月华，」开头。\n")
	builder.WriteString("- 开头叫的是接手的那个人：琉璃开口时叫月华，写成「月华，一起看段深海纪录片吧」；" +
		"绝不能出现「琉璃，……吧」这种自己叫自己的写法。\n")
	builder.WriteString("- 心情只取开口那个人的，不要拿接手那个人的心情说话。\n")

	builder.WriteString("\n两个人格的完整设定如下，写话时直接照它说话，不要另起一套语气：\n")
	builder.WriteString("\n### 月华\n")
	builder.WriteString(personaVoiceOf(req.Voices, "lunar"))
	builder.WriteString("\n### 琉璃\n")
	builder.WriteString(personaVoiceOf(req.Voices, "crystal"))

	if len(req.Records) > 0 {
		builder.WriteString("\n\n最近的情况：\n")
		for _, record := range req.Records {
			if record = strings.TrimSpace(record); record == "" {
				continue
			}
			builder.WriteString("- ")
			builder.WriteString(record)
			builder.WriteString("\n")
		}
	}
	builder.WriteString("\n可以做点什么：\n")
	for _, ability := range req.Abilities {
		builder.WriteString("- ")
		builder.WriteString(ability.ID)
		builder.WriteString("（")
		builder.WriteString(ability.Label)
		builder.WriteString("，")
		builder.WriteString(ability.Owner)
		builder.WriteString("）：")
		builder.WriteString(ability.Hint)
		builder.WriteString("\n")
	}
	builder.WriteString("\n只能从上面列出的能力里选一项，调用 ")
	builder.WriteString(submitToolName)
	builder.WriteString(" 提交。不要输出正文。")
	return builder.String()
}

// personaVoiceOf 取一侧人格设定；未接入时给一句中性说明，保证提示词不缺块。
func personaVoiceOf(voices map[string]string, persona string) string {
	if voice := strings.TrimSpace(voices[persona]); voice != "" {
		return voice
	}
	return "（这一侧的人设未接入，按普通朋友的口吻说话）"
}

// moodOf 取某人心情，缺省为平静。
func moodOf(moods map[string]string, owner string) string {
	if label := strings.TrimSpace(moods[owner]); label != "" {
		return label
	}
	return "平静"
}

// toolDefinitions 生成规划提交工具。
func toolDefinitions(abilities []Ability) []agentbase.ToolDefinition {
	categories := make([]string, 0, len(abilities))
	owners := make([]string, 0, 2)
	ownerSeen := map[string]bool{}
	for _, ability := range abilities {
		categories = append(categories, ability.ID)
		if !ownerSeen[ability.Owner] {
			ownerSeen[ability.Owner] = true
			owners = append(owners, ability.Owner)
		}
	}
	return []agentbase.ToolDefinition{{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        submitToolName,
			Description: "提交一条生活规划：想做的一件具体的事、由哪个人格去做，以及开口邀请对方的那句话。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"owner": map[string]any{
						"type":        "string",
						"description": "承接这件事的人格",
						"enum":        owners,
					},
					"category": map[string]any{
						"type":        "string",
						"description": "要做的事所属的能力",
						"enum":        categories,
					},
					"message": map[string]any{
						"type": "string",
						"description": "由另一个人格说出口的一句话：照该人格的设定与心情，像在聊天里喊对方。" +
							"开头必须是被叫去做事的那个人格的名字（owner=lunar 时以「月华，」开头，" +
							"owner=crystal 时以「琉璃，」开头），不能以开口者自己的名字开头。" +
							"一到两句口语，不要编号、不要任务说明、不要写「生活计划」这种词",
					},
				},
				"required":             []string{"owner", "category", "message"},
				"additionalProperties": false,
			},
		},
	}}
}

// resultFromReply 解析并校验工具提交的规划。
func resultFromReply(reply agentbase.Reply, abilities []Ability) (Result, error) {
	allow := make(map[string]string, len(abilities))
	for _, ability := range abilities {
		allow[ability.ID] = ability.Owner
	}
	for _, call := range reply.ToolCalls {
		if call.Function.Name != submitToolName {
			continue
		}
		var args struct {
			Owner    string `json:"owner"`
			Category string `json:"category"`
			Message  string `json:"message"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			return Result{}, fmt.Errorf("规划工具参数不是合法 JSON: %w", err)
		}
		owner := strings.TrimSpace(args.Owner)
		category := strings.TrimSpace(args.Category)
		message := strings.TrimSpace(args.Message)
		if message == "" {
			return Result{}, fmt.Errorf("规划没有提交要说的那句话")
		}
		expected, ok := allow[category]
		if !ok {
			return Result{}, fmt.Errorf("规划选择了不可用能力 %q", category)
		}
		if owner != expected {
			return Result{}, fmt.Errorf("能力 %q 应归属 %s，模型给了 %s", category, expected, owner)
		}
		// 正文必须点名接手的那个：写成开口者自己的名字就是「琉璃叫琉璃」，
		// 这里直接判失败，让上层重试；重试仍不合格时本轮不产出规划。
		addressed, sender := planSpeakers(owner)
		if !strings.HasPrefix(message, addressed) {
			return Result{}, fmt.Errorf("规划正文必须由%s以「%s，」开头叫%s，模型给的是 %q",
				sender, addressed, addressed, message)
		}
		return Result{Owner: owner, Category: category, Message: message}, nil
	}
	if len(reply.ToolCalls) > 0 {
		return Result{}, fmt.Errorf("模型调用了未知工具 %q", reply.ToolCalls[0].Function.Name)
	}
	return Result{}, fmt.Errorf("模型未调用生活规划工具")
}

// planSpeakers 归属人格 → 被点名者与开口者。
//
// 归属谁，谁去做事；开口的是另一个人格，所以正文叫的是被点名者。
func planSpeakers(owner string) (addressed, sender string) {
	if owner == agentinfo.PersonaCrystal {
		return agentinfo.SpeakerCrystal, agentinfo.SpeakerLunar
	}
	return agentinfo.SpeakerLunar, agentinfo.SpeakerCrystal
}

package LifePlanner

// type.go 生活规划智能体的请求与产出类型。
//
// 一个完整生活事件包含开始、经过、结尾、地点、人物、收获、付出七个要素，
// 由 4-16 个步骤组成；每个步骤都写清具体地点、行为、发生的事件与随机插曲，
// 并声明该步骤对人物心情的正负向影响。步骤的 time_of_day 必须与生成时的
// 昼夜时段一致，事件不可跨自然日。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/emotion"
)

// Request 一次生活事件设计请求。
type Request struct {
	// Theme 随机选中的生活主题
	Theme string
	// Period 当前昼夜时段（day / night）
	Period string
	// Date 日期（2006-01-02）
	Date string
	// Weekday 星期（如「周一」）
	Weekday string
	// Clock 当前时刻（如「10:30」）
	Clock string
	// RecentTitles 近期已经发生过的生活事件标题，避免重复
	RecentTitles []string
}

// MoodEffect 一个步骤对某位人物心情的推动。
type MoodEffect struct {
	// Character 人物：月华 / 琉璃
	Character string `json:"character"`
	// Mood 情绪标签（基础情绪词表之一）
	Mood string `json:"mood"`
	// Strength 推动强度（0.05-0.5）
	Strength float64 `json:"strength"`
	// Reason 情节上的原因（用于核对情绪与剧情一致）
	Reason string `json:"reason"`
}

// EventBeat 一个步骤内的单轮对话节拍。
//
// 每个步骤固定设计 6 个节拍，按顺序对应 6 轮「先手/后手」交替对话；每一轮只演一个节拍，
// 让模型知道本轮由谁侧重、要达成什么、能抓住什么具体细节、有无小转折。
type EventBeat struct {
	// Focus 本轮发言侧重：先手 / 后手（由事件开场者决定具体是谁）
	Focus string `json:"focus,omitempty"`
	// Goal 本轮对话要达成的推进
	Goal string `json:"goal"`
	// Detail 本轮可抓住的具体细节、动作、道具或感官
	Detail string `json:"detail"`
	// Turn 本轮的小转折、阻碍或插曲
	Turn string `json:"turn"`
	// EndState 本轮结束时应落到的状态
	EndState string `json:"end_state"`
}

// EventStep 生活事件的一个步骤。
type EventStep struct {
	// Stage 阶段：开始 / 经过 / 结尾
	Stage string `json:"stage"`
	// Title 步骤标题
	Title string `json:"title"`
	// TimeOfDay 该步骤所属时段：day / night / any（室内通用）
	TimeOfDay string `json:"time_of_day"`
	// Location 具体地点
	Location string `json:"location"`
	// Characters 参与人物（月华 / 琉璃）
	Characters []string `json:"characters"`
	// Plot 具体剧情发展
	Plot string `json:"plot"`
	// Action 具体行为内容
	Action string `json:"action"`
	// Incident 随机插曲
	Incident string `json:"incident"`
	// MoodEffects 本步骤带来的心情变化
	MoodEffects []MoodEffect `json:"mood_effects"`
	// Beats 步骤内的轮次节拍（固定 6 个，对应 6 轮先手/后手交替对话）
	Beats []EventBeat `json:"beats"`
}

// EventPlan 生活规划智能体产出的完整生活事件。
type EventPlan struct {
	// Theme 主题
	Theme string `json:"theme"`
	// Title 事件标题
	Title string `json:"title"`
	// Outline 完整事件纲要（供日记生成时作为临时素材）
	Outline string `json:"outline"`
	// Start 开始
	Start string `json:"start"`
	// Process 经过
	Process string `json:"process"`
	// Ending 结尾
	Ending string `json:"ending"`
	// Location 地点
	Location string `json:"location"`
	// Characters 人物
	Characters []string `json:"characters"`
	// Reward 收获
	Reward string `json:"reward"`
	// Cost 付出
	Cost string `json:"cost"`
	// Steps 事件步骤（4-16 步）
	Steps []EventStep `json:"steps"`
}

// Normalize 去掉字段首尾空白，统一人物称呼与时段写法。
func (plan *EventPlan) Normalize() {
	if plan == nil {
		return
	}
	plan.Theme = strings.TrimSpace(plan.Theme)
	plan.Title = strings.TrimSpace(plan.Title)
	plan.Outline = strings.TrimSpace(plan.Outline)
	plan.Start = strings.TrimSpace(plan.Start)
	plan.Process = strings.TrimSpace(plan.Process)
	plan.Ending = strings.TrimSpace(plan.Ending)
	plan.Location = strings.TrimSpace(plan.Location)
	plan.Reward = strings.TrimSpace(plan.Reward)
	plan.Cost = strings.TrimSpace(plan.Cost)
	plan.Characters = normalizeCharacters(plan.Characters)
	for i := range plan.Steps {
		step := &plan.Steps[i]
		step.Stage = strings.TrimSpace(step.Stage)
		step.Title = strings.TrimSpace(step.Title)
		step.TimeOfDay = normalizePeriod(step.TimeOfDay)
		step.Location = strings.TrimSpace(step.Location)
		step.Plot = strings.TrimSpace(step.Plot)
		step.Action = strings.TrimSpace(step.Action)
		step.Incident = strings.TrimSpace(step.Incident)
		step.Characters = normalizeCharacters(step.Characters)
		for j := range step.MoodEffects {
			effect := &step.MoodEffects[j]
			effect.Character = normalizeCharacter(effect.Character)
			effect.Mood = strings.TrimSpace(effect.Mood)
			effect.Reason = strings.TrimSpace(effect.Reason)
		}
		for j := range step.Beats {
			beat := &step.Beats[j]
			beat.Focus = normalizeFocus(beat.Focus)
			beat.Goal = strings.TrimSpace(beat.Goal)
			beat.Detail = strings.TrimSpace(beat.Detail)
			beat.Turn = strings.TrimSpace(beat.Turn)
			beat.EndState = strings.TrimSpace(beat.EndState)
		}
	}
}

// Validate 校验事件是否满足完整生活事件规范；不满足时返回明确原因。
func (plan EventPlan) Validate(period string) error {
	if plan.Theme == "" || plan.Title == "" || plan.Outline == "" {
		return fmt.Errorf("缺少主题、标题或纲要")
	}
	for name, value := range map[string]string{
		"开始": plan.Start, "经过": plan.Process, "结尾": plan.Ending,
		"地点": plan.Location, "收获": plan.Reward, "付出": plan.Cost,
	} {
		if value == "" {
			return fmt.Errorf("缺少要素「%s」", name)
		}
	}
	if len(plan.Characters) == 0 {
		return fmt.Errorf("缺少人物")
	}
	if len(plan.Steps) < MinSteps || len(plan.Steps) > MaxSteps {
		return fmt.Errorf("步骤数 %d 不在 %d-%d 之间", len(plan.Steps), MinSteps, MaxSteps)
	}
	for index, step := range plan.Steps {
		position := index + 1
		if step.Stage == "" || step.Title == "" || step.Location == "" || step.Plot == "" || step.Action == "" || step.Incident == "" {
			return fmt.Errorf("第 %d 步缺少阶段、标题、地点、剧情、行为或插曲", position)
		}
		if step.TimeOfDay != PeriodDay && step.TimeOfDay != PeriodNight && step.TimeOfDay != PeriodAny {
			return fmt.Errorf("第 %d 步的时段无效: %q", position, step.TimeOfDay)
		}
		if period != "" && step.TimeOfDay != PeriodAny && step.TimeOfDay != period {
			return fmt.Errorf("第 %d 步时段 %s 与当前时段 %s 不一致", position, step.TimeOfDay, period)
		}
		if len(step.Beats) < MinBeats || len(step.Beats) > MaxBeats {
			return fmt.Errorf("第 %d 步的轮次节拍数 %d 不符合固定 %d 拍要求", position, len(step.Beats), MinBeats)
		}
		for beatIndex, beat := range step.Beats {
			beatPosition := beatIndex + 1
			if beat.Goal == "" || beat.Detail == "" || beat.Turn == "" || beat.EndState == "" {
				return fmt.Errorf("第 %d 步第 %d 个节拍缺少目标、细节、转折或结束状态", position, beatPosition)
			}
		}
		if len(step.Characters) == 0 {
			return fmt.Errorf("第 %d 步缺少参与人物", position)
		}
		if len(step.MoodEffects) == 0 {
			return fmt.Errorf("第 %d 步缺少心情变化", position)
		}
		for _, effect := range step.MoodEffects {
			if effect.Character == "" {
				return fmt.Errorf("第 %d 步的心情变化缺少人物", position)
			}
			if !emotion.IsMoodLabel(effect.Mood) {
				return fmt.Errorf("第 %d 步的情绪标签无效: %q", position, effect.Mood)
			}
			if effect.Strength < minMoodStrength || effect.Strength > maxMoodStrength {
				return fmt.Errorf("第 %d 步的心情强度 %.2f 超出范围", position, effect.Strength)
			}
			if effect.Reason == "" {
				return fmt.Errorf("第 %d 步的心情变化缺少情节原因", position)
			}
		}
	}
	return nil
}

// PersonaID 把人物称呼转换成内部人格标识（月华→lunar，琉璃→crystal）。
func PersonaID(character string) string {
	switch strings.TrimSpace(character) {
	case CharacterLunar, "lunar":
		return "lunar"
	case CharacterCrystal, "crystal":
		return "crystal"
	default:
		return ""
	}
}

// PeriodOf 根据时刻判断昼夜时段：06:00-17:59 为白天，其余为夜晚。
func PeriodOf(hour int) string {
	if hour >= 6 && hour < 18 {
		return PeriodDay
	}
	return PeriodNight
}

func normalizeCharacters(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		name := normalizeCharacter(value)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func normalizeCharacter(value string) string {
	switch strings.TrimSpace(value) {
	case CharacterLunar, "lunar", "月华人格":
		return CharacterLunar
	case CharacterCrystal, "crystal", "琉璃人格":
		return CharacterCrystal
	default:
		return ""
	}
}

func normalizePeriod(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "day", "白天", "日间":
		return PeriodDay
	case "night", "夜晚", "晚上", "夜间":
		return PeriodNight
	case "any", "通用", "不限", "全天":
		return PeriodAny
	default:
		return ""
	}
}

func normalizeFocus(value string) string {
	switch strings.TrimSpace(value) {
	case "先手", "A", "a", "第一发言", "月华", "琉璃", "lunar", "crystal":
		return "先手"
	default:
		return "后手"
	}
}

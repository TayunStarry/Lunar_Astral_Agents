package life

// event_type.go 生活事件系统的类型与持久化结构。
//
// 生活事件由「生活规划」智能体按随机主题设计成 4-16 步的完整故事；
// 生活链每次触发只推进一个步骤，并把步骤内容交给月华与琉璃的对话回合展开。
// 事件不可跨自然日，也不允许在错误的昼夜时段执行。

import (
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
)

// EventState 生活事件系统的持久化状态。
type EventState struct {
	Day          string   `json:"day,omitempty"`
	CountToday   int      `json:"count_today,omitempty"`
	LastAt       int64    `json:"last_at,omitempty"`
	NextEarliest int64    `json:"next_earliest,omitempty"`
	History      []string `json:"history,omitempty"`
	// Active 当前自然日正在进行（或已完成）的生活事件。
	Active *ActiveEvent `json:"active,omitempty"`
	// PendingDiary 已完成事件待生成的日记任务。
	PendingDiary *DiaryTask `json:"pending_diary,omitempty"`
	// LastTitle / LastLead 最近一条生活事件的标题与由头，供「话题延续」引用。
	LastTitle string `json:"last_title,omitempty"`
	LastLead  string `json:"last_lead,omitempty"`
	// LastContinueAt 上次话题延续提示的时间（Unix 秒）。
	LastContinueAt int64 `json:"last_continue_at,omitempty"`
}

// ActiveEvent 当前自然日的生活事件与推进进度。
type ActiveEvent struct {
	Day            string                `json:"day"`
	Plan           LifePlanner.EventPlan `json:"plan"`
	CompletedSteps int                   `json:"completed_steps"`
	// StepIndex / StepRound / StepRounds 当前正在演绎的步骤与轮次进度。
	StepIndex  int `json:"step_index,omitempty"`
	StepRound  int `json:"step_round,omitempty"`
	StepRounds int `json:"step_rounds,omitempty"`
	// StepOpener 当前步骤的开场人格，用于重启续演时保持先手/后手顺序。
	StepOpener string `json:"step_opener,omitempty"`
	// StepBubble 当前步骤的场景气泡正文，用于重启续演时复用同一场景上下文。
	StepBubble string `json:"step_bubble,omitempty"`
	Completed  bool   `json:"completed,omitempty"`
	CreatedAt  int64  `json:"created_at"`
}

// DiaryTask 一条待生成的日记任务：由已完成事件随机指定一位人格书写。
type DiaryTask struct {
	Day       string `json:"day"`
	Persona   string `json:"persona"`
	Outline   string `json:"outline"`
	Attempts  int    `json:"attempts,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// EventTurn 一次生活事件触发要交给人格回合的内容。
type EventTurn struct {
	Opener string
	// Bubble 场景气泡正文：写入共享历史并渲染到前端居中虚线气泡。
	Bubble string
	// Content 本轮私有的节拍引导（ContextOnly，不进前端与持久化缓存）。
	Content string
	Rounds  int
	// Round 本次是当前步骤的第几轮（1-based）。
	Round int
}

// TopicContinuation 一条「接着上一轮聊」的运行时提示。
type TopicContinuation struct {
	At int64
	// AnchorTitle / AnchorLead 仅在上一轮生活事件仍然新鲜时提供，作为话题参考。
	AnchorTitle string
	AnchorLead  string
}

// ContextText 把话题延续提示渲染成运行时消息。
func (c TopicContinuation) ContextText() string {
	var b strings.Builder
	b.WriteString("## 对话延续\n")
	b.WriteString("（这一轮不引入新的生活事件。顺着上一轮还没聊完的话题继续：可以补一句、追问对方，或把刚才没说完的感受说完，不要另起无关话题。）")
	if c.AnchorTitle != "" {
		b.WriteString("\n- 如果还接得上，可以参考刚才的生活背景：")
		b.WriteString(c.AnchorTitle)
		if c.AnchorLead != "" {
			b.WriteString("——")
			b.WriteString(c.AnchorLead)
		}
	}
	return b.String()
}

// stepSceneText 渲染事件气泡正文：承载当前步骤的场景上下文，写入共享历史并展示到前端。
func stepSceneText(plan LifePlanner.EventPlan, step LifePlanner.EventStep, index, total int, now time.Time) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("生活片段 · %s\n", plan.Title))
	b.WriteString(fmt.Sprintf("第 %d/%d 步 · %s · %s · %s", index+1, total, step.Stage, step.Location, now.Format("15:04")))
	if len(step.Characters) > 0 {
		b.WriteString(" · 人物：")
		b.WriteString(strings.Join(step.Characters, "、"))
	}
	b.WriteString("\n")
	b.WriteString(step.Plot)
	if strings.TrimSpace(step.Action) != "" {
		b.WriteString("\n行动：")
		b.WriteString(step.Action)
	}
	if strings.TrimSpace(step.Incident) != "" {
		b.WriteString("\n插曲：")
		b.WriteString(step.Incident)
	}
	if len(step.MoodEffects) > 0 {
		effects := make([]string, 0, len(step.MoodEffects))
		for _, effect := range step.MoodEffects {
			effects = append(effects, fmt.Sprintf("%s→%s（%s）", effect.Character, effect.Mood, effect.Reason))
		}
		b.WriteString("\n情绪：")
		b.WriteString(strings.Join(effects, "；"))
	}
	if index == 0 && plan.Outline != "" {
		b.WriteString("\n这次事件的整体经过：")
		b.WriteString(plan.Outline)
	}
	return strings.TrimSpace(b.String())
}

// stepBeatText 渲染本轮私有的节拍引导（ContextOnly 运行时消息）。
func stepBeatText(plan LifePlanner.EventPlan, step LifePlanner.EventStep, index, total, round, rounds int, now time.Time, speaker string) string {
	if round < 1 {
		round = 1
	}
	if rounds < 1 {
		rounds = len(step.Beats)
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## 本轮节拍（第 %d/%d 轮）\n", round, rounds))
	b.WriteString("（当前场景见前文「生活片段」气泡；按本轮节拍自然接话，不必照念提纲，也不要一次把整件事说完。）\n")
	b.WriteString(fmt.Sprintf("- 事件：%s（第 %d/%d 步 · %s · %s）\n", plan.Title, index+1, total, step.Location, now.Format("15:04")))
	focus := "先手"
	if round%2 == 0 {
		focus = "后手"
	}
	other := otherPersonaLabel(speaker)
	if speaker != "" && other != "" {
		b.WriteString(fmt.Sprintf("- 本轮由 %s 发言（%s），对方是 %s\n", speakerNameOf(speaker), focus, other))
	}
	if len(step.Beats) > 0 {
		beatIndex := round - 1
		if beatIndex < 0 {
			beatIndex = 0
		}
		if beatIndex >= len(step.Beats) {
			beatIndex = len(step.Beats) - 1
		}
		beat := step.Beats[beatIndex]
		b.WriteString(fmt.Sprintf("- 本轮目标：%s\n", beat.Goal))
		b.WriteString(fmt.Sprintf("- 具体细节：%s\n", beat.Detail))
		b.WriteString(fmt.Sprintf("- 小转折/阻碍：%s\n", beat.Turn))
		b.WriteString(fmt.Sprintf("- 本轮结束状态：%s\n", beat.EndState))
	}
	if round == rounds {
		b.WriteString("（这是本轮事件的最后一拍：把这一轮节拍落到实处，留下能让下一步接上的结果或悬念。）\n")
	}
	return strings.TrimSpace(b.String())
}

// EventSummary 一行事件摘要，用于日志与调试。
func EventSummary(turn EventTurn) string {
	return fmt.Sprintf("%s/第%d/%d轮/气泡%d字/节拍%d字", turn.Opener, turn.Round, turn.Rounds,
		len([]rune(turn.Bubble)), len([]rune(turn.Content)))
}

func speakerNameOf(persona string) string {
	switch persona {
	case "lunar":
		return "月华"
	case "crystal":
		return "琉璃"
	default:
		if persona == "" {
			return "月华"
		}
		return persona
	}
}

func otherPersonaLabel(persona string) string {
	switch persona {
	case "lunar":
		return "琉璃"
	case "crystal":
		return "月华"
	default:
		return ""
	}
}

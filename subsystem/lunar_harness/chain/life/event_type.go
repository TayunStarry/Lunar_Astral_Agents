package life

// event_type.go 生活事件系统的类型、持久化结构与上下文渲染。
//
// 生活事件由「生活规划」生成带分支的情境模板；每次决策由一个人格根据自己的
// 状态与意愿从可行行动中选择。引擎只做三件事：校验选择、结算类型化效果、
// 把真实的已执行操作与已发生事件记入账本；后续决策与日记都基于真实账本。

import (
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// EventState 生活事件系统的持久化状态。
type EventState struct {
	Day          string   `json:"day,omitempty"`
	CountToday   int      `json:"count_today,omitempty"`
	LastAt       int64    `json:"last_at,omitempty"`
	NextEarliest int64    `json:"next_earliest,omitempty"`
	History      []string `json:"history,omitempty"`
	// Active 当前自然日正在进行（或已完成）的生活事件实例。
	Active *ActiveEvent `json:"active,omitempty"`
	// PendingDiary 已完成事件待生成的日记任务。
	PendingDiary *DiaryTask `json:"pending_diary,omitempty"`
	// LastTitle / LastLead 最近一条生活事件的标题与由头，供「话题延续」引用。
	LastTitle string `json:"last_title,omitempty"`
	LastLead  string `json:"last_lead,omitempty"`
	// LastContinueAt 上次话题延续提示的时间（Unix 秒）。
	LastContinueAt int64 `json:"last_continue_at,omitempty"`
}

// ActiveEvent 当前自然日进行中的分支事件实例与真实账本。
type ActiveEvent struct {
	Day      string                    `json:"day"`
	Template LifePlanner.EventTemplate `json:"template"`
	// NodeID 当前所在的情境节点。
	NodeID string `json:"node_id"`
	// StepCount 已经落账的行动数。
	StepCount int `json:"step_count,omitempty"`
	// Ledger 已执行操作与已发生事件的真实账本，按发生顺序追加。
	Ledger []LedgerEntry `json:"ledger,omitempty"`
	// LastActor 上一位做决定的人格；下一步优先由另一位人格决定，保证双方都参与生活。
	LastActor string `json:"last_actor,omitempty"`
	// Pending 当前等待人格做决定的行动请求；重启后用于原样续发。
	Pending   *PendingDecision `json:"pending,omitempty"`
	Completed bool             `json:"completed,omitempty"`
	CreatedAt int64            `json:"created_at"`
	UpdatedAt int64            `json:"updated_at,omitempty"`
}

// PendingDecision 一次等待人格选择的决策请求。
type PendingDecision struct {
	ID         string   `json:"id"`
	Actor      string   `json:"actor"`
	NodeID     string   `json:"node_id"`
	OptionIDs  []string `json:"option_ids,omitempty"`
	PreparedAt int64    `json:"prepared_at"`
}

// LedgerEntry 一条真实的行动账本：谁执行了什么操作、发生了什么事件、数值如何变化。
type LedgerEntry struct {
	Step      int    `json:"step"`
	At        int64  `json:"at"`
	Actor     string `json:"actor"`
	NodeID    string `json:"node_id"`
	OptionID  string `json:"option_id"`
	Label     string `json:"label"`
	Operation string `json:"operation"`
	Event     string `json:"event"`
	// MoodDelta / SatietyDelta 实际生效的数值变化（按人格标识记录，仅含非零项）。
	MoodDelta    map[string]int `json:"mood_delta,omitempty"`
	SatietyDelta map[string]int `json:"satiety_delta,omitempty"`
	// CoinsDelta 实际生效的星月币变化。
	CoinsDelta int `json:"coins_delta,omitempty"`
	// Fallback 是否因模型未调用决策工具而由引擎按文本兜底落账。
	Fallback bool `json:"fallback,omitempty"`
}

// DiaryTask 一条待生成的日记任务：由已完成事件随机指定一位人格书写。
type DiaryTask struct {
	Day       string `json:"day"`
	Persona   string `json:"persona"`
	Title     string `json:"title,omitempty"`
	Record    string `json:"record"`
	Attempts  int    `json:"attempts,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// EventTurn 一次生活事件决策要交给人格回合的内容。
type EventTurn struct {
	DecisionID string
	Actor      string
	// Bubble 开场场景气泡正文（仅事件第一次决策时非空）；写入共享历史并展示到前端。
	Bubble string
	// Decision 私有的情境决策卡（ContextOnly，不进前端与持久化缓存）。
	Decision string
	Step     int
}

// DecisionResolution 一次行动选择被引擎接受并落账后的结果。
type DecisionResolution struct {
	DecisionID  string
	Actor       string
	OptionID    string
	OptionLabel string
	// Bubble 公开的行动结果气泡正文；写入共享历史并展示到前端。
	Bubble string
	// ToolResult 回填给模型的工具结果说明（私有，不直接展示给用户）。
	ToolResult string
	// Completed 这次行动是否让整段生活事件收束。
	Completed bool
	// Fallback 是否由引擎在模型未调用工具时按回复文本兜底选择。
	Fallback bool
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

// buildOpeningBubble 渲染事件的开场场景气泡。
func buildOpeningBubble(tpl LifePlanner.EventTemplate, now time.Time) string {
	var b strings.Builder
	b.WriteString("生活片段 · ")
	b.WriteString(tpl.Title)
	b.WriteString("\n")
	b.WriteString(fmt.Sprintf("%s · %s\n", tpl.Location, now.Format("15:04")))
	b.WriteString(tpl.Premise)
	return strings.TrimSpace(b.String())
}

// buildDecisionCard 渲染私有的情境决策卡：当前场景 + 真实账本 + 此刻状态 + 可行行动。
func buildDecisionCard(active *ActiveEvent, node LifePlanner.EventNode, pending *PendingDecision, snap petstate.Status, now time.Time) string {
	var b strings.Builder
	actorName := petstate.PersonaName(pending.Actor)
	partnerName := petstate.PersonaName(otherPersonaID(pending.Actor))
	b.WriteString("## 生活事件决策卡\n")
	b.WriteString("（这不是对方刚说的话，也不是写好的剧本；你就是")
	b.WriteString(actorName)
	b.WriteString("，请结合此刻的心意、处境与对对方的在意，自己决定接下来怎么做。必须调用 life_choose_action 工具选择一项可行行动；选完后用你自己平时的口吻自然说话或行动，不要复述选项编号，也不要说自己在做选择题。）\n")
	b.WriteString(fmt.Sprintf("- 事件：%s（%s）\n", active.Template.Title, active.Template.Location))
	b.WriteString(fmt.Sprintf("- 当前场景：%s\n", node.Situation))
	b.WriteString("- 已执行操作：\n")
	if len(active.Ledger) == 0 {
		b.WriteString("  - 暂无，这件事刚刚发生。\n")
	} else {
		for _, entry := range active.Ledger {
			b.WriteString(fmt.Sprintf("  - 第 %d 步 %s：%s\n", entry.Step, petstate.PersonaName(entry.Actor), entry.Operation))
		}
	}
	b.WriteString("- 已发生事件：\n")
	if len(active.Ledger) == 0 {
		b.WriteString("  - 暂无。\n")
	} else {
		for _, entry := range active.Ledger {
			b.WriteString(fmt.Sprintf("  - 第 %d 步：%s\n", entry.Step, entry.Event))
		}
	}
	coins := snap.Coins
	mood := snap.MoodOf(pending.Actor)
	satiety := snap.SatietyOf(pending.Actor)
	wealthLabel, wealthGuide := petstate.WealthBand(coins)
	moodLabel, moodGuide := petstate.MoodBand(mood)
	satietyLabel, satietyGuide := petstate.SatietyBand(satiety)
	b.WriteString("- 此刻你的状态（行为与选择要与此保持一致）：\n")
	b.WriteString(fmt.Sprintf("  - 星月币：%d / %d（%s）——%s。\n", coins, petstate.CoinsMax, wealthLabel, wealthGuide))
	b.WriteString(fmt.Sprintf("  - 心情值：%d / %d（%s）——%s。\n", mood, petstate.MoodMax, moodLabel, moodGuide))
	b.WriteString(fmt.Sprintf("  - 饱食度：%d / %d（%s）——%s。\n", satiety, petstate.SatietyMax, satietyLabel, satietyGuide))
	b.WriteString(fmt.Sprintf("  - 与%s的关系：同住的熟悉搭档——相处自然默契，会互相照应，但也会按自己的真实心意做决定。\n", partnerName))
	b.WriteString("- 可行行动（只能从其中选择；括号里是这件事对你的大致含义，不是台词）：\n")
	optionByID := make(map[string]LifePlanner.EventOption, len(node.Options))
	for _, opt := range node.Options {
		optionByID[opt.ID] = opt
	}
	number := 0
	for _, optionID := range pending.OptionIDs {
		opt, ok := optionByID[optionID]
		if !ok {
			continue
		}
		number++
		effects := resolveEventEffects(opt.Effects, pending.Actor)
		b.WriteString(fmt.Sprintf("  %d. [%s] %s", number, opt.ID, opt.Label))
		if hint := qualitativeEffectHint(effects); hint != "" {
			b.WriteString("（")
			b.WriteString(hint)
			b.WriteString("）")
		}
		b.WriteString("\n")
	}
	b.WriteString("请调用 life_choose_action，并用 option_id 参数选择最符合你此刻心意的一项；随后自然地说出你的话或动作，不要照念选项。\n")
	b.WriteString(fmt.Sprintf("（时间：%s）", now.Format("15:04")))
	return strings.TrimSpace(b.String())
}

// qualitativeEffectHint 把类型化效果转成不暴露精确数值的定性提示（星月币花费保留价格感）。
func qualitativeEffectHint(effects resolvedEffects) string {
	parts := make([]string, 0, 4)
	addMood := func(persona string, delta int) {
		if delta == 0 {
			return
		}
		who := "你"
		if persona != "self" {
			who = petstate.PersonaName(persona)
		}
		if delta > 0 {
			parts = append(parts, who+"会开心一些")
		} else {
			parts = append(parts, who+"会有些扫兴或失落")
		}
	}
	for _, persona := range []string{petstate.PersonaLunar, petstate.PersonaCrystal} {
		addMood(persona, effects.Mood[persona])
	}
	for _, persona := range []string{petstate.PersonaLunar, petstate.PersonaCrystal} {
		delta := effects.Satiety[persona]
		if delta == 0 {
			continue
		}
		who := petstate.PersonaName(persona)
		if delta > 0 {
			parts = append(parts, who+"会吃得更饱/舒服些")
		} else {
			parts = append(parts, who+"会消耗些精力、肚子空一点")
		}
	}
	if effects.Coins < 0 {
		parts = append(parts, fmt.Sprintf("会花 %d 枚星月币", -effects.Coins))
	} else if effects.Coins > 0 {
		parts = append(parts, fmt.Sprintf("会得到约 %d 枚星月币", effects.Coins))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "；")
}

// buildOutcomeBubble 渲染一次行动后的公开场景气泡。
func buildOutcomeBubble(active *ActiveEvent, entry LedgerEntry, terminalSituation string, now time.Time) string {
	var b strings.Builder
	b.WriteString("生活片段 · ")
	b.WriteString(active.Template.Title)
	b.WriteString("\n")
	b.WriteString(fmt.Sprintf("第 %d 步 · %s · %s\n", entry.Step, now.Format("15:04"), active.Template.Location))
	b.WriteString(petstate.PersonaName(entry.Actor))
	b.WriteString("：")
	b.WriteString(entry.Operation)
	b.WriteString("\n结果：")
	b.WriteString(entry.Event)
	if strings.TrimSpace(terminalSituation) != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(terminalSituation))
	}
	return strings.TrimSpace(b.String())
}

// buildDiaryRecord 根据真实账本整理日记素材；不再使用预写纲要。
func buildDiaryRecord(active *ActiveEvent, now time.Time) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("事件：%s（%s）\n", active.Template.Title, active.Template.Location))
	if strings.TrimSpace(active.Template.Premise) != "" {
		b.WriteString("开场：")
		b.WriteString(active.Template.Premise)
		b.WriteString("\n")
	}
	b.WriteString("真实经过（按已执行操作与已发生事件记录）：\n")
	if len(active.Ledger) == 0 {
		b.WriteString("- 这次事件没有来得及发生任何行动。\n")
	} else {
		for _, entry := range active.Ledger {
			b.WriteString(fmt.Sprintf("- 第 %d 步（%s）%s：%s；%s",
				entry.Step, time.Unix(entry.At, 0).Format("15:04"), petstate.PersonaName(entry.Actor), entry.Operation, entry.Event))
			if effectText := ledgerEffectSummary(entry); effectText != "" {
				b.WriteString("（")
				b.WriteString(effectText)
				b.WriteString("）")
			}
			b.WriteString("\n")
		}
	}
	if node, ok := active.Template.Node(active.NodeID); ok && node.Terminal && strings.TrimSpace(node.Situation) != "" {
		b.WriteString("收束场景：")
		b.WriteString(strings.TrimSpace(node.Situation))
		b.WriteString("\n")
	}
	b.WriteString("（记录时间：")
	b.WriteString(now.Format("2006-01-02 15:04"))
	b.WriteString("；只写账本里真实发生的事，不要编造没有发生的经过。）")
	return strings.TrimSpace(b.String())
}

func ledgerEffectSummary(entry LedgerEntry) string {
	parts := make([]string, 0, 4)
	for _, persona := range []string{petstate.PersonaLunar, petstate.PersonaCrystal} {
		if delta := entry.MoodDelta[persona]; delta != 0 {
			parts = append(parts, fmt.Sprintf("%s心情%+d", petstate.PersonaName(persona), delta))
		}
	}
	for _, persona := range []string{petstate.PersonaLunar, petstate.PersonaCrystal} {
		if delta := entry.SatietyDelta[persona]; delta != 0 {
			parts = append(parts, fmt.Sprintf("%s饱食度%+d", petstate.PersonaName(persona), delta))
		}
	}
	if entry.CoinsDelta != 0 {
		parts = append(parts, fmt.Sprintf("星月币%+d", entry.CoinsDelta))
	}
	return strings.Join(parts, "，")
}

// EventSummary 一行事件摘要，用于日志与调试。
func EventSummary(turn EventTurn) string {
	return fmt.Sprintf("%s/第%d步/气泡%d字/决策卡%d字", petstate.PersonaName(turn.Actor), turn.Step,
		len([]rune(turn.Bubble)), len([]rune(turn.Decision)))
}

func otherPersonaID(persona string) string {
	if persona == petstate.PersonaCrystal {
		return petstate.PersonaLunar
	}
	return petstate.PersonaCrystal
}

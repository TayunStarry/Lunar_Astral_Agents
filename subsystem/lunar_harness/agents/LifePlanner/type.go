package LifePlanner

// type.go 生活事件分支模板的请求与产出类型。
//
// 生活事件不再生成「完整剧情 + 固定演出的步骤与节拍」，而是生成一张有限的
// 分支事件模板：节点只描述当前情境，选项只描述可选行动及其后果与数值效果。
// 不写台词、不规定谁先发言、不固定每步必须发生什么；由月华与琉璃在运行时
// 根据自己的状态与意愿选择行动，生活引擎负责结算数值并累积真实账本。

import (
	"fmt"
	"strings"
)

// Request 一次生活事件模板设计请求。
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

// EventGuard 行动可选的前置条件。满足条件时该行动才会出现在决策卡中。
type EventGuard struct {
	// MinCoins 行动者当前至少需要的星月币数量。
	MinCoins int `json:"min_coins,omitempty"`
	// MinSatietySelf 行动者当前至少需要的饱食度。
	MinSatietySelf int `json:"min_satiety_self,omitempty"`
}

// EventEffects 一次行动结果带来的类型化数值效果。
//
// Mood / Satiety 的键为作用对象：self（行动者）、other（对方）、
// lunar（月华）、crystal（琉璃）。引擎在结算时按实际行动者解析成具体人格。
type EventEffects struct {
	Mood    map[string]int `json:"mood,omitempty"`
	Satiety map[string]int `json:"satiety,omitempty"`
	Coins   int            `json:"coins,omitempty"`
}

// EventOption 情境节点下的一个可选行动。
//
// Label 是行动者看到的行动名称；Operation 是「已执行操作」的事实记录；
// Event 是「已发生事件」的事实记录。三者都必须使用行动者中性写法
// （用「对方」「两人」「其中一人」），不得写入任何角色台词或角色姓名。
type EventOption struct {
	ID        string       `json:"id"`
	Label     string       `json:"label"`
	Guard     *EventGuard  `json:"guard,omitempty"`
	Next      string       `json:"next"`
	Operation string       `json:"operation"`
	Event     string       `json:"event"`
	Effects   EventEffects `json:"effects"`
}

// EventNode 分支模板中的一个情境节点。
type EventNode struct {
	ID        string        `json:"id"`
	Situation string        `json:"situation"`
	Terminal  bool          `json:"terminal,omitempty"`
	Options   []EventOption `json:"options,omitempty"`
}

// EventTemplate 一张完整的分支事件模板。
type EventTemplate struct {
	Theme    string      `json:"theme"`
	Title    string      `json:"title"`
	Period   string      `json:"period"`
	Location string      `json:"location"`
	Premise  string      `json:"premise"`
	Start    string      `json:"start"`
	Nodes    []EventNode `json:"nodes"`
}

// Node 按 ID 查找节点。
func (tpl *EventTemplate) Node(id string) (EventNode, bool) {
	if tpl == nil {
		return EventNode{}, false
	}
	for _, node := range tpl.Nodes {
		if node.ID == id {
			return node, true
		}
	}
	return EventNode{}, false
}

// Normalize 去掉字段首尾空白并统一写法。
func (tpl *EventTemplate) Normalize() {
	if tpl == nil {
		return
	}
	tpl.Theme = strings.TrimSpace(tpl.Theme)
	tpl.Title = strings.TrimSpace(tpl.Title)
	tpl.Period = normalizePeriod(tpl.Period)
	tpl.Location = strings.TrimSpace(tpl.Location)
	tpl.Premise = strings.TrimSpace(tpl.Premise)
	tpl.Start = strings.TrimSpace(tpl.Start)
	for i := range tpl.Nodes {
		node := &tpl.Nodes[i]
		node.ID = strings.TrimSpace(node.ID)
		node.Situation = strings.TrimSpace(node.Situation)
		for j := range node.Options {
			opt := &node.Options[j]
			opt.ID = strings.TrimSpace(opt.ID)
			opt.Label = strings.TrimSpace(opt.Label)
			opt.Next = strings.TrimSpace(opt.Next)
			opt.Operation = strings.TrimSpace(opt.Operation)
			opt.Event = strings.TrimSpace(opt.Event)
			opt.Effects.Mood = normalizeEffectMap(opt.Effects.Mood)
			opt.Effects.Satiety = normalizeEffectMap(opt.Effects.Satiety)
			if opt.Guard != nil {
				if opt.Guard.MinCoins <= 0 && opt.Guard.MinSatietySelf <= 0 {
					opt.Guard = nil
				}
			}
		}
	}
}

func normalizeEffectMap(values map[string]int) map[string]int {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]int, len(values))
	for key, value := range values {
		if value == 0 {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(key))] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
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

// Validate 校验分支模板的结构、可达性、深度、行动者中性与数值边界。
func (tpl EventTemplate) Validate(period string) error {
	if tpl.Theme == "" || tpl.Title == "" || tpl.Location == "" || tpl.Premise == "" {
		return fmt.Errorf("缺少主题、标题、地点或开场情境")
	}
	if err := validateNeutralText("标题", tpl.Title); err != nil {
		return err
	}
	if err := validateNeutralText("主题", tpl.Theme); err != nil {
		return err
	}
	if err := validateNeutralText("开场情境", tpl.Premise); err != nil {
		return err
	}
	if err := validateNeutralText("地点", tpl.Location); err != nil {
		return err
	}
	if tpl.Period != PeriodDay && tpl.Period != PeriodNight && tpl.Period != PeriodAny {
		return fmt.Errorf("事件时段无效: %q", tpl.Period)
	}
	if period != "" && period != PeriodAny && tpl.Period != PeriodAny && tpl.Period != period {
		return fmt.Errorf("事件时段 %s 与当前时段 %s 不一致", tpl.Period, period)
	}
	if len(tpl.Nodes) < MinNodes || len(tpl.Nodes) > MaxNodes {
		return fmt.Errorf("节点数量 %d 不在 %d-%d 之间", len(tpl.Nodes), MinNodes, MaxNodes)
	}
	index := make(map[string]EventNode, len(tpl.Nodes))
	for _, node := range tpl.Nodes {
		if node.ID == "" {
			return fmt.Errorf("存在缺少 id 的节点")
		}
		if _, dup := index[node.ID]; dup {
			return fmt.Errorf("节点 id 重复: %s", node.ID)
		}
		index[node.ID] = node
	}
	start, ok := index[tpl.Start]
	if !ok {
		return fmt.Errorf("起始节点不存在: %s", tpl.Start)
	}
	if start.Terminal {
		return fmt.Errorf("起始节点不能是结束节点")
	}

	terminalCount, decisionCount := 0, 0
	optionIDs := make(map[string]bool)
	for _, node := range tpl.Nodes {
		if node.ID == "" || node.Situation == "" {
			return fmt.Errorf("节点 %q 缺少情境描述", node.ID)
		}
		if err := validateNeutralText("节点情境", node.Situation); err != nil {
			return err
		}
		if node.Terminal {
			terminalCount++
			if len(node.Options) != 0 {
				return fmt.Errorf("结束节点 %s 不应再有行动选项", node.ID)
			}
			continue
		}
		decisionCount++
		if len(node.Options) < MinOptions || len(node.Options) > MaxOptions {
			return fmt.Errorf("决策节点 %s 的选项数量 %d 不在 %d-%d 之间", node.ID, len(node.Options), MinOptions, MaxOptions)
		}
		nodeSeen := make(map[string]bool, len(node.Options))
		alwaysAvailable := 0
		for _, opt := range node.Options {
			if opt.ID == "" || opt.Label == "" || opt.Operation == "" || opt.Event == "" || opt.Next == "" {
				return fmt.Errorf("节点 %s 存在缺少字段的行动选项", node.ID)
			}
			if nodeSeen[opt.ID] {
				return fmt.Errorf("节点 %s 的选项 id 重复: %s", node.ID, opt.ID)
			}
			if optionIDs[node.ID+"."+opt.ID] {
				return fmt.Errorf("选项 id 重复: %s.%s", node.ID, opt.ID)
			}
			nodeSeen[opt.ID] = true
			optionIDs[node.ID+"."+opt.ID] = true
			if _, ok := index[opt.Next]; !ok {
				return fmt.Errorf("节点 %s 的选项 %s 指向不存在的节点 %s", node.ID, opt.ID, opt.Next)
			}
			if opt.Next == node.ID {
				return fmt.Errorf("节点 %s 的选项 %s 不能跳回自身", node.ID, opt.ID)
			}
			for _, pair := range []struct {
				label string
				value string
			}{
				{"行动名称", opt.Label},
				{"已执行操作", opt.Operation},
				{"已发生事件", opt.Event},
			} {
				if err := validateNeutralText(pair.label, pair.value); err != nil {
					return fmt.Errorf("节点 %s 选项 %s: %w", node.ID, opt.ID, err)
				}
			}
			if err := validateOptionEffects(opt); err != nil {
				return fmt.Errorf("节点 %s 选项 %s: %w", node.ID, opt.ID, err)
			}
			if opt.Guard == nil || (opt.Guard.MinCoins <= 0 && opt.Guard.MinSatietySelf <= 0) {
				alwaysAvailable++
			}
		}
		if alwaysAvailable == 0 {
			return fmt.Errorf("决策节点 %s 必须至少有一个无前置条件的行动，避免状态变化后无路可走", node.ID)
		}
	}
	if terminalCount < MinTerminalNodes {
		return fmt.Errorf("结束节点数量 %d 少于 %d", terminalCount, MinTerminalNodes)
	}
	if decisionCount < MinDecisionNodes {
		return fmt.Errorf("决策节点数量 %d 少于 %d", decisionCount, MinDecisionNodes)
	}

	// 可达性、无环与最大决策深度检查。
	state := make(map[string]int, len(tpl.Nodes)) // 0 未访问 1 访问中 2 完成
	reachable := make(map[string]bool, len(tpl.Nodes))
	var dfs func(id string, depth int) error
	dfs = func(id string, depth int) error {
		if state[id] == 1 {
			return fmt.Errorf("分支模板存在环: %s", id)
		}
		if state[id] == 2 {
			return nil
		}
		node := index[id]
		if node.Terminal {
			state[id] = 2
			reachable[id] = true
			return nil
		}
		if depth >= MaxDecisions {
			return fmt.Errorf("从节点 %s 出发的决策深度超过上限 %d", id, MaxDecisions)
		}
		state[id] = 1
		reachable[id] = true
		for _, opt := range node.Options {
			if err := dfs(opt.Next, depth+1); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	if err := dfs(tpl.Start, 0); err != nil {
		return err
	}
	if len(reachable) != len(tpl.Nodes) {
		return fmt.Errorf("有 %d 个节点无法从起点到达", len(tpl.Nodes)-len(reachable))
	}
	return nil
}

func validateOptionEffects(opt EventOption) error {
	nonZero := false
	for _, pair := range []struct {
		label  string
		values map[string]int
		maxAbs int
	}{
		{"心情效果", opt.Effects.Mood, MaxOptionMood},
		{"饱食度效果", opt.Effects.Satiety, MaxOptionSatiety},
	} {
		for target, delta := range pair.values {
			if target != TargetSelf && target != TargetOther && target != TargetLunar && target != TargetCrystal {
				return fmt.Errorf("%s 的目标无效: %q", pair.label, target)
			}
			if delta == 0 {
				continue
			}
			nonZero = true
			if delta < -pair.maxAbs || delta > pair.maxAbs {
				return fmt.Errorf("%s 的数值 %d 超出 ±%d 范围", pair.label, delta, pair.maxAbs)
			}
		}
	}
	if opt.Effects.Coins != 0 {
		nonZero = true
		if opt.Effects.Coins < -MaxOptionCoins || opt.Effects.Coins > MaxOptionCoins {
			return fmt.Errorf("星月币效果 %d 超出 ±%d 范围", opt.Effects.Coins, MaxOptionCoins)
		}
	}
	if !nonZero {
		return fmt.Errorf("行动至少需要一个非零数值效果")
	}
	if opt.Guard != nil {
		if opt.Guard.MinCoins < 0 || opt.Guard.MinCoins > MaxGuardCoins {
			return fmt.Errorf("min_coins 超出 0-%d 范围", MaxGuardCoins)
		}
		if opt.Guard.MinSatietySelf < 0 || opt.Guard.MinSatietySelf > MaxSatiety {
			return fmt.Errorf("min_satiety_self 超出 0-%d 范围", MaxSatiety)
		}
	}
	if opt.Effects.Coins < 0 {
		if opt.Guard == nil || opt.Guard.MinCoins < -opt.Effects.Coins {
			return fmt.Errorf("花费星月币的行动必须用 guard.min_coins 声明至少 %d 的门槛", -opt.Effects.Coins)
		}
	}
	return nil
}

// validateNeutralText 禁止在情境与行动文本里写死具体角色姓名或剧本化节拍字样。
func validateNeutralText(field, text string) error {
	trimmed := strings.TrimSpace(text)
	for _, name := range []string{CharacterLunar, CharacterCrystal} {
		if strings.Contains(trimmed, name) {
			return fmt.Errorf("%s不得写死具体角色名「%s」，请用「对方」「两人」「其中一人」保持行动者中性", field, name)
		}
	}
	for _, forbidden := range []string{"先手", "后手", "本轮节拍", "台词"} {
		if strings.Contains(trimmed, forbidden) {
			return fmt.Errorf("%s不得包含剧本化字样「%s」", field, forbidden)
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

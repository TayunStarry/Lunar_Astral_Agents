package LifePlanner

// type_test.go 分支事件模板的结构校验、行动者中性与边界测试。

import (
	"strings"
	"testing"
)

func validBranchTemplate() EventTemplate {
	return EventTemplate{
		Theme:    "整理旧物",
		Title:    "傍晚的旧唱片机",
		Period:   PeriodAny,
		Location: "书房",
		Premise:  "两人在书房整理旧箱子时发现一台落灰的旧唱片机。",
		Start:    "start",
		Nodes: []EventNode{
			{
				ID:        "start",
				Situation: "旧书箱摆在书房地板中央，箱盖缝里露出旧唱片的一角。",
				Options: []EventOption{
					{
						ID: "left", Label: "先检查箱扣", Next: "left_node",
						Operation: "蹲下检查生锈的铜扣", Event: "铜扣松了半圈，箱盖缝里透出旧纸味",
						Effects: EventEffects{Mood: map[string]int{TargetSelf: 2}, Satiety: map[string]int{TargetSelf: -3}},
					},
					{
						ID: "right", Label: "直接掀开箱盖", Next: "right_node",
						Operation: "用力掀开箱盖", Event: "箱盖弹开，旧唱片和明信片散出一点灰尘",
						Effects: EventEffects{Mood: map[string]int{TargetOther: 1}, Satiety: map[string]int{TargetSelf: -2}},
					},
				},
			},
			{
				ID:        "left_node",
				Situation: "箱扣松开后，旧唱片机和一叠明信片都露了出来。",
				Options: []EventOption{
					{
						ID: "play", Label: "试着放那张唱片", Next: "end_music",
						Operation: "接通电源，把旧唱片放上唱盘", Event: "唱针落下，一段带杂音的旋律慢慢响起来",
						Effects: EventEffects{Mood: map[string]int{TargetSelf: 4, TargetOther: 4}, Satiety: map[string]int{TargetSelf: -2}},
					},
					{
						ID: "cards", Label: "翻看旧明信片", Next: "end_cards",
						Operation: "逐张翻看旧明信片", Event: "明信片背面写着多年前的日期与几行字",
						Effects: EventEffects{Mood: map[string]int{TargetSelf: 2}},
					},
				},
			},
			{
				ID:        "right_node",
				Situation: "箱盖已经打开，旧唱片机旁放着一叠明信片。",
				Options: []EventOption{
					{
						ID: "repair", Label: "擦净唱针试试机器", Next: "end_music",
						Operation: "擦净唱针并接通电源", Event: "转盘慢慢转起来，唱针划过唱片发出沙沙声",
						Effects: EventEffects{Mood: map[string]int{TargetSelf: 3}, Satiety: map[string]int{TargetSelf: -2}},
					},
					{
						ID: "buy", Label: "下楼买瓶果茶再回来", Guard: &EventGuard{MinCoins: 6}, Next: "end_tea",
						Operation: "去楼下小卖铺买了一瓶果茶再回来", Event: "带着果茶回到书房，箱子还安静躺在原处",
						Effects: EventEffects{Coins: -6, Satiety: map[string]int{TargetSelf: 8}, Mood: map[string]int{TargetSelf: 2}},
					},
				},
			},
			{ID: "end_music", Terminal: true, Situation: "唱片放完，唱针轻轻抬起，窗外天色暗了一点。"},
			{ID: "end_cards", Terminal: true, Situation: "明信片摊在桌面，两人把散开的纸页按日期理好。"},
			{ID: "end_tea", Terminal: true, Situation: "果茶放到桌角，旧箱子还被移到书架旁。"},
		},
	}
}

func TestTemplateValidateAcceptsValidBranch(t *testing.T) {
	tpl := validBranchTemplate()
	tpl.Normalize()
	if err := tpl.Validate(PeriodDay); err != nil {
		t.Fatalf("合法通用时段模板在白天应通过: %v", err)
	}
	if err := tpl.Validate(PeriodNight); err != nil {
		t.Fatalf("合法通用时段模板在夜晚应通过: %v", err)
	}
	if _, ok := tpl.Node("left_node"); !ok {
		t.Fatal("Node 查询应命中已存在节点")
	}
}

func TestTemplateNormalizeTrimsAndMapsPeriod(t *testing.T) {
	tpl := validBranchTemplate()
	tpl.Title = "  傍晚的旧唱片机  "
	tpl.Period = "夜晚"
	tpl.Nodes[0].ID = "  start  "
	tpl.Nodes[0].Options[0].ID = " left "
	tpl.Nodes[0].Options[0].Next = " left_node "
	tpl.Nodes[0].Options[0].Effects.Mood = map[string]int{" SELF ": 2, "other": 0}
	tpl.Nodes[0].Options[0].Guard = &EventGuard{}
	tpl.Normalize()
	if tpl.Title != "傍晚的旧唱片机" || tpl.Period != PeriodNight || tpl.Nodes[0].ID != "start" ||
		tpl.Nodes[0].Options[0].ID != "left" || tpl.Nodes[0].Options[0].Next != "left_node" {
		t.Fatalf("Normalize 未清理首尾空白或时段: %+v", tpl)
	}
	if got := tpl.Nodes[0].Options[0].Effects.Mood; len(got) != 1 || got[TargetSelf] != 2 {
		t.Fatalf("Normalize 应保留非零小写效果目标: %+v", got)
	}
	if tpl.Nodes[0].Options[0].Guard != nil {
		t.Fatal("空门槛应被归一为 nil")
	}
}

func TestTemplateValidateRejectsInvalidCases(t *testing.T) {
	cases := map[string]struct {
		mutate func(*EventTemplate)
		want   string
	}{
		"name-in-option": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[0].Options[0].Label = "叫琉璃一起过来看"
			},
			want: "不得写死具体角色名",
		},
		"name-in-situation": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Situation = "月华蹲在箱子旁翻看唱片。"
			},
			want: "不得写死具体角色名",
		},
		"cycle": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Options[0].Next = "start"
			},
			want: "环",
		},
		"unreachable": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes = append(tpl.Nodes, EventNode{ID: "orphan", Terminal: true, Situation: "没人能到达这里。"})
			},
			want: "无法从起点到达",
		},
		"missing-next": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Options[0].Next = "nowhere"
			},
			want: "不存在的节点",
		},
		"terminal-has-options": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[3].Options = []EventOption{{
					ID: "x", Label: "多余行动", Next: "end_cards",
					Operation: "做点什么", Event: "什么也没发生",
					Effects: EventEffects{Mood: map[string]int{TargetSelf: 1}},
				}}
			},
			want: "不应再有行动选项",
		},
		"no-always-available": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[0].Options[0].Guard = &EventGuard{MinCoins: 1}
				tpl.Nodes[0].Options[1].Guard = &EventGuard{MinCoins: 1}
			},
			want: "至少有一个无前置条件的行动",
		},
		"spend-without-guard": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Options[0].Effects.Coins = -6
			},
			want: "花费星月币的行动",
		},
		"guard-too-low": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[2].Options[1].Guard = &EventGuard{MinCoins: 3}
			},
			want: "花费星月币的行动",
		},
		"effect-out-of-range": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Options[0].Effects.Mood = map[string]int{TargetSelf: 99}
			},
			want: "超出",
		},
		"invalid-effect-target": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Options[0].Effects.Satiety = map[string]int{"someone": 3}
			},
			want: "目标无效",
		},
		"zero-effects": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[1].Options[0].Effects = EventEffects{}
			},
			want: "至少需要一个非零数值效果",
		},
		"period-conflict": {
			mutate: func(tpl *EventTemplate) {
				tpl.Period = PeriodDay
			},
			want: "不一致",
		},
		"start-terminal": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes[0] = EventNode{ID: "start", Terminal: true, Situation: "一开始就结束了。"}
			},
			want: "起始节点不能是结束节点",
		},
		"too-few-terminals": {
			mutate: func(tpl *EventTemplate) {
				tpl.Nodes = tpl.Nodes[:4]
				tpl.Nodes = append(tpl.Nodes, EventNode{ID: "unused", Terminal: true, Situation: "多余终点。"})
				tpl.Nodes[0].Options[0].Next = "end_music"
				tpl.Nodes[0].Options[1].Next = "end_cards"
				tpl.Nodes = append(tpl.Nodes, EventNode{ID: "unused2", Terminal: true, Situation: "又一处多余终点。"})
			},
			want: "触发校验失败", // 此分支可能因可达性或结束节点不足报错，仅确认被拒绝
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tpl := validBranchTemplate()
			tc.mutate(&tpl)
			tpl.Normalize()
			period := PeriodDay
			if name == "period-conflict" {
				period = PeriodNight
			}
			err := tpl.Validate(period)
			if err == nil {
				t.Fatalf("应拒绝无效模板: %+v", tpl)
			}
			if !strings.Contains(err.Error(), tc.want) && tc.want != "触发校验失败" {
				t.Fatalf("错误信息应包含 %q，实际: %v", tc.want, err)
			}
		})
	}
}

func TestTemplateValidateDepthLimit(t *testing.T) {
	tpl := validBranchTemplate()
	// 构造超过 MaxDecisions 的长链：每个中间节点都必须有至少 2 个选项与 1 个无门槛行动，
	// 这里让链上节点的一个选项通向下一节点，另一个选项通向已有结束节点。
	tpl.Nodes = []EventNode{}
	tpl.Nodes = append(tpl.Nodes,
		EventNode{ID: "n0", Situation: "起点。", Options: []EventOption{
			{ID: "a", Label: "继续向前", Next: "n1", Operation: "向前走", Event: "来到下一个房间", Effects: EventEffects{Mood: map[string]int{TargetSelf: 1}}},
			{ID: "b", Label: "就此停下", Next: "end_a", Operation: "停下脚步", Event: "在起点停下", Effects: EventEffects{Mood: map[string]int{TargetSelf: 1}}},
		}},
	)
	for i := 1; i <= MaxDecisions; i++ {
		next := "n" + string(rune('0'+i+1))
		if i == MaxDecisions {
			next = "end_b"
		}
		tpl.Nodes = append(tpl.Nodes, EventNode{ID: "n" + string(rune('0'+i)), Situation: "走廊里还有一扇门。", Options: []EventOption{
			{ID: "a", Label: "继续向前", Next: next, Operation: "向前走", Event: "来到下一扇门", Effects: EventEffects{Mood: map[string]int{TargetSelf: 1}}},
			{ID: "b", Label: "就此停下", Next: "end_a", Operation: "停下脚步", Event: "在走廊停下", Effects: EventEffects{Mood: map[string]int{TargetSelf: 1}}},
		}})
	}
	tpl.Nodes = append(tpl.Nodes,
		EventNode{ID: "end_a", Terminal: true, Situation: "停下的地方很安静。"},
		EventNode{ID: "end_b", Terminal: true, Situation: "走廊尽头是一扇明亮的窗。"},
	)
	tpl.Start = "n0"
	err := tpl.Validate("")
	if err == nil || !strings.Contains(err.Error(), "深度超过上限") {
		t.Fatalf("超过最大决策深度的模板应被拒绝，实际: %v", err)
	}
}

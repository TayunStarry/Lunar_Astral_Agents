package persona

// life_event_decision_test.go 生活事件在人格回合中的接入：决策卡入队、
// 动态 life_choose_action 工具、无效选择重试、兜底落账与失败释放。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func personaLifeTemplate() LifePlanner.EventTemplate {
	return LifePlanner.EventTemplate{
		Theme:    "整理旧物",
		Title:    "傍晚的旧唱片机",
		Period:   LifePlanner.PeriodAny,
		Location: "书房",
		Premise:  "两人在书房整理旧箱子时发现一台落灰的旧唱片机。",
		Start:    "start",
		Nodes: []LifePlanner.EventNode{
			{
				ID:        "start",
				Situation: "旧书箱摆在书房地板中央，箱盖缝里露出旧唱片的一角。",
				Options: []LifePlanner.EventOption{
					{
						ID: "left", Label: "先检查箱扣", Next: "left_node",
						Operation: "蹲下检查生锈的铜扣", Event: "铜扣松了半圈，箱盖缝里透出旧纸味",
						Effects: LifePlanner.EventEffects{Mood: map[string]int{"self": 2}, Satiety: map[string]int{"self": -3}},
					},
					{
						ID: "right", Label: "直接掀开箱盖", Next: "right_node",
						Operation: "用力掀开箱盖", Event: "箱盖弹开，旧唱片和明信片散出一点灰尘",
						Effects: LifePlanner.EventEffects{Mood: map[string]int{"self": 1}, Satiety: map[string]int{"self": -2}},
					},
				},
			},
			{
				ID:        "left_node",
				Situation: "箱扣松开后，旧唱片机和一叠明信片都露了出来。",
				Options: []LifePlanner.EventOption{
					{
						ID: "play", Label: "试着放那张唱片", Next: "end_music",
						Operation: "接通电源，把旧唱片放上唱盘", Event: "唱针落下，一段带杂音的旋律慢慢响起来",
						Effects: LifePlanner.EventEffects{Mood: map[string]int{"self": 4}, Satiety: map[string]int{"self": -2}},
					},
					{
						ID: "cards", Label: "翻看旧明信片", Next: "end_cards",
						Operation: "逐张翻看旧明信片", Event: "明信片背面写着多年前的日期与几行字",
						Effects: LifePlanner.EventEffects{Mood: map[string]int{"self": 2}},
					},
				},
			},
			{
				ID:        "right_node",
				Situation: "箱盖已经打开，旧唱片机旁放着一叠明信片。",
				Options: []LifePlanner.EventOption{
					{
						ID: "repair", Label: "擦净唱针试试机器", Next: "end_music",
						Operation: "擦净唱针并接通电源", Event: "转盘慢慢转起来，唱针划过唱片发出沙沙声",
						Effects: LifePlanner.EventEffects{Mood: map[string]int{"self": 3}, Satiety: map[string]int{"self": -2}},
					},
					{
						ID: "cards2", Label: "翻看旧明信片", Next: "end_other",
						Operation: "逐张翻看旧明信片", Event: "明信片背面写着多年前的日期与几行字",
						Effects: LifePlanner.EventEffects{Mood: map[string]int{"self": 2}},
					},
				},
			},
			{ID: "end_music", Terminal: true, Situation: "唱片放完，唱针轻轻抬起，窗外天色暗了一点。"},
			{ID: "end_cards", Terminal: true, Situation: "明信片摊在桌面，两人把散开的纸页按日期理好。"},
			{ID: "end_other", Terminal: true, Situation: "箱子重新扣好，靠在书架旁边。"},
		},
	}
}

// prepareLifeDecision 在隔离的数据目录里写入一条带未决决策的生活事件并载入。
func prepareLifeDecision(t *testing.T, decisionID, actor string, optionIDs []string) {
	t.Helper()
	resetIdleTest(t)
	cacheMu.Lock()
	cachedMessages = nil
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cachedMessages = nil
		cacheMu.Unlock()
	})
	petstate.ResetForTest()

	now := time.Now().Unix()
	state := life.State{
		Version: stateVersionForTest,
		Event: life.EventState{
			Day:        time.Now().Format("2006-01-02"),
			CountToday: 1,
			Active: &life.ActiveEvent{
				Day:      time.Now().Format("2006-01-02"),
				Template: personaLifeTemplate(),
				NodeID:   "start",
				Pending: &life.PendingDecision{
					ID:         decisionID,
					Actor:      actor,
					NodeID:     "start",
					OptionIDs:  append([]string(nil), optionIDs...),
					PreparedAt: now,
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
		UpdatedAt: now,
	}
	raw, err := json.MarshalIndent(&state, "", "  ")
	if err != nil {
		t.Fatalf("序列化生活状态失败: %v", err)
	}
	if err := persistence.WriteFileAtomic("database/json/life_state.json", raw); err != nil {
		t.Fatalf("写入生活状态失败: %v", err)
	}
	life.Init()
	t.Cleanup(func() {
		raw, _ := json.Marshal(life.State{Version: stateVersionForTest})
		_ = persistence.WriteFileAtomic("database/json/life_state.json", raw)
		life.Init()
	})
}

const stateVersionForTest = 2

type pushedContext struct {
	Type    string
	Content string
}

func captureContextPush(t *testing.T) *[]pushedContext {
	t.Helper()
	previousPush := PushMessageFunc
	pushed := make([]pushedContext, 0, 4)
	PushMessageFunc = func(kind string, data any) {
		if kind != "context" {
			return
		}
		if ctx, ok := data.(PushContextData); ok {
			pushed = append(pushed, pushedContext{Type: ctx.Type, Content: ctx.Content})
		}
	}
	t.Cleanup(func() { PushMessageFunc = previousPush })
	return &pushed
}

func newDecisionRole(persona string) *DialogueRole {
	return &DialogueRole{Persona: persona, ModelBuilder: &ModelBuilder{Persona: persona}}
}
func decisionToolFrom(tools []ToolCall) *ToolCall {
	for i := range tools {
		if tools[i].Function.Name == life.DecisionToolName {
			return &tools[i]
		}
	}
	return nil
}

func TestEnqueueLifeEventTurnQueuesBubbleAndSinglePeerReply(t *testing.T) {
	resetIdleTest(t)
	broadcast := 0
	previousPush := PushMessageFunc
	PushMessageFunc = func(string, any) { broadcast++ }
	t.Cleanup(func() { PushMessageFunc = previousPush })

	EnqueueLifeEventTurn(life.EventTurn{
		DecisionID: "dec-queue",
		Actor:      agentinfo.PersonaLunar,
		Bubble:     "生活片段 · 傍晚的旧唱片机\n书房 · 10:00\n两人在书房整理旧箱子时发现一台落灰的旧唱片机。",
		Decision:   "## 生活事件决策卡\n请调用 life_choose_action。",
		Step:       1,
	})
	if broadcast != 1 {
		t.Fatalf("开场场景气泡应推送到前端一次，实际 %d 次", broadcast)
	}
	batch := TakeUnreadContext()
	if len(batch) != 2 {
		t.Fatalf("首轮应入队场景气泡与决策卡，实际 %d 条", len(batch))
	}
	if batch[0].Source != lifeEventBubbleSource || batch[0].Role != RoleUser || batch[0].ContextOnly || batch[0].ID == "" {
		t.Fatalf("开场气泡消息结构异常: %#v", batch[0])
	}
	if !strings.Contains(messageText(batch[0]), "傍晚的旧唱片机") {
		t.Fatalf("开场气泡内容异常: %q", messageText(batch[0]))
	}
	if batch[1].Source != lifeEventSource || batch[1].Role != RoleUser || !batch[1].ContextOnly || batch[1].DecisionID != "dec-queue" {
		t.Fatalf("决策卡消息结构异常: %#v", batch[1])
	}
	if !hasLifeEventMessage(batch) || !isIdleBatch(batch) {
		t.Fatal("事件气泡与决策卡应被识别为生活事件空闲批次")
	}
	if !isEventSession() {
		t.Fatal("入队决策卡后应进入事件会话")
	}
	idleMu.Lock()
	remaining, addressed, active, event := idleRemaining, idleAddressed, idleActive, idleEvent
	idleMu.Unlock()
	if !active || !event || addressed != agentinfo.PersonaLunar || remaining != idleEventPeerReplies {
		t.Fatalf("事件会话参数异常: active=%v event=%v addressed=%s remaining=%d", active, event, addressed, remaining)
	}

	// 行动者决定后只转发一次给对方自然回应，随后不再继续接话。
	if !forwardToPeer(agentinfo.PersonaLunar, "我决定先检查一下箱扣。") {
		t.Fatal("行动者应能交给对方回应一次")
	}
	peer := TakeUnreadContext()
	if len(peer) != 1 || peer[0].Persona != agentinfo.PersonaCrystal || peer[0].Source != peerSource {
		t.Fatalf("应转发给琉璃一次: %#v", peer)
	}
	if forwardToPeer(agentinfo.PersonaCrystal, "好呀，我来看看。") {
		t.Fatal("对方只回应一次，不应继续互相接话")
	}
	endIdleSession()
	if isEventSession() {
		t.Fatal("会话结束后应清除事件会话标记")
	}

	// 只有场景气泡、没有决策卡（例如开场规划失败）时不开启事件会话。
	EnqueueLifeEventTurn(life.EventTurn{
		Actor:  agentinfo.PersonaCrystal,
		Bubble: "生活片段 · 只有场景没有决策\n书房 · 10:01\n请稍候。",
	})
	if isEventSession() {
		t.Fatal("没有决策卡时不应进入事件会话")
	}
	if next := TakeUnreadContext(); len(next) != 1 || next[0].Source != lifeEventBubbleSource {
		t.Fatalf("只有气泡时仅入队一条场景气泡: %#v", next)
	}
}

func TestBeginLifeDecisionBindsToolsAndExecute(t *testing.T) {
	prepareLifeDecision(t, "dec-bind", agentinfo.PersonaLunar, []string{"left", "right"})
	pushed := captureContextPush(t)

	if got := lifeDecisionFromMessages([]PostMessage{{Role: RoleUser, Content: "普通消息"}, {Source: lifeEventSource, DecisionID: "dec-old"}, {Source: lifeEventSource, DecisionID: "dec-bind"}}); got != "dec-bind" {
		t.Fatalf("应从最后一条决策卡提取决策 ID，实际 %q", got)
	}
	if got := lifeDecisionFromMessages([]PostMessage{{Role: RoleUser, Content: "没有决策"}}); got != "" {
		t.Fatalf("没有决策卡时应返回空，实际 %q", got)
	}

	role := newDecisionRole(agentinfo.PersonaLunar)
	role.beginLifeDecision("dec-bind")
	if role.LifeDecisionID != "dec-bind" || len(role.LifeOptionIDs) != 2 || role.LifeOptionIDs[0] != "left" || role.LifeOptionIDs[1] != "right" {
		t.Fatalf("决策绑定异常: id=%q options=%v", role.LifeDecisionID, role.LifeOptionIDs)
	}
	tool := decisionToolFrom(role.personaTools())
	if tool == nil {
		t.Fatal("决策回合应动态暴露 life_choose_action 工具")
	}
	params, ok := tool.Function.Parameters.(map[string]any)
	if !ok {
		t.Fatalf("工具参数结构异常: %#v", tool.Function.Parameters)
	}
	props := params["properties"].(map[string]any)
	optProp := props["option_id"].(map[string]any)
	enumVals := optProp["enum"].([]string)
	if len(enumVals) != 2 || enumVals[0] != "left" || enumVals[1] != "right" {
		t.Fatalf("工具选项枚举应来自未决决策: %v", enumVals)
	}
	if !hasExecutableTool([]ToolCallItem{{Type: "function", Function: ToolCallFunction{Name: life.DecisionToolName}}}) {
		t.Fatal("hasExecutableTool 应识别动态决策工具")
	}

	// 不存在的决策绑定会清空，且不暴露工具。
	role.beginLifeDecision("dec-missing")
	if role.LifeDecisionID != "" || decisionToolFrom(role.personaTools()) != nil {
		t.Fatal("无效决策 ID 不应绑定或暴露决策工具")
	}

	// 非行动者执行工具不会落账，并提示重新选择；决策保持待选。
	role.beginLifeDecision("dec-bind")
	wrongActor := newDecisionRole(agentinfo.PersonaCrystal)
	wrongActor.beginLifeDecision("dec-bind")
	content, _, err := wrongActor.executeLifeDecisionTool(agentbase.ToolCall{
		ID: "call-wrong", Type: "function",
		Function: agentbase.ToolFunction{Name: life.DecisionToolName, Arguments: `{"option_id":"left"}`},
	})
	if err != nil || !strings.Contains(content, "没有被接受") {
		t.Fatalf("非行动者应收到重试提示: err=%v content=%q", err, content)
	}
	if got := life.DecisionOptionIDs("dec-bind"); len(got) != 2 {
		t.Fatalf("非行动者尝试后决策应保持待选，实际 %v", got)
	}

	// 非法 option_id 同样回填工具错误让模型重选，不终止回合。
	role.beginLifeDecision("dec-bind")
	role.Messages = nil
	content, _, err = role.executeLifeDecisionTool(agentbase.ToolCall{
		ID: "call-bad", Type: "function",
		Function: agentbase.ToolFunction{Name: life.DecisionToolName, Arguments: `{"option_id":"not_exists"}`},
	})
	if err != nil || !strings.Contains(content, "这次选择没有被接受") || role.LifeDecisionID != "dec-bind" {
		t.Fatalf("非法选项应回填错误并保持决策绑定: err=%v content=%q id=%q", err, content, role.LifeDecisionID)
	}
	if len(role.Messages) != 1 || role.Messages[0].Role != RoleTool || role.Messages[0].Content != content {
		t.Fatalf("工具错误应回填为 RoleTool: %#v", role.Messages)
	}

	// 合法选择：真实落账、推送结果气泡、清除绑定并回填工具结果。
	content, _, err = role.executeLifeDecisionTool(agentbase.ToolCall{
		ID: "call-ok", Type: "function",
		Function: agentbase.ToolFunction{Name: life.DecisionToolName, Arguments: `{"option_id":"left"}`},
	})
	if err != nil {
		t.Fatalf("合法选择不应报错: %v", err)
	}
	if role.LifeDecisionID != "" || len(role.LifeOptionIDs) != 0 {
		t.Fatalf("落账后应清除决策绑定: id=%q options=%v", role.LifeDecisionID, role.LifeOptionIDs)
	}
	if content == "" || !strings.Contains(content, "已执行") {
		t.Fatalf("工具结果应说明已执行操作: %q", content)
	}
	if len(role.Messages) != 2 || role.Messages[1].Role != RoleTool || role.Messages[1].ToolCallID != "call-ok" {
		t.Fatalf("工具结果应回填到上下文: %#v", role.Messages[len(role.Messages)-1])
	}
	if len(*pushed) != 1 || (*pushed)[0].Type != "life_event" || !strings.Contains((*pushed)[0].Content, "蹲下检查生锈的铜扣") {
		t.Fatalf("应推送行动结果场景气泡: %+v", *pushed)
	}
	if got := life.DecisionOptionIDs("dec-bind"); got != nil {
		t.Fatalf("落账后未决决策应消失，实际 %v", got)
	}
	snap := petstate.Snapshot(time.Now())
	if snap.MoodOf(petstate.PersonaLunar) != petstate.MoodInitial+2 || snap.SatietyOf(petstate.PersonaLunar) != petstate.SatietyInitial-3 {
		t.Fatalf("行动后果应真实结算: mood=%d satiety=%d", snap.MoodOf(petstate.PersonaLunar), snap.SatietyOf(petstate.PersonaLunar))
	}
}

func TestResolvePendingLifeDecisionFallbackAndRelease(t *testing.T) {
	t.Run("fallback by reply text", func(t *testing.T) {
		prepareLifeDecision(t, "dec-fallback", agentinfo.PersonaLunar, []string{"left", "right"})
		pushed := captureContextPush(t)
		role := newDecisionRole(agentinfo.PersonaLunar)
		role.beginLifeDecision("dec-fallback")
		role.resolvePendingLifeDecision(agentinfo.PersonaLunar, "我先检查一下箱扣，看看能不能打开。", "")
		if role.LifeDecisionID != "" {
			t.Fatal("兜底落账后应清除决策绑定")
		}
		if life.DecisionOptionIDs("dec-fallback") != nil {
			t.Fatal("兜底落账后未决决策应消失")
		}
		if len(*pushed) != 1 || !strings.Contains((*pushed)[0].Content, "蹲下检查生锈的铜扣") {
			t.Fatalf("兜底选择也应推送行动结果气泡: %+v", *pushed)
		}
		snap := petstate.Snapshot(time.Now())
		if snap.SatietyOf(petstate.PersonaLunar) != petstate.SatietyInitial-3 {
			t.Fatalf("兜底选择应真实结算后果: satiety=%d", snap.SatietyOf(petstate.PersonaLunar))
		}
	})

	t.Run("empty reply releases without choosing", func(t *testing.T) {
		prepareLifeDecision(t, "dec-empty", agentinfo.PersonaLunar, []string{"left", "right"})
		role := newDecisionRole(agentinfo.PersonaLunar)
		role.beginLifeDecision("dec-empty")
		role.resolvePendingLifeDecision(agentinfo.PersonaLunar, "   ", "")
		if role.LifeDecisionID != "" {
			t.Fatal("空回复后应清除本回合绑定")
		}
		if got := life.DecisionOptionIDs("dec-empty"); len(got) != 2 {
			t.Fatalf("空回复不应替人格做选择，未决决策应保留: %v", got)
		}
		snap := petstate.Snapshot(time.Now())
		if snap.SatietyOf(petstate.PersonaLunar) != petstate.SatietyInitial || snap.MoodOf(petstate.PersonaLunar) != petstate.MoodInitial {
			t.Fatalf("空回复不应结算任何数值: %+v", snap)
		}
		// 未决决策保留，下一回合可以重新绑定并正常选择。
		role.beginLifeDecision("dec-empty")
		if role.LifeDecisionID != "dec-empty" {
			t.Fatal("未决决策应能在下一回合重新绑定")
		}
	})

	t.Run("failure releases without choosing", func(t *testing.T) {
		prepareLifeDecision(t, "dec-fail", agentinfo.PersonaLunar, []string{"left", "right"})
		role := newDecisionRole(agentinfo.PersonaLunar)
		role.beginLifeDecision("dec-fail")
		role.resolvePendingLifeDecision(agentinfo.PersonaLunar, "我会先检查箱扣。", "模型调用失败（第 1 轮）")
		if role.LifeDecisionID != "" {
			t.Fatal("模型失败后应清除本回合绑定")
		}
		if got := life.DecisionOptionIDs("dec-fail"); len(got) != 2 {
			t.Fatalf("模型失败不应替人格落账，未决决策应保留: %v", got)
		}
	})
}

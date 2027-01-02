package persona

// persona_route_test.go 批次路由与人格输出出口的回归用例。
//
// 路由是双人格架构的唯一分派入口，测试覆盖：明确点名、同时点名、历史沿用、
// 结构化提示优先、以及「同一批消息不会被下一个 Tick 重复处理」这条老回归。

import (
	"testing"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

// resetRouteState 清空路由状态并隔离落盘目录。
func resetRouteState(t *testing.T) {
	t.Helper()
	testenv.Isolate(t)
	routeMu.Lock()
	routeLastAddressed = ""
	routeLoaded = true
	routeMu.Unlock()
	t.Cleanup(func() {
		routeMu.Lock()
		routeLastAddressed = ""
		routeLoaded = false
		routeMu.Unlock()
		routeRandHook = fixedRand(0)
	})
}

// fixedRand 确定性随机源：按固定百分位返回。
func fixedRand(percent int) func(int) int {
	return func(int) int { return percent }
}

func TestRouteExplicitMentions(t *testing.T) {
	cases := []struct {
		name     string
		messages []PostMessage
		want     string
	}{
		{
			name:     "点名月华",
			messages: []PostMessage{{Role: RoleUser, Content: "@月华 画一张图"}},
			want:     PersonaLunar,
		},
		{
			name:     "点名琉璃",
			messages: []PostMessage{{Role: RoleUser, Content: "麻烦 @琉璃 改下配置"}},
			want:     PersonaCrystal,
		},
		{
			name: "批内任意一条点名即整批归属",
			messages: []PostMessage{
				{Role: RoleUser, Content: "先聊点别的"},
				{Role: RoleUser, Content: "@琉璃 看一下 general.json"},
			},
			want: PersonaCrystal,
		},
		{
			name:     "结构化提示优先于正文",
			messages: []PostMessage{{Role: RoleUser, Content: "@月华 看看这个", Persona: PersonaCrystal}},
			want:     PersonaCrystal,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetRouteState(t)
			routeRandHook = fixedRand(0) // 兜底会选月华，确保命中来自点名而非随机
			if got := RoutePersona(tc.messages); got != tc.want {
				t.Fatalf("RoutePersona = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// 只有 @ 才算点名：第三人称叙述或名字开头不得把整轮转走。
func TestScanMentionsRequiresAtSign(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"琉璃，帮我看看配置", false},
		{"琉璃帮我打开图表应用", false},
		{"你好琉璃", false},
		{"@琉璃 看一下配置", true},
	}
	for _, tc := range cases {
		atLunar, atCrystal := scanMentions([]PostMessage{{Role: RoleUser, Content: tc.text}})
		if atLunar || atCrystal != tc.want {
			t.Fatalf("scanMentions(%q) = (%v,%v)，期望琉璃=%v", tc.text, atLunar, atCrystal, tc.want)
		}
	}
}

// 同时 @ 两人按 75/25 分派，且不更新「上次被点名」。
func TestRouteBothMentionFallsBackAndKeepsHistory(t *testing.T) {
	resetRouteState(t)
	setLastAddressed(PersonaCrystal)
	routeRandHook = fixedRand(0)
	messages := []PostMessage{{Role: RoleUser, Content: "@月华 @琉璃 这事你们商量下"}}
	if got := RoutePersona(messages); got != PersonaLunar {
		t.Fatalf("同时点名应按 75%% 分派给月华，实得 %q", got)
	}
	if got := lastAddressedPersona(); got != PersonaCrystal {
		t.Fatalf("同时点名不应覆盖上次被点名人，实得 %q", got)
	}
}

// 都没 @ 时优先沿用上一轮被点名人。
func TestRouteNoMentionUsesLastAddressed(t *testing.T) {
	resetRouteState(t)
	setLastAddressed(PersonaCrystal)
	routeRandHook = fixedRand(0) // 若走随机必然选月华，命中琉璃即证明沿用了历史
	if got := RoutePersona([]PostMessage{{Role: RoleUser, Content: "继续"}}); got != PersonaCrystal {
		t.Fatalf("无点名应沿用上次被点名人，实得 %q", got)
	}
}

// 无历史且无点名时按 75/25 分派。
func TestRouteFallbackDistribution(t *testing.T) {
	resetRouteState(t)
	routeRandHook = func(n int) int { return n - 1 } // 只要不是 75 以下就走琉璃
	if got := pickFallbackPersona(); got != PersonaCrystal {
		t.Fatalf("高位随机数应落到磺璃，实得 %q", got)
	}
}

// 结构化提示不参与随机：显式指定的人格优先。
func TestRoutePersonaHintBypassesRandom(t *testing.T) {
	resetRouteState(t)
	routeRandHook = fixedRand(99) // 随机必选琉璃
	messages := []PostMessage{{Role: RoleUser, Content: "有人点名你", Persona: PersonaLunar}}
	if got := RoutePersona(messages); got != PersonaLunar {
		t.Fatalf("结构化提示应优先，实得 %q", got)
	}
}

// 回归：琉璃回合不能把消息回填到未读队列。
// writeMessage 只把本回合消息放进 turnContext；琉璃分支在上下文重组前就返回，
// 若回填 unreadContext，队列永远清不空——同一批用户消息被每个 Tick 反复处理，
// 表现为琉璃「自启动」式不停回答。
func TestCrystalTurnDoesNotRequeueMessages(t *testing.T) {
	testenv.Isolate(t)
	unreadMu.Lock()
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	t.Cleanup(func() {
		unreadMu.Lock()
		unreadContext = nil
		turnContext = nil
		unreadMu.Unlock()
	})

	previousPush := PushMessageFunc
	PushMessageFunc = func(string, any) {}
	t.Cleanup(func() { PushMessageFunc = previousPush })

	EnqueueMessage(PostMessage{Role: RoleUser, Content: "@琉璃 帮我把 developer 打开"})

	incoming := pullContext()
	if len(incoming) != 1 {
		t.Fatalf("首轮应取到 1 条消息，实得 %d", len(incoming))
	}
	if incoming[0].ID == "" {
		t.Fatal("用户消息入队时应分配稳定 ID")
	}

	// 模拟回合：写入本回合缓冲，随后琉璃分支清理
	writeMessage(incoming[0])
	if UnreadCount() != 0 {
		t.Fatalf("写入本回合缓冲后未读队列应为空，实得 %d", UnreadCount())
	}
	clearTurnContext()

	if next := pullContext(); len(next) != 0 {
		t.Fatalf("同一批消息不应再次入队，实得 %d 条", len(next))
	}

	// 同一 ID 重复写入近期记忆时只保留一份
	if got := countCachedID(incoming[0].ID); got != 1 {
		t.Fatalf("同一用户消息应只写入 1 份近期记忆，实得 %d", got)
	}
}

// countCachedID 统计缓存中指定 ID 的记录数
func countCachedID(id string) int {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	count := 0
	for _, record := range cachedMessages {
		if record.ID == id {
			count++
		}
	}
	return count
}

// 琉璃的回复进入近期记忆时带统一说话人前缀；模型上下文里仍是 assistant，
// 且前缀被剥掉——两个人格共用同一个 assistant 侧，不做角色翻转。
func TestCrystalReplyCarriesSpeakerPrefixIntoContext(t *testing.T) {
	cacheMu.Lock()
	saved := cachedMessages
	cachedMessages = nil
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cachedMessages = saved
		cacheMu.Unlock()
	})

	content := Crystal.WithSpeakerPrefix("已经改好了")
	recordAssistantContextFrom(Crystal.SpeakerName, "text", content, "")

	cacheMu.Lock()
	records := append([]CachedMessage(nil), cachedMessages...)
	cacheMu.Unlock()
	if len(records) != 1 {
		t.Fatalf("应写入 1 条近期记忆，实得 %d", len(records))
	}
	want := "[用户: 琉璃]: 已经改好了"
	if records[0].Content != want {
		t.Fatalf("缓存正文应带统一说话人前缀，实得 %q", records[0].Content)
	}
	if records[0].Sender != Crystal.SpeakerName {
		t.Fatalf("Sender 应保留供前端区分发言人，实得 %q", records[0].Sender)
	}
	message := cachedToContext(records[0])
	if message == nil || message.Role != RoleAssistant || message.Content != want {
		t.Fatalf("琉璃的发言应带着前缀回放为 assistant，实得 %#v", message)
	}
}

// 两个人格的回合都写回同一个历史数组：不存在「谁回答就搬到谁的历史」。
func TestBothPersonasAppendToSharedHistory(t *testing.T) {
	role := withSharedHistory(t)

	unreadMu.Lock()
	savedTurn := turnContext
	turnContext = []PostMessage{{ID: "u-1", Role: RoleUser, Content: "[用户: 钛宇]: @琉璃 简单介绍一下你自己"}}
	unreadMu.Unlock()
	t.Cleanup(func() {
		unreadMu.Lock()
		turnContext = savedTurn
		unreadMu.Unlock()
	})

	drainTurnContextToHistory()
	appendHistory(PostMessage{Role: RoleAssistant, Content: "我是琉璃，在星月智能担任领航员。"})

	messages := role.Messages
	if len(messages) != 2 {
		t.Fatalf("应写入用户消息与人格终稿，实得 %d 条", len(messages))
	}
	if messages[0].Role != RoleUser || messages[0].ID != "u-1" || messages[0].Content != "[用户: 钛宇]: @琉璃 简单介绍一下你自己" {
		t.Fatalf("本回合用户消息应原样进入共享窗口，实得 %#v", messages[0])
	}
	if messages[1].Role != RoleAssistant || messages[1].Content != "我是琉璃，在星月智能担任领航员。" {
		t.Fatalf("人格终稿应以 assistant 进入共享窗口，实得 %#v", messages[1])
	}
}

// 月华的正式发言同样带说话人前缀进入近期记忆，她自己重放时再剥掉。
func TestLunarReplyCarriesSpeakerPrefixIntoContext(t *testing.T) {
	testenv.Isolate(t)
	cacheMu.Lock()
	saved := cachedMessages
	cachedMessages = nil
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cachedMessages = saved
		cacheMu.Unlock()
	})

	previousPush := PushMessageFunc
	PushMessageFunc = func(string, any) {}
	t.Cleanup(func() { PushMessageFunc = previousPush })

	pushAssistantContextFrom("", "text", "已经处理好了", "", false)

	cacheMu.Lock()
	records := append([]CachedMessage(nil), cachedMessages...)
	cacheMu.Unlock()
	if len(records) != 1 {
		t.Fatalf("应写入 1 条近期记忆，实得 %d", len(records))
	}
	want := "[用户: 月华]: 已经处理好了"
	if records[0].Content != want {
		t.Fatalf("缓存正文应带说话人前缀，实得 %q", records[0].Content)
	}
	message := cachedToContext(records[0])
	if message == nil || message.Role != RoleAssistant || message.Content != want {
		t.Fatalf("月华的上下文应带着前缀原样回放，实得 %#v", message)
	}
}

// 桌面提醒内部消息只进入模型上下文：不写近期记忆、不广播给前端，并路由到月华。
func TestPetReminderIsInternalContextMessage(t *testing.T) {
	testenv.Isolate(t)
	unreadMu.Lock()
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	t.Cleanup(func() {
		unreadMu.Lock()
		unreadContext = nil
		turnContext = nil
		unreadMu.Unlock()
	})

	pushed := 0
	previousPush := PushMessageFunc
	PushMessageFunc = func(string, any) { pushed++ }
	t.Cleanup(func() { PushMessageFunc = previousPush })

	if !isInternalSource(petReminderSource) || !isInternalSource(petInteractionSource) ||
		!isInternalSource(petFeedingSource) || !isInternalSource(lifeDiarySource) {
		t.Fatalf("pet_reminder / pet_interaction / pet_feeding / life_diary 都应属于内部运行时来源")
	}
	prompt := "## 时间提醒\n（现在是午餐时间，用户还在电脑前；请以月华自己的口吻直接提醒对方吃饭。）"
	EnqueueMessage(PostMessage{
		Role:    RoleUser,
		Content: prompt,
		Source:  petReminderSource,
		Persona: "lunar",
	})

	if pushed != 0 {
		t.Fatalf("内部提醒消息不应广播给前端，实际广播 %d 次", pushed)
	}
	incoming := TakeUnreadContext()
	if len(incoming) != 1 {
		t.Fatalf("应入队 1 条提醒消息，实得 %d", len(incoming))
	}
	if !incoming[0].ContextOnly {
		t.Errorf("内部提醒消息应标记为 ContextOnly")
	}
	if isIdleBatch(incoming) {
		t.Errorf("桌面提醒是月华与用户的对话，不应被当作空闲人格批次")
	}
	if got := RoutePersona(incoming); got != PersonaLunar {
		t.Errorf("提醒批次应固定路由到月华，实得 %s", got)
	}
	if got := lastConversationPartner(incoming); got != currentUserName() {
		t.Errorf("提醒批次的对话者应是真实用户 %q，实得 %q", currentUserName(), got)
	}
	// 与真实用户消息同批时拆开处理：提醒归月华，@琉璃 的消息仍归琉璃
	reminder := PostMessage{Role: RoleUser, Source: petReminderSource, Persona: "lunar", Content: prompt}
	real := PostMessage{Role: RoleUser, Content: "@琉璃 帮我看下配置"}
	pets, rest := splitPetDirectMessages([]PostMessage{reminder, real})
	if len(pets) != 1 || len(rest) != 1 || pets[0].Source != petReminderSource || rest[0].Content != real.Content {
		t.Fatalf("桌宠运行时事件应与真实消息拆开: pets=%+v rest=%+v", pets, rest)
	}
	if got := RoutePersona(pets); got != PersonaLunar {
		t.Errorf("拆出的提醒应归月华，实得 %s", got)
	}
	if got := RoutePersona(rest); got != PersonaCrystal {
		t.Errorf("拆出的 @琉璃 消息仍应归琉璃，实得 %s", got)
	}

	// 对比：真实用户消息仍会广播
	EnqueueMessage(PostMessage{Role: RoleUser, Content: "@月华 你好"})
	if pushed != 1 {
		t.Fatalf("真实用户消息应广播一次，实际 %d", pushed)
	}
	TakeUnreadContext()
}

package persona

// idle_session_test.go 空闲会话与共享历史角色还原的回归用例。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// resetIdleTest 清空未读队列与空闲会话，避免用例之间互相影响。
func resetIdleTest(t *testing.T) {
	t.Helper()
	testenv.Isolate(t)
	unreadMu.Lock()
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	endIdleSession()
	t.Cleanup(func() {
		unreadMu.Lock()
		unreadContext = nil
		turnContext = nil
		unreadMu.Unlock()
		endIdleSession()
	})
}

// 空闲唤醒只入模型上下文，不广播前端；路由直接落到被唤醒的人格。
func TestEnqueueIdleTurnRoutesWithoutBroadcast(t *testing.T) {
	resetIdleTest(t)
	broadcast := 0
	previousPush := PushMessageFunc
	PushMessageFunc = func(string, any) { broadcast++ }
	t.Cleanup(func() { PushMessageFunc = previousPush })

	EnqueueIdleTurn(agentinfo.PersonaCrystal)
	if broadcast != 0 {
		t.Fatalf("空闲唤醒不应广播到前端，实际广播 %d 次", broadcast)
	}
	if UnreadCount() != 1 {
		t.Fatalf("空闲唤醒应写入一条未读消息，实际 %d", UnreadCount())
	}
	incoming := TakeUnreadContext()
	if !isIdleBatch(incoming) {
		t.Fatalf("空闲唤醒应被识别为空闲批次: %#v", incoming)
	}
	if incoming[0].Role != RoleUser || incoming[0].Persona != agentinfo.PersonaCrystal || !incoming[0].ContextOnly {
		t.Fatalf("空闲唤醒消息结构不正确: %#v", incoming[0])
	}
	if !strings.Contains(messageText(incoming[0]), agentinfo.SpeakerLunar) {
		t.Fatalf("唤醒琉璃时应提示可以和月华说话，实际 %q", messageText(incoming[0]))
	}
	if got := RoutePersona(incoming); got != agentinfo.PersonaCrystal {
		t.Fatalf("空闲唤醒应路由到琉璃，实际 %s", got)
	}
}

// 一次空闲会话只允许两次转发：发起者请求、接手者回应、发起者回应，然后结束。
func TestIdleSessionForwardsTwiceThenStops(t *testing.T) {
	resetIdleTest(t)
	EnqueueIdleTurn(agentinfo.PersonaCrystal)
	TakeUnreadContext()

	if !forwardToPeer(agentinfo.PersonaCrystal, "月华，我想画一张深海的画") {
		t.Fatal("发起者应能把回合交给月华")
	}
	first := TakeUnreadContext()
	if len(first) != 1 || first[0].Persona != agentinfo.PersonaLunar || !isInternalSource(first[0].Source) {
		t.Fatalf("第一次转发应交给月华: %#v", first)
	}
	if text := messageText(first[0]); !strings.Contains(text, agentinfo.SpeakerCrystal) || strings.Contains(text, agentinfo.PersonaCrystal) {
		t.Fatalf("转发提示应使用中文称呼而不是人格标识: %q", text)
	}

	if !forwardToPeer(agentinfo.PersonaLunar, "画好了，你看看") {
		t.Fatal("接手者应能把回合交回琉璃")
	}
	second := TakeUnreadContext()
	if len(second) != 1 || second[0].Persona != agentinfo.PersonaCrystal {
		t.Fatalf("第二次转发应交回琉璃: %#v", second)
	}

	if forwardToPeer(agentinfo.PersonaCrystal, "好漂亮") {
		t.Fatal("两次转发后空闲会话应结束，不应继续接话")
	}
}

// 生活事件 6 轮会话：第 5 轮转发派出第 6 轮后仍保持事件会话，第 6 轮结束再收尾。
func TestLifeEventSessionRunsSixRounds(t *testing.T) {
	resetIdleTest(t)
	EnqueueLifeEventTurn(agentinfo.PersonaLunar, "生活片段 · 测试气泡", "第 1/6 轮节拍", 6)
	first := TakeUnreadContext()
	if len(first) != 2 {
		t.Fatalf("首轮应入队场景气泡与首轮节拍，实际 %d 条", len(first))
	}
	speaker := agentinfo.PersonaLunar
	for round := 1; round <= 5; round++ {
		if !forwardToPeer(speaker, "这一轮的发言") {
			t.Fatalf("第 %d 轮应能转发给下一轮", round)
		}
		if speaker == agentinfo.PersonaLunar {
			speaker = agentinfo.PersonaCrystal
		} else {
			speaker = agentinfo.PersonaLunar
		}
		if next := TakeUnreadContext(); len(next) != 1 || next[0].Persona != speaker {
			t.Fatalf("第 %d 轮转发对象异常: %#v", round+1, next)
		}
	}
	if !isEventSession() {
		t.Fatal("派出第 6 轮后、第 6 轮尚未发言前仍应处于事件会话")
	}
	if forwardToPeer(speaker, "第六轮收尾") {
		t.Fatal("第 6 轮发言后不应继续接话")
	}
	endIdleSession()
	if isEventSession() {
		t.Fatal("会话结束后应清除事件会话标记")
	}
}

// 真实用户消息到达时，空闲会话必须让出主导权。
func TestIdleBatchRejectsRealMessage(t *testing.T) {
	real := PostMessage{Role: RoleUser, Content: "在吗"}
	if isIdleBatch([]PostMessage{real}) {
		t.Fatal("真实用户消息不应被当作空闲批次")
	}
	internal := PostMessage{Role: RoleUser, Content: "（空闲）", Source: peerSource, Persona: PersonaLunar}
	if !isIdleBatch([]PostMessage{internal}) {
		t.Fatal("人格转发消息应被识别为空闲批次")
	}
	if isIdleBatch([]PostMessage{internal, real}) {
		t.Fatal("混入真实用户消息后不应继续空闲会话")
	}
	for _, source := range []string{petReminderSource, petInteractionSource} {
		pet := PostMessage{Role: RoleUser, Content: "（桌面运行时事件）", Source: source, Persona: PersonaLunar}
		if isIdleBatch([]PostMessage{pet}) {
			t.Fatalf("%s 是月华与用户的对话，不应被当作空闲批次", source)
		}
	}
}

// 共享历史装配：自己的发言保持 assistant，对方的纯文本发言还原成 user。
func TestMessageForPersonaRestoresPeerRole(t *testing.T) {
	own := PostMessage{
		Role: RoleAssistant, Speaker: agentinfo.SpeakerLunar,
		Content: "[用户: 月华]: 我在呢",
	}
	if got := messageForPersona(own, PersonaLunar); got.Role != RoleAssistant {
		t.Fatalf("自己的发言应保持 assistant，实际 %s", got.Role)
	}
	peer := PostMessage{
		Role: RoleAssistant, Speaker: agentinfo.SpeakerCrystal,
		Content: "[用户: 琉璃]: 我想画张画",
	}
	if got := messageForPersona(peer, PersonaLunar); got.Role != RoleUser {
		t.Fatalf("对方的发言应还原成 user，实际 %s", got.Role)
	}
	// 重启后 Speaker 不持久化，必须能从正文前缀还原归属。
	reloaded := PostMessage{
		Role:    RoleAssistant,
		Content: "[用户: 琉璃]: 我想画张画",
	}
	if got := messageForPersona(reloaded, PersonaLunar); got.Role != RoleUser {
		t.Fatalf("回放历史应从正文前缀还原对方归属，实际 %s", got.Role)
	}
	tool := PostMessage{
		Role: RoleAssistant, Speaker: agentinfo.SpeakerCrystal,
		Content: "[用户: 琉璃]: 调用工具", ToolCalls: []ToolCallItem{{ID: "1", Type: "function"}},
	}
	if got := messageForPersona(tool, PersonaLunar); got.Role != RoleAssistant {
		t.Fatalf("工具调用段不能改写角色，实际 %s", got.Role)
	}
}

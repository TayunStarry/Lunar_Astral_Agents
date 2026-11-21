package thinking

// crystal_route_test.go 点名琉璃的路由判定与回合去重。

import (
	"testing"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestCrystalAddressed(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"at 前缀", "@琉璃 帮我把渲染器换成 live2d", true},
		{"句中 at", "麻烦 @琉璃 看一下 general.json", true},
		// 「以琉璃开头」不再算点名：第三人称叙述或连续对话会把整轮误转给琉璃
		{"名字开头", "琉璃，帮我看看配置", false},
		{"名字开头无标点", "琉璃帮我打开图表应用", false},
		{"名字收尾", "你好琉璃", false},
		{"第三人称", "琉璃的界面仅用于承载应用", false},
		{"普通对话", "今天天气怎么样", false},
		{"空文本", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := crystalAddressed(tc.text); got != tc.want {
				t.Fatalf("crystalAddressed(%q) = %v，期望 %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestCrystalAddressedInstructionUsesLastUserMessage(t *testing.T) {
	messages := []PostMessage{
		{Role: RoleUser, Content: "先聊点别的"},
		{Role: RoleAssistant, Content: "好呀"},
		{Role: RoleUser, Content: "@琉璃 把 developer 打开"},
	}
	instruction, ok := crystalAddressedInstruction(messages)
	if !ok {
		t.Fatal("最后一条用户消息点名琉璃，应转交")
	}
	if instruction != "@琉璃 把 developer 打开" {
		t.Fatalf("应回传最后一条用户文本，实际 %q", instruction)
	}
}

// 回归：点名琉璃的回合不能把消息回填到未读队列。
// 曾经 writeMessage 会把本回合消息重新塞回 unreadContext，而琉璃分支在
// 上下文重组前就返回，队列永远清不空——同一批用户消息被每个 Tick 反复处理，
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

	// 模拟 runDialogueTurn 的写入与琉璃分支清理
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

// 琉璃的回复自带统一说话人前缀进入近期记忆，月华重放时才分得清说话人。
// 前缀由 agents/Crystal 产出，链只原样存储。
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
		t.Fatalf("月华上下文应保留说话人前缀，实得 %#v", message)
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
	if message == nil || message.Role != RoleAssistant || message.Content != "已经处理好了" {
		t.Fatalf("月华自己的上下文应剥掉前缀，实得 %#v", message)
	}
}

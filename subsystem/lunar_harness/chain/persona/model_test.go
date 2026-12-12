package persona

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/engine/config"
)

// TestWriteContextBatchEviction 近期记忆只追加，触顶时批量淘汰最早的 80 条。
func TestWriteContextBatchEviction(t *testing.T) {
	resetUnreadRecords(t)
	builder := &ModelBuilder{ContextLimit: maxCacheMessages, ArchiveDiscarded: true}

	for i := 1; i <= maxCacheMessages; i++ {
		builder.writeContext(PostMessage{Role: RoleUser, Content: fmt.Sprintf("第%d条", i)})
	}
	if len(builder.Messages) != maxCacheMessages {
		t.Fatalf("未触顶时窗口应为 %d 条，实际 %d", maxCacheMessages, len(builder.Messages))
	}
	if got := len(readUnreadRecords()); got != 0 {
		t.Fatalf("未触顶时不应淘汰任何消息，实际淘汰 %d 条", got)
	}

	// 第 129 条写入前窗口已到 128：最早的 80 条入记忆库，剩下 48 条继续累加。
	builder.writeContext(PostMessage{Role: RoleUser, Content: "第129条"})
	discarded := readUnreadRecords()
	if len(discarded) != recentArchiveBatch {
		t.Fatalf("应淘汰 %d 条，实际 %d 条", recentArchiveBatch, len(discarded))
	}
	lastArchived := fmt.Sprintf("第%d条", recentArchiveBatch)
	if discarded[0].Content != "第1条" || discarded[len(discarded)-1].Content != lastArchived {
		t.Fatalf("淘汰的应是最早的 %d 条，实际 %q ... %q",
			recentArchiveBatch, discarded[0].Content, discarded[len(discarded)-1].Content)
	}
	if len(builder.Messages) != recentKeepMessages+1 {
		t.Fatalf("保留窗口应为 %d 条，实际 %d", recentKeepMessages+1, len(builder.Messages))
	}
	if builder.Messages[0].Content != "第81条" {
		t.Fatalf("保留窗口应从第 81 条开始，实际 %q", builder.Messages[0].Content)
	}
	if builder.Messages[len(builder.Messages)-1].Content != "第129条" {
		t.Fatalf("新消息应追加在窗口末尾，实际 %q", builder.Messages[len(builder.Messages)-1].Content)
	}
}

// TestTrimWindowAlignsToUser 淘汰切点对齐到用户消息，不把工具调用与结果拆开。
func TestTrimWindowAlignsToUser(t *testing.T) {
	messages := []PostMessage{
		{Role: RoleUser, Content: "u1"},
		{Role: RoleAssistant, Content: "a1"},
		{Role: RoleTool, Content: "t1"},
		{Role: RoleTool, Content: "t2"},
		{Role: RoleUser, Content: "u2"},
		{Role: RoleAssistant, Content: "a2"},
		{Role: RoleUser, Content: "u3"},
	}
	if cut := trimWindow(messages, 1); cut != 4 {
		t.Fatalf("切点应对齐到用户消息 u2（下标 4），实际 %d", cut)
	}
	if cut := trimWindow(messages, 0); cut != 4 {
		t.Fatalf("切点小于 1 时按 1 处理并对齐，实际 %d", cut)
	}
	// 半段里没有用户消息时至少避开工具消息。
	noUser := []PostMessage{
		{Role: RoleUser, Content: "u1"},
		{Role: RoleTool, Content: "t1"},
		{Role: RoleTool, Content: "t2"},
		{Role: RoleAssistant, Content: "a1"},
	}
	if cut := trimWindow(noUser, 1); cut != 3 {
		t.Fatalf("应跳过工具消息，实际 %d", cut)
	}
}

// TestWriteContextDropsArchivedCache 批量淘汰时持久化缓存同步退缩，
// 已入档的消息不会留在文件里、重启后又被读回窗口二次入档。
func TestWriteContextDropsArchivedCache(t *testing.T) {
	origDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = origDir })

	resetUnreadRecords(t)
	records := make([]CachedMessage, 0, maxCacheMessages)
	for i := 1; i <= maxCacheMessages; i++ {
		records = append(records, CachedMessage{
			ID:      fmt.Sprintf("m-%d", i),
			Role:    RoleUser,
			Content: fmt.Sprintf("第%d条", i),
		})
	}
	withCachedMessages(t, records)

	builder := &ModelBuilder{ContextLimit: maxCacheMessages, ArchiveDiscarded: true}
	for i := 1; i <= maxCacheMessages+1; i++ {
		builder.writeContext(PostMessage{ID: fmt.Sprintf("m-%d", i), Role: RoleUser, Content: fmt.Sprintf("第%d条", i)})
	}

	// 窗口保留第 81 条起，缓存里第 1–80 条已入档，不该再留。
	cacheMu.Lock()
	first, length := "", len(cachedMessages)
	if length > 0 {
		first = cachedMessages[0].ID
	}
	cacheMu.Unlock()
	if first != "m-81" {
		t.Fatalf("缓存应从已入档边界之后开始（m-81），实际 %q", first)
	}
	if length != recentKeepMessages {
		t.Fatalf("缓存应剩 %d 条，实际 %d 条", recentKeepMessages, length)
	}

	// 落到磁盘的那份也必须已经退缩，否则重启仍会把它们读回窗口。
	raw, err := os.ReadFile(filepath.Join(config.LocalDir, filepath.FromSlash(conversationCacheFile)))
	if err != nil {
		t.Fatalf("读取对话缓存失败: %v", err)
	}
	var saved []CachedMessage
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("对话缓存不是合法 JSON: %v", err)
	}
	if len(saved) == 0 || saved[0].ID != "m-81" {
		t.Fatalf("落盘缓存应从 m-81 开始，实际 %+v", saved)
	}
}

// TestAssembleMessagesOrder 本轮用户消息排在最后，运行时消息落在其前，
// 历史整体保持在前缀位置（缓存命中），且 ID 不进提示词。
func TestAssembleMessagesOrder(t *testing.T) {
	builder := &ModelBuilder{
		SystemPrompt: "系统提示",
		Messages: []PostMessage{
			{ID: "m1", Role: RoleUser, Content: "上一轮提问"},
			{ID: "m2", Role: RoleAssistant, Content: "上一轮回答"},
			{ID: "m3", Role: RoleUser, Content: "这一轮提问"},
		},
		RuntimeMessages: []PostMessage{{Role: RoleUser, Content: "## 当前状态"}},
	}
	messages := builder.assembleMessages()

	got := make([]string, 0, len(messages))
	for _, message := range messages {
		got = append(got, message.Role+":"+message.Content.(string))
	}
	want := []string{
		"system:系统提示",
		"user:上一轮提问",
		"assistant:上一轮回答",
		"user:## 当前状态",
		"user:这一轮提问",
	}
	if len(got) != len(want) {
		t.Fatalf("消息条数 = %d，期望 %d：%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 条 = %q，期望 %q（全部：%v）", i+1, got[i], want[i], got)
		}
	}
	for _, message := range messages {
		if message.ID != "" {
			t.Fatalf("提示词里不应带消息 ID：%+v", message)
		}
	}
}

// TestAssembleMessagesToolRound 工具轮把「调用 + 结果」整段留在末尾，
// 运行时状态插在它之前，调用消息与工具结果始终相邻且结果在最后。
func TestAssembleMessagesToolRound(t *testing.T) {
	builder := &ModelBuilder{
		SystemPrompt: "系统提示",
		Messages: []PostMessage{
			{Role: RoleUser, Content: "查一下天气"},
			{Role: RoleAssistant, Content: "", ToolCalls: []ToolCallItem{{ID: "call_1", Type: "function"}}},
			{Role: RoleTool, Content: "晴", ToolCallID: "call_1"},
		},
		RuntimeMessages: []PostMessage{{Role: RoleUser, Content: "## 当前状态"}},
	}
	messages := builder.assembleMessages()
	if len(messages) != 5 {
		t.Fatalf("消息条数 = %d，期望 5: %+v", len(messages), messages)
	}
	if messages[2].Content != "## 当前状态" {
		t.Fatalf("运行时状态应插在工具轮之前，实际第 3 条: %+v", messages[2])
	}
	if messages[3].Role != RoleAssistant || len(messages[3].ToolCalls) == 0 {
		t.Fatalf("第 4 条应是带工具调用的 assistant，实际: %+v", messages[3])
	}
	if last := messages[4]; last.Role != RoleTool || last.Content != "晴" {
		t.Fatalf("工具结果应保持在末尾，实际: %+v", last)
	}
}

// TestAssembleMessagesKeepsAssistantRole 历史发言写入时已带说话人前缀，
// 装配时角色原样保留：人格发言始终是 assistant，只靠前缀区分月华与琉璃。
func TestAssembleMessagesKeepsAssistantRole(t *testing.T) {
	builder := &ModelBuilder{
		SystemPrompt: "系统提示",
		Messages: []PostMessage{
			{Role: RoleUser, Content: "[用户: 钛宇]: 早上好"},
			{Role: RoleAssistant, Content: "[用户: 月华]: 我在呢"},
			{Role: RoleUser, Content: "[用户: 钛宇]: @琉璃 看看配置"},
			{Role: RoleAssistant, Content: "[用户: 琉璃]: 已经改好了"},
			{Role: RoleUser, Content: "[用户: 钛宇]: 谢谢"},
		},
	}
	messages := builder.assembleMessages()

	got := make([]string, 0, len(messages))
	for _, message := range messages {
		got = append(got, message.Role+":"+message.Content.(string))
	}
	want := []string{
		"system:系统提示",
		"user:[用户: 钛宇]: 早上好",
		"assistant:[用户: 月华]: 我在呢",
		"user:[用户: 钛宇]: @琉璃 看看配置",
		"assistant:[用户: 琉璃]: 已经改好了",
		"user:[用户: 钛宇]: 谢谢",
	}
	if len(got) != len(want) {
		t.Fatalf("消息条数 = %d，期望 %d：%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 条 = %q，期望 %q（全部：%v）", i+1, got[i], want[i], got)
		}
	}
}

// TestAssistantHistoryCarriesSpeakerPrefix 人格输出先清洗再补前缀，写入历史即定型：
// 装配时不剥离或补写，谁说的在记录里本来就明确。
func TestAssistantHistoryCarriesSpeakerPrefix(t *testing.T) {
	crystal := messageFromAssistant(PersonaCrystal, AssistantMessage{Content: "已经改好了（点头）"})
	if crystal.Role != RoleAssistant || crystal.Content != "[用户: 琉璃]: 已经改好了" {
		t.Fatalf("琉璃的输出应在写入前清洗并补前缀，实得 %#v", crystal)
	}
	lunar := messageFromAssistant(PersonaLunar, AssistantMessage{Content: "我在呢"})
	if lunar.Content != "[用户: 月华]: 我在呢" {
		t.Fatalf("月华的输出应补自己的前缀，实得 %#v", lunar)
	}
}

// TestPersonaAgentIdentity 两个人格在标识上是两个智能体：各自持有独立快照。
func TestPersonaAgentIdentity(t *testing.T) {
	lunar := personaConfig(PersonaLunar)
	crystal := personaConfig(PersonaCrystal)
	if lunar.AgentID == crystal.AgentID {
		t.Fatalf("两个人格必须使用不同的智能体标识，实得 %q", lunar.AgentID)
	}
	if lunar.AgentID != Dialogue.AgentIDLunar || crystal.AgentID != Crystal.AgentID {
		t.Fatalf("人格标识应为 lunar / crystal，实得 %q / %q", lunar.AgentID, crystal.AgentID)
	}
	// 共享基座标识不等于任何一个人格：它只用于工具注册与上下文导出。
	if Dialogue.AgentID == Dialogue.AgentIDLunar {
		t.Fatalf("共享基座标识不应与月华的智能体标识相同: %q", Dialogue.AgentID)
	}
}

// resetUnreadRecords 清空轮转队列（旧用例名保留，避免大范围改动）。
func resetUnreadRecords(t *testing.T) {
	t.Helper()
	rotationQueue.mu.Lock()
	rotationQueue.jobs = nil
	rotationQueue.prevSummary = ""
	rotationQueue.mu.Unlock()
	t.Cleanup(func() {
		rotationQueue.mu.Lock()
		rotationQueue.jobs = nil
		rotationQueue.prevSummary = ""
		rotationQueue.mu.Unlock()
	})
}

// readUnreadRecords 读取首个轮转任务的条目（测试观察窗口淘汰结果）。
func readUnreadRecords() []rotationItem {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	if len(rotationQueue.jobs) == 0 {
		return nil
	}
	return append([]rotationItem(nil), rotationQueue.jobs[0].Items...)
}

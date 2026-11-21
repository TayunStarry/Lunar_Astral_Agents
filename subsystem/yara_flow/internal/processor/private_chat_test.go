package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/config"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/reply"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/storage"
	"YaraFlow/internal/tts"
	"YaraFlow/internal/webui"
)

type fakePrivateLLM struct {
	mu            sync.Mutex
	responses     []*llm.ToolCallResponse
	callCount     int
	chatExCalls   int
	chatExContent string
	responseAt    time.Time // 最后一次工具循环模型返回时刻（用于校验文本先于语音）
	lastTools     []string  // 最后一次 ChatWithTools 收到的工具名，校验投影刷新
}

func (f *fakePrivateLLM) Chat(messages []llm.ChatMessage) (string, error) {
	resp, err := f.ChatEx(messages)
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

func (f *fakePrivateLLM) ChatEx(_ []llm.ChatMessage) (*llm.ChatResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chatExCalls++
	return &llm.ChatResponse{Content: f.chatExContent}, nil
}

func (f *fakePrivateLLM) ChatWithTools(_ []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callCount++
	f.lastTools = f.lastTools[:0]
	for _, def := range tools {
		f.lastTools = append(f.lastTools, def.Function.Name)
	}
	var resp *llm.ToolCallResponse
	if f.callCount <= len(f.responses) {
		resp = f.responses[f.callCount-1]
	} else if len(f.responses) > 0 {
		resp = f.responses[len(f.responses)-1]
	} else {
		resp = &llm.ToolCallResponse{}
	}
	f.responseAt = time.Now()
	return resp, nil
}

func (f *fakePrivateLLM) callCountValue() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.callCount
}

func (f *fakePrivateLLM) lastToolsValue() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.lastTools...)
}

type fakePoolLLM struct {
	content string
}

func (f fakePoolLLM) Chat(_ []llm.ChatMessage) (string, error) {
	return f.content, nil
}

func (f fakePoolLLM) ChatEx(_ []llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: f.content}, nil
}

func (f fakePoolLLM) ChatWithTools(_ []llm.ChatMessage, _ []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	return &llm.ToolCallResponse{Content: f.content}, nil
}

type fakeReplyLLM struct{}

func (fakeReplyLLM) Chat(_ []llm.ChatMessage) (string, error) {
	return "兜底回复", nil
}

func (fakeReplyLLM) ChatEx(_ []llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "兜底回复"}, nil
}

type fakePsycheStatus struct{}

func (fakePsycheStatus) StatusJSON() map[string]any {
	return map[string]any{"status": "测试状态"}
}
func (fakePsycheStatus) RecentJSON(_ int) map[string]any {
	return map[string]any{"items": []any{}}
}
func (fakePsycheStatus) ScanInterest(_ string) ([]string, error) { return nil, nil }
func (fakePsycheStatus) WishesJSON(_ int) map[string]any {
	return map[string]any{"items": []any{}}
}
func (fakePsycheStatus) ManageWish(_, _ string, _ int64) (string, error) { return "", nil }
func (fakePsycheStatus) ManageWishFrom(_, _ string, _ int64, _ string) (string, error) {
	return "", nil
}
func (fakePsycheStatus) StartWorkTask(_, _, _, _ string, _ []string) (int64, error) {
	return 0, nil
}
func (fakePsycheStatus) ResumeWorkTask(_ string) (int64, error)            { return 0, nil }
func (fakePsycheStatus) WaitTask(_ int64, _ int) (string, []string, error) { return "", nil, nil }

func privateTestConfig() *config.Config {
	return &config.Config{
		Bot: config.BotConfig{Nickname: "测试角色", MaxReplyLen: 200},
		LocalChat: config.LocalChatConfig{
			Enabled:               true,
			UserID:                "local_user",
			UserName:              "本地用户",
			ContextMessages:       20,
			ContextMaxChars:       4000,
			MaxRounds:             3,
			MaxToolCalls:          8,
			TurnTimeoutSec:        5,
			ToolTimeoutSec:        2,
			ToolResultInlineChars: 600,
			ToolResultKeepRounds:  2,
			MemoryScope:           "isolated",
			MemoryTopK:            3,
			DispatchMode:          "steer",
			MaxQueue:              8,
			MaxSteerPerTurn:       2,
			WaitDefaultSeconds:    1,
			WaitMaxSeconds:        3,
			MaxWaitCount:          3,
			AgentPool:             "tool_use",
			FinalizerPool:         "replyer",
		},
	}
}

func newPrivateTestBot(t *testing.T, cfg *config.Config, provider llm.ToolCallingProvider) *ChatBot {
	t.Helper()
	oldApp := config.AppConfig
	config.AppConfig.Bot.Nickname = "测试角色"
	config.AppConfig.Personality.BaseIdentity = "测试人设"
	config.AppConfig.Personality.DefaultStyle = "自然"
	t.Cleanup(func() { config.AppConfig = oldApp })

	te := tool.NewToolExecutor(cfg, nil)
	registry := tool.NewBuiltinToolRegistry()
	registry.SetPsycheProvider(fakePsycheStatus{})
	registry.RegisterPsycheTools()
	te.SetBuiltinTools(registry)

	bot := &ChatBot{
		config:          cfg,
		toolExecutor:    te,
		builtinRegistry: registry,
		replyGenerator:  reply.NewReplyGenerator(cfg, fakeReplyLLM{}),
	}
	bot.privateAgentProviderOverride = func(_ string) (llm.ToolCallingProvider, bool) {
		return provider, true
	}
	return bot
}

func newPrivateTestSession(cfg *config.Config, bot *ChatBot) *privateChatSession {
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+cfg.LocalChat.UserID, cfg.LocalChat.UserID, "")
	chatSession.SetLLMProvider(nil)
	return newPrivateChatSession(cfg.LocalChat, chatSession, bot.runPrivateTurn)
}

func newPrivateTestInput(content string) *privateChatInput {
	message := platform.Message{
		ID:         platform.GenerateMessageID(),
		SenderID:   "local_user",
		SenderName: "本地用户",
		Platform:   "local",
		Content:    content,
		Timestamp:  platform.NowMilliseconds(),
	}
	return &privateChatInput{
		Content: content,
		Message: message,
		done:    make(chan privateChatResult, 1),
	}
}

func toolCallResponse(id, name, args string) *llm.ToolCallResponse {
	return &llm.ToolCallResponse{
		ToolCalls: []llm.ToolCall{{
			ID:   id,
			Type: "function",
			Function: llm.ToolCallFunction{
				Name:      name,
				Arguments: args,
			},
		}},
	}
}

func TestPrivateChatNoToolCallsModelOnce(t *testing.T) {
	cfg := privateTestConfig()
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{{Content: "你好"}}}
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("在吗"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if result.Reply != "你好" {
		t.Fatalf("reply = %q, want 你好", result.Reply)
	}
	if got := provider.callCountValue(); got != 1 {
		t.Fatalf("ChatWithTools calls = %d, want 1", got)
	}
}

func TestPrivateChatToolCallThenFinalReply(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 4
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_1", "life_status", "{}"),
		{Content: "现在状态正常"},
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("你现在在做什么"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if result.Reply != "现在状态正常" {
		t.Fatalf("reply = %q, want 现在状态正常", result.Reply)
	}
	if got := provider.callCountValue(); got != 2 {
		t.Fatalf("ChatWithTools calls = %d, want 2", got)
	}
}

func TestPrivateChatMaxRoundsForcesFinalizer(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 2
	cfg.LocalChat.MaxToolCalls = 10
	provider := &fakePrivateLLM{
		responses: []*llm.ToolCallResponse{
			toolCallResponse("call_1", "life_status", "{}"),
			toolCallResponse("call_2", "life_status", "{}"),
		},
		chatExContent: "收尾回复",
	}
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("查一下"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if result.Reply != "收尾回复" {
		t.Fatalf("reply = %q, want 收尾回复", result.Reply)
	}
	if provider.chatExCalls == 0 {
		t.Fatalf("finalizer model not called")
	}
}

func TestPrivateChatFinalizerPoolSelectsConfiguredPool(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 2
	cfg.LocalChat.FinalizerPool = "final_light"
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_1", "life_status", "{}"),
		toolCallResponse("call_2", "life_status", "{}"),
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	gotPool := ""
	bot.privateFinalizerProviderOverride = func(pool string) (llm.ToolCallingProvider, bool) {
		gotPool = pool
		return fakePoolLLM{content: "收尾池回复"}, true
	}
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("查一下"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if result.Reply != "收尾池回复" {
		t.Fatalf("reply = %q, want 收尾池回复", result.Reply)
	}
	if gotPool != "final_light" {
		t.Fatalf("finalizer pool = %q, want final_light", gotPool)
	}
}

func TestPrivateChatFinalizerEmptyUsesPrivateFallback(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 2
	cfg.LocalChat.FinalizerPool = "final_empty"
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_1", "life_status", "{}"),
		toolCallResponse("call_2", "life_status", "{}"),
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	called := false
	bot.privateFinalizerProviderOverride = func(_ string) (llm.ToolCallingProvider, bool) {
		called = true
		return fakePoolLLM{content: ""}, true
	}
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("查一下"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	// 收尾池为空时，私聊使用自己的静态兜底，不回退群聊 replyGenerator 文案。
	if result.Reply != privateEmptyFallback {
		t.Fatalf("reply = %q, want private fallback %q", result.Reply, privateEmptyFallback)
	}
	if result.Reply == "兜底回复" {
		t.Fatalf("reply fell back to group replyGenerator text")
	}
	if !called {
		t.Fatalf("finalizer pool was not called before private fallback")
	}
}

func TestPrivateChatRepeatedToolGuard(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 6
	cfg.LocalChat.MaxToolCalls = 10
	responses := make([]*llm.ToolCallResponse, 0, 6)
	for i := 0; i < 6; i++ {
		responses = append(responses, toolCallResponse(fmt.Sprintf("call_%d", i+1), "life_status", "{}"))
	}
	provider := &fakePrivateLLM{responses: responses, chatExContent: "停止回复"}
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("反复查"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if result.Reply != "停止回复" {
		t.Fatalf("reply = %q, want 停止回复", result.Reply)
	}
	if got := provider.callCountValue(); got != 3 {
		t.Fatalf("ChatWithTools calls = %d, want 3 before guard abort", got)
	}
}

func TestPrivateChatSessionSteerInjection(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	cfg.LocalChat.MaxSteerPerTurn = 2
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	started := make(chan struct{})
	runner := func(_ context.Context, s *privateChatSession, _ []*privateChatInput) (string, error) {
		close(started)
		time.Sleep(120 * time.Millisecond)
		steers := s.TakeSteer()
		if len(steers) == 0 {
			return "无插话", nil
		}
		return "插话:" + steers[0].Content, nil
	}
	session := newPrivateChatSession(cfg.LocalChat, chatSession, runner)
	defer session.Close()

	firstDone := make(chan privateChatResult, 1)
	go func() {
		firstDone <- session.Submit(context.Background(), newPrivateTestInput("第一条"))
	}()
	<-started
	secondDone := make(chan privateChatResult, 1)
	go func() {
		secondDone <- session.Submit(context.Background(), newPrivateTestInput("补充"))
	}()
	first := <-firstDone
	second := <-secondDone
	if first.Err != nil || second.Err != nil {
		t.Fatalf("submit errors: %v / %v", first.Err, second.Err)
	}
	if first.Reply != "插话:补充" || second.Reply != "插话:补充" {
		t.Fatalf("replies = %q / %q", first.Reply, second.Reply)
	}
	if first.TurnID != second.TurnID || first.TurnID == "" {
		t.Fatalf("turn ids = %q / %q, want same non-empty", first.TurnID, second.TurnID)
	}
}

func TestPrivateChatSessionWaitWakeByUser(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	started := make(chan struct{})
	runner := func(ctx context.Context, s *privateChatSession, _ []*privateChatInput) (string, error) {
		close(started)
		_, inputs, _, err := s.Wait(ctx, 1, "等信息")
		if err != nil {
			return "", err
		}
		if len(inputs) == 0 {
			return "等待超时", nil
		}
		return "唤醒:" + inputs[0].Content, nil
	}
	session := newPrivateChatSession(cfg.LocalChat, chatSession, runner)
	defer session.Close()

	firstDone := make(chan privateChatResult, 1)
	go func() {
		firstDone <- session.Submit(context.Background(), newPrivateTestInput("等我"))
	}()
	<-started
	waitDeadline := time.Now().Add(2 * time.Second)
	for session.State() != privateStateWaiting && time.Now().Before(waitDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if session.State() != privateStateWaiting {
		t.Fatalf("state = %q, want waiting", session.State())
	}
	secondDone := make(chan privateChatResult, 1)
	go func() {
		secondDone <- session.Submit(context.Background(), newPrivateTestInput("补充信息"))
	}()
	first := <-firstDone
	second := <-secondDone
	if first.Err != nil || second.Err != nil {
		t.Fatalf("submit errors: %v / %v", first.Err, second.Err)
	}
	if first.Reply != "唤醒:补充信息" || second.Reply != "唤醒:补充信息" {
		t.Fatalf("replies = %q / %q", first.Reply, second.Reply)
	}
}

func TestPrivateChatSessionQueuesBeyondSteerLimit(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	cfg.LocalChat.MaxSteerPerTurn = 1
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	started := make(chan struct{})
	var calls int32
	runner := func(_ context.Context, s *privateChatSession, _ []*privateChatInput) (string, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
			time.Sleep(100 * time.Millisecond)
			s.TakeSteer()
			return "第一轮", nil
		}
		return "第二轮", nil
	}
	session := newPrivateChatSession(cfg.LocalChat, chatSession, runner)
	defer session.Close()

	firstDone := make(chan privateChatResult, 1)
	go func() {
		firstDone <- session.Submit(context.Background(), newPrivateTestInput("第一条"))
	}()
	<-started
	steerDone := make(chan privateChatResult, 1)
	go func() {
		steerDone <- session.Submit(context.Background(), newPrivateTestInput("插话"))
	}()
	for session.SteerCount() < 1 {
		time.Sleep(5 * time.Millisecond)
	}
	queuedDone := make(chan privateChatResult, 1)
	go func() {
		queuedDone <- session.Submit(context.Background(), newPrivateTestInput("队列"))
	}()

	first := <-firstDone
	steer := <-steerDone
	queued := <-queuedDone
	if first.Err != nil || steer.Err != nil || queued.Err != nil {
		t.Fatalf("submit errors: %v / %v / %v", first.Err, steer.Err, queued.Err)
	}
	if first.Reply != "第一轮" || steer.Reply != "第一轮" {
		t.Fatalf("first/steer replies = %q / %q", first.Reply, steer.Reply)
	}
	if queued.Reply != "第二轮" {
		t.Fatalf("queued reply = %q, want 第二轮", queued.Reply)
	}
}

func TestPrivateChatClientMsgIdempotent(t *testing.T) {
	cfg := privateTestConfig()
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	var calls int32
	runner := func(_ context.Context, _ *privateChatSession, _ []*privateChatInput) (string, error) {
		atomic.AddInt32(&calls, 1)
		return "只回一次", nil
	}
	session := newPrivateChatSession(cfg.LocalChat, chatSession, runner)
	defer session.Close()

	input1 := newPrivateTestInput("重复消息")
	input1.ClientMsgID = "client_1"
	first := session.Submit(context.Background(), input1)
	if first.Err != nil {
		t.Fatalf("first submit: %v", first.Err)
	}
	input2 := newPrivateTestInput("重复消息")
	input2.ClientMsgID = "client_1"
	second := session.Submit(context.Background(), input2)
	if second.Err != nil {
		t.Fatalf("second submit: %v", second.Err)
	}
	if first.Reply != "只回一次" || second.Reply != first.Reply || second.TurnID != first.TurnID {
		t.Fatalf("results = %+v / %+v", first, second)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
}

func TestPrivateChatWaitStatusAndCancel(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	started := make(chan struct{})
	runner := func(ctx context.Context, s *privateChatSession, _ []*privateChatInput) (string, error) {
		close(started)
		_, _, _, err := s.Wait(ctx, 2, "等待测试")
		return "", err
	}
	session := newPrivateChatSession(cfg.LocalChat, chatSession, runner)
	defer session.Close()

	done := make(chan privateChatResult, 1)
	go func() {
		done <- session.Submit(context.Background(), newPrivateTestInput("等我"))
	}()
	<-started
	deadline := time.Now().Add(time.Second)
	for session.State() != privateStateWaiting && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	status := session.Status()
	if status.State != privateStateWaiting || status.WaitReason != "等待测试" || status.WaitRemaining <= 0 {
		t.Fatalf("status = %+v", status)
	}
	if err := session.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	result := <-done
	if result.Status != privateStateCancelled {
		t.Fatalf("result status = %q, want cancelled", result.Status)
	}
	if result.Err == nil {
		t.Fatalf("cancelled turn should carry context error")
	}
}

func TestPrivateSessionAttachmentCollection(t *testing.T) {
	cfg := privateTestConfig()
	bot := newPrivateTestBot(t, cfg, &fakePrivateLLM{})
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	session.AddAttachment(webui.LocalChatAttachment{Kind: "emoji", URL: "/api/emoji/file?hash=abc", Tag: "开心"})
	session.AddAttachment(webui.LocalChatAttachment{Kind: "emoji", URL: "/api/emoji/file?hash=abc", Tag: "开心"})
	session.AddAttachment(webui.LocalChatAttachment{Kind: "audio", URL: "/api/local-chat/media/abcdef0123456789.mp3"})

	got := session.TurnAttachments()
	if len(got) != 2 {
		t.Fatalf("attachments = %+v, want 2 (deduplicated)", got)
	}
	if got[0].Kind != "emoji" || got[1].Kind != "audio" {
		t.Fatalf("unexpected attachment kinds: %+v", got)
	}
}

func TestLocalChatAttachmentURLClassification(t *testing.T) {
	items := localChatAttachmentsFromURLs([]string{
		"/api/emoji/file?hash=abc",
		"/api/local-chat/media/abcdef0123456789.png",
		"/api/local-chat/media/abcdef0123456789.mp3",
	})
	if len(items) != 3 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].Kind != "emoji" || items[1].Kind != "image" || items[2].Kind != "audio" {
		t.Fatalf("kinds = %s/%s/%s", items[0].Kind, items[1].Kind, items[2].Kind)
	}
}

func TestLocalMediaKindDetection(t *testing.T) {
	cases := []struct {
		contentType string
		ext         string
		want        string
	}{
		{"image/png", ".png", "image"},
		{"", ".jpg", "image"},
		{"audio/mpeg", ".mp3", "audio"},
		{"", ".amr", "audio"},
		{"application/pdf", ".pdf", ""},
	}
	for _, tc := range cases {
		if got := detectLocalMediaKind(tc.contentType, tc.ext); got != tc.want {
			t.Fatalf("detectLocalMediaKind(%q,%q) = %q, want %q", tc.contentType, tc.ext, got, tc.want)
		}
	}
}

func TestLocalChatAttachmentPlaceholder(t *testing.T) {
	if got := localChatAttachmentPlaceholder([]webui.LocalChatAttachment{{Kind: "image"}}); got != "[图片]" {
		t.Fatalf("image placeholder = %q", got)
	}
	if got := localChatAttachmentPlaceholder([]webui.LocalChatAttachment{{Kind: "audio"}}); got != "[语音]" {
		t.Fatalf("audio placeholder = %q", got)
	}
	if got := localChatAttachmentPlaceholder([]webui.LocalChatAttachment{{Kind: "image"}, {Kind: "audio"}}); got != "[图片/语音]" {
		t.Fatalf("mixed placeholder = %q", got)
	}
}

func TestExtensionLocalPolicy(t *testing.T) {
	// 未显式限制：本地可用。
	info := extension.ExtensionToolInfo{}
	if !extensionEntryAllowed(info, "local", "", "local_user") {
		t.Fatal("未限制的扩展应在本地可用")
	}
	// 只声明群白名单：本地排除。
	info.AllowedGroups = []string{"qq:123"}
	if extensionEntryAllowed(info, "local", "", "local_user") {
		t.Fatal("只声明群白名单的扩展不应进入本地")
	}
	// 同时声明用户白名单：本地可用。
	info.AllowedUsers = []string{"local:local_user"}
	if !extensionEntryAllowed(info, "local", "", "local_user") {
		t.Fatal("声明用户白名单的扩展应在本地可用")
	}
}

func TestPrivatePluginLocalPolicy(t *testing.T) {
	cases := map[string]privatePluginClass{
		"com.yaraflow.qingyan": privatePluginGroupAdmin,
		"com.yaraflow.silence": privatePluginGroupAdmin,
		"com.yaraflow.art":     privatePluginGroupDelivery,
		"com.yaraflow.weather": privatePluginAvailable,
	}
	for id, want := range cases {
		if got := privatePluginClassOf(id); got != want {
			t.Fatalf("plugin %s class = %v, want %v", id, got, want)
		}
	}
}

func TestLocalizePrivateToolDef(t *testing.T) {
	mem := localizePrivateToolDef(config.ToolDefData{
		Name: "query_memory",
		Parameters: []config.ToolParamData{
			{Name: "query", Required: true},
			{Name: "group_name"},
		},
	})
	foundGroup := false
	for _, p := range mem.Parameters {
		if p.Name == "group_name" {
			foundGroup = true
		}
	}
	if !foundGroup {
		t.Fatal("本地 query_memory 应保留 group_name，允许显式查分身")
	}
	facts := localizePrivateToolDef(config.ToolDefData{
		Name:       "query_facts",
		Parameters: []config.ToolParamData{{Name: "query", Required: true}},
	})
	foundScope := false
	for _, p := range facts.Parameters {
		if p.Name == "scope" {
			foundScope = true
		}
	}
	if !foundScope {
		t.Fatal("本地 query_facts 应暴露显式 scope")
	}
	profile := localizePrivateToolDef(config.ToolDefData{
		Name:       "query_profile",
		Parameters: []config.ToolParamData{{Name: "name", Required: true}},
	})
	if profile.Parameters[0].Required {
		t.Fatal("本地 query_profile 的 name 应为可选")
	}
}

func TestPrivateConfirmArg(t *testing.T) {
	if !privateConfirmArg(true) || !privateConfirmArg("true") || !privateConfirmArg("确认") {
		t.Fatal("confirm=true variants should be accepted")
	}
	if privateConfirmArg(false) || privateConfirmArg("false") || privateConfirmArg("") || privateConfirmArg(nil) {
		t.Fatal("non-confirm values should be rejected")
	}
}

func TestPrivateToolTraceCarriedInResult(t *testing.T) {
	cfg := privateTestConfig()
	bot := newPrivateTestBot(t, cfg, &fakePrivateLLM{})
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	input := newPrivateTestInput("测试工具过程")
	session.AddToolTrace(webui.LocalChatToolTrace{Name: "life_status", DurationMs: 10, Success: true})
	session.AddToolTrace(webui.LocalChatToolTrace{Name: "wait", DurationMs: 1000, Success: false})
	session.finishTurn("turn_trace", "回复", privateStateCompleted, nil, []*privateChatInput{input})

	select {
	case result := <-input.done:
		if len(result.ToolTrace) != 2 || result.ToolTrace[0].Name != "life_status" || result.ToolTrace[1].Name != "wait" {
			t.Fatalf("tool trace = %+v", result.ToolTrace)
		}
	case <-time.After(time.Second):
		t.Fatal("finishTurn result not delivered")
	}
}

func TestPrivateToolProjectionPolicy(t *testing.T) {
	allowed := []string{"send_emoji", "download_file", "work_task", "resume_work_task", "query_memory", "query_facts", "query_profile", "search_messages", "web_search", "forget_memory"}
	for _, name := range allowed {
		if !privateToolAllowed(name) {
			t.Fatalf("%s should be available in local chat", name)
		}
	}
	denied := []string{"list_groups", "list_group_members", "relay_task", "scan_interest", "tool_search", "inject_reply_context"}
	for _, name := range denied {
		if privateToolAllowed(name) {
			t.Fatalf("%s should be excluded from local chat", name)
		}
	}
}

// 群聊/平台私聊里 wish_manage 只读：schema 只留 list，title/id 不出现，
// 不给模型一个"注定会被拒"的参数。
func TestTrimWishManageForChat(t *testing.T) {
	defs := []config.ToolDefData{
		{
			Name:        "wish_manage",
			Description: "原始说明",
			Parameters: []config.ToolParamData{
				{Name: "action", Type: "string", Required: true},
				{Name: "title", Type: "string"},
				{Name: "id", Type: "integer"},
			},
		},
		{Name: "life_status"},
	}
	got := trimWishManageForChat(defs)
	if len(got) != 2 || got[1].Name != "life_status" {
		t.Fatalf("非目标工具不该被改动: %+v", got)
	}
	wm := got[0]
	if len(wm.Parameters) != 1 || wm.Parameters[0].Name != "action" {
		t.Fatalf("只应保留 action 参数: %+v", wm.Parameters)
	}
	if len(wm.Parameters[0].Enum) != 1 || wm.Parameters[0].Enum[0] != "list" {
		t.Fatalf("action 只允许 list: %+v", wm.Parameters[0])
	}
	for _, p := range wm.Parameters {
		if p.Name == "title" || p.Name == "id" {
			t.Fatalf("不该出现 %s 参数", p.Name)
		}
	}
}

// 论坛是独立子智能体：父模型只看到 forum_agent，不能直接拿到论坛读写工具。
func TestPrivateForumDelegationOnly(t *testing.T) {
	if !privateCoreTools["forum_agent"] {
		t.Fatal("forum_agent 应为本地私聊常驻工具")
	}
	for _, name := range []string{"forum_read", "forum_write"} {
		if privateToolAllowed(name) {
			t.Fatalf("%s 不应直接投给私聊规划器（应交给论坛智能体）", name)
		}
	}
	if privateToolAllowed("forum_agent") == false {
		t.Fatal("forum_agent 应允许投给私聊规划器")
	}
}

func TestBuildPrivateWaitResult(t *testing.T) {
	got := buildPrivateWaitResult("", time.Second, "user")
	if !strings.Contains(got, "新的用户消息") {
		t.Fatalf("wait result = %q", got)
	}
	data, _ := json.Marshal(fakePsycheStatus{}.StatusJSON())
	if !strings.Contains(string(data), "测试状态") {
		t.Fatalf("fake psyche status = %s", data)
	}
}

func TestPrivateReplyUsable(t *testing.T) {
	cases := map[string]bool{
		"":                   false,
		"   ":                false,
		"\n\t":               false,
		"\u200b\u200c\ufeff": false,
		"你好":                 true,
		" 你好 ":               true,
	}
	for text, want := range cases {
		_, got := privateReplyUsable(text)
		if got != want {
			t.Fatalf("privateReplyUsable(%q)=%v, want %v", text, got, want)
		}
	}
}

func TestPrivateReplyRepeats(t *testing.T) {
	history := []llm.ChatMessage{{Role: "assistant", Content: "老板，等会儿给你画个发光茶杯，配乌龙茶"}}
	if !privateReplyRepeats("老板，我这就给你画个发光茶杯！配草莓蛋糕", history) {
		t.Fatal("相似提议应判定为复读")
	}
	if privateReplyRepeats("今天工作别太累，先休息十分钟再继续", history) {
		t.Fatal("无关回复不应判定为复读")
	}
}

func TestPrivateChatVoiceReplyRecordsVoiceMessage(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 4

	originalApp := config.AppConfig
	t.Cleanup(func() {
		config.AppConfig = originalApp
		tts.SetDefaultVoices(nil)
	})
	tts.SetDefaultVoices([]tts.VoiceProfile{{
		Name: "ja_voice", Language: "ja", RefAudioPath: "ref.wav",
		PromptText: "こんにちは", PromptLang: "ja", Speed: 1,
	}})
	config.AppConfig = config.Config{
		Bot:       cfg.Bot,
		LocalChat: cfg.LocalChat,
		TTS: config.TTSConfig{
			Enabled: true, Provider: "local", Speed: 1, DefaultLanguage: "ja",
			VoiceMap: map[string]config.TTSVoiceBinding{
				"ja": {Voice: "ja_voice", Enabled: true},
			},
		},
	}
	if err := storage.Init(filepath.Join(t.TempDir(), "voice_reply.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)

	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_voice", "send_voice", `{"language":"ja"}`),
		{Content: "你好，今天过得怎么样？"},
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	bot.voiceOutput = &voiceOutput{
		provider:         &fakeSpeech{},
		translator:       &fakeTranslator{result: "こんにちは、今日はどうですか？"},
		config:           config.TTSConfig{Speed: 1},
		defaultLanguage:  "ja",
		translateTimeout: time.Second,
	}
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	var mu sync.Mutex
	var events []webui.LocalChatEvent
	session.mu.Lock()
	session.events = func(event webui.LocalChatEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}
	session.mu.Unlock()

	result := session.Submit(context.Background(), newPrivateTestInput("用日语语音回复我"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	for _, att := range result.Attachments {
		if att.Kind != "audio" || att.MediaID == "" {
			continue
		}
		mediaID := att.MediaID
		t.Cleanup(func() {
			_ = os.Remove(filepath.Join(localChatMediaDir, mediaID))
			_ = os.Remove(filepath.Join(localChatMediaDir, mediaID+".json"))
		})
	}

	const want = "[语音：こんにちは、今日はどうですか？]"
	if result.Reply != want {
		t.Fatalf("reply = %q, want %q", result.Reply, want)
	}
	if strings.Contains(result.Reply, "今天过得怎么样") {
		t.Fatalf("original text leaked into voice reply: %q", result.Reply)
	}

	records, err := storage.GetLocalChatHistory("local", session.sessionID(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var out *storage.MessageRecord
	for i := range records {
		if records[i].Direction == "out" {
			out = &records[i]
		}
	}
	if out == nil {
		t.Fatal("outbound message not persisted")
	}
	if out.Content != want {
		t.Fatalf("persisted content = %q, want %q", out.Content, want)
	}
	if len(out.ImageURLs) == 0 {
		t.Fatal("audio attachment not persisted")
	}

	mu.Lock()
	captured := append([]webui.LocalChatEvent{}, events...)
	mu.Unlock()
	var voiceChunks, replies []webui.LocalChatEvent
	for _, event := range captured {
		switch event.Type {
		case "voice_chunk":
			voiceChunks = append(voiceChunks, event)
		case "reply":
			replies = append(replies, event)
		}
	}
	if len(voiceChunks) == 0 {
		t.Fatal("voice_chunk event not emitted")
	}
	for _, event := range voiceChunks {
		if event.Reply != want {
			t.Fatalf("voice_chunk reply = %q, want %q", event.Reply, want)
		}
	}
	if len(replies) == 0 {
		t.Fatal("reply event not emitted")
	}
	if last := replies[len(replies)-1]; last.Reply != want || len(last.Attachments) == 0 {
		t.Fatalf("reply event = %+v", last)
	}
}

func TestPrivateChatVoiceMessageTimestampUsesAudioReadyTime(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 4

	originalApp := config.AppConfig
	t.Cleanup(func() {
		config.AppConfig = originalApp
		tts.SetDefaultVoices(nil)
	})
	tts.SetDefaultVoices([]tts.VoiceProfile{{
		Name: "ja_voice", Language: "ja", RefAudioPath: "ref.wav",
		PromptText: "こんにちは", PromptLang: "ja", Speed: 1,
	}})
	config.AppConfig = config.Config{
		Bot:       cfg.Bot,
		LocalChat: cfg.LocalChat,
		TTS: config.TTSConfig{
			Enabled: true, Provider: "local", Speed: 1, DefaultLanguage: "ja",
			VoiceMap: map[string]config.TTSVoiceBinding{
				"ja": {Voice: "ja_voice", Enabled: true},
			},
		},
	}
	if err := storage.Init(filepath.Join(t.TempDir(), "voice_time.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)

	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_voice", "send_voice", `{"language":"ja"}`),
		{Content: "你好，这个周末一起去看海吧。"},
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	speech := &fakeSpeech{delay: 250 * time.Millisecond}
	bot.voiceOutput = &voiceOutput{
		provider:         speech,
		translator:       &fakeTranslator{result: "こんにちは、今週末一緒に海を見に行きましょう。"},
		config:           config.TTSConfig{Speed: 1},
		defaultLanguage:  "ja",
		translateTimeout: time.Second,
	}
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	var mu sync.Mutex
	var events []webui.LocalChatEvent
	session.mu.Lock()
	session.events = func(event webui.LocalChatEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}
	session.mu.Unlock()

	result := session.Submit(context.Background(), newPrivateTestInput("用日语语音回复我"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	for _, att := range result.Attachments {
		if att.Kind != "audio" || att.MediaID == "" {
			continue
		}
		mediaID := att.MediaID
		t.Cleanup(func() {
			_ = os.Remove(filepath.Join(localChatMediaDir, mediaID))
			_ = os.Remove(filepath.Join(localChatMediaDir, mediaID+".json"))
		})
	}

	textAt := provider.responseAt
	if textAt.IsZero() || speech.finishedAt.IsZero() {
		t.Fatal("缺少文本/语音完成时间")
	}
	// 人为让合成明显晚于文本，确认消息时间没有被记成文本时刻。
	if gap := speech.finishedAt.Sub(textAt); gap < 200*time.Millisecond {
		t.Fatalf("语音完成与文本返回间隔 = %v，测试未能构造出明显延迟", gap)
	}

	records, err := storage.GetLocalChatHistory("local", session.sessionID(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var out *storage.MessageRecord
	for i := range records {
		if records[i].Direction == "out" {
			out = &records[i]
		}
	}
	if out == nil {
		t.Fatal("outbound message not persisted")
	}
	if out.Timestamp < speech.finishedAt.UnixMilli() {
		t.Fatalf("persisted timestamp %d 早于音频就绪时刻 %d", out.Timestamp, speech.finishedAt.UnixMilli())
	}
	if delta := out.Timestamp - speech.finishedAt.UnixMilli(); delta > 200 {
		t.Fatalf("persisted timestamp 距音频就绪 %dms，落库时间未采用音频完成时刻", delta)
	}
	if out.Timestamp <= textAt.UnixMilli() {
		t.Fatalf("persisted timestamp %d 仍是文本时刻 %d", out.Timestamp, textAt.UnixMilli())
	}
	if result.CreatedAt != out.Timestamp {
		t.Fatalf("result.CreatedAt = %d, want persisted %d", result.CreatedAt, out.Timestamp)
	}

	mu.Lock()
	captured := append([]webui.LocalChatEvent{}, events...)
	mu.Unlock()
	var chunks, replies []webui.LocalChatEvent
	for _, event := range captured {
		switch event.Type {
		case "voice_chunk":
			chunks = append(chunks, event)
		case "reply":
			replies = append(replies, event)
		}
	}
	if len(chunks) == 0 || len(replies) == 0 {
		t.Fatal("voice_chunk/reply 事件缺失")
	}
	if last := chunks[len(chunks)-1]; last.CreatedAt < speech.finishedAt.UnixMilli() {
		t.Fatalf("voice_chunk.created_at = %d, want >= 音频就绪 %d", last.CreatedAt, speech.finishedAt.UnixMilli())
	}
	if last := replies[len(replies)-1]; last.CreatedAt != out.Timestamp {
		t.Fatalf("reply.created_at = %d, want %d", last.CreatedAt, out.Timestamp)
	}

	items, err := bot.LocalChatHistory(context.Background(), session.sessionID(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var assistantAt int64
	for _, item := range items {
		if item.Role == "assistant" && item.Content == result.Reply {
			assistantAt = item.Timestamp
		}
	}
	if assistantAt != out.Timestamp {
		t.Fatalf("history timestamp = %d, want %d", assistantAt, out.Timestamp)
	}
}

func TestPrivateWantsMemoryRecall(t *testing.T) {
	if privateWantsMemoryRecall("今天工作有点多，我有点烦。") {
		t.Fatal("普通情绪表达不应触发经历召回")
	}
	if !privateWantsMemoryRecall("你还记得上次聊过的乌龙茶吗") {
		t.Fatal("明确回忆往事应触发经历召回")
	}
}

func TestPrivateExplicitToolRequest(t *testing.T) {
	tools := []llm.ToolDefinition{{Type: "function", Function: llm.ToolFunctionSchema{Name: "life_status"}}}
	name, ok := privateExplicitToolRequest("必须调用 life_status 工具，然后告诉我结果。", tools)
	if !ok || name != "life_status" {
		t.Fatalf("explicit request = %q, %v", name, ok)
	}
	if _, ok := privateExplicitToolRequest("今天天气不错，随便聊聊。", tools); ok {
		t.Fatal("普通聊天不应识别为工具请求")
	}
}

func TestPrivateChatCoreToolParamsKeepTimeFilters(t *testing.T) {
	cases := map[string][]string{
		"query_memory":    {"query", "scope", "group_name", "from", "to", "order", "limit"},
		"query_facts":     {"query", "scope", "from", "to", "order", "limit"},
		"search_messages": {"query", "scope", "group_name", "from", "to", "limit"},
	}
	for name, want := range cases {
		got := privateCoreToolParams[name]
		if len(got) != len(want) {
			t.Fatalf("%s params = %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s params = %v, want %v", name, got, want)
			}
		}
	}
}

func TestPrivateChatToolSetEvictsOldestVisible(t *testing.T) {
	set := privateToolSet{visible: []config.ToolDefData{{Name: "tool_search"}}}
	for i := 0; i < privateToolVisibleCap-1; i++ {
		set.visible = append(set.visible, config.ToolDefData{Name: fmt.Sprintf("extra_%d", i)})
	}
	set.deferred = []config.ToolDefData{{Name: "office_workspace"}}
	if _, ok := set.promote("office_workspace"); !ok {
		t.Fatal("promote should succeed before the visible cap")
	}
	if len(set.visible) != privateToolVisibleCap {
		t.Fatalf("visible = %d, want cap %d", len(set.visible), privateToolVisibleCap)
	}
	evicted := set.takeEvicted()
	if len(evicted) != 1 || evicted[0] != "extra_0" {
		t.Fatalf("evicted = %v, want [extra_0]（最旧的非核心工具）", evicted)
	}
	promotedVisible := false
	for _, def := range set.visible {
		if def.Name == "office_workspace" {
			promotedVisible = true
		}
	}
	if !promotedVisible {
		t.Fatal("新工具应已进入可见集合")
	}
}

func TestPrivateChatWaitReturnsSteerImmediately(t *testing.T) {
	cfg := privateTestConfig()
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	session := newPrivateChatSession(cfg.LocalChat, chatSession, nil)
	defer session.Close()

	steer := newPrivateTestInput("插话内容")
	session.mu.Lock()
	session.steer = []*privateChatInput{steer}
	session.mu.Unlock()

	started := time.Now()
	reason, inputs, _, err := session.Wait(context.Background(), 3, "等待中")
	if err != nil {
		t.Fatalf("wait error: %v", err)
	}
	if reason != "steer" || len(inputs) != 1 || inputs[0].Content != "插话内容" {
		t.Fatalf("wait result = %q / %d, want steer with pending input", reason, len(inputs))
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("wait 未立即返回，耗时 %v", elapsed)
	}
	if len(session.steer) != 0 {
		t.Fatal("steer 应已交回本轮，不应残留")
	}
}

func TestPrivateChatQueueFullMergesIntoNextTurn(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	cfg.LocalChat.MaxQueue = 1
	cfg.LocalChat.MaxSteerPerTurn = 0 // 强制走队列而不是 steer
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	runner := func(_ context.Context, _ *privateChatSession, batch []*privateChatInput) (string, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
			<-release
		}
		if len(batch) == 0 {
			return "", nil
		}
		return batch[0].modelContent(), nil
	}
	session := newPrivateChatSession(cfg.LocalChat, chatSession, runner)
	defer session.Close()

	firstDone := make(chan privateChatResult, 1)
	go func() {
		firstDone <- session.Submit(context.Background(), newPrivateTestInput("第一条"))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("runner not started")
	}
	secondDone := make(chan privateChatResult, 1)
	go func() {
		secondDone <- session.Submit(context.Background(), newPrivateTestInput("第二条"))
	}()
	deadline := time.Now().Add(time.Second)
	for {
		session.mu.Lock()
		queueLen := len(session.queue)
		session.mu.Unlock()
		if queueLen == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("第二条未入队，queue_len=%d", queueLen)
		}
		time.Sleep(5 * time.Millisecond)
	}
	merged := session.Submit(context.Background(), newPrivateTestInput("第三条"))
	if merged.Err != nil {
		t.Fatalf("merged submit error: %v", merged.Err)
	}
	if merged.Status != "queued" {
		t.Fatalf("merged status = %q, want queued（区别于失败）", merged.Status)
	}
	if merged.TurnID != "" {
		t.Fatalf("merged turn_id = %q, want empty（尚无回合）", merged.TurnID)
	}
	close(release)
	first := <-firstDone
	second := <-secondDone
	if first.Reply != "第一条" {
		t.Fatalf("first reply = %q", first.Reply)
	}
	if !strings.Contains(second.Reply, "第三条") {
		t.Fatalf("merged reply = %q, want 含第三条", second.Reply)
	}
}

func TestPrivateChatCloseResolvesPoppedInput(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 150
	chatSession := chat.NewChatSession(chat.LocalSessionPrefix+"local_user", "local_user", "")
	session := newPrivateChatSession(cfg.LocalChat, chatSession, func(_ context.Context, _ *privateChatSession, _ []*privateChatInput) (string, error) {
		return "不应执行", nil
	})
	defer session.Close()

	first := newPrivateTestInput("首条")
	// 直接把首条放进队列，等 worker 弹出后（此时正在 debounce 睡眠）再 Close，
	// 复现"已弹出首条"的窗口，避免依赖 Submit 的入队时序。
	session.mu.Lock()
	session.queue = []*privateChatInput{first}
	session.mu.Unlock()
	select {
	case session.wakeCh <- struct{}{}:
	default:
	}

	deadline := time.Now().Add(time.Second)
	popped := false
	for time.Now().Before(deadline) {
		session.mu.Lock()
		queueLen := len(session.queue)
		session.mu.Unlock()
		if queueLen == 0 {
			popped = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !popped {
		t.Fatal("首条未被 worker 弹出")
	}
	session.Close()

	select {
	case result := <-first.done:
		if result.Status != privateStateCancelled {
			t.Fatalf("result status = %q, want cancelled", result.Status)
		}
		if result.Err == nil {
			t.Fatal("关闭时的首条应带错误返回，而不是悬挂")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close 后首条输入悬挂未返回")
	}
}

type hangingPrivateLLM struct {
	once     sync.Once
	stopOnce sync.Once
	started  chan struct{}
	release  chan struct{}
}

func newHangingPrivateLLM() *hangingPrivateLLM {
	return &hangingPrivateLLM{started: make(chan struct{}), release: make(chan struct{})}
}

func (f *hangingPrivateLLM) stop() {
	f.stopOnce.Do(func() { close(f.release) })
}

func (f *hangingPrivateLLM) Chat(_ []llm.ChatMessage) (string, error) { return "", nil }

func (f *hangingPrivateLLM) ChatEx(_ []llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{}, nil
}

func (f *hangingPrivateLLM) ChatWithTools(_ []llm.ChatMessage, _ []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	f.once.Do(func() { close(f.started) })
	<-f.release
	return nil, fmt.Errorf("hanging provider released")
}

func TestPrivateChatCancelReturnsPromptlyWithHangingProvider(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	cfg.LocalChat.TurnTimeoutSec = 60
	provider := newHangingPrivateLLM()
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	t.Cleanup(func() {
		provider.stop()
		session.Close()
	})

	done := make(chan privateChatResult, 1)
	go func() {
		done <- session.Submit(context.Background(), newPrivateTestInput("在吗"))
	}()
	select {
	case <-provider.started:
	case <-time.After(2 * time.Second):
		t.Fatal("provider 未被调用")
	}

	started := time.Now()
	if err := session.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case result := <-done:
		if elapsed := time.Since(started); elapsed > 800*time.Millisecond {
			t.Fatalf("取消耗时 %v，未在几百毫秒内返回", elapsed)
		}
		if result.Status != privateStateCancelled {
			t.Fatalf("result status = %q, want cancelled", result.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Cancel 后仍等待挂起的 provider 返回")
	}
}

func TestPrivateChatInterruptDispatchCancelsRunningTurn(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.DebounceMS = 0
	cfg.LocalChat.DispatchMode = "interrupt"
	cfg.LocalChat.TurnTimeoutSec = 60
	provider := newHangingPrivateLLM()
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	t.Cleanup(func() {
		provider.stop()
		session.Close()
	})

	firstDone := make(chan privateChatResult, 1)
	go func() {
		firstDone <- session.Submit(context.Background(), newPrivateTestInput("第一条"))
	}()
	select {
	case <-provider.started:
	case <-time.After(2 * time.Second):
		t.Fatal("provider 未被调用")
	}

	secondDone := make(chan privateChatResult, 1)
	go func() {
		secondDone <- session.Submit(context.Background(), newPrivateTestInput("打断并说第二条"))
	}()
	select {
	case first := <-firstDone:
		if first.Status != privateStateCancelled {
			t.Fatalf("interrupt 后第一条状态 = %q, want cancelled", first.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("interrupt 未打断当前 turn")
	}
	provider.stop()
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("第二条未继续处理")
	}
}

func TestPrivateChatToolSearchGroupRefreshesDefsSameRound(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 4
	cfg.LocalChat.MaxToolCalls = 6
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_search", "tool_search", `{"group":"office"}`),
		toolCallResponse("call_ws", "office_workspace", `{}`),
		{Content: "办公区信息已拿到"},
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("帮我看看有哪些办公工具"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if result.Reply != "办公区信息已拿到" {
		t.Fatalf("reply = %q", result.Reply)
	}
	if got := provider.callCountValue(); got < 3 {
		t.Fatalf("ChatWithTools calls = %d, want >= 3（tool_search 后同一轮应能调用新工具）", got)
	}
	tools := provider.lastToolsValue()
	found := false
	for _, name := range tools {
		if name == "office_workspace" {
			found = true
		}
	}
	if !found {
		t.Fatalf("office 组工具未在 tool_search 后刷新到本轮投影: %v", tools)
	}
}

func TestLocalChatHistoryAttachmentKeepsMediaMetadata(t *testing.T) {
	atts := localChatAttachmentsFromURLs([]string{
		"/api/local-chat/media/voice123.mp3?duration_ms=1200",
		"/api/emoji/file?hash=deadbeef",
		"/api/local-chat/media/image456.png",
	})
	if len(atts) != 3 {
		t.Fatalf("attachments = %d, want 3", len(atts))
	}
	if atts[0].Kind != "audio" || atts[0].MediaID != "voice123.mp3" {
		t.Fatalf("voice = %#v, want kind=audio media_id=voice123.mp3", atts[0])
	}
	if !strings.Contains(atts[0].URL, "duration_ms=1200") {
		t.Fatalf("voice url 应保留时长: %s", atts[0].URL)
	}
	if atts[1].Kind != "emoji" || atts[1].MediaID != "" {
		t.Fatalf("emoji = %#v, want kind=emoji 且无 media_id", atts[1])
	}
	if atts[2].Kind != "image" || atts[2].MediaID != "image456.png" {
		t.Fatalf("image = %#v, want kind=image media_id=image456.png", atts[2])
	}
}

func TestPrivateExplicitDeferredToolRequest(t *testing.T) {
	deferred := []config.ToolDefData{{Name: "fetch_url"}, {Name: "life_recent"}}
	// 真实失败用例的原文：句尾"不要假装成功"不能把整句判成否定，否则点名的工具不会被提升可见。
	content := "请调用 fetch_url 工具抓取 http://127.0.0.1:1/deadbeef 的内容，并如实告诉我结果，不要假装成功。"
	name, ok := privateExplicitDeferredToolRequest(content, deferred)
	if !ok || name != "fetch_url" {
		t.Fatalf("deferred explicit request = %q, %v", name, ok)
	}
	// 被点名的工具还没有出现在可见集合里，必须先提升，否则模型只能编造结果。
	set := privateToolSet{deferred: append([]config.ToolDefData{}, deferred...)}
	if _, promoted := set.promote(name); !promoted || !set.visibleTool(name) {
		t.Fatal("deferred explicit tool should be promoted into visible set")
	}
	if _, ok := privateExplicitDeferredToolRequest("今天天气不错，随便聊聊。", deferred); ok {
		t.Fatal("普通聊天不应识别为 deferred 工具请求")
	}
	if _, ok := privateExplicitDeferredToolRequest("不要调用 fetch_url，直接回答我。", deferred); ok {
		t.Fatal("否定表达不应识别为工具请求")
	}
	args, ok := privateDirectToolArgs("fetch_url", content)
	if !ok || args["url"] != "http://127.0.0.1:1/deadbeef" {
		t.Fatalf("direct fetch_url args = %#v, %v", args, ok)
	}
	// 弱模型只说不做时，web_search 的兜底代执行要从"搜索「…」"里取到 query。
	searchArgs, ok := privateDirectToolArgs("web_search", "请用 web_search 搜索「Go 1.24 发布说明」，然后总结三条要点。")
	if !ok || searchArgs["query"] != "Go 1.24 发布说明" {
		t.Fatalf("direct web_search args = %#v, %v", searchArgs, ok)
	}
}

// 论坛是独立子智能体：私聊模型通过 forum_agent 委派，自己不再直接操作论坛工具。
func TestPrivateChatForumAgentDelegation(t *testing.T) {
	cfg := privateTestConfig()
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{{
			ID:       "call_forum",
			Type:     "function",
			Function: llm.ToolCallFunction{Name: "forum_agent", Arguments: `{"instruction":"去论坛看看有没有人回我"}`},
		}}},
		{Content: "哥哥，论坛那边我看过啦"},
	}}
	bot := newPrivateTestBot(t, cfg, provider)
	var gotInstruction string
	bot.SetPrivateForumRunner(func(_ context.Context, instruction string) (string, error) {
		gotInstruction = instruction
		return "论坛里最新一帖在聊排查思路", nil
	})
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("瞳瞳，去论坛看看有没有人回我"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if gotInstruction != "去论坛看看有没有人回我" {
		t.Fatalf("论坛智能体收到的指令 = %q", gotInstruction)
	}
	if result.Reply != "哥哥，论坛那边我看过啦" {
		t.Fatalf("reply = %q", result.Reply)
	}
}

func TestPrivateChatNonForumDoesNotCallForumAgent(t *testing.T) {
	cfg := privateTestConfig()
	provider := &fakePrivateLLM{responses: []*llm.ToolCallResponse{{Content: "今天挺暖和的"}}}
	bot := newPrivateTestBot(t, cfg, provider)
	called := false
	bot.SetPrivateForumRunner(func(_ context.Context, _ string) (string, error) {
		called = true
		return "", nil
	})
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	result := session.Submit(context.Background(), newPrivateTestInput("今天天气怎么样"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	if called {
		t.Fatal("普通聊天不该调用论坛智能体")
	}
}

package processor

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"YaraFlow/internal/bus"
	"YaraFlow/internal/chat"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/storage"
)

// fakeTextOnlyDriver 群聊发送的最小假驱动：记录实际发出去的文本，不实现 VoiceSender。
type fakeTextOnlyDriver struct {
	sentTexts []platform.Message
}

func (d *fakeTextOnlyDriver) Name() string                  { return "fake" }
func (d *fakeTextOnlyDriver) Start() error                  { return nil }
func (d *fakeTextOnlyDriver) Stop() error                   { return nil }
func (d *fakeTextOnlyDriver) Events() <-chan platform.Event { return nil }
func (d *fakeTextOnlyDriver) IsRunning() bool               { return true }
func (d *fakeTextOnlyDriver) SendMessage(m platform.Message) error {
	d.sentTexts = append(d.sentTexts, m)
	return nil
}
func (d *fakeTextOnlyDriver) SendImageMessage([]string, string, int) error { return nil }
func (d *fakeTextOnlyDriver) SendEmojiMessage(string, string) error        { return nil }
func (d *fakeTextOnlyDriver) SendFileMessage(string, string, string) error { return nil }
func (d *fakeTextOnlyDriver) SendTypingStatus(string, string) error        { return nil }
func (d *fakeTextOnlyDriver) SendCommand(string, map[string]any) error {
	return nil
}

// fakeGroupDriver 在文字驱动之上实现 VoiceSender，记录语音路径。
type fakeGroupDriver struct {
	fakeTextOnlyDriver
	voicePaths []string
}

func (d *fakeGroupDriver) SendVoiceMessage(groupID string, audioPath string) (platform.VoiceSendResult, error) {
	d.voicePaths = append(d.voicePaths, audioPath)
	return platform.VoiceSendResult{Status: platform.VoiceSendOK}, nil
}

// fakeFailingDriver 文字发送直接失败，用于验证"发送成功前不写历史"。
type fakeFailingDriver struct {
	fakeTextOnlyDriver
}

func (d *fakeFailingDriver) SendMessage(platform.Message) error { return errors.New("send failed") }

func initTestBus(t *testing.T) {
	t.Helper()
	old := bus.DefaultBus
	bus.Init()
	t.Cleanup(func() { bus.DefaultBus = old })
}

func newGroupVoiceTestSession(t *testing.T, groupID string) *chat.ChatSession {
	t.Helper()
	msg := platform.Message{SenderID: "10001", GroupID: groupID}
	sessionID := chat.CalculateSessionID(&msg)
	session := chat.DefaultChatManager.GetOrCreateSession(sessionID, msg.SenderID, groupID)
	session.SetBotIdentity("10001", "语瞳")
	t.Cleanup(func() { chat.DefaultChatManager.RemoveSession(sessionID) })
	return session
}

func lastSessionContent(t *testing.T, session *chat.ChatSession) string {
	t.Helper()
	msgs := session.Context.RecentMessages
	if len(msgs) == 0 {
		t.Fatal("会话上下文为空")
	}
	return msgs[len(msgs)-1].Content
}

func latestOutboundRecord(t *testing.T, platform, groupID string) *storage.MessageRecord {
	t.Helper()
	records, err := storage.GetRecentMessages(platform, groupID, 20)
	if err != nil {
		t.Fatalf("读取历史失败: %v", err)
	}
	for i := range records {
		if records[i].Direction == "out" {
			return &records[i]
		}
	}
	t.Fatal("数据库里没有出站记录")
	return nil
}

// 群聊语音发送成功：落库、历史、会话上下文都应是统一语音格式，而不是念的原文。
func TestGroupVoiceSuccessRecordsVoiceFormat(t *testing.T) {
	if err := storage.Init(filepath.Join(t.TempDir(), "group_voice.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)
	initTestBus(t)

	driver := &fakeGroupDriver{}
	gp := &GroupProcessor{groups: map[string]*groupRuntime{}, driver: driver}
	msg := platform.Message{ID: "m10", Platform: "lunar", GroupID: "g-voice", SenderID: "10001", Timestamp: 100}
	session := newGroupVoiceTestSession(t, msg.GroupID)

	const voiceText = "[语音：哥哥好呀]"
	resp := &ProcessResponse{
		Content: "哥哥好呀", // 要念的干净台词
		Voice: &VoiceOutput{
			Path:        "voice.wav",
			Format:      "wav",
			Language:    "ja",
			MessageText: voiceText,
		},
	}
	gp.sendReply(msg, resp)

	if len(driver.sentTexts) != 0 {
		t.Fatalf("语音成功后不应再发文字，实际发了 %d 条", len(driver.sentTexts))
	}
	if len(driver.voicePaths) != 1 {
		t.Fatalf("应发送 1 条语音，实际 %d", len(driver.voicePaths))
	}
	if got := lastSessionContent(t, session); got != voiceText {
		t.Fatalf("会话上下文 = %q, want %q", got, voiceText)
	}
	if got := latestOutboundRecord(t, msg.Platform, msg.GroupID).Content; got != voiceText {
		t.Fatalf("落库/历史 = %q, want %q", got, voiceText)
	}
}

// 群聊语音失败降级文字：历史与落库记干净原文，不带任何 (语音) 标记。
func TestGroupVoiceFallbackRecordsPlainText(t *testing.T) {
	if err := storage.Init(filepath.Join(t.TempDir(), "group_voice_fallback.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)
	initTestBus(t)

	driver := &fakeTextOnlyDriver{}
	gp := &GroupProcessor{groups: map[string]*groupRuntime{}, driver: driver}
	msg := platform.Message{ID: "m12", Platform: "lunar", GroupID: "g-fallback", SenderID: "10001", Timestamp: 200}
	session := newGroupVoiceTestSession(t, msg.GroupID)

	resp := &ProcessResponse{
		Content: "换个说法？（语音）", // 模型自己带的投递标记
		Voice: &VoiceOutput{
			Path:        "voice.wav",
			Format:      "wav",
			Language:    "ja",
			MessageText: "[语音：换个说法？]",
		},
	}
	gp.sendReply(msg, resp)

	if len(driver.sentTexts) != 1 {
		t.Fatalf("降级后应发 1 条文字，实际 %d", len(driver.sentTexts))
	}
	if got := driver.sentTexts[0].Content; got != "换个说法？" {
		t.Fatalf("发出的文字 = %q, want 干净原文", got)
	}
	if got := lastSessionContent(t, session); got != "换个说法？" {
		t.Fatalf("会话上下文 = %q, want 干净原文", got)
	}
	recorded := latestOutboundRecord(t, msg.Platform, msg.GroupID).Content
	if recorded != "换个说法？" {
		t.Fatalf("落库/历史 = %q, want 干净原文", recorded)
	}
	if strings.Contains(recorded, "语音") {
		t.Fatalf("降级记录不应带语音标记: %q", recorded)
	}
}

// 语音轮降级文字：只有文字真的发出去之后才补记历史。
func TestGroupVoiceRecordAfterSuccessfulTextSend(t *testing.T) {
	if err := storage.Init(filepath.Join(t.TempDir(), "group_voice_after_send.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)
	initTestBus(t)

	driver := &fakeTextOnlyDriver{}
	gp := &GroupProcessor{groups: map[string]*groupRuntime{}, driver: driver}
	msg := platform.Message{ID: "m14", Platform: "lunar", GroupID: "g-after-send", SenderID: "10001", Timestamp: 300}
	session := newGroupVoiceTestSession(t, msg.GroupID)

	const line = "梧桐姐姐，你好呀"
	resp := &ProcessResponse{Content: line, RecordAfterSend: true}
	gp.sendReply(msg, resp)

	if len(driver.sentTexts) != 1 || driver.sentTexts[0].Content != line {
		t.Fatalf("应发出兜底台词 %q，实际 %+v", line, driver.sentTexts)
	}
	if got := lastSessionContent(t, session); got != line {
		t.Fatalf("会话上下文 = %q, want %q", got, line)
	}
	if got := latestOutboundRecord(t, msg.Platform, msg.GroupID).Content; got != line {
		t.Fatalf("落库/历史 = %q, want %q", got, line)
	}
}

// 语音轮发送失败：上下文/历史/DB 都不能提前出现这条语音消息。
func TestGroupVoiceNoHistoryBeforeSendSuccess(t *testing.T) {
	if err := storage.Init(filepath.Join(t.TempDir(), "group_voice_send_fail.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)
	initTestBus(t)

	driver := &fakeFailingDriver{}
	gp := &GroupProcessor{groups: map[string]*groupRuntime{}, driver: driver}
	msg := platform.Message{ID: "m16", Platform: "lunar", GroupID: "g-send-fail", SenderID: "10001", Timestamp: 400}
	session := newGroupVoiceTestSession(t, msg.GroupID)

	resp := &ProcessResponse{Content: "哥哥好呀", RecordAfterSend: true}
	gp.sendReply(msg, resp)

	if msgs := session.Context.RecentMessages; len(msgs) != 0 {
		t.Fatalf("发送失败前不应写入会话上下文，实际 %+v", msgs)
	}
	records, err := storage.GetRecentMessages(msg.Platform, msg.GroupID, 20)
	if err != nil {
		t.Fatalf("读取历史失败: %v", err)
	}
	for _, r := range records {
		if r.Direction == "out" {
			t.Fatalf("发送失败前不应写数据库，实际 %+v", r)
		}
	}
}

// SSE pipeline_end 的 ReplyContent：有语音时用统一语音格式，不截断破坏括号。
func TestPipelineReplyContentUsesVoiceFormat(t *testing.T) {
	const voiceText = "[语音：哥哥好呀]"
	resp := &ProcessResponse{
		Content: "哥哥好呀",
		Voice:   &VoiceOutput{MessageText: voiceText},
	}
	if got := pipelineReplyContent(resp); got != voiceText {
		t.Fatalf("SSE 内容 = %q, want %q", got, voiceText)
	}

	plain := &ProcessResponse{Content: strings.Repeat("长", 80)}
	got := pipelineReplyContent(plain)
	if !strings.HasPrefix(got, "长") || strings.Contains(got, "[语音：") {
		t.Fatalf("无语音时应沿用原文摘要，got=%q", got)
	}
}

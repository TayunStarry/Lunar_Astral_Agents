package processor

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/decision"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/tts"
)

// groupVoiceProvider 记录每轮真正发给 planner 的工具表，并按脚本返回响应。
type groupVoiceProvider struct {
	mu        sync.Mutex
	tools     []llm.ToolDefinition
	responses []*llm.ToolCallResponse
	calls     int
}

func (p *groupVoiceProvider) Chat(messages []llm.ChatMessage) (string, error) {
	resp, err := p.ChatEx(messages)
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

func (p *groupVoiceProvider) ChatEx(_ []llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: ""}, nil
}

func (p *groupVoiceProvider) ChatWithTools(_ []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tools = tools
	p.calls++
	if p.calls <= len(p.responses) {
		return p.responses[p.calls-1], nil
	}
	return &llm.ToolCallResponse{}, nil
}

func (p *groupVoiceProvider) findTool(name string) *llm.ToolDefinition {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.tools {
		if p.tools[i].Function.Name == name {
			return &p.tools[i]
		}
	}
	return nil
}

// newGroupVoiceTestBot 构建真实的群聊决策工具快照：注册表 + planner 快照。
func newGroupVoiceTestBot(t *testing.T, provider *groupVoiceProvider) (*ChatBot, *platform.Message, *platform.ProcessedMessage) {
	t.Helper()
	// 规划器预览和语音缓存都写在进程 cwd 下，测试期间切到临时目录，避免污染仓库。
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	cfg := privateTestConfig()
	cfg.TTS = config.TTSConfig{
		Enabled:         true,
		DefaultLanguage: "ja",
		TimeoutSec:      5,
		VoiceMap: map[string]config.TTSVoiceBinding{
			"ja": {Voice: "ja_voice", Enabled: true},
		},
	}

	oldApp := config.AppConfig
	config.AppConfig = *cfg
	config.AppConfig.Bot.Nickname = "瞳瞳"
	config.AppConfig.Personality.BaseIdentity = "测试人设"
	config.AppConfig.Personality.DefaultStyle = "自然"
	oldVoices := tts.DefaultVoices()
	tts.SetDefaultVoices([]tts.VoiceProfile{{Name: "ja_voice", Language: "ja"}})
	tts.SetVoicePrepareHook(nil)
	t.Cleanup(func() {
		config.AppConfig = oldApp
		tts.SetDefaultVoices(oldVoices)
		tts.SetVoicePrepareHook(nil)
	})

	te := tool.NewToolExecutor(cfg, nil)
	registry := tool.NewBuiltinToolRegistry()
	te.SetBuiltinTools(registry)
	dm := decision.NewDecisionMaker(cfg, provider)

	bot := &ChatBot{
		config:          cfg,
		toolExecutor:    te,
		builtinRegistry: registry,
		decisionMaker:   dm,
	}

	message := &platform.Message{
		ID:         "m1",
		Platform:   "qq",
		GroupID:    "160063908",
		GroupName:  "V",
		SenderID:   "1628993759",
		SenderName: "月白清风",
		Content:    "瞳瞳，用语音打个招呼，用语音",
		Timestamp:  platform.NowMilliseconds(),
	}
	processedMsg := &platform.ProcessedMessage{
		OriginalMessage: *message,
		Content:         message.Content,
		Timestamp:       message.Timestamp,
	}
	return bot, message, processedMsg
}

func runGroupPlanner(t *testing.T, bot *ChatBot, message *platform.Message, processedMsg *platform.ProcessedMessage) (*tool.BuiltinToolContext, decision.ToolSet) {
	t.Helper()
	bctx, toolSet := bot.setupDecisionTools(context.Background(), message, processedMsg)
	chatMessages := []llm.ChatMessage{{Role: "user", Content: "月白清风: " + message.Content}}
	if _, err := bot.decisionMaker.PlanFC(processedMsg, "", chatMessages, "", "", bot.toolExecutor, bctx, toolSet); err != nil {
		t.Fatalf("PlanFC: %v", err)
	}
	return bctx, toolSet
}

// 群聊 planner 的工具投影里必须真的存在 send_voice，且语言枚举只来自已启用配置。
func TestGroupPlannerProjectsSendVoice(t *testing.T) {
	provider := &groupVoiceProvider{responses: []*llm.ToolCallResponse{
		{Content: `{"kind":"reply","reason":"回应语音问候","needs_action":false}`},
	}}
	bot, message, processedMsg := newGroupVoiceTestBot(t, provider)
	runGroupPlanner(t, bot, message, processedMsg)

	def := provider.findTool("send_voice")
	if def == nil {
		t.Fatal("群聊 planner 的工具表里没有 send_voice")
	}
	language, ok := def.Function.Parameters.Properties["language"]
	if !ok {
		t.Fatal("send_voice 缺少 language 参数")
	}
	if len(language.Enum) != 1 || language.Enum[0] != "ja" {
		t.Fatalf("language enum 应只包含已启用的 ja，实际 %+v", language.Enum)
	}
	if !strings.Contains(def.Function.Description, "不必等用户明确要求") ||
		!strings.Contains(def.Function.Description, "适合") {
		t.Fatalf("工具描述缺少主动使用场景: %q", def.Function.Description)
	}
}

// 模型选中 send_voice 后，回复文本走正常 reply 流程，语音意图写入本轮上下文。
func TestGroupPlannerSelectedVoiceSynthesizesReply(t *testing.T) {
	finalReply := "大家好，初次见面。"
	provider := &groupVoiceProvider{responses: []*llm.ToolCallResponse{
		{
			ToolCalls: []llm.ToolCall{{
				ID:   "call_voice",
				Type: "function",
				Function: llm.ToolCallFunction{
					Name:      "send_voice",
					Arguments: `{"language":"ja"}`,
				},
			}},
		},
		{Content: `{"kind":"reply","reason":"语音问候","needs_action":false}`},
	}}
	bot, message, processedMsg := newGroupVoiceTestBot(t, provider)
	bctx, _ := runGroupPlanner(t, bot, message, processedMsg)

	if !bctx.Voice.Requested {
		t.Fatalf("planner 选中 send_voice 后应按语音发送，实际 %+v", bctx.Voice)
	}
	if bctx.Voice.Language != "ja" || bctx.Voice.Voice != "ja_voice" {
		t.Fatalf("语音意图 = %+v", bctx.Voice)
	}
	if provider.calls != 2 {
		t.Fatalf("应先调工具再输出 reply，实际模型轮次 = %d", provider.calls)
	}

	bot.voiceOutput = &voiceOutput{
		provider:        &fakeSpeech{},
		translator:      &fakeTranslator{result: "みなさん、こんにちは。"},
		config:          config.TTSConfig{TimeoutSec: 5, MaxChars: 40},
		defaultLanguage: "ja",
	}
	result, err := bot.voiceOutput.SynthesizeProgressive(context.Background(), finalReply, bctx.Voice, nil)
	if err != nil {
		t.Fatalf("SynthesizeProgressive: %v", err)
	}
	if result.Language != "ja" || result.MessageText != "[语音：みなさん、こんにちは。]" {
		t.Fatalf("语音结果 language=%s message=%q", result.Language, result.MessageText)
	}
}

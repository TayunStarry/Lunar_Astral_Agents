package decision

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

func makeDMTestConfig(timeout int) *config.Config {
	return &config.Config{
		Bot: config.BotConfig{Nickname: "瞳瞳"},
		Trigger: config.TriggerConfig{
			AutoReply: true,
		},
		Decision: config.DecisionConfig{DecisionTimeout: timeout},
	}
}

func TestTruncateForTrace(t *testing.T) {
	tests := []struct {
		input    string
		maxLen   int
		expected string
	}{
		{"短文本", 10, "短文本"},
		{"一个非常长的文本需要被截断", 5, "一个非常长..."},
		{"", 5, ""},
		{"hello", 3, "hel..."},
	}

	for _, tt := range tests {
		got := types.Truncate(tt.input, tt.maxLen)
		if got != tt.expected {
			t.Errorf("Truncate(%q, %d) = %q, want %q",
				tt.input, tt.maxLen, got, tt.expected)
		}
	}
}

// TestBuildDecisionSystem 验证系统提示词生成（私聊场景，发送者名应出现在场景描述中）
func TestBuildDecisionSystem(t *testing.T) {
	cfg := &config.Config{
		Bot: config.BotConfig{
			Nickname: "瞳瞳",
			Aliases:  []string{"小瞳"},
		},
		Trigger: config.TriggerConfig{
			AutoReply: true,
		},
		Decision: config.DecisionConfig{DecisionTimeout: 120},
		Personality: config.PersonalityConfig{
			BaseIdentity: "你是瞳瞳，18岁女大学生。",
		},
	}
	config.AppConfig = *cfg

	dm := NewDecisionMaker(cfg, nil)

	msg := &platform.ProcessedMessage{
		OriginalMessage: platform.Message{
			ID:         "msg_001",
			SenderID:   "123456",
			SenderName: "月白清风",
			GroupID:    "", // 私聊场景
			Content:    "你好",
		},
		Content: "你好",
	}

	systemPrompt := dm.buildDecisionSystem(msg, "测试对话摘要", "【当前情绪】有点得意（这是你此刻的真实状态）")

	// 验证系统提示词包含关键元素
	if !strings.Contains(systemPrompt, "瞳瞳") {
		t.Error("系统提示词应包含昵称'瞳瞳'")
	}
	if !strings.Contains(systemPrompt, "月白清风") {
		t.Error("系统提示词应包含发送者名")
	}
	if !strings.Contains(systemPrompt, "测试对话摘要") {
		t.Error("系统提示词应包含对话历史摘要")
	}
	if !strings.Contains(systemPrompt, "【当前情绪】") {
		t.Error("系统提示词应包含独立的当前情绪块")
	}
}

// TestBuildDecisionUserFC 验证 FC 模式用户提示词生成
func TestBuildDecisionUserFC(t *testing.T) {
	cfg := &config.Config{
		Bot: config.BotConfig{Nickname: "瞳瞳"},
		Trigger: config.TriggerConfig{
			AutoReply: true,
		},
		Decision:      config.DecisionConfig{DecisionTimeout: 120},
		BehaviorRules: "1. 回复尽量简短\n2. 不要频繁插话",
	}
	config.AppConfig = *cfg

	dm := NewDecisionMaker(cfg, nil)

	userPrompt := dm.buildDecisionUserFC("")

	// 验证 FC 用户提示词包含关键元素
	if !strings.Contains(userPrompt, "规划器") {
		t.Error("FC 用户提示词应包含'规划器'")
	}
	if !strings.Contains(userPrompt, "inject_reply_context") {
		t.Error("FC 用户提示词应包含'inject_reply_context'")
	}
	if !strings.Contains(userPrompt, "回复器") {
		t.Error("FC 用户提示词应包含'回复器'")
	}
	if !strings.Contains(userPrompt, "reply") {
		t.Error("FC 用户提示词应包含'reply' kind")
	}
	if !strings.Contains(userPrompt, "no_reply") {
		t.Error("FC 用户提示词应包含'no_reply' kind")
	}
	if !strings.Contains(userPrompt, "回复尽量简短") {
		t.Error("FC 用户提示词应包含行为规则")
	}

	// 验证不包含旧格式的工具定义
	if strings.Contains(userPrompt, "tool_use") {
		t.Error("FC 用户提示词不应包含旧的'tool_use'动作")
	}
	// think_level / question 在 FC 路径是死字段（解析了没人用），不该再要求模型输出
	if strings.Contains(userPrompt, "think_level") || strings.Contains(userPrompt, "question") {
		t.Error("FC 用户提示词不应再要求 think_level / question")
	}
}

// TestBuildDecisionUserFCMentionsSendVoice 语音工具在可见集合里时，
// 规划器提示必须点明"用语音回复要先选它"，否则弱模型只当普通工具忽略掉。
func TestBuildDecisionUserFCMentionsSendVoice(t *testing.T) {
	cfg := makeDMTestConfig(120)
	oldApp := config.AppConfig
	config.AppConfig = *cfg
	t.Cleanup(func() { config.AppConfig = oldApp })

	dm := NewDecisionMaker(cfg, nil)
	withVoice := []config.ToolDefData{{Name: "send_voice", Description: "合成语音", Visibility: "visible"}}
	prompt := dm.buildDecisionUserFCFor("", ToolSet{Visible: withVoice, All: withVoice}, "")
	if !strings.Contains(prompt, "send_voice") || !strings.Contains(prompt, "投递方式") {
		t.Fatalf("可见语音工具时提示词应点明用法，实际：%s", prompt)
	}
	if strings.Contains(prompt, "【语音提示】") {
		t.Fatalf("消息未提语音时不应出现提醒，实际：%s", prompt)
	}

	withoutVoice := []config.ToolDefData{{Name: "send_emoji", Description: "发表情", Visibility: "visible"}}
	prompt = dm.buildDecisionUserFCFor("", ToolSet{Visible: withoutVoice, All: withoutVoice}, "用语音打招呼")
	if strings.Contains(prompt, "send_voice") || strings.Contains(prompt, "【语音提示】") {
		t.Errorf("语音工具不可见时提示词不应提到它，实际：%s", prompt)
	}
}

// TestVoiceReminderOnlyWhenMentionedAndLanguageEnabled 覆盖：
// 提到语音才提醒、提醒不强制、不可见不提醒、点名未启用语言也不提醒。
func TestVoiceReminderOnlyWhenMentionedAndLanguageEnabled(t *testing.T) {
	cfg := makeDMTestConfig(120)
	cfg.TTS = config.TTSConfig{
		Enabled: true,
		VoiceMap: map[string]config.TTSVoiceBinding{
			"ja": {Voice: "ja_voice", Enabled: true},
		},
	}
	oldApp := config.AppConfig
	config.AppConfig = *cfg
	t.Cleanup(func() { config.AppConfig = oldApp })

	dm := NewDecisionMaker(cfg, nil)
	visible := []config.ToolDefData{{Name: "send_voice", Description: "合成语音", Visibility: "visible"}}
	toolSet := ToolSet{Visible: visible, All: visible}

	// 明确要求用语音：温和提醒，但不再写"必须/不调算没完成"。
	explicit := dm.buildDecisionUserFCFor("", toolSet, "瞳瞳，用语音打个招呼")
	if !strings.Contains(explicit, "【语音提示】") || !strings.Contains(explicit, "可以调用 send_voice") {
		t.Fatalf("提到语音时应出现温和提醒，实际：%s", explicit)
	}
	if strings.Contains(explicit, "必须先调用 send_voice") || strings.Contains(explicit, "算没完成") {
		t.Fatalf("提醒不应写成强制，实际：%s", explicit)
	}
	if !strings.HasPrefix(explicit, "【语音提示】") {
		t.Fatalf("语音提醒应位于 user 消息开头，实际：%s", explicit)
	}

	// 只是提到语音、不是明确要求：同样走温和提醒。
	mentioned := dm.buildDecisionUserFCFor("", toolSet, "瞳瞳，你那个语音功能挺有意思")
	if !strings.Contains(mentioned, "【语音提示】") || !strings.Contains(mentioned, "随你判断") {
		t.Fatalf("仅提到语音时应追加温和提醒，实际：%s", mentioned)
	}
	if strings.Count(mentioned, "【语音提示】") != 1 {
		t.Fatalf("提醒只应出现一次，实际：%s", mentioned)
	}

	// 明确拒绝语音：不提醒。
	negated := dm.buildDecisionUserFCFor("", toolSet, "瞳瞳，别用语音，打字就行")
	if strings.Contains(negated, "【语音提示】") {
		t.Fatalf("否定语音时不应触发提醒，实际：%s", negated)
	}

	withoutVoice := dm.buildDecisionUserFCFor("", toolSet, "瞳瞳，今天天气不错")
	if strings.Contains(withoutVoice, "【语音提示】") {
		t.Fatalf("未提语音时不应出现提醒，实际：%s", withoutVoice)
	}

	// 只启用日语时，点名中文语音不应诱导调用。
	unavailable := dm.buildDecisionUserFCFor("", toolSet, "用中文语音说句话")
	if strings.Contains(unavailable, "【语音提示】") {
		t.Fatalf("点名未启用语言时不应出现提醒，实际：%s", unavailable)
	}

	// 英文 voice 也算明显意图词。
	english := dm.buildDecisionUserFCFor("", toolSet, "send me a voice message")
	if !strings.Contains(english, "【语音提示】") {
		t.Fatalf("英文 voice 也应触发提醒，实际：%s", english)
	}
}

// TestPlannerRequestPayloadContainsVoiceHint 直接把规划器 user prompt 送进真实的
// OpenAIProvider.ChatWithTools（指向 httptest），抓取最终请求体做断言——
// 不是只测字符串拼接，确保提醒真的进了发往 provider 的 messages。
func TestPlannerRequestPayloadContainsVoiceHint(t *testing.T) {
	cfg := makeDMTestConfig(120)
	cfg.TTS = config.TTSConfig{
		Enabled: true,
		VoiceMap: map[string]config.TTSVoiceBinding{
			"ja": {Voice: "ja_voice", Enabled: true},
		},
	}
	oldApp := config.AppConfig
	config.AppConfig = *cfg
	t.Cleanup(func() { config.AppConfig = oldApp })

	dm := NewDecisionMaker(cfg, nil)
	visible := []config.ToolDefData{{Name: "send_voice", Description: "合成语音", Visibility: "visible"}}
	toolSet := ToolSet{Visible: visible, All: visible}

	payloadFor := func(userText string) string {
		var bodyBytes []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bodyBytes, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		provider := llm.NewOpenAIProvider(llm.ProviderConfig{
			BaseURL: srv.URL, Model: "test-model", ProviderName: "test",
			MaxRetries: 0, Timeout: 5,
		})
		userPrompt := dm.buildDecisionUserFCFor("", toolSet, userText)
		_, err := provider.ChatWithTools([]llm.ChatMessage{{Role: "user", Content: userPrompt}}, nil)
		if err != nil {
			t.Fatalf("ChatWithTools(%q) error: %v", userText, err)
		}
		return string(bodyBytes)
	}

	withVoice := payloadFor("瞳瞳，用语音跟我打招呼")
	if !strings.Contains(withVoice, "【语音提示】") || !strings.Contains(withVoice, "可以调用 send_voice") {
		t.Fatalf("发给 provider 的 payload 应包含语音提醒，实际：%s", withVoice)
	}
	if strings.Contains(withVoice, "必须先调用 send_voice") || strings.Contains(withVoice, "算没完成") {
		t.Fatalf("提醒不应包含强制措辞，实际：%s", withVoice)
	}

	withoutVoice := payloadFor("瞳瞳，今天天气不错")
	if strings.Contains(withoutVoice, "【语音提示】") {
		t.Fatalf("不含语音关键词时 payload 不应出现提醒，实际：%s", withoutVoice)
	}
}

// fakeBuiltinTools 只实现 BuildFCToolDefinitions 用到的两个方法。
type fakeBuiltinTools struct {
	defs []config.ToolDefData
}

func (f fakeBuiltinTools) GetDeferredToolNames() []string           { return nil }
func (f fakeBuiltinTools) GetToolDefinitions() []config.ToolDefData { return f.defs }

// TestBuildDecisionUserFCHiddenManifest 隐藏工具必须在规划器提示里报到名字，
// 否则它们既不可见、也没有入口，能力等于不存在。
func TestBuildDecisionUserFCHiddenManifest(t *testing.T) {
	cfg := makeDMTestConfig(120)
	config.AppConfig = *cfg
	dm := NewDecisionMaker(cfg, nil)
	dm.SetToolDefinitions(nil)
	dm.SetAllToolDefinitions([]config.ToolDefData{
		{Name: "list_groups", Description: "列出可用群聊", Visibility: "deferred", Group: "social"},
		{Name: "relay_task", Description: "把话带到别的群", Visibility: "deferred", Group: "social"},
	})

	prompt := dm.buildDecisionUserFC("")
	if !strings.Contains(prompt, "list_groups") || !strings.Contains(prompt, "relay_task") {
		t.Fatalf("隐藏工具应出现在规划器提示的能力清单里，实际提示：%s", prompt)
	}
	if !strings.Contains(prompt, "tool_search") {
		t.Error("能力清单应说明用 tool_search 取回隐藏工具")
	}
}

// TestBuildFCToolDefinitionsExposesToolSearch 有隐藏工具时才补 tool_search 入口；
// 没有隐藏工具就不该多一个绕路入口。
func TestBuildFCToolDefinitionsExposesToolSearch(t *testing.T) {
	cfg := makeDMTestConfig(120)
	config.AppConfig = *cfg
	dm := NewDecisionMaker(cfg, nil)
	dm.SetBuiltinTools(fakeBuiltinTools{defs: []config.ToolDefData{
		{Name: "tool_search", Description: "搜索隐藏工具", Visibility: "hidden"},
	}})

	dm.SetToolDefinitions(nil)
	dm.SetAllToolDefinitions([]config.ToolDefData{
		{Name: "list_groups", Visibility: "deferred"},
	})
	if !hasToolDef(dm.buildFCToolDefinitions(), "tool_search") {
		t.Error("存在隐藏工具时，规划器工具表应包含 tool_search 入口")
	}

	dm.SetAllToolDefinitions(nil)
	if hasToolDef(dm.buildFCToolDefinitions(), "tool_search") {
		t.Error("没有隐藏工具时不应把 tool_search 放回规划器工具表")
	}
}

func hasToolDef(defs []config.ToolDefData, name string) bool {
	for _, d := range defs {
		if d.Name == name {
			return true
		}
	}
	return false
}

// TestReplyReasonNegation 决策自相矛盾的识别：理由明确说"不该开口"时不能还判 reply。
func TestReplyReasonNegation(t *testing.T) {
	cases := []struct {
		reason string
		want   bool
	}{
		{"对方在讨论外卖袋的问题，没有明确针对我，继续观察对话", true},
		{"群里在聊别人的事，无需回复", true},
		{"他们聊得热闹，我想接一句", false},
		{"这条是问我的，可以回", false},
		{"芋圆在调侃无名，梅林发图，与我无关但可插一句", false},
		{"他们在聊别的事，与我无关", true},
	}
	for _, c := range cases {
		if got := replyReasonNegation(c.reason); got != c.want {
			t.Errorf("replyReasonNegation(%q) = %v, want %v", c.reason, got, c.want)
		}
	}
}

// TestNormalizeToolCallName 验证模型误带进工具名的代码块标记/引号能被清理
func TestNormalizeToolCallName(t *testing.T) {
	cases := map[string]string{
		"```json":            "",
		"json":               "",
		"`generate_picture`": "generate_picture",
		`"web_search"`:       "web_search",
		"  web_search \n":    "web_search",
		"```json\n":          "",
	}
	for input, want := range cases {
		if got := normalizeToolCallName(input); got != want {
			t.Errorf("normalizeToolCallName(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestParseToolArgs 验证工具参数解析对代码块包裹、双重编码、空参数的容错
func TestParseToolArgs(t *testing.T) {
	// 包在代码块里并带说明文字
	args, err := parseToolArgs("```json\n{\"query\":\"今天天气\"}\n```")
	if err != nil {
		t.Fatalf("代码块包裹的参数解析失败: %v", err)
	}
	if args["query"] != "今天天气" {
		t.Errorf("query = %v, want 今天天气", args["query"])
	}

	// 双重编码：JSON 字符串里再套一层 JSON
	args, err = parseToolArgs(`"{\"query\":\"双重编码\"}"`)
	if err != nil {
		t.Fatalf("双重编码参数解析失败: %v", err)
	}
	if args["query"] != "双重编码" {
		t.Errorf("query = %v, want 双重编码", args["query"])
	}

	// 无参工具：空字符串按空参数处理
	args, err = parseToolArgs("")
	if err != nil || len(args) != 0 {
		t.Errorf("空参数应返回空 map，got %v, err %v", args, err)
	}

	// 真正非法的参数仍然报错
	if _, err := parseToolArgs("这不是 JSON"); err == nil {
		t.Error("非法参数应返回错误")
	}
}

// TestRecoverFencedDecision 验证伪工具调用（工具名是代码块标记、参数是决策 JSON）的回收逻辑
func TestRecoverFencedDecision(t *testing.T) {
	tools := []llm.ToolDefinition{{Function: llm.ToolFunctionSchema{Name: "web_search"}}}
	decision := `{"kind":"no_reply","reason":"只是表情包"}`

	newCall := func(id, name, args string) llm.ToolCall {
		return llm.ToolCall{ID: id, Type: "function", Function: llm.ToolCallFunction{Name: name, Arguments: args}}
	}

	// 单个伪调用：还原为最终决策
	calls, content := recoverFencedDecision([]llm.ToolCall{newCall("1", "```json", decision)}, "", tools)
	if len(calls) != 0 || content != decision {
		t.Errorf("伪调用应还原为决策，got calls=%d content=%q", len(calls), content)
	}

	// 名称被代码块污染但可还原：就地修正名称，仍执行工具
	calls, _ = recoverFencedDecision([]llm.ToolCall{newCall("1", "`web_search`", `{"query":"x"}`)}, "", tools)
	if len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Errorf("应修正为 web_search，got %+v", calls)
	}

	// 混合：真实调用 + 伪调用，只丢弃伪调用
	calls, _ = recoverFencedDecision([]llm.ToolCall{
		newCall("1", "web_search", `{"query":"x"}`),
		newCall("2", "```json", decision),
	}, "", tools)
	if len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Errorf("应仅保留真实工具调用，got %+v", calls)
	}

	// 未知工具名但参数不是决策：保留原样交给执行器回显错误
	calls, _ = recoverFencedDecision([]llm.ToolCall{newCall("1", "not_exists", `{"x":1}`)}, "", tools)
	if len(calls) != 1 {
		t.Errorf("非决策参数不应被吞掉，got %+v", calls)
	}
}

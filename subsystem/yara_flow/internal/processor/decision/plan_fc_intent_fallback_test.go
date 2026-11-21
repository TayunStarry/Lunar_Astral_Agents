package decision

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
)

// scriptedFCProvider 按顺序返回预设的 Function Calling 响应。
type scriptedFCProvider struct {
	responses []*llm.ToolCallResponse
	idx       int
	seen      [][]llm.ChatMessage
}

func (p *scriptedFCProvider) Chat([]llm.ChatMessage) (string, error) { return "", nil }
func (p *scriptedFCProvider) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{}, nil
}
func (p *scriptedFCProvider) ChatWithTools(messages []llm.ChatMessage, _ []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.seen = append(p.seen, append([]llm.ChatMessage(nil), messages...))
	if p.idx >= len(p.responses) {
		return &llm.ToolCallResponse{Content: `{"kind":"no_reply","reason":"脚本结束","needs_action":false}`}, nil
	}
	resp := p.responses[p.idx]
	p.idx++
	return resp, nil
}

// recordingToolExecutor 只记录 PlanFC 让它执行了什么，不真正跑工具。
type recordingToolExecutor struct {
	calls       []string
	voiceLangs  []string
	args        []map[string]any
	replyBuffer *types.ReplyContextBuffer
}

func (e *recordingToolExecutor) ExecuteToolsWithName(*types.DecisionResult, *platform.ProcessedMessage, string, map[string]any) ([]types.ToolResult, error) {
	return nil, nil
}
func (e *recordingToolExecutor) ExecuteToolsWithNameCtx(bctx *tool.BuiltinToolContext, _ *types.DecisionResult, _ *platform.ProcessedMessage, toolName string, args map[string]any) ([]types.ToolResult, error) {
	e.calls = append(e.calls, toolName)
	recorded := make(map[string]any, len(args))
	for k, v := range args {
		recorded[k] = v
	}
	e.args = append(e.args, recorded)
	if toolName == "send_voice" {
		if lang, _ := args["language"].(string); lang != "" {
			e.voiceLangs = append(e.voiceLangs, lang)
		}
		// 模拟真实 handleSendVoice：只有语音真的被接受时才置 Requested。
		if bctx != nil && bctx.Voice != nil {
			bctx.Voice.Requested = true
		}
	}
	return []types.ToolResult{{Success: true, Result: "已触发语音"}}, nil
}
func (e *recordingToolExecutor) SetToolCtxReasoning(string) {}
func (e *recordingToolExecutor) GetReplyContextBuffer() *types.ReplyContextBuffer {
	return e.replyBuffer
}

func voiceTestTTSConfig() config.TTSConfig {
	return config.TTSConfig{
		Enabled:         true,
		DefaultLanguage: "ja",
		VoiceMap: map[string]config.TTSVoiceBinding{
			"ja": {Voice: "ja_neutral", Enabled: true},
		},
	}
}

func withVoiceTestConfig(t *testing.T) {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = config.Config{TTS: voiceTestTTSConfig()}
	t.Cleanup(func() { config.AppConfig = old })
}

func runIntentFallback(t *testing.T, responses ...*llm.ToolCallResponse) (*types.LoopResult, *recordingToolExecutor) {
	t.Helper()
	return runIntentFallbackWithHistory(t, nil, responses...)
}

func runIntentFallbackWithHistory(t *testing.T, history []llm.ChatMessage, responses ...*llm.ToolCallResponse) (*types.LoopResult, *recordingToolExecutor) {
	t.Helper()
	withVoiceTestConfig(t)
	provider := &scriptedFCProvider{responses: responses}
	dm := NewDecisionMaker(&config.Config{}, provider)
	executor := &recordingToolExecutor{}
	processed := &platform.ProcessedMessage{
		OriginalMessage: platform.Message{ID: "m1", GroupID: "g1", SenderID: "u1"},
		Content:         "用语音打个招呼",
	}
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}}
	result, err := dm.PlanFC(processed, "", history, "", "", executor, &tool.BuiltinToolContext{Voice: &types.VoiceRequest{}}, toolSet)
	if err != nil {
		t.Fatalf("PlanFC 返回错误: %v", err)
	}
	return result, executor
}

func TestPlanFCIntentFallbackExecutesSendVoice(t *testing.T) {
	claims := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"用户问能不能语音回复，我需要调用 send_voice 工具来尝试回答。","needs_action":true}`,
	}
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"已按语音方式打招呼","needs_action":false}`,
	}
	result, executor := runIntentFallback(t, claims, claims, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("应按模型意图补执行一次 send_voice，实际 calls=%v", executor.calls)
	}
	if len(executor.voiceLangs) != 1 || executor.voiceLangs[0] != "ja" {
		t.Fatalf("语音语言应从已启用语言推断为 ja，实际 %v", executor.voiceLangs)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("最终仍应正常回复: %+v", result)
	}
	if !result.Decision.DidAction {
		t.Fatal("补执行成功后 DidAction 应为 true")
	}
}

func TestPlanFCIntentFallbackDoesNotDuplicateToolCall(t *testing.T) {
	called := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"需要调用 send_voice","needs_action":true}`,
		ToolCalls: []llm.ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: llm.ToolCallFunction{Name: "send_voice", Arguments: `{"language":"ja"}`},
		}},
	}
	// 后续轮次写成 no_reply：已执行的 send_voice 意图必须保留，不能被这句 false 丢掉。
	final := &llm.ToolCallResponse{
		Content: `{"kind":"no_reply","reason":"语音已发出","needs_action":false}`,
	}
	result, executor := runIntentFallback(t, called, final)

	if len(executor.calls) != 1 {
		t.Fatalf("已经调用过工具时不应重复执行，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("已执行语音意图必须保留并强制回复，实际 %+v", result)
	}
}

func TestPlanFCIntentFallbackIgnoresNeedsActionFalse(t *testing.T) {
	plain := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"只是闲聊，不需要工具","needs_action":false}`,
	}
	_, executor := runIntentFallback(t, plain)

	if len(executor.calls) != 0 {
		t.Fatalf("needs_action=false 且未声称调用工具时不应触发，实际 calls=%v", executor.calls)
	}
}

func TestPlanFCIntentFallbackIgnoresNegatedVoice(t *testing.T) {
	negated := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"用户说别用语音，不需要调用 send_voice，直接文字回复","needs_action":false}`,
	}
	_, executor := runIntentFallback(t, negated)

	if len(executor.calls) != 0 {
		t.Fatalf("否定句不应触发语音执行，实际 calls=%v", executor.calls)
	}
}

// no_reply + needs_action=false 一律不触发，哪怕上下文/历史里遍布工具名。
func TestPlanFCIntentFallbackIgnoresNoReplyWhenNeedsActionFalse(t *testing.T) {
	history := []llm.ChatMessage{
		{Role: "user", Content: "[m19] 03:02:48, 月白清风: 瞳瞳，跟我念：无名姐姐"},
		{Role: "assistant", Content: "[m20] 03:02:49, 语瞳(你): [语音：（无名姐姐）]"},
		{Role: "user", Content: "（工具目录：send_voice / 语音回复 / 需要调用 send_voice 时使用）"},
	}
	noReply := &llm.ToolCallResponse{
		Content: `{"kind":"no_reply","reason":"未读区只有表情/图片、没有文字，也没被@或点名","needs_action":false,"unknown_words":[],"quote":false,"target_message_id":""}`,
	}
	result, executor := runIntentFallbackWithHistory(t, history, noReply)

	if len(executor.calls) != 0 {
		t.Fatalf("no_reply+needs_action=false 不应触发兜底，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || result.Decision.ReplyNeeded {
		t.Fatalf("应按 no_reply 正常返回，实际 %+v", result)
	}
}

// 日志实例：no_reply + needs_action=false + 泛泛理由，不得被当成"声称要调用工具"追问。
// 判据用 provider 调用次数：旧逻辑会多追一轮，executor.calls 看不出这个差别。
func TestPlanFCNoReplyGenericReasonDoesNotClaimToolUse(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{
		{Name: "do_task", Visibility: "visible"},
		{Name: "send_voice", Visibility: "visible"},
	}}
	resp := &llm.ToolCallResponse{Content: `{"kind":"no_reply","reason":"未读区只有表情/图片、没有文字，也没被@或点名","needs_action":false,"unknown_words":[],"quote":false,"target_message_id":""}`}
	executor, provider := runPlanFCWithToolsRecorder(t, toolSet, resp)

	if len(provider.seen) != 1 {
		t.Fatalf("needs_action=false 且无具体工具意图时不应追问，模型被调用 %d 次", len(provider.seen))
	}
	if len(executor.calls) != 0 {
		t.Fatalf("不应执行任何工具，实际 calls=%v", executor.calls)
	}
}

// kind=reply + needs_action=false + 泛泛理由（不带"我要用某工具"）同样不得追问。
func TestPlanFCReplyGenericReasonDoesNotClaimToolUse(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "do_task", Visibility: "visible"}}}
	resp := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"回应月白清风的话","needs_action":false}`}
	executor, provider := runPlanFCWithToolsRecorder(t, toolSet, resp)

	if len(provider.seen) != 1 {
		t.Fatalf("reply + 无工具意图不应追问，模型被调用 %d 次", len(provider.seen))
	}
	if len(executor.calls) != 0 {
		t.Fatalf("不应执行任何工具，实际 calls=%v", executor.calls)
	}
}

// needs_action=false 但 reason 明确说要调用某个工具：仍要触发追问。
func TestPlanFCExplicitToolIntentStillClaims(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice", Visibility: "visible"}}}
	resp := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"我需要调用 send_voice 工具","needs_action":false}`}
	_, provider := runPlanFCWithToolsRecorder(t, toolSet, resp)

	if len(provider.seen) < 2 {
		t.Fatalf("明确表达工具意图时应追问一次，模型只被调用 %d 次", len(provider.seen))
	}
}

// needs_action=false 但 reason 用"我去查/我去做"这类第一人称表态：同样算意图。
func TestPlanFCManualActionIntentStillClaims(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "do_task", Visibility: "visible"}}}
	resp := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"我去查一下群里的原话","needs_action":false}`}
	_, provider := runPlanFCWithToolsRecorder(t, toolSet, resp)

	if len(provider.seen) < 2 {
		t.Fatalf("reason 明确说要去查时应追问一次，模型只被调用 %d 次", len(provider.seen))
	}
}

// needs_action=false 且 reason 是完成态（"已用语音回复"）：不是意图，不该追问。
func TestPlanFCPastTenseStatementDoesNotClaim(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice", Visibility: "visible"}}}
	resp := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"已用语音回复月白清风","needs_action":false}`}
	executor, provider := runPlanFCWithToolsRecorder(t, toolSet, resp)

	if len(provider.seen) != 1 {
		t.Fatalf("完成态陈述不应追问，模型被调用 %d 次", len(provider.seen))
	}
	if len(executor.calls) != 0 {
		t.Fatalf("不应执行任何工具，实际 calls=%v", executor.calls)
	}
}

// 决策 JSON 的键名不能被当成工具名：旧逻辑扫整段 JSON，
// 会让名字与字段名重合的工具（例如旧入口 action）凭空产生意图。
func TestDecisionNarrativeTextSkipsJSONKeys(t *testing.T) {
	raw := `{"kind":"no_reply","reason":"未读区只有表情/图片、没有文字，也没被@或点名","needs_action":false}`
	got := decisionNarrativeText(raw)
	if strings.Contains(got, "kind") || strings.Contains(got, "needs_action") {
		t.Fatalf("自然语言部分不应包含 JSON 键名，实际 %q", got)
	}
	if !strings.Contains(got, "未读区只有表情") {
		t.Fatalf("应保留 reason 正文，实际 %q", got)
	}
}

// 上下文里出现工具名但本轮没有任何工具意图：不得触发。
func TestPlanFCIntentFallbackIgnoresContextToolNames(t *testing.T) {
	history := []llm.ChatMessage{
		{Role: "user", Content: "[语音：（こんにちは）] send_voice 用语音回复"},
	}
	plain := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"只是普通闲聊，直接回一句就好","needs_action":false}`,
	}
	_, executor := runIntentFallbackWithHistory(t, history, plain)

	if len(executor.calls) != 0 {
		t.Fatalf("上下文里的工具名不应触发兜底，实际 calls=%v", executor.calls)
	}
}

// voiceRejectedExecutor 工具返回成功，但语音并未真正被接受（模拟音色缺失等）。
type voiceRejectedExecutor struct{ recordingToolExecutor }

func (e *voiceRejectedExecutor) ExecuteToolsWithNameCtx(_ *tool.BuiltinToolContext, _ *types.DecisionResult, _ *platform.ProcessedMessage, toolName string, _ map[string]any) ([]types.ToolResult, error) {
	e.calls = append(e.calls, toolName)
	return []types.ToolResult{{Success: true, Result: "未配置中文音色，语音不可用"}}, nil
}

// 工具调用成功 ≠ 语音真的发出：未置 Requested 时不能强制回复。
func TestPlanFCVoiceNotAcceptedDoesNotForceReply(t *testing.T) {
	withVoiceTestConfig(t)
	provider := &scriptedFCProvider{responses: []*llm.ToolCallResponse{
		{Content: `{"kind":"reply","reason":"需要调用 send_voice","needs_action":true}`,
			ToolCalls: []llm.ToolCall{{ID: "call_1", Type: "function",
				Function: llm.ToolCallFunction{Name: "send_voice", Arguments: `{"language":"zh"}`}}}},
		{Content: `{"kind":"no_reply","reason":"没有可回的内容","needs_action":false}`},
	}}
	dm := NewDecisionMaker(&config.Config{}, provider)
	executor := &voiceRejectedExecutor{}
	processed := &platform.ProcessedMessage{
		OriginalMessage: platform.Message{ID: "m1", GroupID: "g1", SenderID: "u1"},
		Content:         "随便聊聊",
	}
	result, err := dm.PlanFC(processed, "", nil, "", "", executor,
		&tool.BuiltinToolContext{Voice: &types.VoiceRequest{}},
		ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}})
	if err != nil {
		t.Fatalf("PlanFC 返回错误: %v", err)
	}
	if result == nil || result.Decision == nil || result.Decision.ReplyNeeded {
		t.Fatalf("语音未真正接受时不应强制回复，实际 %+v", result)
	}
}

// 先成功调用一次 tool_search，下一轮才声称要发语音：仍必须按"本轮无 tool_call"兜住，
// 不能因为整场 toolCallCount 已经大于 0 就跳过。
func TestPlanFCIntentFallbackAfterSuccessfulToolSearch(t *testing.T) {
	search := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"先搜一下可用工具","needs_action":true}`,
		ToolCalls: []llm.ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: llm.ToolCallFunction{Name: "tool_search", Arguments: `{"query":"voice"}`},
		}},
	}
	claims := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"前面搜到了，我现在用语音回","needs_action":true}`,
	}
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"已按语音方式回答","needs_action":false}`,
	}
	result, executor := runIntentFallback(t, search, claims, claims, final)

	if len(executor.calls) != 2 || executor.calls[0] != "tool_search" || executor.calls[1] != "send_voice" {
		t.Fatalf("应先执行 tool_search，再兜底执行 send_voice，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("语音被接受后必须强制回复，实际 %+v", result)
	}
}

// voiceCallIntent 否定识别：明确的否定句不能当成"要发语音"。
func TestVoiceCallIntentNegation(t *testing.T) {
	negated := []string{
		"不想发送语音",
		"不想发语音",
		"别发语音",
		"不要发语音",
		"不用语音",
		"我暂时不想用语音回",
	}
	for _, text := range negated {
		if voiceCallIntent(text) {
			t.Fatalf("否定句不应触发语音意图: %q", text)
		}
	}
	positive := []string{"我要发语音", "发送语音回复一下", "用语音说吧", `{"kind":"send_voice","needs_action":true}`}
	for _, text := range positive {
		if !voiceCallIntent(text) {
			t.Fatalf("肯定句应触发语音意图: %q", text)
		}
	}
}

// 复现 doubao 日志：模型把 send_voice 写进 kind 字段、零 tool_call，也必须走意图兜底。
func TestPlanFCIntentFallbackExecutesSendVoiceFromActionField(t *testing.T) {
	claims := &llm.ToolCallResponse{
		Content: `{"kind":"send_voice","reason":"回应月白清风的请求","needs_action":true}`,
	}
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"已按语音方式回应","needs_action":false}`,
	}
	result, executor := runIntentFallback(t, claims, claims, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("kind=send_voice 应补执行一次 send_voice，实际 calls=%v", executor.calls)
	}
	if len(executor.voiceLangs) != 1 || executor.voiceLangs[0] != "ja" {
		t.Fatalf("语音语言应从已启用语言推断为 ja，实际 %v", executor.voiceLangs)
	}
	if result == nil || result.Decision == nil || !result.Decision.DidAction {
		t.Fatalf("补执行成功后 DidAction 应为 true，实际 %+v", result)
	}
}

// 真实 needs_action=true：最多 1 次追问 + 1 次兜底执行，不得反复重试。
func TestPlanFCIntentFallbackAsksOnlyOnce(t *testing.T) {
	claims := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"我需要调用 send_voice 工具","needs_action":true}`,
	}
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"语音处理完毕","needs_action":false}`,
	}
	result, executor := runIntentFallback(t, claims, claims, claims, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("应只补执行一次 send_voice，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("最终仍应正常回复: %+v", result)
	}
}

// 用指定工具表跑一次 PlanFC，便于构造"可见/隐藏工具名写进 kind"的漂移场景。
func runPlanFCWithTools(t *testing.T, toolSet ToolSet, responses ...*llm.ToolCallResponse) (*types.LoopResult, *recordingToolExecutor) {
	t.Helper()
	return runPlanFCWithTTS(t, voiceTestTTSConfig(), toolSet, responses...)
}

// runPlanFCWithTTS 允许为单个用例指定 TTS 配置，验证语言/默认值确实来自配置。
func runPlanFCWithTTS(t *testing.T, tts config.TTSConfig, toolSet ToolSet, responses ...*llm.ToolCallResponse) (*types.LoopResult, *recordingToolExecutor) {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = config.Config{TTS: tts}
	t.Cleanup(func() { config.AppConfig = old })

	provider := &scriptedFCProvider{responses: responses}
	dm := NewDecisionMaker(&config.Config{}, provider)
	executor := &recordingToolExecutor{}
	processed := &platform.ProcessedMessage{
		OriginalMessage: platform.Message{ID: "m1", GroupID: "g1", SenderID: "u1"},
		Content:         "用语音打个招呼",
	}
	result, err := dm.PlanFC(processed, "", nil, "", "", executor, &tool.BuiltinToolContext{Voice: &types.VoiceRequest{}}, toolSet)
	if err != nil {
		t.Fatalf("PlanFC 返回错误: %v", err)
	}
	return result, executor
}

// ① action 是可见工具名：应转成一次隐式工具调用并真正执行，而不是按 no_reply 静默丢弃。
func TestPlanFCActionToolNameBecomesImplicitToolCall(t *testing.T) {
	drift := &llm.ToolCallResponse{
		Content: `{"kind":"send_voice","parameters":{"language":"ja"}}`,
	}
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"已用语音打招呼","needs_action":false}`,
	}
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}}
	result, executor := runPlanFCWithTools(t, toolSet, drift, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("action 为可见工具名时应转成工具调用并执行，实际 calls=%v", executor.calls)
	}
	if len(executor.voiceLangs) != 1 || executor.voiceLangs[0] != "ja" {
		t.Fatalf("parameters 应透传为工具参数，实际 %v", executor.voiceLangs)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded || !result.Decision.DidAction {
		t.Fatalf("执行语音后应正常回复且 DidAction=true: %+v", result)
	}
}

// ② 未知且不是工具名的 action：重问一次仍非法则降级为普通回复，绝不能整轮静默。
func TestPlanFCUnknownActionDoesNotStaySilent(t *testing.T) {
	bad := &llm.ToolCallResponse{Content: `{"kind":"sing","reason":"想唱首歌"}`}
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}}
	result, executor := runPlanFCWithTools(t, toolSet, bad, bad)

	if len(executor.calls) != 0 {
		t.Fatalf("未知 kind 不应猜工具执行，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("未知 kind 降级后必须回复（不能静默）: %+v", result)
	}
	found := false
	for _, a := range result.Decision.Actions {
		if a == "reply" {
			found = true
		}
	}
	if !found {
		t.Fatalf("降级回复应带 reply 动作，实际 actions=%v", result.Decision.Actions)
	}
}

// ③ 隐藏工具名写进 kind：不能直接执行；映射不到可见域入口时按未知处理（不报错、不静默）。
func TestPlanFCActionHiddenToolNameNotExecuted(t *testing.T) {
	hidden := &llm.ToolCallResponse{
		Content: `{"kind":"web_search","parameters":{"query":"今天天气"}}`,
	}
	toolSet := ToolSet{
		Visible: []config.ToolDefData{{Name: "send_voice"}},
		All:     []config.ToolDefData{{Name: "send_voice"}, {Name: "web_search"}},
	}
	result, executor := runPlanFCWithTools(t, toolSet, hidden, hidden)

	if len(executor.calls) != 0 {
		t.Fatalf("隐藏工具不应被直接执行，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("隐藏工具名应按未知处理并降级回复: %+v", result)
	}
}

// ④ 正常 reply / no_reply 不受容错逻辑影响。
func TestParseFinalActionKnownActionsUnchanged(t *testing.T) {
	actions, _, _, _, replyNeeded, _ := parseFinalAction(`{"kind":"no_reply","reason":"只是表情包"}`)
	if replyNeeded || len(actions) != 0 {
		t.Fatalf("no_reply 应保持不回复，got replyNeeded=%v actions=%v", replyNeeded, actions)
	}
	if finalActionUnknown(`{"kind":"no_reply","reason":"只是表情包"}`) {
		t.Fatal("no_reply 不应被判定为未知 kind")
	}

	actions, _, _, _, replyNeeded, _ = parseFinalAction(`{"kind":"reply","reason":"接一句"}`)
	if !replyNeeded || len(actions) != 1 || actions[0] != "reply" {
		t.Fatalf("reply 应保持回复，got replyNeeded=%v actions=%v", replyNeeded, actions)
	}
	if finalActionUnknown(`{"kind":"reply","reason":"接一句"}`) {
		t.Fatal("reply 不应被判定为未知 kind")
	}
}

// ⑤ 参数齐全时按模型给的语言执行，不能被配置默认值覆盖。
func TestPlanFCActionToolCallKeepsModelLanguage(t *testing.T) {
	tts := config.TTSConfig{
		Enabled:         true,
		DefaultLanguage: "zh",
		VoiceMap: map[string]config.TTSVoiceBinding{
			"zh": {Voice: "zh_neutral", Enabled: true},
			"ja": {Voice: "ja_neutral", Enabled: true},
		},
	}
	toolSet := ToolSet{Visible: []config.ToolDefData{{
		Name: "send_voice",
		Parameters: []config.ToolParamData{{
			Name: "language", Type: "string", Required: true, Enum: []string{"zh", "ja"},
		}},
	}}}
	drift := &llm.ToolCallResponse{Content: `{"kind":"send_voice","parameters":{"language":"ja"}}`}
	final := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"已用日语打招呼","needs_action":false}`}
	_, executor := runPlanFCWithTTS(t, tts, toolSet, drift, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("参数齐全时应执行，实际 calls=%v", executor.calls)
	}
	if len(executor.voiceLangs) != 1 || executor.voiceLangs[0] != "ja" {
		t.Fatalf("语言应来自模型参数 ja，而不是配置默认 zh，实际 %v", executor.voiceLangs)
	}
}

// ⑥ 参数写在扁平顶层也能完整取出。
func TestPlanFCActionFlatArgumentParsed(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{
		Name:       "search_text",
		Parameters: []config.ToolParamData{{Name: "query", Type: "string", Required: true}},
	}}}
	drift := &llm.ToolCallResponse{Content: `{"kind":"search_text","query":"今天天气"}`}
	final := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"已查到","needs_action":false}`}
	_, executor := runPlanFCWithTools(t, toolSet, drift, final)

	if len(executor.calls) != 1 || executor.calls[0] != "search_text" {
		t.Fatalf("扁平参数应能执行工具，实际 calls=%v", executor.calls)
	}
	if got, _ := executor.args[0]["query"].(string); got != "今天天气" {
		t.Fatalf("扁平 query 应完整透传，实际 args=%v", executor.args[0])
	}
}

// ⑦ arguments 是字符串形式的 JSON 时二次解析。
func TestPlanFCActionStringJSONArgumentsParsed(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{
		Name:       "search_text",
		Parameters: []config.ToolParamData{{Name: "query", Type: "string", Required: true}},
	}}}
	drift := &llm.ToolCallResponse{Content: `{"kind":"search_text","arguments":"{\"query\":\"今天天气\"}"}`}
	final := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"已查到","needs_action":false}`}
	_, executor := runPlanFCWithTools(t, toolSet, drift, final)

	if len(executor.calls) != 1 || executor.calls[0] != "search_text" {
		t.Fatalf("字符串 JSON 参数应能执行工具，实际 calls=%v", executor.calls)
	}
	if got, _ := executor.args[0]["query"].(string); got != "今天天气" {
		t.Fatalf("字符串 JSON 解析后 query 应完整，实际 args=%v", executor.args[0])
	}
}

func runPlanFCWithToolsRecorder(t *testing.T, toolSet ToolSet, responses ...*llm.ToolCallResponse) (*recordingToolExecutor, *scriptedFCProvider) {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = config.Config{TTS: voiceTestTTSConfig()}
	t.Cleanup(func() { config.AppConfig = old })

	provider := &scriptedFCProvider{responses: responses}
	dm := NewDecisionMaker(&config.Config{}, provider)
	executor := &recordingToolExecutor{}
	processed := &platform.ProcessedMessage{
		OriginalMessage: platform.Message{ID: "m1", GroupID: "g1", SenderID: "u1"},
		Content:         "处理一下",
	}
	if _, err := dm.PlanFC(processed, "", nil, "", "", executor, &tool.BuiltinToolContext{Voice: &types.VoiceRequest{}}, toolSet); err != nil {
		t.Fatalf("PlanFC 返回错误: %v", err)
	}
	return executor, provider
}

// ⑪ 发现后的工具必须同步进本轮可见快照，JSON 动作才能解析。
func TestPlanFCJsonActionResolvableAfterVisibleSync(t *testing.T) {
	relayDef := config.ToolDefData{Name: "relay_task", Description: "定时任务", Visibility: "deferred",
		Parameters: []config.ToolParamData{{Name: "content", Type: "string"}}}
	toolSet := ToolSet{All: []config.ToolDefData{relayDef}}

	if _, ok := resolveActionToolTarget("relay_task", toolSet); ok {
		t.Fatal("同步前不应把 deferred 工具当成可见工具")
	}
	toolSet.Visible = mergeVisibleToolDefs(toolSet.Visible, []config.ToolDefData{relayDef})
	tc, detail, ok := implicitToolCallFromAction(`{"kind":"relay_task","content":"明天九点提醒"}`, toolSet, 0, nil)
	if !ok || tc.Function.Name != "relay_task" {
		t.Fatalf("同步后发现类工具的 JSON 动作应可解析，ok=%v detail=%s", ok, detail)
	}
}

// ⑫ 缺必填时把具体原因回灌模型一次，且不执行。
func TestPlanFCJsonActionMissingRequiredFeedbackAndNotExecuted(t *testing.T) {
	webDef := config.ToolDefData{Name: "web_search", Parameters: []config.ToolParamData{
		{Name: "query", Type: "string", Required: true},
	}}
	toolSet := ToolSet{Visible: []config.ToolDefData{webDef}, All: []config.ToolDefData{webDef}}
	drift := &llm.ToolCallResponse{Content: `{"kind":"web_search","reason":"想搜一下"}`}
	final := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"没有查到","needs_action":false}`}
	executor, provider := runPlanFCWithToolsRecorder(t, toolSet, drift, final)

	if len(executor.calls) != 0 {
		t.Fatalf("缺 query 不应执行，实际 calls=%v", executor.calls)
	}
	if len(provider.seen) < 2 {
		t.Fatalf("应发生二次请求，实际请求次数=%d", len(provider.seen))
	}
	last := provider.seen[1]
	if len(last) == 0 {
		t.Fatal("二次请求没有消息")
	}
	got := last[len(last)-1].Content
	if !strings.Contains(got, "这次动作没有执行") || !strings.Contains(got, "query") {
		t.Fatalf("回灌消息应包含失败原因和缺失字段，实际=%q", got)
	}
	if strings.Contains(got, "不要再声称调用") {
		t.Fatalf("回灌消息不应再出现放弃式文案，实际=%q", got)
	}
}

// ⑬ 原生 tool_call 与 JSON 动作同轮出现：只执行原生调用，不双执行。
func TestPlanFCPrimaryNativeWinsOverJsonAction(t *testing.T) {
	toolSet := ToolSet{
		Visible: []config.ToolDefData{
			{Name: "send_emoji", Parameters: []config.ToolParamData{{Name: "emotion", Type: "string", Required: true}}},
			{Name: "send_voice", Parameters: []config.ToolParamData{{Name: "language", Type: "string", Required: true}}},
		},
	}
	both := &llm.ToolCallResponse{
		Content: `{"kind":"send_voice","parameters":{"language":"ja"}}`,
		ToolCalls: []llm.ToolCall{{
			ID: "call_1", Type: "function",
			Function: llm.ToolCallFunction{Name: "send_emoji", Arguments: `{"emotion":"开心"}`},
		}},
	}
	final := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"已表态","needs_action":false}`}
	_, executor := runPlanFCWithTools(t, toolSet, both, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_emoji" {
		t.Fatalf("同轮原生+JSON 只能执行原生一次，实际 calls=%v", executor.calls)
	}
}

// ⑭ 提示词只剩一套工具调用契约：要动手就给原生 tool call，不宣传 JSON 动作兜底。
func TestDecisionPromptHasSingleToolContract(t *testing.T) {
	dm := NewDecisionMaker(&config.Config{}, &scriptedFCProvider{})
	prompt := dm.buildDecisionUserFCFor("", ToolSet{}, "")
	if strings.Contains(prompt, "不要再声称调用") {
		t.Fatal("不应保留“不要再声称调用”的放弃式文案")
	}
	if strings.Contains(prompt, "不要把工具名写进 kind") {
		t.Fatal("不应保留“不要把工具名写进 kind”的互斥文案")
	}
	// 兜底路径不对外宣传：提示词里不能出现"写 JSON 动作"的引导。
	for _, banned := range []string{"JSON 动作", `"kind":"<真实工具名>"`, `"parameters"`} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("提示词不应宣传 JSON 动作兜底，出现 %q\n实际=%q", banned, prompt)
		}
	}
	if !strings.Contains(prompt, "原生 tool call") || !strings.Contains(prompt, "等于没做") {
		t.Fatalf("提示词仍须强调“必须真的调用工具、只说不做等于没做”，实际=%q", prompt)
	}
}

// ⑧ 缺必填参数：不执行，走"重问一次 → 降级回复"，不能补空串凑合。
func TestPlanFCActionMissingRequiredNotExecuted(t *testing.T) {
	toolSet := ToolSet{Visible: []config.ToolDefData{{
		Name:       "search_text",
		Parameters: []config.ToolParamData{{Name: "query", Type: "string", Required: true}},
	}}}
	drift := &llm.ToolCallResponse{Content: `{"kind":"search_text","reason":"想搜一下"}`}
	result, executor := runPlanFCWithTools(t, toolSet, drift, drift)

	if len(executor.calls) != 0 {
		t.Fatalf("缺必填 query 不应执行，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("缺参数应降级为普通回复，实际 %+v", result)
	}
}

// ⑨ 没给 language 时补齐的是配置里的默认语言，不是硬编码的 ja。
func TestPlanFCActionUsesConfiguredDefaultLanguage(t *testing.T) {
	tts := config.TTSConfig{
		Enabled:         true,
		DefaultLanguage: "zh",
		VoiceMap: map[string]config.TTSVoiceBinding{
			"zh": {Voice: "zh_neutral", Enabled: true},
		},
	}
	toolSet := ToolSet{Visible: []config.ToolDefData{{
		Name: "send_voice",
		Parameters: []config.ToolParamData{{
			Name: "language", Type: "string", Required: true, Enum: []string{"zh"},
		}},
	}}}
	drift := &llm.ToolCallResponse{Content: `{"kind":"send_voice","reason":"用语音打招呼"}`}
	final := &llm.ToolCallResponse{Content: `{"kind":"reply","reason":"已发语音","needs_action":false}`}
	_, executor := runPlanFCWithTTS(t, tts, toolSet, drift, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("应补齐配置默认语言并执行，实际 calls=%v", executor.calls)
	}
	if len(executor.voiceLangs) != 1 || executor.voiceLangs[0] != "zh" {
		t.Fatalf("补齐语言应为配置值 zh，实际 %v", executor.voiceLangs)
	}
}

// ⑫ needs_action=true 却 kind=reply：自相矛盾，判无效并重问一次，不直接放行。
func TestPlanFCNeedsActionWithReplyIsRejected(t *testing.T) {
	contradiction := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"回应一下对方","needs_action":true}`,
	}
	consistent := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"接一句话就行","needs_action":false}`,
	}
	executor, provider := runPlanFCWithToolsRecorder(t, ToolSet{}, contradiction, consistent)

	if got := len(provider.seen); got != 2 {
		t.Fatalf("矛盾决策应被重问一次（2 次调用），实际 %d", got)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("矛盾决策不应触发任何工具调用，实际 %v", executor.calls)
	}
	if msgs := provider.seen[1]; len(msgs) == 0 || !strings.Contains(msgs[len(msgs)-1].Content, "自相矛盾") {
		t.Fatalf("第二次请求应带上自相矛盾的追问，实际 %+v", provider.seen[1])
	}
}

// ⑬ needs_action=false + kind=reply 正常放行，不额外追问。
func TestPlanFCNeedsActionFalseWithReplyPasses(t *testing.T) {
	resp := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"接一句话就行","needs_action":false}`,
	}
	_, provider := runPlanFCWithToolsRecorder(t, ToolSet{}, resp)
	if got := len(provider.seen); got != 1 {
		t.Fatalf("needs_action=false + reply 应一次放行，实际 %d 次调用", got)
	}
}

// ⑭ 重问后仍矛盾：不再无限追问，按 kind 放行（needs_action 视为未兑现）。
func TestPlanFCNeedsActionWithReplyDoesNotLoop(t *testing.T) {
	same := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"回应一下对方","needs_action":true}`,
	}
	_, provider := runPlanFCWithToolsRecorder(t, ToolSet{}, same, same, same)
	if got := len(provider.seen); got > 3 {
		t.Fatalf("同一矛盾最多追问一次，实际 %d 次调用", got)
	}
}

// ⑩ 没有任何启用语言：send_voice 不被转成工具调用，且原因里点名缺 language。
func TestPlanFCActionNoLanguageConfiguredNotExecuted(t *testing.T) {
	old := config.AppConfig
	config.AppConfig = config.Config{TTS: config.TTSConfig{
		Enabled: true, DefaultLanguage: "", VoiceMap: map[string]config.TTSVoiceBinding{},
	}}
	t.Cleanup(func() { config.AppConfig = old })

	toolSet := ToolSet{Visible: []config.ToolDefData{{
		Name: "send_voice",
		Parameters: []config.ToolParamData{{
			Name: "language", Type: "string", Required: true,
		}},
	}}}
	msg := &platform.ProcessedMessage{Content: "用语音打招呼"}
	_, detail, ok := implicitToolCallFromAction(`{"kind":"send_voice","reason":"用语音打招呼"}`, toolSet, 1, msg)
	if ok {
		t.Fatalf("无可用语言时不应硬塞语言执行，detail=%s", detail)
	}
	if !strings.Contains(detail, "language") {
		t.Fatalf("原因应点名缺失字段 language，实际 detail=%q", detail)
	}
}

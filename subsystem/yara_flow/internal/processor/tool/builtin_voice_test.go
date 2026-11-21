package tool

import (
	"strings"
	"testing"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/tts"
)

// newBareBuiltinRegistry 构造一个空壳注册表（只用于直接测处理器/注册函数）。
func newBareBuiltinRegistry() *BuiltinToolRegistry {
	return &BuiltinToolRegistry{
		handlers: make(map[string]BuiltinToolHandler),
		registry: agentcore.NewRegistry(),
	}
}

func withVoiceConfig(t *testing.T, bindings map[string]config.TTSVoiceBinding, voices []tts.VoiceProfile) {
	t.Helper()
	prevMap := config.AppConfig.TTS.VoiceMap
	prevEnabled := config.AppConfig.TTS.Enabled
	prevVoices := tts.DefaultVoices()
	config.AppConfig.TTS.Enabled = true
	config.AppConfig.TTS.VoiceMap = bindings
	tts.SetDefaultVoices(voices)
	t.Cleanup(func() {
		config.AppConfig.TTS.Enabled = prevEnabled
		config.AppConfig.TTS.VoiceMap = prevMap
		tts.SetDefaultVoices(prevVoices)
	})
}

// 描述应鼓励轻松场景主动用语音，但不能退回命令式措辞（"必须""一定要"）。
func TestSendVoiceDefinitionPromotesPlayfulScenes(t *testing.T) {
	withVoiceConfig(t,
		map[string]config.TTSVoiceBinding{"ja": {Voice: "ja_voice", Enabled: true}},
		[]tts.VoiceProfile{{Name: "ja_voice", Language: "ja"}},
	)
	def := voiceToolDef("send_voice")
	for _, want := range []string{"打趣", "开玩笑", "撒娇", "情绪化", "可以主动用", "不能引用消息", "@ 人"} {
		if !strings.Contains(def.Description, want) {
			t.Fatalf("description 缺少 %q: %q", want, def.Description)
		}
	}
	for _, banned := range []string{"必须", "一定要", "算没完成", "必须先调用"} {
		if strings.Contains(def.Description, banned) {
			t.Fatalf("description 不应含强制措辞 %q: %q", banned, def.Description)
		}
	}
}

func TestSendVoiceToolRecordsLanguageIntent(t *testing.T) {
	withVoiceConfig(t,
		map[string]config.TTSVoiceBinding{"ja": {Voice: "ja_voice", Enabled: true}},
		[]tts.VoiceProfile{{Name: "ja_voice", Language: "ja"}},
	)
	registry := newBareBuiltinRegistry()
	ctx := &BuiltinToolContext{Voice: &types.VoiceRequest{}}
	result, err := registry.handleSendVoice(map[string]any{"language": "ja"}, ctx)
	if err != nil {
		t.Fatalf("handleSendVoice: %v", err)
	}
	if !strings.Contains(result, "语音") || !strings.Contains(result, "日语") {
		t.Fatalf("confirmation = %q", result)
	}
	// 工具结果只说已发生的事实：字数上限属于提示词，不能出现在结果里，
	// 否则回灌给回复器后容易被当成台词或指令念出来。
	for _, banned := range []string{"请", "必须", "上限", "控制在", "不超过", "一到两句"} {
		if strings.Contains(result, banned) {
			t.Fatalf("工具结果不应含指令/规则措辞 %q: %q", banned, result)
		}
	}
	if !ctx.Voice.Requested || ctx.Voice.Language != "ja" || ctx.Voice.Voice != "ja_voice" {
		t.Fatalf("intent = %+v", ctx.Voice)
	}
}

func TestSendVoiceToolRejectsUnconfiguredLanguage(t *testing.T) {
	withVoiceConfig(t,
		map[string]config.TTSVoiceBinding{"ja": {Voice: "ja_voice", Enabled: true}},
		[]tts.VoiceProfile{{Name: "ja_voice", Language: "ja"}},
	)
	registry := newBareBuiltinRegistry()
	ctx := &BuiltinToolContext{Voice: &types.VoiceRequest{}}
	result, err := registry.handleSendVoice(map[string]any{"language": "zh"}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "可用语言") || !strings.Contains(result, "日语") {
		t.Fatalf("message = %q", result)
	}
	if ctx.Voice.Requested {
		t.Fatalf("unexpected intent = %+v", ctx.Voice)
	}
}

func TestSendVoiceToolRequiresContext(t *testing.T) {
	registry := newBareBuiltinRegistry()
	if _, err := registry.handleSendVoice(map[string]any{"language": "ja"}, nil); err == nil {
		t.Fatal("nil context should fail")
	}
}

func TestSendVoiceDefinitionFollowsEnabledLanguages(t *testing.T) {
	withVoiceConfig(t,
		map[string]config.TTSVoiceBinding{"ja": {Voice: "ja_voice", Enabled: true}},
		[]tts.VoiceProfile{{Name: "ja_voice", Language: "ja"}},
	)
	registry := newBareBuiltinRegistry()
	registry.registerSendVoice()
	defs := registry.GetToolDefinitions()
	var found *config.ToolDefData
	for i := range defs {
		if defs[i].Name == "send_voice" {
			found = &defs[i]
		}
	}
	if found == nil {
		t.Fatal("send_voice should be visible when a language is enabled")
	}
	if len(found.Parameters) != 1 || found.Parameters[0].Name != "language" {
		t.Fatalf("parameters = %+v", found.Parameters)
	}
	if len(found.Parameters[0].Enum) != 1 || found.Parameters[0].Enum[0] != "ja" {
		t.Fatalf("enum = %+v", found.Parameters[0].Enum)
	}
	if !strings.Contains(found.Description, "日语") || strings.Contains(found.Description, "音色") {
		t.Fatalf("description = %q", found.Description)
	}
	if !strings.Contains(found.Description, "不必等用户明确要求") ||
		!strings.Contains(found.Description, "适合") ||
		!strings.Contains(found.Description, "不适合") ||
		strings.Contains(found.Description, "仅当用户要求") {
		t.Fatalf("description 应说明可主动使用的场景: %q", found.Description)
	}

	withVoiceConfig(t, map[string]config.TTSVoiceBinding{"ja": {Voice: "ja_voice", Enabled: false}}, nil)
	defs = registry.GetToolDefinitions()
	for _, def := range defs {
		if def.Name == "send_voice" {
			t.Fatal("send_voice must be hidden when no language is enabled")
		}
	}
}

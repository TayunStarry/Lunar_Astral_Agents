package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeModels(t *testing.T, raw string) (*File, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoadModelsYAML(t *testing.T) {
	raw := `models:
  - id: gemma-4-12b
    kind: vlm
    model: ./local_data/models/primary_reasoning/a.gguf
    mmproj: ./local_data/models/primary_reasoning/mm.gguf
    ctx: 20480
    kv_cache: {k: q8_0, v: q8_0}
  - id: priori-routing-tool
    kind: tool
    model: ./local_data/models/priori_routing_tool/tool.gguf

mapping:
  primary_reasoning: gemma-4-12b
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(f.Models) != 2 {
		t.Fatalf("物理模型数量 = %d, want 2", len(f.Models))
	}
	if got := len(f.ActiveModels()); got != 2 {
		t.Fatalf("可装载模型数量 = %d, want 2", got)
	}
	vlm, ok := f.Find("primary_reasoning")
	if !ok {
		t.Fatal("未找到 primary_reasoning")
	}
	if vlm.Slot != SlotGPUGenerate || vlm.NGL != 99 {
		t.Fatalf("GPU 槽位默认值不符合预期: slot=%s ngl=%d", vlm.Slot, vlm.NGL)
	}
	if vlm.Base != "gemma-4-12b" || vlm.ID != "primary_reasoning" {
		t.Fatalf("用途绑定身份错误: id=%s base=%s", vlm.ID, vlm.Base)
	}
	tool, _ := f.Find("priori-routing-tool")
	if tool.Slot != SlotCPUTool || BackendForSlot(tool.Slot) != BackendCPU || tool.NGL != 0 {
		t.Fatalf("工具模型应强制 CPU: %+v", tool)
	}
}

// TestRoleOverrides 用途表里的策略覆盖只作用于该用途，不污染物理模型。
func TestRoleOverrides(t *testing.T) {
	raw := `models:
  - id: gemma-4-12b
    kind: vlm
    model: ./g.gguf
  - id: qwen-3-0.6b
    kind: llm
    model: ./l.gguf

mapping:
  primary_reasoning:
    model: gemma-4-12b
    kv_cache_hot_agents_top_k: 3
    kv_cache_hot_agents: [a, b]
    idle_unload_seconds: 600
  auxiliary: qwen-3-0.6b
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	primary, ok := f.Find("primary_reasoning")
	if !ok {
		t.Fatal("未找到 primary_reasoning")
	}
	if primary.KVCacheHotAgentsTopK != 3 || len(primary.KVCacheHotAgents) != 2 {
		t.Fatalf("用途级热点名单未生效: %+v", primary.KVCacheHotAgents)
	}
	if primary.IdleUnloadSeconds != 600 {
		t.Fatalf("用途级 idle_unload_seconds 未生效: %d", primary.IdleUnloadSeconds)
	}
	// 物理模型本身不受用途覆盖影响（按物理 id 取到的仍是它自己那条）。
	if _, ok := f.Find("gemma-4-12b"); !ok {
		t.Fatal("物理模型应可按 id 直接取到")
	}
}

// TestLoadTTSEffectDefaults 语音合成的效果默认值跟着模型条目走。
func TestLoadTTSEffectDefaults(t *testing.T) {
	raw := `models:
  - id: omnivoice-base
    kind: tts
    engine: omnivoice
    model: ./local_data/models/speech_generation/base.gguf
    codec: ./local_data/models/speech_generation/codec.gguf
    language: zh
    instruct: 女声，温柔
    ref_text: 参考音频的转写
    seed: 12345
    disable_postproc: true

mapping:
  voice_fallback: omnivoice-base
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	tts, ok := f.DefaultTTSModel()
	if !ok {
		t.Fatal("未解析出默认语音模型")
	}
	if tts.Language != "zh" || tts.Instruct != "女声，温柔" || tts.RefText != "参考音频的转写" {
		t.Fatalf("语音效果默认值解析错误: %+v", tts)
	}
	if tts.Seed != 12345 || !tts.DisablePostproc {
		t.Fatalf("种子与后处理开关解析错误: seed=%d disable_postproc=%v", tts.Seed, tts.DisablePostproc)
	}
}

func TestTTSPolicyDefaultsAndValidation(t *testing.T) {
	policy, err := NormalizeTTSPolicy(TTSPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if policy != DefaultTTSPolicy() {
		t.Fatalf("空配置应补默认值: %+v", policy)
	}
	if _, err := NormalizeTTSPolicy(TTSPolicy{MaxChunkRunes: -1}); err == nil {
		t.Fatal("负数段长上限应被拒绝")
	}

	path := filepath.Join(t.TempDir(), "models.yaml")
	raw := []byte("tts:\n  split_threshold_runes: 321\n  max_chunk_runes: 123\n  chunk_timeout_seconds: 45\n")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadTTSPolicy(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SplitThresholdRunes != 321 || loaded.MaxChunkRunes != 123 || loaded.ChunkTimeoutSeconds != 45 {
		t.Fatalf("TTS 策略解析错误: %+v", loaded)
	}
}

func TestLoadModelsYAMLIncludesTTSPolicy(t *testing.T) {
	raw := `models:
  - id: qwen-tts-test
    kind: tts
    engine: qwen
    model: ./tts.gguf

tts:
  split_threshold_runes: 180
  max_chunk_runes: 90
  chunk_timeout_seconds: 60

mapping:
  voice_cloning: qwen-tts-test
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if f.TTS.SplitThresholdRunes != 180 || f.TTS.MaxChunkRunes != 90 || f.TTS.ChunkTimeoutSeconds != 60 {
		t.Fatalf("File.TTS 未解析: %+v", f.TTS)
	}
}

func TestLoadRejectsDuplicateID(t *testing.T) {
	raw := `models:
  - id: a
    kind: llm
    model: ./a.gguf
  - id: a
    kind: llm
    model: ./b.gguf

mapping:
  primary_reasoning: a
`
	if _, err := writeModels(t, raw); err == nil {
		t.Fatal("重复 id 应当报错")
	}
}

// TestMappingErrors 用途表本身的错误必须在加载期报出来。
func TestMappingErrors(t *testing.T) {
	base := `models:
  - id: gemma-4-12b
    kind: vlm
    model: ./g.gguf
  - id: qwen-tts-3
    kind: tts
    engine: qwen
    model: ./tts.gguf
`
	cases := map[string]string{
		"缺少 mapping": base,
		"指向不存在的模型": base + `
mapping:
  primary_reasoning: missing
`,
		"用途与类型不符": base + `
mapping:
  primary_reasoning: qwen-tts-3
`,
		"用途重复": base + `
mapping:
  primary_reasoning: gemma-4-12b
  primary_reasoning: gemma-4-12b
`,
	}
	for name, raw := range cases {
		if _, err := writeModels(t, raw); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}

// TestModelIDStyle 物理模型 id 必须符合 mapping 表里的命名风格。
func TestModelIDStyle(t *testing.T) {
	raw := `models:
  - id: Qwen4_35B
    kind: llm
    model: ./a.gguf

mapping:
  primary_reasoning: Qwen4_35B
`
	if _, err := writeModels(t, raw); err == nil {
		t.Fatal("不合规的模型 id 应当报错")
	}
}

// TestSpeechRoles 语音占三个用途键：克隆、音色设计、备用克隆引擎各绑定一个模型，
// 解析按引擎名落到对应用途，三个用途条目都可装载。
func TestSpeechRoles(t *testing.T) {
	raw := `models:
  - id: qwen-tts-3-0.6b
    kind: tts
    engine: qwen
    model: ./local_data/models/speech_generation/clone.gguf
  - id: qwen-tts-3-1.7b-voicedesign
    kind: tts
    engine: qwen
    voice_design: true
    model: ./local_data/models/speech_generation/design.gguf
  - id: omnivoice-base
    kind: tts
    engine: omnivoice
    model: ./local_data/models/speech_generation/base.gguf
    codec: ./local_data/models/speech_generation/codec.gguf

mapping:
  voice_cloning: qwen-tts-3-0.6b
  voice_design: qwen-tts-3-1.7b-voicedesign
  voice_fallback: omnivoice-base
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	names := map[string]bool{}
	for _, name := range f.RoleNames() {
		names[name] = true
	}
	for _, name := range []string{RoleVoiceCloning, RoleVoiceDesign, RoleVoiceFallback} {
		if !names[name] {
			t.Fatalf("缺少语音用途键 %s: %v", name, f.RoleNames())
		}
	}
	if m, ok := f.SpeechModel(EngineQwenTTS, false); !ok || m.ID != RoleVoiceCloning {
		t.Fatalf("克隆语音应取 voice_cloning 用途条目: %+v", m)
	}
	if m, ok := f.SpeechModel(EngineQwenTTS, true); !ok || m.ID != RoleVoiceDesign {
		t.Fatalf("音色设计应取 voice_design 用途条目: %+v", m)
	}
	if m, ok := f.SpeechModel(EngineOmniVoice, false); !ok || m.ID != RoleVoiceFallback {
		t.Fatalf("OmniVoice 应取 voice_fallback 用途条目: %+v", m)
	}
	active := map[string]bool{}
	for _, m := range f.ActiveModels() {
		active[m.ID] = true
	}
	for _, id := range []string{RoleVoiceCloning, RoleVoiceDesign, RoleVoiceFallback} {
		if !active[id] {
			t.Fatalf("%s 应可装载: %v", id, active)
		}
	}
}

// TestSpeechMappingErrors 语音用途绑错模型形态必须在加载期报出来，而不是运行期静默回退。
func TestSpeechMappingErrors(t *testing.T) {
	models := `models:
  - id: qwen-tts-3-0.6b
    kind: tts
    engine: qwen
    model: ./m/clone.gguf
  - id: qwen-tts-3-1.7b-voicedesign
    kind: tts
    engine: qwen
    voice_design: true
    model: ./m/design.gguf
  - id: omnivoice-base
    kind: tts
    engine: omnivoice
    model: ./m/base.gguf
    codec: ./m/codec.gguf
  - id: gemma-4-12b
    kind: vlm
    model: ./g.gguf
`
	cases := map[string]string{
		"音色设计用途指向非设计模型": models + `
mapping:
  voice_design: qwen-tts-3-0.6b
`,
		"备用用途指向 qwen 模型": models + `
mapping:
  voice_fallback: qwen-tts-3-1.7b-voicedesign
`,
		"克隆用途指向音色设计模型": models + `
mapping:
  voice_cloning: qwen-tts-3-1.7b-voicedesign
`,
		"语音用途指向非 tts 模型": models + `
mapping:
  voice_cloning: gemma-4-12b
`,
	}
	for name, raw := range cases {
		if _, err := writeModels(t, raw); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}

// TestActiveModelsSkipsBoundPhysicalID 已绑定用途的物理 id 不再单独可装载，
// 避免同一份权重被装两遍。
func TestActiveModelsSkipsBoundPhysicalID(t *testing.T) {
	raw := `models:
  - id: gemma-4-12b
    kind: vlm
    model: ./g.gguf
  - id: ternary-bonsai-2.5-27b
    kind: vlm
    model: ./t.gguf

mapping:
  primary_reasoning: gemma-4-12b
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	got := map[string]bool{}
	for _, m := range f.ActiveModels() {
		got[m.ID] = true
	}
	if !got["primary_reasoning"] {
		t.Fatal("用途条目应出现在可装载名单")
	}
	if got["gemma-4-12b"] {
		t.Fatal("已绑定用途的物理 id 不应重复出现在可装载名单")
	}
	if !got["ternary-bonsai-2.5-27b"] {
		t.Fatal("未绑定的备用模型应按物理 id 可装载")
	}
}

// TestSamplingExplicitZero 显式写 0 的采样参数是用户意图，不能被默认值覆盖；未写的键仍补默认。
func TestSamplingExplicitZero(t *testing.T) {
	raw := `models:
  - id: explicit-zero
    kind: llm
    model: ./a.gguf
    sampling:
      temperature: 0
      top_k: 0
  - id: omitted
    kind: llm
    model: ./b.gguf

mapping:
  primary_reasoning: explicit-zero
  auxiliary: omitted
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	zero, _ := f.Find("explicit-zero")
	if zero.Sampling.Temperature != 0 || zero.Sampling.TopK != 0 {
		t.Fatalf("显式 0 被默认值覆盖: %+v", zero.Sampling)
	}
	if zero.Sampling.TopP != 0.95 || zero.Sampling.RepeatPenalty != 1.0 {
		t.Fatalf("未显式配置的键应补默认值: %+v", zero.Sampling)
	}
	omitted, _ := f.Find("auxiliary")
	if omitted.Sampling.Temperature != 0.7 || omitted.Sampling.TopK != 64 {
		t.Fatalf("省略 sampling 时应使用默认值: %+v", omitted.Sampling)
	}
}

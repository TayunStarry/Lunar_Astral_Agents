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
  - id: qwen-embedding-3-0.6b
    kind: embedding
    model: ./local_data/models/text_embedding/e.gguf
    embedding: true
  - id: qwen-asr-3-0.6b
    kind: asr
    model: ./local_data/models/audio_transcriber/asr.gguf
    mmproj: ./local_data/models/audio_transcriber/mm.gguf

mapping:
  primary_reasoning: gemma-4-12b
  text_embedding: qwen-embedding-3-0.6b
  audio_transcriber: qwen-asr-3-0.6b
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(f.Models) != 3 {
		t.Fatalf("物理模型数量 = %d, want 3", len(f.Models))
	}
	if got := len(f.ActiveModels()); got != 3 {
		t.Fatalf("可装载模型数量 = %d, want 3", got)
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
	emb, _ := f.Find("text_embedding")
	if emb.Slot != SlotCPUEmbed || emb.Backend != BackendCPU || emb.NGL != 0 {
		t.Fatalf("嵌入模型应强制 CPU: %+v", emb)
	}
	asr, _ := f.Find("audio_transcriber")
	if asr.Slot != SlotCPUASR || asr.NGL != 0 {
		t.Fatalf("ASR 模型应强制 CPU: %+v", asr)
	}
}

// TestRoleOverrides 用途表里的策略覆盖只作用于该用途，不污染物理模型。
func TestRoleOverrides(t *testing.T) {
	raw := `models:
  - id: gemma-4-12b
    kind: vlm
    model: ./g.gguf
    kv_prefix_cache_mb: 256
  - id: qwen-3-0.6b
    kind: llm
    model: ./l.gguf

mapping:
  primary_reasoning:
    model: gemma-4-12b
    kv_prefix_cache_mb: 4096
    kv_cache_hot_agents_top_k: 3
    kv_cache_hot_agents: [a, b]
    idle_unload_seconds: 600
  light_reasoning: qwen-3-0.6b
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	primary, ok := f.Find("primary_reasoning")
	if !ok {
		t.Fatal("未找到 primary_reasoning")
	}
	if primary.KVPrefixCacheMB == nil || *primary.KVPrefixCacheMB != 4096 {
		t.Fatalf("用途级 kv_prefix_cache_mb 未生效: %v", primary.KVPrefixCacheMB)
	}
	if primary.KVCacheHotAgentsTopK != 3 || len(primary.KVCacheHotAgents) != 2 {
		t.Fatalf("用途级热点名单未生效: %+v", primary.KVCacheHotAgents)
	}
	if primary.IdleUnloadSeconds != 600 {
		t.Fatalf("用途级 idle_unload_seconds 未生效: %d", primary.IdleUnloadSeconds)
	}
	// 物理模型本身不受用途覆盖影响（按物理 id 取到的仍是自己的值）。
	physical, ok := f.Find("gemma-4-12b")
	if !ok {
		t.Fatal("物理模型应可按 id 直接取到")
	}
	if physical.KVPrefixCacheMB == nil || *physical.KVPrefixCacheMB != 256 {
		t.Fatalf("物理模型的值被用途覆盖污染: %v", physical.KVPrefixCacheMB)
	}
	light, _ := f.Find("light_reasoning")
	if light.KVPrefixCacheMB == nil || *light.KVPrefixCacheMB != DefaultKVPrefixCacheMB {
		t.Fatalf("未覆盖的用途应沿用默认值: %v", light.KVPrefixCacheMB)
	}
}

// TestLoadTTSEffectDefaults 语音合成的效果默认值跟着模型条目走。
func TestLoadTTSEffectDefaults(t *testing.T) {
	raw := `models:
  - id: omnivoice-base
    kind: tts
    engine: omnivoice
    model_dir: ./local_data/models/speech_generation
    model: ./local_data/models/speech_generation/base.gguf
    codec: ./local_data/models/speech_generation/codec.gguf
    language: zh
    instruct: 女声，温柔
    ref_text: 参考音频的转写
    seed: 12345
    disable_postproc: true

mapping:
  speech_generation: omnivoice-base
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

func TestLoadRejectsDuplicateID(t *testing.T) {
	raw := `models:
  - id: a
    kind: llm
    model: ./a.gguf
  - id: a
    kind: llm
    model: ./b.gguf

mapping:
  light_reasoning: a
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
  - id: qwen-asr-3-0.6b
    kind: asr
    model: ./asr.gguf
`
	cases := map[string]string{
		"缺少 mapping": base,
		"指向不存在的模型": base + `
mapping:
  primary_reasoning: missing
`,
		"用途与类型不符": base + `
mapping:
  primary_reasoning: qwen-asr-3-0.6b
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
  light_reasoning: Qwen4_35B
`
	if _, err := writeModels(t, raw); err == nil {
		t.Fatal("不合规的模型 id 应当报错")
	}
}

// TestSpeechRoleSingleKey 语音只占 speech_generation 一个用途键：
// 默认取 model，音色设计与 OmniVoice 取同一用途条目的字段，且两个附加模型
// 仍可按物理 id 装载（不占用途名，也不被 ActiveModels 吞掉）。
func TestSpeechRoleSingleKey(t *testing.T) {
	raw := `models:
  - id: qwen-tts-3-0.6b
    kind: tts
    engine: qwen
    model_dir: ./local_data/models/speech_generation
    model: ./local_data/models/speech_generation/clone.gguf
  - id: qwen-tts-3-1.7b-voicedesign
    kind: tts
    engine: qwen
    voice_design: true
    model_dir: ./local_data/models/speech_generation
    model: ./local_data/models/speech_generation/design.gguf
  - id: omnivoice-base
    kind: tts
    engine: omnivoice
    model_dir: ./local_data/models/speech_generation
    model: ./local_data/models/speech_generation/base.gguf
    codec: ./local_data/models/speech_generation/codec.gguf

mapping:
  speech_generation:
    model: qwen-tts-3-0.6b
    voice_design_model: qwen-tts-3-1.7b-voicedesign
    omnivoice_model: omnivoice-base
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if names := f.RoleNames(); len(names) != 1 || names[0] != SpeechRole {
		t.Fatalf("语音只应有一个用途键: %v", names)
	}
	if m, ok := f.SpeechModel(EngineQwenTTS, false); !ok || m.ID != SpeechRole {
		t.Fatalf("默认语音应取 speech_generation 用途条目: %+v", m)
	}
	if m, ok := f.SpeechModel(EngineQwenTTS, true); !ok || m.ID != "qwen-tts-3-1.7b-voicedesign" {
		t.Fatalf("音色设计应取 voice_design_model: %+v", m)
	}
	if m, ok := f.SpeechModel(EngineOmniVoice, false); !ok || m.ID != "omnivoice-base" {
		t.Fatalf("OmniVoice 应取 omnivoice_model: %+v", m)
	}
	active := map[string]bool{}
	for _, m := range f.ActiveModels() {
		active[m.ID] = true
	}
	for _, id := range []string{SpeechRole, "qwen-tts-3-1.7b-voicedesign", "omnivoice-base"} {
		if !active[id] {
			t.Fatalf("%s 应可装载: %v", id, active)
		}
	}
}

// TestSpeechMappingErrors 语音字段写错必须在加载期报出来，而不是运行期静默回退。
func TestSpeechMappingErrors(t *testing.T) {
	models := `models:
  - id: qwen-tts-3-0.6b
    kind: tts
    engine: qwen
    model_dir: ./m
    model: ./m/clone.gguf
  - id: qwen-tts-3-1.7b-voicedesign
    kind: tts
    engine: qwen
    voice_design: true
    model_dir: ./m
    model: ./m/design.gguf
  - id: gemma-4-12b
    kind: vlm
    model: ./g.gguf
`
	cases := map[string]string{
		"音色设计字段指向非设计模型": models + `
mapping:
  speech_generation:
    model: qwen-tts-3-0.6b
    voice_design_model: qwen-tts-3-0.6b
`,
		"OmniVoice 字段指向 qwen 模型": models + `
mapping:
  speech_generation:
    model: qwen-tts-3-0.6b
    omnivoice_model: qwen-tts-3-1.7b-voicedesign
`,
		"语音字段挂在别的用途上": models + `
mapping:
  primary_reasoning:
    model: gemma-4-12b
    voice_design_model: qwen-tts-3-1.7b-voicedesign
`,
		"旧的拆分用途键已废弃": models + `
mapping:
  speech_generation: qwen-tts-3-0.6b
  speech_generation_design: qwen-tts-3-1.7b-voicedesign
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

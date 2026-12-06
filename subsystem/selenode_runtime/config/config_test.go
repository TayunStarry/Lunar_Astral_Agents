package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadModelsYAML(t *testing.T) {
	raw := `models:
  - id: primary_reasoning
    kind: vlm
    model: ./local_data/models/primary_reasoning/a.gguf
    mmproj: ./local_data/models/primary_reasoning/mm.gguf
    ctx: 20480
    kv_cache: {k: q8_0, v: q8_0}
  - id: text_embedding
    kind: embedding
    model: ./local_data/models/text_embedding/e.gguf
    embedding: true
  - id: audio_transcriber
    kind: asr
    model: ./local_data/models/audio_transcriber/asr.gguf
    mmproj: ./local_data/models/audio_transcriber/mm.gguf
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(f.Models) != 3 {
		t.Fatalf("模型数量 = %d, want 3", len(f.Models))
	}
	vlm, ok := f.Find("primary_reasoning")
	if !ok {
		t.Fatal("未找到 primary_reasoning")
	}
	if vlm.Slot != SlotGPUGenerate || vlm.NGL != 99 {
		t.Fatalf("GPU 槽位默认值不符合预期: slot=%s ngl=%d", vlm.Slot, vlm.NGL)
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

// TestLoadTTSEffectDefaults 语音合成的效果默认值跟着模型条目走。
func TestLoadTTSEffectDefaults(t *testing.T) {
	raw := `default_tts: tts_clone
models:
  - id: tts_clone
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
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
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
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("重复 id 应当报错")
	}
}

// TestOverrides 写 overrides 的条目用被指模型的参数：id 不变，来源仍可独立调用。
func TestOverrides(t *testing.T) {
	raw := `models:
  - id: primary_reasoning
    kind: vlm
    model: ./base.gguf
    mmproj: ./base-mm.gguf
    draft: ./base-draft.gguf
    ctx: 20480
    ngl: 99
    flash_attn: true
    kv_cache: {k: q8_0, v: q8_0}
    overrides: qwen4_35b_a3b
  - id: qwen4_35b_a3b
    kind: vlm
    model: ./qwen4.gguf
    mmproj: ./qwen4-mm.gguf
    draft: ""
    ctx: 32768
    ngl: 16
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	m, ok := f.Find("primary_reasoning")
	if !ok {
		t.Fatal("未找到 primary_reasoning")
	}
	if m.ID != "primary_reasoning" || m.Overrides != "qwen4_35b_a3b" {
		t.Fatalf("id/覆写来源错误: %+v", m)
	}
	if m.Model != "./qwen4.gguf" || m.MMProj != "./qwen4-mm.gguf" {
		t.Fatalf("来源的键未生效: %+v", m)
	}
	if m.Ctx != 32768 || m.NGL != 16 {
		t.Fatalf("来源的数值未生效: ctx=%d ngl=%d", m.Ctx, m.NGL)
	}
	if m.Kind != KindVLM || !m.FlashAttn {
		t.Fatalf("本条目独有的键应保留: kind=%s flash_attn=%v", m.Kind, m.FlashAttn)
	}
	if m.Draft != "" {
		t.Fatalf("来源显式写空串应清掉 draft: %q", m.Draft)
	}
	src, ok := f.Find("qwen4_35b_a3b")
	if !ok {
		t.Fatal("来源模型应仍可独立调用")
	}
	if src.Model != "./qwen4.gguf" || src.Overrides != "" {
		t.Fatalf("来源模型被改动: %+v", src)
	}
}

// TestOverridesOrderIndependent 来源写在前面也成立。
func TestOverridesOrderIndependent(t *testing.T) {
	raw := `models:
  - id: profile
    kind: vlm
    model: ./profile.gguf
    ctx: 32768
  - id: base
    kind: vlm
    model: ./base.gguf
    ctx: 8192
    overrides: profile
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	base, _ := f.Find("base")
	if base.Ctx != 32768 || base.Model != "./profile.gguf" || base.Kind != KindVLM {
		t.Fatalf("覆写未生效: %+v", base)
	}
}

func TestOverridesErrors(t *testing.T) {
	cases := map[string]string{
		"来源不存在": `models:
  - id: a
    kind: llm
    model: ./a.gguf
    overrides: missing
`,
		"以自己为来源": `models:
  - id: a
    kind: llm
    model: ./a.gguf
    overrides: a
`,
		"链式覆写": `models:
  - id: a
    kind: llm
    model: ./a.gguf
    overrides: b
  - id: b
    kind: llm
    model: ./b.gguf
    overrides: c
  - id: c
    kind: llm
    model: ./c.gguf
`,
	}
	for name, raw := range cases {
		path := filepath.Join(t.TempDir(), "models.yaml")
		if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}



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

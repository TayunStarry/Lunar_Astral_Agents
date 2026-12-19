package scheduler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

func TestParamsJSONForToolKind(t *testing.T) {
	raw := `models:
  - id: priori-routing-tool
    kind: tool
    model: ./local_data/models/priori_routing_tool/tool-0.8b.gguf
    mmproj: ./local_data/models/priori_routing_tool/mmproj.gguf
    audio_mmproj: ./local_data/models/audio_transcriber/mmproj-Qwen3-ASR-0.6B-Q8_0.gguf
    audio_adapter: ./local_data/models/priori_routing_tool/audio_adapter.gguf
    engram: ./local_data/models/priori_routing_tool/engram.bin
mapping:
  priori_routing: priori-routing-tool
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := hconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	model, ok := f.Find("priori_routing")
	if !ok {
		t.Fatal("未找到 priori_routing")
	}
	params, err := ParamsJSON(model)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(params), &got); err != nil {
		t.Fatal(err)
	}
	if got["kind"] != "text" {
		t.Fatalf("原生 kind = %v, want text", got["kind"])
	}
	if got["embedding"] != true {
		t.Fatalf("embedding = %v, want true", got["embedding"])
	}
	if got["backend"] != "cpu" {
		t.Fatalf("backend = %v, want cpu", got["backend"])
	}
	if got["ngl"].(float64) != 0 {
		t.Fatalf("ngl = %v, want 0", got["ngl"])
	}
	if got["audio_adapter_path"] == "" {
		t.Fatalf("audio_adapter_path 未下发: %v", got["audio_adapter_path"])
	}
	if got["audio_mmproj_path"] == "" || got["mmproj_path"] == "" {
		t.Fatalf("视觉/ASR mmproj 未同时下发: mmproj=%v audio_mmproj=%v", got["mmproj_path"], got["audio_mmproj_path"])
	}
	if _, ok := got["lora_adapters"]; ok {
		t.Fatalf("LoRA 已内嵌在 GGUF 中，调度参数不应再下发 lora_adapters: %v", got["lora_adapters"])
	}
}

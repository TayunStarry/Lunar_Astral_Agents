package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadToolModelReservesCPUToolSlot(t *testing.T) {
	raw := `models:
  - id: qwen-primary
    kind: vlm
    model: ./local_data/models/primary_reasoning/a.gguf
    mmproj: ./local_data/models/primary_reasoning/mm.gguf
  - id: priori-routing-tool
    kind: tool
    model: ./local_data/models/priori_routing_tool/tool-0.8b.gguf
    mmproj: ./local_data/models/priori_routing_tool/mmproj.gguf
    audio_mmproj: ./local_data/models/audio_transcriber/mmproj-Qwen3-ASR-0.6B-Q8_0.gguf
    audio_adapter: ./local_data/models/priori_routing_tool/audio_adapter.gguf
    engram: ./local_data/models/priori_routing_tool/engram.bin
mapping:
  primary_reasoning: qwen-primary
  priori_routing: priori-routing-tool
`
	f, err := writeModels(t, raw)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	tool, ok := f.Find(RolePrioriRouting)
	if !ok {
		t.Fatal("未找到 priori_routing")
	}
	if tool.Kind != KindTool {
		t.Fatalf("kind = %s, want %s", tool.Kind, KindTool)
	}
	if tool.Slot != SlotCPUTool {
		t.Fatalf("tool 模型应占用专用 CPU 槽位 %s，实得 %s", SlotCPUTool, tool.Slot)
	}
	if tool.NGL != 0 {
		t.Fatalf("tool 模型 ngl 必须为 0，实得 %d", tool.NGL)
	}
	if !tool.Embedding {
		t.Fatal("tool 模型必须以 embedding 模式装载")
	}
	if tool.Base != "priori-routing-tool" || tool.ID != RolePrioriRouting {
		t.Fatalf("用途绑定身份错误: id=%s base=%s", tool.ID, tool.Base)
	}
	if tool.AudioAdapter == "" || tool.AudioMMProj == "" || tool.EngramPath == "" {
		t.Fatalf("音频适配器 / ASR 音频塔 / Engram 路径丢失: %+v", tool)
	}
}

func TestLoadToolModelRejectsGPU(t *testing.T) {
	// Slot 由 kind 推导而非 YAML 配置项，直接校验配置模型也不能落在 GPU 槽位。
	m := Model{Kind: KindTool, Slot: SlotGPUGenerate, Model: "./tool.gguf"}
	if err := validate(&m); err == nil || !strings.Contains(err.Error(), SlotCPUTool) {
		t.Fatalf("tool 模型指到 GPU 槽位应报错，实得 %v", err)
	}
}

func TestLoadToolModelRejectsAudioAdapterWithoutMMProj(t *testing.T) {
	raw := `models:
  - id: priori-routing-tool
    kind: tool
    model: ./tool.gguf
    audio_adapter: ./adapter.gguf
mapping:
  priori_routing: priori-routing-tool
`
	_, err := writeModels(t, raw)
	if err == nil || !strings.Contains(err.Error(), "audio_mmproj") {
		t.Fatalf("缺少 audio_mmproj 应报错，实得 %v", err)
	}
}

func TestLoadToolModelRejectsAudioMMProjWithoutAdapter(t *testing.T) {
	raw := `models:
  - id: priori-routing-tool
    kind: tool
    model: ./tool.gguf
    audio_mmproj: ./asr.gguf
mapping:
  priori_routing: priori-routing-tool
`
	_, err := writeModels(t, raw)
	if err == nil || !strings.Contains(err.Error(), "audio_adapter") {
		t.Fatalf("缺少 audio_adapter 应报错，实得 %v", err)
	}
}

func TestMappingPrioriRoutingRequiresToolKind(t *testing.T) {
	raw := `models:
  - id: qwen-primary
    kind: vlm
    model: ./a.gguf
    mmproj: ./mm.gguf
mapping:
  priori_routing: priori-routing-tool
`
	_, err := writeModels(t, raw)
	if err == nil || !strings.Contains(err.Error(), RolePrioriRouting) {
		t.Fatalf("priori_routing 绑定非 tool 模型应报错，实得 %v", err)
	}
}

func TestLoadToolModelRejectsNonZeroNGL(t *testing.T) {
	raw := `models:
  - id: priori-routing-tool
    kind: tool
    ngl: 99
    model: ./tool.gguf
mapping:
  priori_routing: priori-routing-tool
`
	// 读取时先断言配置本身能写盘与解析流程被要求拒绝。
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "ngl") {
		t.Fatalf("tool 模型 ngl != 0 应报错，实得 %v", err)
	}
}

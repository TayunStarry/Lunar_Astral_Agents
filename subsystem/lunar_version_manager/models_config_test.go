package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveModelsMergesConfigAndCatalog(t *testing.T) {
	app := testApp(t)
	externalFile := filepath.Join(t.TempDir(), "external-model.gguf")
	if err := os.WriteFile(externalFile, []byte("external"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := `
models:
  - id: qwen-tts-3
    kind: tts
    model: ./local_data/models/speech_generation/Qwen3-tts-0.6b-q8_0.gguf
  - id: minimax-music-3
    kind: music
    model: ./local_data/models/minimax_music3/MiniMax-Music3-language_model-Q5_K_M.gguf
    depth: MiniMax-Music3-rvq_depth_decoder-Q8_0.gguf
  - id: gemma-4
    kind: vlm
    model: ` + externalFile + `
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	byID := map[string]*resolvedModel{}
	for i := range resolved {
		byID[resolved[i].dto.ID] = &resolved[i]
	}
	tts := byID["qwen-tts-3"]
	if tts == nil || !tts.dto.Active || tts.dto.Origin != "config" {
		t.Fatalf("未合并配置中的 qwen-tts-3: %+v", tts)
	}
	if len(tts.files) != 2 {
		t.Fatalf("qwen-tts-3 应包含主模型与配套分词器，实际 %d 个文件", len(tts.files))
	}
	// 裸文件名 depth 应该解析到主模型所在目录。
	music := byID["minimax-music-3"]
	if music == nil || len(music.files) < 2 {
		t.Fatalf("未合并 minimax-music-3: %+v", music)
	}
	if got, want := music.files[1].dto.Target, "local_data/models/minimax_music3/MiniMax-Music3-rvq_depth_decoder-Q8_0.gguf"; got != want {
		t.Fatalf("裸文件名未按主模型目录解析: got %q want %q", got, want)
	}
	ext := byID["gemma-4"]
	if ext == nil || !ext.dto.External || !ext.dto.Installed {
		t.Fatalf("外部模型应只读展示为已就绪: %+v", ext)
	}
	if ext.dto.Slot != "primary_reasoning" || ext.dto.SlotLabel != "主力推理" {
		t.Fatalf("外部 VLM 应归入主力推理候选: %+v", ext.dto)
	}
	if ext.dto.Downloadable {
		t.Fatal("外部模型不应提供下载")
	}
	// 配置里没有出现的内嵌扩展模型仍应保留在列表末尾。
	if byID["qwen3.5-9b"] == nil || byID["qwen3.5-9b"].dto.Origin != "catalog" {
		t.Fatal("内嵌可选低配 VLM 扩展模型丢失")
	}
}

func TestResolveModelsShowsPrioriRoutingWithVocalSeparation(t *testing.T) {
	app := testApp(t)
	cfg := `
models:
  - id: priori-routing-tool
    kind: tool
    model: ./local_data/models/priori_routing_tool/Priori-Routing-2-0.8b-tool.gguf
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	byID := map[string]*resolvedModel{}
	for i := range resolved {
		byID[resolved[i].dto.ID] = &resolved[i]
	}
	tool := byID["priori-routing-tool"]
	if tool == nil {
		t.Fatal("缺少 Priori-Routing 卡片")
	}
	if tool.dto.SlotLabel != "Priori Routing 先验路由" {
		t.Fatalf("Priori-Routing 卡片应标明承接人声分离: %q", tool.dto.SlotLabel)
	}
	if strings.Contains(tool.dto.Note, "独立人声") {
		t.Fatalf("说明中不应出现独立人声模型: %q", tool.dto.Note)
	}
}

func TestResolveModelsWithoutConfigFileFallsBackToCatalog(t *testing.T) {
	app := testApp(t)
	resolved := app.resolveModels()
	if len(resolved) != len(app.catalog.Models) {
		t.Fatalf("没有配置文件时应只展示内嵌列表，实际 %d 条，内嵌 %d 条", len(resolved), len(app.catalog.Models))
	}
}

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
  - id: qwen-tts-3-base
    kind: tts
    model: ./local_data/models/voice-generation/Qwen3-tts-0.6b-q8_0.gguf
  - id: minimax-music-3
    kind: music
    model: ./local_data/models/music-generation/MiniMax-Music3-language_model-Q5_K_M.gguf
    depth: MiniMax-Music3-rvq_depth_decoder-Q8_0.gguf
  - id: custom-vlm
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
	tts := byID["qwen-tts-3-base"]
	if tts == nil || !tts.dto.Active || tts.dto.Origin != "config" {
		t.Fatalf("未合并配置中的 qwen-tts-3-base: %+v", tts)
	}
	if len(tts.files) != 2 {
		t.Fatalf("qwen-tts-3-base 应包含主模型与配套分词器，实际 %d 个文件", len(tts.files))
	}
	// 裸文件名 depth 应该解析到主模型所在目录。
	music := byID["minimax-music-3"]
	if music == nil || len(music.files) < 2 {
		t.Fatalf("未合并 minimax-music-3: %+v", music)
	}
	if got, want := music.files[1].dto.Target, "local_data/models/music-generation/MiniMax-Music3-rvq_depth_decoder-Q8_0.gguf"; got != want {
		t.Fatalf("裸文件名未按主模型目录解析: got %q want %q", got, want)
	}
	ext := byID["custom-vlm"]
	if ext == nil || !ext.dto.External || !ext.dto.Installed {
		t.Fatalf("外部模型应只读展示为已就绪: %+v", ext)
	}
	if ext.dto.Slot != "default_reasoning" || ext.dto.SlotLabel != "主力推理" {
		t.Fatalf("外部 VLM 应归入主力推理候选: %+v", ext.dto)
	}
	if ext.dto.Downloadable {
		t.Fatal("外部模型不应提供下载")
	}
	if byID["gemma-4-12b"] == nil || !byID["gemma-4-12b"].dto.Downloadable {
		t.Fatalf("内置候选模型应可从链接表下载: %+v", byID["gemma-4-12b"])
	}
	// 配置里没有出现的内嵌扩展模型仍应保留在列表末尾。
	if byID["qwen-3.5-9b"] == nil || byID["qwen-3.5-9b"].dto.Origin != "catalog" {
		t.Fatal("内嵌可选低配 VLM 扩展模型丢失")
	}
}

func TestResolveModelsVideoCapabilityUsesVideoSlot(t *testing.T) {
	app := testApp(t)
	dir := t.TempDir()
	mainFile := filepath.Join(dir, "video.gguf")
	audioFile := filepath.Join(dir, "audio-vae.safetensors")
	upscalerFile := filepath.Join(dir, "upscaler.safetensors")
	for _, p := range []string{mainFile, audioFile, upscalerFile} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := `
models:
  - id: custom-video
    kind: image
    model: ` + mainFile + `
    audio_vae: ` + audioFile + `
    video_upscaler: ` + upscalerFile + `
    studio:
      capabilities:
        video: true
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	var video *resolvedModel
	for i := range resolved {
		if resolved[i].dto.ID == "custom-video" {
			video = &resolved[i]
			break
		}
	}
	if video == nil {
		t.Fatal("未解析出自定义视频模型")
	}
	if video.dto.Slot != "default_video" || video.dto.SlotLabel != "视频生成" {
		t.Fatalf("studio.capabilities.video=true 的模型应归入视频生成槽位: %+v", video.dto)
	}
	targets := map[string]bool{}
	for _, f := range video.files {
		targets[f.dto.Role] = true
	}
	for _, role := range []string{"音频 VAE", "视频潜空间放大器"} {
		if !targets[role] {
			t.Fatalf("视频模型文件列表缺少 %s: %+v", role, targets)
		}
	}
}

func TestQwenImageUncensoredConfigMatchesCatalogOnce(t *testing.T) {
	app := testApp(t)
	cfg := `
models:
  - id: qwen-image-2.1-uncensored
    kind: image
    model: ./local_data/models/image-generation/qwen-image-2.1-Q4_K_M.gguf
    llm: ./local_data/models/image-generation/Qwen-Image-2.1-Turbo-Uncensored-AD-Q4_K.gguf
    mmproj: ./local_data/models/image-generation/mmproj-Qwen-Image-2.1-Turbo-Uncensored-F16.gguf
    vae: ./local_data/models/image-generation/qwen_image_2.1_vae_bf16.safetensors
    upscale: ./local_data/models/image-generation/4x-AnimeSharp.pth
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	count := 0
	for _, rm := range resolved {
		if rm.dto.ID == "qwen-image-2.1-uncensored" {
			count++
			if rm.dto.Name != "Qwen-Image 2.1 无审查版" || rm.dto.Note == "" {
				t.Fatalf("无审查版应复用目录文案: %+v", rm.dto)
			}
		}
	}
	if count != 1 {
		t.Fatalf("无审查版只应生成一张卡片，实际 %d 张", count)
	}
}

func TestResolveModelsQwen36UsesModelScopeSource(t *testing.T) {
	app := testApp(t)
	cfg := `
models:
  - id: qwen-3.6-35b-a3b
    kind: vlm
    model: ./local_data/models/text-generation/Qwen3.6-35B-A3B-UD-Q4_K_M.gguf
    mmproj: ./local_data/models/text-generation/Qwen3.6-35B-A3B-mmproj-F16.gguf
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	var target *resolvedModel
	for i := range resolved {
		if resolved[i].dto.ID == "qwen-3.6-35b-a3b" {
			target = &resolved[i]
			break
		}
	}
	if target == nil {
		t.Fatal("缺少 Qwen3.6 35B A3B 卡片")
	}
	dto := target.dto
	if dto.Name != "Qwen3.6 35B A3B 主力候选" || dto.Slot != "default_reasoning" || dto.SlotLabel != "主力推理" {
		t.Fatalf("Qwen3.6 标题或分组不正确: %+v", dto)
	}
	if dto.Vendor != "Qwen" || dto.Params == "" || dto.Quant != "UD-Q4_K_M" || dto.Note == "" {
		t.Fatalf("Qwen3.6 卡片缺少文案: %+v", dto)
	}
	if !dto.Downloadable || dto.LocalOnly || len(target.downloadableFiles) != 2 {
		t.Fatalf("Qwen3.6 应可从 ModelScope 下载: %+v", dto)
	}
	for _, f := range target.downloadableFiles {
		if !strings.Contains(f.URL, "www.modelscope.cn/models/unsloth/Qwen3.6-35B-A3B-GGUF/resolve/master/") {
			t.Fatalf("Qwen3.6 下载源应为 ModelScope 标准 Unsloth 仓库: %s", f.URL)
		}
		if !strings.HasPrefix(f.Target, "local_data/models/text-generation/") {
			t.Fatalf("Qwen3.6 文件应保存至 text-generation: %s", f.Target)
		}
	}
}

func TestResolveModelsSortsBySlotAndPriority(t *testing.T) {
	app := testApp(t)
	cfg := `
models:
  - id: z-image-turbo
    kind: image
    model: ./local_data/models/image-generation/z_image_turbo-Q4_K.gguf
  - id: gemma-4-12b
    kind: vlm
    model: ./local_data/models/text-generation/gemma-4-12B-it-qat-UD-Q4_K_XL.gguf
  - id: qwen-tts-3-base
    kind: tts
    model: ./local_data/models/voice-generation/Qwen3-tts-0.6b-q8_0.gguf
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	if len(resolved) == 0 || resolved[0].dto.Slot != "runtime" {
		t.Fatal("推理引擎运行库应固定排在最前")
	}
	lastRank := -1
	idx := map[string]int{}
	for i, rm := range resolved {
		idx[rm.dto.ID] = i
		rank := modelSlotRank(rm.dto.Slot)
		if rank < lastRank {
			t.Fatalf("模型未按槽位分组排序: %s 出现在更靠后的槽位之后", rm.dto.ID)
		}
		lastRank = rank
	}
	if !(idx["qwen-4-35b-a3b"] < idx["gemma-4-12b"] && idx["gemma-4-12b"] < idx["embeddinggemma-2"] &&
		idx["embeddinggemma-2"] < idx["z-image-turbo"] && idx["z-image-turbo"] < idx["qwen-tts-3-base"]) {
		t.Fatalf("同槽位推荐优先、跨槽位按能力顺序排序异常: %v", idx)
	}
	if idx["embeddinggemma-2"] == len(resolved)-1 {
		t.Fatalf("工具模型不应排在列表最后: %v", idx)
	}
}

func TestResolveModelsShowsSharedToolSlotMember(t *testing.T) {
	app := testApp(t)
	cfg := `
models:
  - id: embeddinggemma-2
    kind: tool
    model: ./local_data/models/factor-generation/embeddinggemma-2-Q8_0.gguf
    mmproj: ./local_data/models/factor-generation/embeddinggemma-2-mmproj-Q8_0.gguf
    reverse: ./local_data/models/factor-generation/embeddinggemma-2-reverse_concept.gguf
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	byID := map[string]*resolvedModel{}
	for i := range resolved {
		byID[resolved[i].dto.ID] = &resolved[i]
	}
	tool := byID["embeddinggemma-2"]
	if tool == nil {
		t.Fatal("缺少 EmbeddingGemma 2 工具模型卡片")
	}
	if tool.dto.Slot != "default_tool" || tool.dto.SlotLabel != "工具槽位 · 图文嵌入" {
		t.Fatalf("工具槽位共享成员元数据异常: %+v", tool.dto)
	}
	if len(tool.files) != 3 {
		t.Fatalf("应登记主模型、视觉投影与反向理解三个文件: %d", len(tool.files))
	}
}

func TestPrimaryCandidatesHaveDownloadSources(t *testing.T) {
	app := testApp(t)
	cfg := `
models:
  - id: gemma-4-12b
    kind: vlm
    model: ./local_data/models/text-generation/gemma-4-12B-it-qat-UD-Q4_K_XL.gguf
    mmproj: ./local_data/models/text-generation/gemma-4-12B-mmproj-BF16.gguf
    draft: ./local_data/models/text-generation/mtp-gemma-4-12B-it.gguf
  - id: gemma-4-26b-a4b
    kind: vlm
    model: ./local_data/models/text-generation/gemma-4-26B-A4B-it-UD-Q4_K_M.gguf
    mmproj: ./local_data/models/text-generation/gemma-4-26B-A4B-mmproj-BF16.gguf
    draft: ./local_data/models/text-generation/mtp-gemma-4-26B-A4B-it-Q8_0.gguf
  - id: gemma-4-e4b
    kind: vlm
    model: ./local_data/models/text-generation/gemma-4-E4B-it-qat-UD-Q4_K_XL.gguf
    mmproj: ./local_data/models/text-generation/gemma-4-E4B-mmproj-BF16.gguf
    draft: ./local_data/models/text-generation/mtp-gemma-4-E4B-it.gguf
  - id: gemma-4-e2b
    kind: vlm
    model: ./local_data/models/text-generation/gemma-4-E2B-it-qat-UD-Q4_K_XL.gguf
    mmproj: ./local_data/models/text-generation/gemma-4-E2B-mmproj-BF16.gguf
    draft: ./local_data/models/text-generation/mtp-gemma-4-E2B-it.gguf
  - id: ternary-bonsai-2.5
    kind: vlm
    model: ./local_data/models/text-generation/Ternary-Bonsai-2.5-27B-PTQ1_0-mtp.gguf
    mmproj: ./local_data/models/text-generation/Ternary-Bonsai-2.5-27B-mmproj-Q8_0.gguf
`
	if err := os.WriteFile(filepath.Join(app.root, "local_data", "config", "models.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved := app.resolveModels()
	byID := map[string]*resolvedModel{}
	for i := range resolved {
		byID[resolved[i].dto.ID] = &resolved[i]
	}
	wantFiles := map[string]int{"gemma-4-12b": 3, "gemma-4-26b-a4b": 3, "gemma-4-e4b": 3, "gemma-4-e2b": 3, "ternary-bonsai-2.5": 2}
	for id, count := range wantFiles {
		rm := byID[id]
		if rm == nil {
			t.Fatalf("缺少候选模型 %s", id)
		}
		if !rm.dto.Downloadable || rm.dto.External || rm.dto.LocalOnly {
			t.Fatalf("%s 应可从链接表下载: %+v", id, rm.dto)
		}
		if len(rm.files) != count || len(rm.downloadableFiles) != count {
			t.Fatalf("%s 文件数量不符: files=%d downloadable=%d want=%d", id, len(rm.files), len(rm.downloadableFiles), count)
		}
		for _, f := range rm.files {
			if f.url == "" || f.dto.Target == "" {
				t.Fatalf("%s 存在没有下载来源的文件: %+v", id, f.dto)
			}
			if !strings.HasPrefix(f.dto.Target, "local_data/models/text-generation/") {
				t.Fatalf("%s 的落盘路径应位于 text-generation: %s", id, f.dto.Target)
			}
			if rm.dto.Installed || rm.dto.Verifying {
				t.Fatalf("%s 未安装且无本地文件时不应就绪或校验中: %+v", id, rm.dto)
			}
		}
		if byID[id].downloadEntry() == nil {
			t.Fatalf("%s 缺少下载入口", id)
		}
	}
}

func TestResolveModelsWithoutConfigFileFallsBackToCatalog(t *testing.T) {
	app := testApp(t)
	resolved := app.resolveModels()
	if len(resolved) != len(app.catalog.Models) {
		t.Fatalf("没有配置文件时应只展示内嵌列表，实际 %d 条，内嵌 %d 条", len(resolved), len(app.catalog.Models))
	}
}

func TestRepoConfigGemma4LitePresetsAlignWithCatalog(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(repoRoot, "local_data", "config", "models.yaml"))
	if err != nil {
		t.Skipf("仓库根目录没有本地模型配置: %v", err)
	}
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "local_data", "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local_data", "config", "models.yaml"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{root: root, catalog: cat}
	resolved := app.resolveModels()
	byID := map[string]*resolvedModel{}
	for i := range resolved {
		byID[resolved[i].dto.ID] = &resolved[i]
	}
	want := map[string]map[string]string{
		"gemma-4-e4b": {
			"主模型":    "local_data/models/text-generation/gemma-4-E4B-it-qat-UD-Q4_K_XL.gguf",
			"视觉投影":   "local_data/models/text-generation/gemma-4-E4B-mmproj-BF16.gguf",
			"投机草稿模型": "local_data/models/text-generation/mtp-gemma-4-E4B-it.gguf",
		},
		"gemma-4-e2b": {
			"主模型":    "local_data/models/text-generation/gemma-4-E2B-it-qat-UD-Q4_K_XL.gguf",
			"视觉投影":   "local_data/models/text-generation/gemma-4-E2B-mmproj-BF16.gguf",
			"投机草稿模型": "local_data/models/text-generation/mtp-gemma-4-E2B-it.gguf",
		},
	}
	for id, roles := range want {
		rm := byID[id]
		if rm == nil {
			t.Fatalf("实际配置缺少预设 %s", id)
		}
		if rm.dto.Slot != "default_lite" || rm.dto.SlotLabel != "低配候选" {
			t.Fatalf("%s 未使用轻量候选槽位: slot=%q label=%q", id, rm.dto.Slot, rm.dto.SlotLabel)
		}
		if rm.dto.TargetDir != "local_data/models/text-generation" {
			t.Fatalf("%s 落盘目录不符: %q", id, rm.dto.TargetDir)
		}
		if len(rm.downloadableFiles) != len(roles) || rm.downloadEntry() == nil {
			t.Fatalf("%s 下载入口不完整: files=%d", id, len(rm.downloadableFiles))
		}
		got := map[string]string{}
		for _, f := range rm.files {
			got[f.dto.Role] = f.dto.Target
		}
		for role, target := range roles {
			if got[role] != target {
				t.Fatalf("%s 的%s路径与预设不一致: got %q want %q", id, role, got[role], target)
			}
		}
	}
}

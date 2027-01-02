package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestEmbeddedModelCatalogIsValid(t *testing.T) {
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatalf("加载内嵌链接表失败: %v", err)
	}
	if len(cat.Models) < 10 {
		t.Fatalf("链接表应覆盖配置文件中的全部模型，当前只有 %d 条", len(cat.Models))
	}
	if !strings.Contains(cat.Source, "ModelScope") || !strings.Contains(cat.Homepage, "modelscope.cn") {
		t.Fatalf("链接表来源不正确: %q %q", cat.Source, cat.Homepage)
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, m := range cat.Models {
		if ids[m.ID] {
			t.Fatalf("重复的模型 id: %s", m.ID)
		}
		ids[m.ID] = true
		if names[m.Name] {
			t.Fatalf("重复的模型名称: %s", m.Name)
		}
		names[m.Name] = true
		if m.SlotLabel == "" {
			t.Fatalf("模型 %s 缺少能力标签", m.ID)
		}
		for _, f := range m.Files {
			u, err := url.Parse(f.URL)
			okHost := u != nil && (strings.Contains(u.Host, "modelscope.cn") || strings.Contains(u.Host, "hf-mirror.com"))
			if err != nil || u.Scheme != "https" || !okHost {
				t.Fatalf("模型 %s 的地址不是受信任的 https 直链: %s", m.ID, f.URL)
			}
			wantPrefix := "local_data/models/"
			if m.Slot == "runtime" {
				wantPrefix = "local_data/engine/"
			}
			if !strings.HasPrefix(f.Target, wantPrefix) {
				t.Fatalf("模型 %s 的目标路径越界: %s（期望前缀 %s）", m.ID, f.Target, wantPrefix)
			}
			if f.Size <= 0 || len(f.SHA256) != 64 {
				t.Fatalf("模型 %s 的文件校验信息不完整: %+v", m.ID, f)
			}
		}
	}
}

// 覆盖 local_data/config/models.yaml 中需要在线下载的模型 id，避免新增配置后忘记补链接表。
func TestCatalogCoversConfiguredModels(t *testing.T) {
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"qwen-4-35b-a3b", "qwen-image-2.1", "qwen-image-2.1-uncensored", "z-image-turbo", "z-image-turbo-abliterated",
		"qwen-tts-3-base", "qwen-tts-voicedesign-3",
		"omnivoice-base", "minimax-music-3", "qwen-aligner-3-0.6b",
		"minimax-h3", "minimax-h3-ref2va",
		"embeddinggemma-2", "qwen3-asr-0.6b", "selenode-spleeter",
		"gemma-4-12b", "gemma-4-26b-a4b", "gemma-4-e4b", "gemma-4-e2b", "ternary-bonsai-2.5",
		"qwen-3.5-9b", "qwen-3.5-4b", "qwen-3.6-35b-a3b", "qwen-3-vl-8b-instruct",
		"qwen-image-2.1-uncensored",
	}
	for _, id := range want {
		if cat.entry(id) == nil {
			t.Fatalf("链接表缺少配置文件中的模型: %s", id)
		}
	}
	if e := cat.entry("z-image-turbo-abliterated"); e == nil || e.Name != "Z-Image Turbo 无审查版" || !strings.Contains(e.Note, "无审查") {
		t.Fatalf("z-image-turbo-abliterated 卡片应描述为 Z-Image Turbo 无审查版: %+v", e)
	}
	for _, oldID := range []string{"qwen-4", "z-image-abliterated", "qwen-tts-3", "qwen-3.5-35b-a3b", "qwen-image-2.1-abliterated"} {
		if cat.entry(oldID) != nil {
			t.Fatalf("链接表残留旧模型标识: %s", oldID)
		}
	}
	if e := cat.entry("qwen-3.6-35b-a3b"); e == nil || e.Name != "Qwen3.6 35B A3B 主力候选" || e.Slot != "default_reasoning" || !strings.Contains(e.Note, "主力候选") {
		t.Fatalf("Qwen3.6 35B A3B 卡片缺少主力候选文案: %+v", e)
	} else if len(e.Files) != 2 || !strings.Contains(e.Files[0].URL, "www.modelscope.cn/models/unsloth/Qwen3.6-35B-A3B-GGUF/resolve/master/Qwen3.6-35B-A3B-UD-Q4_K_M.gguf") || e.Files[0].Size != 22134528992 {
		t.Fatalf("Qwen3.6 35B A3B 应使用 ModelScope 标准 Unsloth 源: %+v", e.Files)
	}
	if e := cat.entry("qwen-image-2.1-uncensored"); e == nil || e.Name != "Qwen-Image 2.1 无审查版" || !strings.Contains(e.Note, "无审查") {
		t.Fatalf("qwen-image-2.1-uncensored 卡片缺少无审查说明: %+v", e)
	}
	for _, id := range []string{"minimax-h3", "minimax-h3-ref2va"} {
		e := cat.entry(id)
		if e == nil || e.Slot != "default_video" || e.SlotLabel != "视频生成" || len(e.Files) != 5 {
			t.Fatalf("视频模型 %s 目录条目不完整（需要 default_video 与 5 个权重文件）: %+v", id, e)
		}
		targets := map[string]bool{}
		for _, f := range e.Files {
			targets[f.Target] = true
		}
		for _, target := range []string{
			"local_data/models/video-generation/qwen3vl_32b_minimax_h3-Q4_K_M.gguf",
			"local_data/models/video-generation/minimax_h3_video_vae_fp16.safetensors",
			"local_data/models/video-generation/minimax_h3_audio_vae_fp32.safetensors",
			"local_data/models/video-generation/minimax_h3_latent_upscaler_3d_conv_v1_bf16.safetensors",
		} {
			if !targets[target] {
				t.Fatalf("视频模型 %s 缺少共用权重 %s", id, target)
			}
		}
	}
}

func TestSharedToolSlotCatalogFiles(t *testing.T) {
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	embed := cat.entry("embeddinggemma-2")
	if embed == nil || len(embed.Files) != 3 {
		t.Fatalf("EmbeddingGemma 2 应包含主模型、视觉投影与反向理解三个文件: %+v", embed)
	}
	wantRepo := "/models/" + runtimeModelRepo + "/resolve/" + runtimeModelRevision + "/"
	rev := embed.Files[2]
	if rev.Role != "反向理解模块" || rev.Target != "local_data/models/factor-generation/embeddinggemma-2-reverse_concept.gguf" ||
		!strings.Contains(rev.URL, wantRepo+"embeddinggemma-2-reverse_concept.gguf") || rev.Size != 19280896 ||
		rev.SHA256 != "8d4b73682855f54f24adbd9dc242f55205b8326f41988e74394058ff2360c71f" {
		t.Fatalf("EmbeddingGemma 2 反向理解文件未对齐 ModelScope 发布库: %+v", rev)
	}
	spl := cat.entry("selenode-spleeter")
	if spl == nil || len(spl.Files) != 1 {
		t.Fatalf("人声分离应提供 ModelScope 目录条目: %+v", spl)
	}
	f := spl.Files[0]
	if spl.Slot != "default_tool" || f.Target != "local_data/models/factor-generation/selenode_spleeter-f16.gguf" ||
		!strings.Contains(f.URL, wantRepo+"selenode_spleeter-f16.gguf") || f.Size != 39310824 ||
		f.SHA256 != "3681ad1dff3168931f377b68136f576cb8f5a8b1f8806d707bc9925196e093f0" {
		t.Fatalf("Selenode Spleeter 文件未对齐 ModelScope 发布库: %+v", spl)
	}
}

func TestRuntimeOnModelScope(t *testing.T) {
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if old := cat.entry("priori-routing-tool"); old != nil {
		t.Fatalf("旧 Lunar-QuadCore 模型条目应随业务拆分移除: %+v", old)
	}
	wantRepo := "/models/" + runtimeModelRepo + "/resolve/" + runtimeModelRevision + "/"
	engine := cat.entry("selenode-engine")
	if engine.Slot != "runtime" || len(engine.Files) < 10 {
		t.Fatalf("推理引擎目录应覆盖 ModelScope 上的运行库 DLL: slot=%s files=%d", engine.Slot, len(engine.Files))
	}
	targets := map[string]bool{}
	for _, f := range engine.Files {
		if !strings.Contains(f.URL, wantRepo) {
			t.Fatalf("推理引擎运行库应走 ModelScope 发布仓库 %s，实际 %s", runtimeModelRepo, f.URL)
		}
		targets[f.Target] = true
	}
	wantTargets := []string{
		"local_data/engine/selenode_runtime.dll",
		"local_data/engine/selenode_kernel_cuda.dll",
		"local_data/engine/ffmpeg/ffmpeg.exe",
		"local_data/engine/ffmpeg/ffprobe.exe",
		"local_data/engine/7zip/7z.exe",
		"local_data/engine/7zip/7z.dll",
	}
	// 主库直接导入 cublas64_13 / cublasLt64_13，CUDA 运行库缺失会导致加载失败（错误 126）。
	for _, name := range cudaRuntime {
		wantTargets = append(wantTargets, "local_data/engine/"+name)
	}
	for _, want := range wantTargets {
		if !targets[want] {
			t.Fatalf("推理引擎目录缺少目标 %s", want)
		}
	}
}

func TestLowSpecCandidatesAreVLMInPrimaryReasoning(t *testing.T) {
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"qwen-3.5-9b", "qwen-3.5-4b"} {
		m := cat.entry(id)
		if m == nil {
			t.Fatalf("链接表缺少低配 VLM 候选: %s", id)
		}
		if m.Slot != "default_lite" || m.SlotLabel != "低配候选" {
			t.Fatalf("%s 应归类为低配候选: slot=%q label=%q", id, m.Slot, m.SlotLabel)
		}
		if len(m.Files) != 2 {
			t.Fatalf("%s 应同时包含主模型与视觉投影，实际 %d 个文件", id, len(m.Files))
		}
		hasModel, hasMmproj := false, false
		for _, f := range m.Files {
			if !strings.HasPrefix(f.Target, "local_data/models/text-generation/") {
				t.Fatalf("%s 的 %s 落盘位置应在主力推理目录: %s", id, f.Role, f.Target)
			}
			name := strings.ToLower(f.Target)
			if strings.Contains(name, "mmproj") {
				hasMmproj = true
			} else if strings.HasSuffix(name, ".gguf") {
				hasModel = true
			}
		}
		if !hasModel || !hasMmproj {
			t.Fatalf("%s 必须同时声明主模型与 mmproj: model=%v mmproj=%v", id, hasModel, hasMmproj)
		}
	}
	if cat.entry("qwen-3-vl-8b-instruct").Slot != "default_lite" {
		t.Fatal("Qwen3-VL 8B 也应归入低配候选")
	}
	for _, old := range []string{"qwen3-4b-instruct", "qwen3-8b-instruct"} {
		if cat.entry(old) != nil {
			t.Fatalf("纯文本 LLM 条目不应继续提供: %s", old)
		}
	}
	for _, id := range []string{"gemma-4-e4b", "gemma-4-e2b"} {
		m := cat.entry(id)
		if m == nil {
			t.Fatalf("链接表缺少 Gemma 4 轻量 VLM 候选: %s", id)
		}
		if m.Slot != "default_lite" || m.SlotLabel != "低配候选" {
			t.Fatalf("%s 应归类为低配候选: slot=%q label=%q", id, m.Slot, m.SlotLabel)
		}
		if len(m.Files) != 3 {
			t.Fatalf("%s 应同时包含主模型、视觉投影与投机草稿模型，实际 %d 个文件", id, len(m.Files))
		}
		for _, f := range m.Files {
			if !strings.HasPrefix(f.Target, "local_data/models/text-generation/") {
				t.Fatalf("%s 的 %s 落盘位置应在主力推理目录: %s", id, f.Role, f.Target)
			}
		}
	}
}

func TestParseRepoFileURL(t *testing.T) {
	key, path, ok := parseRepoFileURL("https://www.modelscope.cn/models/TayunStarry/Priori-Routing-1-0.8b-tool/resolve/master/engine/7zip/7z.exe")
	if !ok || key.Host != "www.modelscope.cn" || key.Repo != "TayunStarry/Priori-Routing-1-0.8b-tool" || key.Revision != "master" || path != "engine/7zip/7z.exe" {
		t.Fatalf("ModelScope 地址解析错误: key=%+v path=%q ok=%v", key, path, ok)
	}
	key, path, ok = parseRepoFileURL("https://hf-mirror.com/unsloth/Qwen3.5-9B-GGUF/resolve/main/Qwen3.5-9B-UD-Q4_K_XL.gguf")
	if !ok || key.Host != "hf-mirror.com" || key.Repo != "unsloth/Qwen3.5-9B-GGUF" || key.Revision != "main" || path != "Qwen3.5-9B-UD-Q4_K_XL.gguf" {
		t.Fatalf("HF 镜像地址解析错误: key=%+v path=%q ok=%v", key, path, ok)
	}
}

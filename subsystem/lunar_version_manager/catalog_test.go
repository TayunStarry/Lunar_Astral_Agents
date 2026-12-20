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
	for _, m := range cat.Models {
		if ids[m.ID] {
			t.Fatalf("重复的模型 id: %s", m.ID)
		}
		ids[m.ID] = true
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
		"qwen-4", "qwen-image-2.1", "qwen-tts-3", "qwen-tts-voicedesign-3",
		"omnivoice-base", "minimax-music-3", "qwen-aligner-3-0.6b", "priori-routing-tool",
	}
	for _, id := range want {
		if cat.entry(id) == nil {
			t.Fatalf("链接表缺少配置文件中的模型: %s", id)
		}
	}
}

func TestRuntimeAndPrioriRoutingOnModelScope(t *testing.T) {
	cat, err := loadModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	priori := cat.entry("priori-routing-tool")
	if priori == nil || len(priori.Files) != 1 {
		t.Fatalf("先验路由模型应由 ModelScope 目录提供: %+v", priori)
	}
	if priori.Files[0].Target != prioriModelTarget || !strings.HasSuffix(priori.Files[0].URL, "/"+prioriModelFileName) {
		t.Fatalf("先验路由模型条目未对齐 PR08v2 文件: %+v", priori.Files[0])
	}
	if priori.Files[0].Size != 1092602688 || priori.Files[0].SHA256 != "6c7889d325231fc9a8f65a226e8a9fe94e23adec78e5400c15ed88d9f4ce6ecc" {
		t.Fatalf("先验路由模型校验信息不是 PR08v2 部署权重: %+v", priori.Files[0])
	}
	if !strings.Contains(priori.Name, "2") || strings.Contains(priori.Note, "搜索") || strings.Contains(priori.Note, "vocal_separate") {
		t.Fatalf("先验路由模型目录描述未对齐当前能力: %+v", priori)
	}
	wantRepo := "/models/" + runtimeModelRepo + "/resolve/" + runtimeModelRevision + "/"
	for _, id := range []string{"priori-routing-tool", "selenode-engine"} {
		m := cat.entry(id)
		if m == nil {
			t.Fatalf("缺少目录条目: %s", id)
		}
		for _, f := range m.Files {
			if !strings.Contains(f.URL, "modelscope.cn") || !strings.Contains(f.URL, wantRepo) {
				t.Fatalf("%s 应走 ModelScope 发布仓库 %s，实际 %s", id, runtimeModelRepo, f.URL)
			}
		}
	}
	engine := cat.entry("selenode-engine")
	if engine.Slot != "runtime" || len(engine.Files) < 10 {
		t.Fatalf("推理引擎目录应覆盖 ModelScope 上的运行库 DLL: slot=%s files=%d", engine.Slot, len(engine.Files))
	}
	targets := map[string]bool{}
	for _, f := range engine.Files {
		targets[f.Target] = true
	}
	for _, want := range []string{
		"local_data/engine/selenode_runtime.dll",
		"local_data/engine/selenode_kernel_cuda.dll",
		"local_data/engine/ffmpeg/ffmpeg.exe",
		"local_data/engine/ffmpeg/ffprobe.exe",
		"local_data/engine/7zip/7z.exe",
		"local_data/engine/7zip/7z.dll",
	} {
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
	for _, id := range []string{"qwen3.5-9b", "qwen3.5-4b"} {
		m := cat.entry(id)
		if m == nil {
			t.Fatalf("链接表缺少低配 VLM 候选: %s", id)
		}
		if m.Slot != "primary_lite" || m.SlotLabel != "低配候选" {
			t.Fatalf("%s 应归类为低配候选: slot=%q label=%q", id, m.Slot, m.SlotLabel)
		}
		if len(m.Files) != 2 {
			t.Fatalf("%s 应同时包含主模型与视觉投影，实际 %d 个文件", id, len(m.Files))
		}
		hasModel, hasMmproj := false, false
		for _, f := range m.Files {
			if !strings.HasPrefix(f.Target, "local_data/models/primary_reasoning/") {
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
	if cat.entry("qwen3-vl-8b-instruct").Slot != "primary_lite" {
		t.Fatal("Qwen3-VL 8B 也应归入低配候选")
	}
	for _, old := range []string{"qwen3-4b-instruct", "qwen3-8b-instruct"} {
		if cat.entry(old) != nil {
			t.Fatalf("纯文本 LLM 条目不应继续提供: %s", old)
		}
	}
}

func TestFileReadyToleranceAndAltSizes(t *testing.T) {
	if !fileReadySize(5027784800, 5027785568) {
		t.Fatal("768 字节的本地重打包差异应视为就绪")
	}
	if fileReadySize(1000000, 2000000) {
		t.Fatal("明显偏小的文件不应视为就绪")
	}
	f := ModelFile{Size: 1182630816, AltSizes: []int64{1083958080}}
	if !fileMatches(1083958080, f) {
		t.Fatal("登记过的等价本地量化大小应视为就绪")
	}
	if fileMatches(1083958081, f) {
		t.Fatal("未登记的差异大小不应视为就绪")
	}
}

package llm

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalServerConfigDefaults(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{}
	cfg := LocalServerConfig()
	if !cfg.Enabled {
		t.Fatalf("旧配置应回落到默认并启用本地服务")
	}
	if cfg.Port != 8080 {
		t.Fatalf("默认端口应为 8080，实际 %d", cfg.Port)
	}
	if cfg.EnginePath == "" || cfg.ModelsDir == "" {
		t.Fatalf("默认路径不应为空: %+v", cfg)
	}

	GlobalLLMConfig.YaraFlow.LocalModels = LocalModelsConfig{Enabled: false, Port: 9090}
	cfg = LocalServerConfig()
	if cfg.Enabled {
		t.Fatalf("显式关闭时不应被默认值覆盖")
	}
	if cfg.Port != 9090 {
		t.Fatalf("端口应保留用户值，实际 %d", cfg.Port)
	}
}

func TestGeneratePresetFile(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	dir := t.TempDir()
	modelPath := filepath.Join(dir, "demo.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf"), 0644); err != nil {
		t.Fatal(err)
	}
	mmprojPath := filepath.Join(dir, "mmproj-demo.gguf")
	if err := os.WriteFile(mmprojPath, []byte("mmproj"), 0644); err != nil {
		t.Fatal(err)
	}
	draftPath := filepath.Join(dir, "mtp-demo.gguf")
	if err := os.WriteFile(draftPath, []byte("draft"), 0644); err != nil {
		t.Fatal(err)
	}

	GlobalLLMConfig = LLMConfig{}
	GlobalLLMConfig.YaraFlow.LocalModels = LocalModelsConfig{
		Enabled:    true,
		ModelsDir:  dir,
		Port:       8080,
		CtxSize:    16384,
		CacheTypeK: "q8_0",
		CacheTypeV: "q8_0",
	}
	GlobalLLMConfig.YaraFlow.APIProviders = []APIProvider{{Name: "LocalLLM", ClientType: "local"}}
	GlobalLLMConfig.YaraFlow.Models = map[string]any{
		"demo": map[string]any{
			"model_identifier": "demo",
			"api_provider":     "LocalLLM",
			"model_path":       modelPath,
			"mmproj_path":      mmprojPath,
			"draft_path":       draftPath,
			"model_type":       "multimodal",
		},
	}

	preset := filepath.Join(dir, "models.ini")
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatalf("生成预设失败: %v", err)
	}
	data, err := os.ReadFile(preset)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{"[demo]", "model = ", "mmproj = ", "media-path = ", "reasoning = auto", "model-draft = ", "spec-type = draft-mtp", "spec-draft-n-max = 2", "ctx-size = 16384", "cache-type-k = q8_0"} {
		if !strings.Contains(content, want) {
			t.Fatalf("预设缺少 %q:\n%s", want, content)
		}
	}
	if !isAutoPreset(preset) {
		t.Fatalf("预设应被标记为自动生成")
	}

	// 模型条目可覆盖全局上下文
	entry := GlobalLLMConfig.YaraFlow.Models["demo"].(map[string]any)
	entry["ctx_size"] = float64(4096)
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "ctx-size = 4096") {
		t.Fatalf("模型级 ctx_size 未生效:\n%s", string(data))
	}

	// 模型配置页暴露的是 context_window：本地模型也应认它，驱动预设的 ctx-size。
	delete(entry, "ctx_size")
	entry["context_window"] = float64(32768)
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "ctx-size = 32768") {
		t.Fatalf("模型级 context_window 未生效:\n%s", string(data))
	}

	// ctx_size 比 context_window 更具体：两个都写时以 ctx_size 为准。
	entry["ctx_size"] = float64(4096)
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "ctx-size = 4096") {
		t.Fatalf("ctx_size 应优先于 context_window:\n%s", string(data))
	}
	delete(entry, "ctx_size")
	delete(entry, "context_window")

	// KV 缓存类型与草稿 token 数：模型单独配置优先，否则用全局默认。
	entry["cache_type_k"] = "f16"
	entry["spec_draft_n_max"] = float64(4)
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "cache-type-k = f16") || !strings.Contains(string(data), "spec-draft-n-max = 4") {
		t.Fatalf("模型级缓存/草稿配置未生效:\n%s", string(data))
	}
	delete(entry, "cache_type_k")
	delete(entry, "spec_draft_n_max")

	// MTP 草稿 token 数可配置
	GlobalLLMConfig.YaraFlow.LocalModels.SpecDraftNMax = 3
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "spec-draft-n-max = 3") {
		t.Fatalf("spec_draft_n_max 未生效:\n%s", string(data))
	}

	// -1 关闭 MTP
	GlobalLLMConfig.YaraFlow.LocalModels.SpecDraftNMax = -1
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if strings.Contains(string(data), "draft-mtp") || strings.Contains(string(data), "model-draft") {
		t.Fatalf("关闭 MTP 后不应再写入草稿模型:\n%s", string(data))
	}

	// 普通 llm 条目：thinking=disabled 时思考预算压到 0（不是 reasoning = off：
	// 模板级关思考会让真实 planner 首轮工具调用从 6/6 掉到 3/6）
	entry["model_type"] = "llm"
	entry["mmproj_path"] = ""
	entry["thinking"] = "disabled"
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "reasoning-budget = 0") {
		t.Fatalf("thinking=disabled 的 llm 条目应写 reasoning-budget = 0:\n%s", string(data))
	}
	entry["thinking"] = "enabled"
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if strings.Contains(string(data), "reasoning-budget = 0") {
		t.Fatalf("thinking=enabled 时不应关闭思考:\n%s", string(data))
	}
	if !strings.Contains(string(data), "reasoning = on") || !strings.Contains(string(data), "reasoning-budget = -1") {
		t.Fatalf("thinking=enabled 应写 reasoning = on / budget -1:\n%s", string(data))
	}

	// 思考强度档位：打开思考 + 下发 effort。
	entry["thinking"] = "high"
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "reasoning = on") ||
		!strings.Contains(string(data), "reasoning-effort = high") ||
		!strings.Contains(string(data), "reasoning-budget = -1") {
		t.Fatalf("thinking=high 应写 on / effort=high / budget=-1:\n%s", string(data))
	}

	// auto：显式跟随模板，不写预算。
	entry["thinking"] = "auto"
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(preset)
	if !strings.Contains(string(data), "reasoning = auto") || strings.Contains(string(data), "reasoning-budget") {
		t.Fatalf("thinking=auto 应只写 reasoning = auto:\n%s", string(data))
	}
}

// 前端保存后是否要重建推理预设：只看本地模型配置，云端模型改动不打扰本地服务。
func TestLocalModelConfigFingerprint(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{
			{Name: "LocalLLM", ClientType: "local"},
			{Name: "Cloud", ClientType: "openai"},
		},
		Models: map[string]any{
			"local-a": map[string]any{
				"api_provider": "LocalLLM",
				"model_path":   "models/a.gguf",
				"model_type":   "llm",
			},
			"cloud-b": map[string]any{
				"api_provider":     "Cloud",
				"model_identifier": "cloud-b",
			},
		},
	}}

	before := LocalModelConfigFingerprint()
	// 改云端模型：指纹不变，不需要动本地推理服务。
	GlobalLLMConfig.YaraFlow.Models["cloud-b"].(map[string]any)["temperature"] = float64(0.9)
	if got := LocalModelConfigFingerprint(); got != before {
		t.Fatal("只改云端模型不应触发本地预设重建")
	}
	// 改本地模型的上下文：指纹变化，应重建预设。
	GlobalLLMConfig.YaraFlow.Models["local-a"].(map[string]any)["context_window"] = float64(32768)
	if got := LocalModelConfigFingerprint(); got == before {
		t.Fatal("本地模型配置变化应触发预设重建")
	}
}

// 模型配置页 thinking 到 llama-server 参数的映射：
// 没配置跟随模板，auto 显式自动，强度档位打开思考并带 effort。
func TestLocalReasoningConfigMapping(t *testing.T) {
	cases := []struct {
		thinking, kind string
		wantReasoning  string
		wantEffort     string
		wantBudget     int
		wantHasBudget  bool
	}{
		{"", "llm", "auto", "", 0, false},
		{"auto", "llm", "auto", "", 0, false},
		{"enabled", "llm", "on", "", -1, true},
		{"disabled", "llm", "", "", 0, true},
		{"low", "llm", "on", "low", -1, true},
		{"high", "llm", "on", "high", -1, true},
		{"max", "llm", "on", "max", -1, true},
		{"", "multimodal", "auto", "", 0, false},
		{"auto", "multimodal", "auto", "", 0, false},
		{"disabled", "multimodal", "off", "", 0, false},
		{"", "embedding", "off", "", 0, false},
		{"high", "reranker", "off", "", 0, false},
	}
	for _, c := range cases {
		r, e, b, hb := localReasoningConfig(c.thinking, c.kind)
		if r != c.wantReasoning || e != c.wantEffort || b != c.wantBudget || hb != c.wantHasBudget {
			t.Fatalf("thinking=%q kind=%q => (%q,%q,%d,%v)，期望 (%q,%q,%d,%v)",
				c.thinking, c.kind, r, e, b, hb, c.wantReasoning, c.wantEffort, c.wantBudget, c.wantHasBudget)
		}
	}
}

// 新丢进模型目录的模型只生成身份模板（路径/类型/投影/草稿），
// 上下文、GPU 层数、缓存、MTP、思考这些运行参数都不写死，
// 由预设生成时按"模型配置 > 类型默认 > 全局默认"补齐。
func TestNewLocalModelInheritsDefaults(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	dir := t.TempDir()
	t.Chdir(dir)
	modelDir := filepath.Join(dir, "models")
	if err := os.MkdirAll(modelDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "plain.gguf"), []byte("gguf"), 0644); err != nil {
		t.Fatal(err)
	}

	GlobalLLMConfig = LLMConfig{}
	added, _, err := ScanLocalModels(modelDir)
	if err != nil || len(added) != 1 {
		t.Fatalf("扫描失败: added=%v err=%v", added, err)
	}
	entry, ok := GlobalLLMConfig.YaraFlow.Models["plain"].(map[string]any)
	if !ok {
		t.Fatal("模型未注册")
	}
	for _, key := range []string{
		"ctx_size", "context_window", "n_gpu_layers",
		"cache_type_k", "cache_type_v", "spec_draft_n_max", "thinking",
	} {
		if _, exists := entry[key]; exists {
			t.Fatalf("新模型模板不应写死 %s: %v", key, entry[key])
		}
	}

	preset := filepath.Join(dir, "preset.ini")
	if err := GeneratePresetFile(preset); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(preset)
	for _, want := range []string{
		"ctx-size = 16384",
		"n-gpu-layers = 99",
		"cache-type-k = q8_0",
		"cache-type-v = q8_0",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("新模型应继承默认 %q:\n%s", want, string(data))
		}
	}
	// 没配置 thinking 就是自动：写 reasoning = auto，交给模型模板。
	if !strings.Contains(string(data), "reasoning = auto") {
		t.Fatalf("没配置思考的模型应写 reasoning = auto:\n%s", string(data))
	}
	if strings.Contains(string(data), "reasoning-budget") {
		t.Fatalf("auto 不应写 reasoning-budget:\n%s", string(data))
	}
}

func TestNormalizeTaskDefaultsOmni(t *testing.T) {
	cfg := YaraFlowConfig{}
	normalizeTaskDefaults(&cfg)
	if cfg.ModelTaskConfig.Omni.Temperature != 0.7 {
		t.Fatalf("omni 默认温度应为 0.7，实际 %v", cfg.ModelTaskConfig.Omni.Temperature)
	}
	if cfg.ModelTaskConfig.Omni.SelectionStrategy != "random" {
		t.Fatalf("omni 默认策略应为 random")
	}
}

// 老配置补办公池只补参数，不补模型（模型由用户/直接写配置决定）。
func TestNormalizeTaskDefaultsOffice(t *testing.T) {
	cfg := YaraFlowConfig{}
	normalizeTaskDefaults(&cfg)
	office := cfg.ModelTaskConfig.Office
	if office.Temperature != 0.3 || office.MaxTokens != 8192 || office.SelectionStrategy != "random" {
		t.Fatalf("office 默认参数不对: %+v", office)
	}
	if len(office.ModelList) != 0 {
		t.Fatalf("空的办公池不该被默认值填上模型: %+v", office.ModelList)
	}
}

// 只有列表里有"真实存在且配了 provider"的模型，才算这个池可用。
func TestHasTaskModelsRequiresUsableModel(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{}
	GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office = TaskConfig{
		ModelList: []string{"missing"}, SelectionStrategy: "first",
	}
	if HasTaskModels("office") {
		t.Fatal("models 表里不存在的模型名不该算可用")
	}

	GlobalLLMConfig.YaraFlow.Models = map[string]any{
		"ok": map[string]any{
			"api_provider": "P", "model_identifier": "ok", "name": "ok",
		},
	}
	GlobalLLMConfig.YaraFlow.APIProviders = []APIProvider{{Name: "P"}}
	GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office.ModelList = []string{"ok"}
	if !HasTaskModels("office") {
		t.Fatal("真实存在且 provider 可用的模型应算可用")
	}
}

func TestParseDeviceOutput(t *testing.T) {
	output := `Available devices:
  Vulkan0: Intel(R) RaptorLake-S Mobile Graphics Controller (24377 MiB, 24377 MiB free)
  Vulkan1: NVIDIA GeForce RTX 5060 Laptop GPU (7899 MiB, 7131 MiB free)
`
	devices := parseDeviceOutput(output)
	if len(devices) != 2 {
		t.Fatalf("应解析出 2 个设备，实际 %d: %+v", len(devices), devices)
	}
	if devices[0].ID != "Vulkan0" || devices[0].VRAMMiB != 24377 {
		t.Fatalf("Vulkan0 解析错误: %+v", devices[0])
	}
	if devices[1].ID != "Vulkan1" || !strings.Contains(devices[1].Name, "NVIDIA") || devices[1].VRAMMiB != 7899 {
		t.Fatalf("Vulkan1 解析错误: %+v", devices[1])
	}
}

func TestScanLocalModelsRecursive(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	dir := t.TempDir()
	t.Chdir(dir)
	modelDir := filepath.Join(dir, "models")
	subDir := filepath.Join(modelDir, "chat")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(subDir, "demo-chat.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf"), 0644); err != nil {
		t.Fatal(err)
	}
	// 投影文件与 TTS 文件不应被注册
	_ = os.WriteFile(filepath.Join(subDir, "mmproj-demo.gguf"), []byte("mmproj"), 0644)
	_ = os.WriteFile(filepath.Join(subDir, "mtp-demo.gguf"), []byte("draft"), 0644)
	_ = os.WriteFile(filepath.Join(modelDir, "demo-tts.gguf"), []byte("tts"), 0644)

	GlobalLLMConfig = LLMConfig{}
	added, removed, err := ScanLocalModels(modelDir)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("首次扫描不应有移除: %v", removed)
	}
	if len(added) != 1 || added[0] != "demo-chat" {
		t.Fatalf("应只注册 demo-chat，实际 %v", added)
	}
	entry, ok := GlobalLLMConfig.YaraFlow.Models["demo-chat"].(map[string]any)
	if !ok {
		t.Fatalf("模型未注册")
	}
	if entry["model_path"] != modelPath {
		t.Fatalf("model_path 不正确: %v", entry["model_path"])
	}
	if len(GlobalLLMConfig.YaraFlow.ModelTaskConfig.Replyer.ModelList) != 0 {
		t.Fatalf("扫描不应自动加入任务池")
	}

	added, _, err = ScanLocalModels(modelDir)
	if err != nil || len(added) != 0 {
		t.Fatalf("重复扫描不应新增: added=%v err=%v", added, err)
	}

	if err := os.Remove(modelPath); err != nil {
		t.Fatal(err)
	}
	_, removed, err = ScanLocalModels(modelDir)
	if err != nil {
		t.Fatalf("清理扫描失败: %v", err)
	}
	if len(removed) != 1 || removed[0] != "demo-chat" {
		t.Fatalf("应移除已删除的模型，实际 %v", removed)
	}
}

func TestInstallEngineZip(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	dir := t.TempDir()
	t.Chdir(dir)
	enginePath := filepath.Join(dir, "models", "llama.cpp", "llama-server.exe")

	GlobalLLMConfig = LLMConfig{}
	GlobalLLMConfig.YaraFlow.LocalModels = LocalModelsConfig{
		Enabled:    true,
		EnginePath: enginePath,
		Port:       65533, // 测试端口，避免误杀本机服务
	}

	// 构造官方发布包结构：顶层目录 + 引擎与依赖 DLL
	zipPath := filepath.Join(dir, "engine.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(f)
	for name, content := range map[string]string{
		"llama-b11854-bin-win-vulkan-x64/llama-server.exe": "exe",
		"llama-b11854-bin-win-vulkan-x64/ggml.dll":         "dll",
	} {
		w, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if err := InstallEngineZip(zipPath); err != nil {
		t.Fatalf("安装引擎失败: %v", err)
	}
	if _, err := os.Stat(enginePath); err != nil {
		t.Fatalf("引擎未安装到目标路径: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(enginePath), "ggml.dll")); err != nil {
		t.Fatalf("依赖 DLL 未一并安装: %v", err)
	}
}

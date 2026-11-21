package llm

import "testing"

// 办公池模型没写 context_window 时不应按模型名猜窗口，返回 0，交给通用办公额度。
func TestOfficeContextWindowRequiresConfig(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		Models: map[string]any{
			"glm-5.3-flash": map[string]any{
				"api_provider":     "智谱AI",
				"model_identifier": "glm-5.3-flash",
				"name":             "glm-5.3-flash",
			},
		},
		ModelTaskConfig: ModelTaskConfig{Office: TaskConfig{
			ModelList: []string{"glm-5.3-flash"},
			MaxTokens: 8192,
		}},
	}}

	if got := OfficeContextWindow(); got != 0 {
		t.Fatalf("没写 context_window 时应返回 0（走通用额度），实际 %d", got)
	}
	if got := OfficeMaxOutputTokens(); got != 8192 {
		t.Fatalf("OfficeMaxOutputTokens() = %d, 期望 8192", got)
	}
}

// 配置里显式写了 context_window 时，应以配置为准。
func TestOfficeContextWindowUsesConfig(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		Models: map[string]any{
			"glm-5.3-flash": map[string]any{
				"api_provider":     "智谱AI",
				"model_identifier": "glm-5.3-flash",
				"name":             "glm-5.3-flash",
				"context_window":   float64(200000),
			},
		},
		ModelTaskConfig: ModelTaskConfig{Office: TaskConfig{
			ModelList: []string{"glm-5.3-flash"},
		}},
	}}

	if got := OfficeContextWindow(); got != 200000 {
		t.Fatalf("OfficeContextWindow() = %d, 期望配置值 200000", got)
	}
}

// 本地模型没写 context_window 时，按 llama-server 实际启动的 ctx-size 计算：
// 没单独配置的模型直接用全局默认（现在默认 16384），不能再当成"窗口未知"。
func TestOfficeContextWindowFallsBackToLocalPreset(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{{Name: "LocalLLM", ClientType: "local"}},
		Models: map[string]any{
			"gemma-local": map[string]any{
				"api_provider":     "LocalLLM",
				"model_identifier": "gemma-local",
				"name":             "gemma-local",
				"model_path":       "models/gemma.gguf",
				"mmproj_path":      "models/mmproj.gguf",
				"model_type":       "multimodal",
			},
		},
		ModelTaskConfig: ModelTaskConfig{Office: TaskConfig{
			ModelList: []string{"gemma-local"},
			MaxTokens: 8192,
		}},
	}}

	if got := OfficeContextWindow(); got != 16384 {
		t.Fatalf("没单独配置的多模态模型应使用默认 16384，实际 %d", got)
	}
	warns := OfficePoolWarnings()
	if len(warns) != 1 {
		t.Fatalf("16384 的办公模型应产生一条窗口偏小告警，实际 %v", warns)
	}
}

// 多模态模型也遵循页面上的默认上下文，不再被固定成 8192。
func TestOfficeContextWindowMultimodalUsesConfiguredCTX(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{{Name: "LocalLLM", ClientType: "local"}},
		LocalModels: LocalModelsConfig{
			CtxSize: 16384,
			// 非空运行字段：否则 LocalServerConfig 会按"旧版空配置"整体走默认值。
			EnginePath: "models/llama.cpp/llama-server.exe",
			ModelsDir:  "models",
			PresetFile: "models/models.auto.ini",
			Port:       8080,
		},
		Models: map[string]any{
			"gemma-local": map[string]any{
				"api_provider":     "LocalLLM",
				"model_identifier": "gemma-local",
				"name":             "gemma-local",
				"model_path":       "models/gemma.gguf",
				"mmproj_path":      "models/mmproj.gguf",
				"model_type":       "multimodal",
			},
		},
		ModelTaskConfig: ModelTaskConfig{Office: TaskConfig{
			ModelList: []string{"gemma-local"},
			MaxTokens: 8192,
		}},
	}}

	if got := OfficeContextWindow(); got != 16384 {
		t.Fatalf("多模态应使用配置的 16384，实际 %d", got)
	}
	// 全局值也没配时回到代码默认值（16384），不是旧的 8192 硬编码。
	GlobalLLMConfig.YaraFlow.LocalModels.CtxSize = 0
	if got := OfficeContextWindow(); got != 16384 {
		t.Fatalf("全局值缺失时应回到默认 16384，实际 %d", got)
	}
}

// 本地模型可以显式写 ctx_size 覆盖类型默认值；context_window 仍然优先级最高。
func TestEffectiveLocalContextWindowPrecedence(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{{Name: "LocalLLM", ClientType: "local"}},
		Models: map[string]any{
			"qwen-local": map[string]any{
				"api_provider":     "LocalLLM",
				"model_identifier": "qwen-local",
				"name":             "qwen-local",
				"model_path":       "models/qwen.gguf",
				"ctx_size":         float64(32768),
			},
			"qwen-declared": map[string]any{
				"api_provider":     "LocalLLM",
				"model_identifier": "qwen-declared",
				"name":             "qwen-declared",
				"model_path":       "models/qwen.gguf",
				"ctx_size":         float64(32768),
				"context_window":   float64(65536),
			},
		},
		ModelTaskConfig: ModelTaskConfig{Office: TaskConfig{
			ModelList: []string{"qwen-local"},
		}},
	}}

	if got := OfficeContextWindow(); got != 32768 {
		t.Fatalf("ctx_size 覆盖后应为 32768，实际 %d", got)
	}
	GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office.ModelList = []string{"qwen-declared"}
	if got := OfficeContextWindow(); got != 65536 {
		t.Fatalf("context_window 应优先于本地预设，实际 %d", got)
	}
}

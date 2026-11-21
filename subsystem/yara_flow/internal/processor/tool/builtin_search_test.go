package tool

import (
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

func TestResolveSearchBackend(t *testing.T) {
	old := llm.GlobalLLMConfig.YaraFlow.APIProviders
	defer func() { llm.GlobalLLMConfig.YaraFlow.APIProviders = old }()
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("MOONSHOT_API_KEY", "")

	// 默认（provider 为空）走本地抓取，即使配了 key 也不擅自切 API。
	llm.GlobalLLMConfig.YaraFlow.APIProviders = []llm.APIProvider{
		{Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-1234567890abcdefghij"},
	}
	if backend, _, _ := resolveSearchBackend(config.WebSearchConfig{}); backend != "scrape" {
		t.Fatalf("默认应走抓取，实际 %s", backend)
	}

	// 占位符 key 不能当成可用密钥。
	llm.GlobalLLMConfig.YaraFlow.APIProviders = []llm.APIProvider{
		{Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", APIKey: "your-api-key-here"},
	}
	if backend, _, _ := resolveSearchBackend(config.WebSearchConfig{Provider: "deepseek"}); backend != "scrape" {
		t.Fatalf("占位符 key 应回退抓取，实际 %s", backend)
	}

	// 指定 DeepSeek：走 API，并补默认基址。
	llm.GlobalLLMConfig.YaraFlow.APIProviders = []llm.APIProvider{
		{Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-1234567890abcdefghij"},
	}
	backend, base, key := resolveSearchBackend(config.WebSearchConfig{Provider: "deepseek"})
	if backend != "deepseek" || key == "" || base != "https://api.deepseek.com/v1/tools" {
		t.Fatalf("应走 DeepSeek：backend=%s base=%s key=%v", backend, base, key != "")
	}

	// Kimi 从环境变量解析密钥。
	t.Setenv("MOONSHOT_API_KEY", "sk-kimi-1234567890abcdef")
	backend, base, key = resolveSearchBackend(config.WebSearchConfig{Provider: "kimi"})
	if backend != "kimi" || key == "" || base != "https://api.moonshot.cn/v1/tools" {
		t.Fatalf("应走 Kimi：backend=%s base=%s key=%v", backend, base, key != "")
	}

	// auto 有可用 Kimi key（环境变量）时选 Kimi。
	llm.GlobalLLMConfig.YaraFlow.APIProviders = nil
	if backend, _, _ := resolveSearchBackend(config.WebSearchConfig{Provider: "auto"}); backend != "kimi" {
		t.Fatalf("auto 应选 Kimi，实际 %s", backend)
	}
}

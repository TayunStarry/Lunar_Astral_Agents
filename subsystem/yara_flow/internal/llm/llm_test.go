package llm

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"

	"YaraFlow/internal/logger"
)

func init() {
	// 初始化 no-op logger 避免测试中 nil pointer
	logger.Logger = zap.NewNop()
	logger.Sugar = logger.Logger.Sugar()
}

// ── CircuitBreaker 测试 ──

func TestNewCircuitBreaker_DefaultConfig(t *testing.T) {
	cb := NewCircuitBreaker(CircuitBreakerConfig{})
	if cb == nil {
		t.Fatal("NewCircuitBreaker 不应返回 nil")
	}
	if cb.State() != CircuitClosed {
		t.Errorf("初始状态应为 CircuitClosed, 实际 %s", cb.State())
	}
}

func TestNewCircuitBreaker_CustomConfig(t *testing.T) {
	cfg := CircuitBreakerConfig{
		FailureThreshold: 3,
		SuccessThreshold: 3,
		WindowDuration:   30 * time.Second,
		OpenDuration:     10 * time.Second,
		HalfOpenMaxReqs:  2,
	}
	cb := NewCircuitBreaker(cfg)
	if cb == nil {
		t.Fatal("NewCircuitBreaker 不应返回 nil")
	}
	if cb.config.FailureThreshold != 3 {
		t.Errorf("FailureThreshold 应为 3, 实际 %d", cb.config.FailureThreshold)
	}
	if cb.config.SuccessThreshold != 3 {
		t.Errorf("SuccessThreshold 应为 3, 实际 %d", cb.config.SuccessThreshold)
	}
	if cb.config.HalfOpenMaxReqs != 2 {
		t.Errorf("HalfOpenMaxReqs 应为 2, 实际 %d", cb.config.HalfOpenMaxReqs)
	}
}

func TestNewCircuitBreaker_ZeroValues(t *testing.T) {
	cb := NewCircuitBreaker(CircuitBreakerConfig{
		FailureThreshold: 0,
		SuccessThreshold: 0,
		WindowDuration:   0,
		OpenDuration:     0,
		HalfOpenMaxReqs:  0,
	})
	if cb.config.FailureThreshold != 5 {
		t.Errorf("零值 FailureThreshold 应默认 5, 实际 %d", cb.config.FailureThreshold)
	}
	if cb.config.SuccessThreshold != 2 {
		t.Errorf("零值 SuccessThreshold 应默认 2, 实际 %d", cb.config.SuccessThreshold)
	}
	if cb.config.HalfOpenMaxReqs != 1 {
		t.Errorf("零值 HalfOpenMaxReqs 应默认 1, 实际 %d", cb.config.HalfOpenMaxReqs)
	}
}

func TestCircuitBreaker_Allow_Closed(t *testing.T) {
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	// 在关闭状态下，请求应该被允许
	for i := 0; i < 4; i++ {
		if err := cb.Allow(); err != nil {
			t.Errorf("关闭状态下第 %d 次 Allow 应成功: %v", i+1, err)
		}
	}
}

func TestCircuitBreaker_Allow_OpenByFailures(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	cfg.FailureThreshold = 3
	cfg.WindowDuration = 10 * time.Second
	cb := NewCircuitBreaker(cfg)

	// 记录 3 次失败，触发熔断
	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}

	// 现在应该拒绝
	if err := cb.Allow(); err == nil {
		t.Error("3 次失败后 Allow 应返回错误")
	}
	if cb.State() != CircuitOpen {
		t.Errorf("3 次失败后状态应为 CircuitOpen, 实际 %s", cb.State())
	}
}

func TestCircuitBreaker_OpenToHalfOpen(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	cfg.FailureThreshold = 3
	cfg.OpenDuration = 10 * time.Millisecond
	cfg.WindowDuration = 10 * time.Second
	cb := NewCircuitBreaker(cfg)

	// 触发熔断
	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}
	if cb.State() != CircuitOpen {
		t.Fatal("应为 CircuitOpen 状态")
	}

	// 等待 OpenDuration 后，应变为 half-open 并允许试探
	time.Sleep(20 * time.Millisecond)
	if err := cb.Allow(); err != nil {
		t.Errorf("OpenDuration 后应允许试探请求: %v", err)
	}
}

func TestCircuitBreaker_HalfOpenSuccess(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	cfg.FailureThreshold = 3
	cfg.SuccessThreshold = 2
	cfg.OpenDuration = 10 * time.Millisecond
	cfg.WindowDuration = 10 * time.Second
	cb := NewCircuitBreaker(cfg)

	// 触发熔断
	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}
	time.Sleep(20 * time.Millisecond)

	// 半开状态下允许一个请求
	if err := cb.Allow(); err != nil {
		t.Fatalf("半开状态应允许试探: %v", err)
	}

	// 记录 2 次成功，应恢复
	cb.RecordSuccess()
	cb.RecordSuccess()
	if cb.State() != CircuitClosed {
		t.Errorf("连续成功 %d 次后应恢复为 CircuitClosed, 实际 %s", cfg.SuccessThreshold, cb.State())
	}
}

func TestCircuitBreaker_HalfOpenFailure(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	cfg.FailureThreshold = 3
	cfg.SuccessThreshold = 2
	cfg.OpenDuration = 10 * time.Millisecond
	cfg.WindowDuration = 10 * time.Second
	cb := NewCircuitBreaker(cfg)

	// 触发熔断
	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}
	time.Sleep(20 * time.Millisecond)

	// 半开试探
	if err := cb.Allow(); err != nil {
		t.Fatalf("半开状态应允许试探: %v", err)
	}

	// 半开状态下失败，应重新打开
	cb.RecordFailure()
	if cb.State() != CircuitOpen {
		t.Errorf("半开探测失败后应重新打开, 实际 %s", cb.State())
	}
}

func TestCircuitBreaker_RecordSuccess_Closed(t *testing.T) {
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	cb.RecordFailure()
	cb.RecordFailure()
	// 成功应清空失败记录
	cb.RecordSuccess()
	if cb.FailureCount() != 0 {
		t.Errorf("成功应清空失败记录, 实际 %d 条", cb.FailureCount())
	}
}

func TestCircuitBreaker_Reset(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	cfg.FailureThreshold = 3
	cb := NewCircuitBreaker(cfg)

	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}
	if cb.State() != CircuitOpen {
		t.Fatal("应为 CircuitOpen 状态")
	}

	cb.Reset()
	if cb.State() != CircuitClosed {
		t.Errorf("Reset 后应为 CircuitClosed, 实际 %s", cb.State())
	}
	if cb.FailureCount() != 0 {
		t.Errorf("Reset 后失败计数应为 0, 实际 %d", cb.FailureCount())
	}
}

func TestCircuitBreaker_Status(t *testing.T) {
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	status := cb.Status()
	if status["state"] != "closed" {
		t.Errorf("status state 应为 closed, 实际 %v", status["state"])
	}
	if status["failure_count"] != 0 {
		t.Errorf("初始 failure_count 应为 0, 实际 %v", status["failure_count"])
	}
}

func TestCircuitBreaker_FailureCount(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	cfg.FailureThreshold = 10
	cfg.WindowDuration = 10 * time.Second
	cb := NewCircuitBreaker(cfg)

	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}
	if cb.FailureCount() != 3 {
		t.Errorf("FailureCount 应为 3, 实际 %d", cb.FailureCount())
	}
}

func TestCircuitState_String(t *testing.T) {
	tests := []struct {
		state    CircuitState
		expected string
	}{
		{CircuitClosed, "closed"},
		{CircuitOpen, "open"},
		{CircuitHalfOpen, "half-open"},
		{CircuitState(99), "unknown"},
	}

	for _, tt := range tests {
		if tt.state.String() != tt.expected {
			t.Errorf("CircuitState(%d).String() = %q, 期望 %q", tt.state, tt.state.String(), tt.expected)
		}
	}
}

// ── DefaultCircuitBreakerConfig 测试 ──

func TestDefaultCircuitBreakerConfig(t *testing.T) {
	cfg := DefaultCircuitBreakerConfig()
	if cfg.FailureThreshold != 5 {
		t.Errorf("FailureThreshold 应为 5, 实际 %d", cfg.FailureThreshold)
	}
	if cfg.SuccessThreshold != 2 {
		t.Errorf("SuccessThreshold 应为 2, 实际 %d", cfg.SuccessThreshold)
	}
	if cfg.HalfOpenMaxReqs != 1 {
		t.Errorf("HalfOpenMaxReqs 应为 1, 实际 %d", cfg.HalfOpenMaxReqs)
	}
}

// ── toFloat64 测试 ──

func TestToFloat64(t *testing.T) {
	tests := []struct {
		input    any
		expected float64
		ok       bool
	}{
		{float64(3.14), 3.14, true},
		{int(42), 42.0, true},
		{int64(99), 99.0, true},
		{"not a number", 0, false},
		{nil, 0, false},
	}

	for _, tt := range tests {
		val, ok := toFloat64(tt.input)
		if ok != tt.ok {
			t.Errorf("toFloat64(%v) ok = %v, 期望 %v", tt.input, ok, tt.ok)
		}
		if ok && val != tt.expected {
			t.Errorf("toFloat64(%v) = %f, 期望 %f", tt.input, val, tt.expected)
		}
	}
}

// ── ValidateRole 测试 ──

func TestValidateRole(t *testing.T) {
	tests := []struct {
		role     string
		expected bool
	}{
		{"user", true},
		{"USER", true},
		{"assistant", true},
		{"Assistant", true},
		{"system", true},
		{"SYSTEM", true},
		{"admin", false},
		{"", false},
		{"tool", true},
	}

	for _, tt := range tests {
		if ValidateRole(tt.role) != tt.expected {
			t.Errorf("ValidateRole(%q) = %v, 期望 %v", tt.role, !tt.expected, tt.expected)
		}
	}
}

// ── findProviderByName 测试 ──

func TestFindProviderByName(t *testing.T) {
	providers := []APIProvider{
		{Name: "DeepSeek", BaseURL: "https://api.deepseek.com"},
		{Name: "BaiLian", BaseURL: "https://api.bailian.com"},
		{Name: "Google", BaseURL: "https://api.google.com"},
	}

	tests := []struct {
		name     string
		expected string
		nilOK    bool
	}{
		{"DeepSeek", "https://api.deepseek.com", false},
		{"BaiLian", "https://api.bailian.com", false},
		{"Google", "https://api.google.com", false},
		{"NonExistent", "", true},
		{"", "", true},
	}

	for _, tt := range tests {
		result := findProviderByName(providers, tt.name)
		if tt.nilOK {
			if result != nil {
				t.Errorf("findProviderByName(%q) 应返回 nil", tt.name)
			}
		} else {
			if result == nil {
				t.Errorf("findProviderByName(%q) 不应返回 nil", tt.name)
			} else if result.BaseURL != tt.expected {
				t.Errorf("findProviderByName(%q).BaseURL = %q, 期望 %q", tt.name, result.BaseURL, tt.expected)
			}
		}
	}
}

// ── parseModelConfig 测试 ──

func TestParseModelConfig(t *testing.T) {
	entry := map[string]any{
		"model_identifier":  "gpt-4",
		"name":              "GPT-4",
		"api_provider":      "OpenAI",
		"price_in":          float64(0.03),
		"price_out":         float64(0.06),
		"force_stream_mode": true,
		"temperature":       float64(0.8),
		"max_tokens":        float64(4096),
	}

	taskCfg := &TaskConfig{
		Temperature: 0.7,
		MaxTokens:   2048,
	}

	cfg := parseModelConfig(entry, taskCfg)
	if cfg.ModelIdentifier != "gpt-4" {
		t.Errorf("ModelIdentifier = %q, 期望 gpt-4", cfg.ModelIdentifier)
	}
	if cfg.Name != "GPT-4" {
		t.Errorf("Name = %q, 期望 GPT-4", cfg.Name)
	}
	if cfg.APIProvider != "OpenAI" {
		t.Errorf("APIProvider = %q, 期望 OpenAI", cfg.APIProvider)
	}
	if cfg.PriceIn != 0.03 {
		t.Errorf("PriceIn = %f, 期望 0.03", cfg.PriceIn)
	}
	if cfg.PriceOut != 0.06 {
		t.Errorf("PriceOut = %f, 期望 0.06", cfg.PriceOut)
	}
	if *cfg.Temperature != 0.8 {
		t.Errorf("Temperature = %f, 期望 0.8", *cfg.Temperature)
	}
	if *cfg.MaxTokens != 4096 {
		t.Errorf("MaxTokens = %d, 期望 4096", *cfg.MaxTokens)
	}
}

func TestParseModelConfig_NonMapEntry(t *testing.T) {
	taskCfg := &TaskConfig{Temperature: 0.7}
	cfg := parseModelConfig("not a map", taskCfg)
	if cfg.ModelIdentifier != "" {
		t.Errorf("非 map 入口应返回空 ModelConfig")
	}
}

func TestParseModelConfig_FallbackDefaults(t *testing.T) {
	entry := map[string]any{
		"model_identifier": "gpt-3.5",
	}
	taskCfg := &TaskConfig{
		Temperature: 0.5,
		MaxTokens:   1024,
	}

	cfg := parseModelConfig(entry, taskCfg)
	if *cfg.Temperature != 0.5 {
		t.Errorf("未设置 temperature 时应用 task 默认值: 期望 0.5, 实际 %f", *cfg.Temperature)
	}
	if *cfg.MaxTokens != 1024 {
		t.Errorf("未设置 max_tokens 时应用 task 默认值: 期望 1024, 实际 %d", *cfg.MaxTokens)
	}
}

// ── selectModel 测试 ──

func TestSelectModel_SingleModel(t *testing.T) {
	modelList := []string{"gpt-4"}
	result := selectModel(modelList, "random")
	if result != "gpt-4" {
		t.Errorf("单个模型应直接返回, 实际 %q", result)
	}
}

func TestSelectModel_EmptyList(t *testing.T) {
	result := selectModel([]string{}, "random")
	if result != "" {
		t.Errorf("空列表应返回空字符串, 实际 %q", result)
	}
}

func TestSelectModel_DefaultStrategy(t *testing.T) {
	modelList := []string{"model-a", "model-b", "model-c"}
	result := selectModel(modelList, "unknown_strategy")
	// 默认策略选第一个
	if result != "model-a" {
		t.Errorf("默认策略应返回第一个模型, 实际 %q", result)
	}
}

func TestSelectModel_RandomStrategy(t *testing.T) {
	modelList := []string{"model-a", "model-b", "model-c"}
	// 运行多次，确保不会 panic
	for i := 0; i < 10; i++ {
		result := selectModel(modelList, "random")
		found := false
		for _, m := range modelList {
			if m == result {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("随机策略返回了不在列表中的模型: %q", result)
		}
	}
}

func TestSelectModel_BalanceStrategy(t *testing.T) {
	modelList := []string{"model-a", "model-b"}
	// 重置使用计数
	modelUsageMu.Lock()
	modelUsageCounts = make(map[string]int64)
	modelUsageMu.Unlock()

	result := selectModel(modelList, "balance")
	if result != "model-a" && result != "model-b" {
		t.Errorf("balance 策略应返回列表中的模型, 实际 %q", result)
	}
}

// ── NewPooledClient 测试 ──

func TestNewPooledClient(t *testing.T) {
	client := NewPooledClient(30 * time.Second)
	if client == nil {
		t.Fatal("NewPooledClient 不应返回 nil")
	}
	if client.Timeout != 30*time.Second {
		t.Errorf("Timeout 应为 30s, 实际 %v", client.Timeout)
	}
	if client.Transport != DefaultTransport {
		t.Error("应使用全局 DefaultTransport")
	}
}

// ── StatsCollector 测试 ──

func TestStatsCollector_Record(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("gpt-4", "OpenAI", "chat", 100, 50, 500, 0.0, true)
	s.Record("gpt-3.5", "OpenAI", "chat", 200, 100, 300, 0.0, false)

	if len(s.records) != 2 {
		t.Errorf("Record 后应有 2 条记录, 实际 %d", len(s.records))
	}
	if s.records[0].Model != "gpt-4" {
		t.Errorf("第一条记录 Model = %q, 期望 gpt-4", s.records[0].Model)
	}
	if s.records[0].PromptTokens != 100 {
		t.Errorf("第一条记录 PromptTokens = %d, 期望 100", s.records[0].PromptTokens)
	}
	if s.records[1].Success {
		t.Error("第二条记录 Success 应为 false")
	}
}

func TestStatsCollector_MaxSize(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 10),
		maxSize: 5,
	}

	for i := 0; i < 10; i++ {
		s.Record("gpt-4", "OpenAI", "chat", 1, 1, 1, 0.0, true)
	}

	if len(s.records) > 5 {
		t.Errorf("记录数不应超过 maxSize=5, 实际 %d", len(s.records))
	}
}

func TestStatsCollector_GetRecentRecords(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("model-a", "p1", "chat", 1, 1, 1, 0.0, true)
	s.Record("model-b", "p2", "chat", 2, 2, 2, 0.0, true)
	s.Record("model-c", "p3", "chat", 3, 3, 3, 0.0, true)

	records := s.GetRecentRecords(2)
	if len(records) != 2 {
		t.Errorf("GetRecentRecords(2) 应返回 2 条, 实际 %d", len(records))
	}
	// 最近的在后面
	if records[1].Model != "model-c" {
		t.Errorf("最新记录应为 model-c, 实际 %q", records[1].Model)
	}
	if records[0].Model != "model-b" {
		t.Errorf("次新记录应为 model-b, 实际 %q", records[0].Model)
	}
}

func TestStatsCollector_GetRecentRecords_MoreThanAvailable(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("model-a", "p1", "chat", 1, 1, 1, 0.0, true)

	records := s.GetRecentRecords(5)
	if len(records) != 1 {
		t.Errorf("请求 5 条但只有 1 条, 应返回 1, 实际 %d", len(records))
	}
}

func TestStatsCollector_GetTotalCalls(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("model-a", "p1", "chat", 1, 1, 1, 0.0, true)
	s.Record("model-b", "p2", "chat", 2, 2, 2, 0.0, true)

	count := s.GetTotalCalls()
	if count != 2 {
		t.Errorf("GetTotalCalls 应为 2, 实际 %d", count)
	}
}

func TestStatsCollector_GetCallTrend(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("model-a", "p1", "chat", 1, 1, 1, 0.0, true)

	trend := s.GetCallTrend()
	if len(trend) != 24 {
		t.Errorf("GetCallTrend 应返回 24 个数据点, 实际 %d", len(trend))
	}
}

func TestStatsCollector_GetTokenUsage(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("gpt-4", "OpenAI", "chat", 100, 50, 500, 0.0, true)
	s.Record("gpt-4", "OpenAI", "chat", 100, 50, 300, 0.0, true)

	usage := s.GetTokenUsage()
	// 按天聚合，最近7天，每天一条记录
	if len(usage) != 7 {
		t.Errorf("应有 7 天的使用统计, 实际 %d", len(usage))
	}
	// 今天的数据应包含两条记录的总和
	today := usage[6]
	totalTokens := today["total_tokens"].(int)
	if totalTokens != 300 {
		t.Errorf("今天总 Token 应为 300, 实际 %d", totalTokens)
	}
}

func TestStatsCollector_GetModelUsage(t *testing.T) {
	s := &StatsCollector{
		records: make([]CallRecord, 0, 100),
		maxSize: 100,
	}

	s.Record("model-a", "p1", "replyer", 100, 50, 1000, 10, true)
	s.Record("model-a", "p1", "planner", 200, 100, 3000, 20, true)
	s.Record("model-a", "p1", "replyer", 0, 0, 500, 0, false)
	s.Record("model-b", "p2", "chat", 10, 10, 100, 0, true)

	usage := s.GetModelUsage(24)
	if len(usage) != 2 {
		t.Fatalf("应聚合出 2 个模型, 实际 %d", len(usage))
	}
	// 调用次数多的排前面
	if usage[0].Model != "model-a" {
		t.Fatalf("首个模型应为 model-a, 实际 %q", usage[0].Model)
	}
	got := usage[0]
	if got.Requests != 3 || got.Success != 2 || got.Failure != 1 {
		t.Errorf("调用计数错误: requests=%d success=%d failure=%d", got.Requests, got.Success, got.Failure)
	}
	if got.PromptTokens != 300 || got.CompletionTokens != 150 || got.TotalTokens != 450 {
		t.Errorf("Token 汇总错误: prompt=%d completion=%d total=%d", got.PromptTokens, got.CompletionTokens, got.TotalTokens)
	}
	if got.AvgLatencyMs != 1500 {
		t.Errorf("平均耗时应为 1500ms, 实际 %f", got.AvgLatencyMs)
	}
	if got.TaskTypes["replyer"] != 2 || got.TaskTypes["planner"] != 1 {
		t.Errorf("任务类型计数错误: %v", got.TaskTypes)
	}
	if got.FailureRate != float64(1)/float64(3) {
		t.Errorf("失败率错误: %f", got.FailureRate)
	}
}

// TestStatsCollector_CacheCost 验证缓存命中 token 按缓存单价计费，并统计命中率与节省金额。
func TestStatsCollector_CacheCost(t *testing.T) {
	oldModels := GlobalLLMConfig.YaraFlow.Models
	GlobalLLMConfig.YaraFlow.Models = map[string]any{
		"cache-model": map[string]any{
			"price_in":    float64(2),
			"price_out":   float64(8),
			"price_cache": float64(0.5),
		},
	}
	defer func() { GlobalLLMConfig.YaraFlow.Models = oldModels }()

	s := &StatsCollector{records: make([]CallRecord, 0, 10), maxSize: 10}
	s.Record("cache-model", "p1", "replyer", 1_000_000, 100_000, 1000, 0, true, 400_000)
	// 没有缓存上报能力的调用（如 embedding）不参与命中率分母
	s.Record("cache-model", "p1", "replyer", 1_000_000, 100_000, 1000, 0, true)
	// 未上报缓存的记录即使带着 cached_tokens，也不能算进命中数和命中率
	s.records = append(s.records, CallRecord{
		Time:         time.Now(),
		Model:        "cache-model",
		Provider:     "p1",
		PromptTokens: 1_000_000,
		CompTokens:   100_000,
		CachedTokens: 300_000,
		Success:      true,
	})

	usage := s.GetModelUsage(24)
	if len(usage) != 1 {
		t.Fatalf("应聚合出 1 个模型, 实际 %d", len(usage))
	}
	got := usage[0]
	if got.PromptTokens != 3_000_000 {
		t.Errorf("PromptTokens = %d, 期望 3000000", got.PromptTokens)
	}
	if got.CachedTokens != 400_000 {
		t.Errorf("CachedTokens = %d, 期望 400000（未上报缓存的记录不计入）", got.CachedTokens)
	}
	if got.CacheHitRate != 0.4 {
		t.Errorf("CacheHitRate = %f, 期望 0.4（未上报缓存的调用不应参与分母）", got.CacheHitRate)
	}
	if got.CacheTrackedTokens != 1_000_000 {
		t.Errorf("CacheTrackedTokens = %d, 期望 1000000", got.CacheTrackedTokens)
	}
	if diff := got.Cost - 7.8; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("Cost = %f, 期望 7.8", got.Cost)
	}
	if diff := got.CacheSavedCost - 0.6; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("CacheSavedCost = %f, 期望 0.6", got.CacheSavedCost)
	}
}

// ── ErrCircuitOpen 测试 ──

func TestErrCircuitOpen(t *testing.T) {
	if ErrCircuitOpen.Error() == "" {
		t.Error("ErrCircuitOpen 应有错误消息")
	}
}

// ReloadConfig 必须整体替换配置：json.Unmarshal 对非 nil map 是合并语义，
// 解析进旧结构体会让已删除的模型残留在内存里。
func TestReloadConfig_RemovesDeletedModels(t *testing.T) {
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "local_data"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(originalDir)

	configPath := filepath.Join("local_data", "lunar_config.json")
	configPathOverride = filepath.Join(dir, configPath)
	defer func() { configPathOverride = "" }()
	writeConfig := func(models string) {
		content := `{"yara_flow":{"models":{` + models + `},"model_task_config":{}}}`
		if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeConfig(`"m1":{"name":"m1","model_identifier":"m1"},"m2":{"name":"m2","model_identifier":"m2"}`)
	if err := ReloadConfig(); err != nil {
		t.Fatalf("首次重载失败: %v", err)
	}

	writeConfig(`"m2":{"name":"m2","model_identifier":"m2"}`)
	if err := ReloadConfig(); err != nil {
		t.Fatalf("二次重载失败: %v", err)
	}
	if _, exists := GlobalLLMConfig.YaraFlow.Models["m1"]; exists {
		t.Error("已从配置文件删除的模型仍残留在内存配置中")
	}
	if _, exists := GlobalLLMConfig.YaraFlow.Models["m2"]; !exists {
		t.Error("未删除的模型应在重载后保留")
	}
}

// TestThinkingParams 验证 thinking/reasoning_effort 的下发：
// 始终思考型模型不能被下发 disabled，档位要能透传给 reasoning_effort。
func TestThinkingParams(t *testing.T) {
	thinkingType := func(p *OpenAIProvider) string {
		m, ok := p.thinkingParam().(map[string]any)
		if !ok {
			return ""
		}
		s, _ := m["type"].(string)
		return s
	}

	// 没配置：不发任何思考参数，交给服务端按模型自身默认处理。
	p := NewOpenAIProvider(ProviderConfig{Model: "glm-5.3-flash", Timeout: 300})
	if p.thinkingParam() != nil {
		t.Errorf("未配置 thinking 时不应下发参数，got %v", p.thinkingParam())
	}
	if got := p.reasoningEffortParam(); got != "" {
		t.Errorf("未配置时不发 reasoning_effort，got %q", got)
	}

	// 未收录模型也一样：不替它猜开关。
	p = NewOpenAIProvider(ProviderConfig{Model: "some-unknown-model", Timeout: 120})
	if p.thinkingParam() != nil {
		t.Errorf("未收录模型未配置时不应下发 thinking，got %v", p.thinkingParam())
	}
	if got := p.reasoningEffortParam(); got != "" {
		t.Errorf("未收录模型不应下发 reasoning_effort，got %q", got)
	}

	// 用户显式填 low/high/max 时直接透传档位
	p = NewOpenAIProvider(ProviderConfig{Model: "glm-5.3-flash", Thinking: "max", Timeout: 300})
	if got := thinkingType(p); got != "enabled" {
		t.Errorf("thinking=max 应下发 enabled，got %q", got)
	}
	if got := p.reasoningEffortParam(); got != "max" {
		t.Errorf("thinking=max 应透传 reasoning_effort=max，got %q", got)
	}

	// 显式关闭才发 disabled，显式"自动"等同于不配置。
	p = NewOpenAIProvider(ProviderConfig{Model: "some-unknown-model", Thinking: "disabled", Timeout: 120})
	if got := thinkingType(p); got != "disabled" {
		t.Errorf("thinking=disabled 应下发 disabled，got %q", got)
	}
	p = NewOpenAIProvider(ProviderConfig{Model: "some-unknown-model", Thinking: "auto", Timeout: 120})
	if p.thinkingParam() != nil || p.reasoningEffortParam() != "" {
		t.Errorf("thinking=auto 不应下发思考参数，got %v / %q", p.thinkingParam(), p.reasoningEffortParam())
	}
}

// TestAlwaysThinkingDegrade 验证智谱 1210（始终思考、不支持关闭）会改为开启思考后立即重试
func TestAlwaysThinkingDegrade(t *testing.T) {
	p := NewOpenAIProvider(ProviderConfig{Model: "glm-5.3-flash", Thinking: "disabled", Timeout: 30})
	err := errors.New(`API error: 该模型始终思考，不支持关闭思考；请使用 low、high 或 max。 (type: , code: 1210)`)

	if got := p.degradeUnsupportedParam(err); got != paramDegradeRetry {
		t.Fatalf("始终思考错误应返回 paramDegradeRetry，got %v", got)
	}
	m, _ := p.thinkingParam().(map[string]any)
	if m["type"] != "enabled" {
		t.Errorf("降级后应强制开启思考，got %v", m)
	}
	if got := p.reasoningEffortParam(); got != "" {
		t.Errorf("降级后不替模型指定强度，got %q", got)
	}

	// 已强制开启后再次收到同类错误：说明不是关闭导致的问题，应放弃该模型
	if got := p.degradeUnsupportedParam(err); got != paramDegradeAbort {
		t.Errorf("重复同类错误应返回 paramDegradeAbort，got %v", got)
	}
}

// TestPersistModelField 验证运行期修正会回写模型配置（下次启动直接使用正确参数）
func TestPersistModelField(t *testing.T) {
	dir := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldDir)

	if err := os.MkdirAll("local_data", 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join("local_data", "lunar_config.json")
	configPathOverride = filepath.Join(dir, configPath)
	defer func() { configPathOverride = "" }()
	initial := `{"yara_flow":{"models":{"glm-5.3-flash":{"name":"glm-5.3-flash","thinking":"disabled"}},"model_task_config":{}}}`
	if err := os.WriteFile(configPath, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}

	persistModelField("glm-5.3-flash", "thinking", "low")
	persistModelField("glm-5.3-flash", "unsupported_params", []string{"temperature"})

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, `"thinking": "low"`) {
		t.Errorf("thinking 未回写为 low: %s", content)
	}
	if !strings.Contains(content, `"unsupported_params"`) || !strings.Contains(content, `"temperature"`) {
		t.Errorf("unsupported_params 未回写: %s", content)
	}
}

// TestStripThinking 验证混进正文的思考块会被剥掉，正常回答不受影响。
func TestStripThinking(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "完整思考块整块删除",
			in:   "<think>\n先分析一下群聊再写摘要。\n</think>\n群聊在聊本地部署和 token 消耗。",
			want: "群聊在聊本地部署和 token 消耗。",
		},
		{
			name: "孤立结束标签前的内容是思考",
			in:   "对方在摆烂不想说话，那就不硬聊了。</think>懂了，那我就不硬聊了，保持轻松氛围就好。",
			want: "懂了，那我就不硬聊了，保持轻松氛围就好。",
		},
		{
			name: "未闭合开始标签后的内容不保留",
			in:   "正常回答。<think>这里还在想",
			want: "正常回答。",
		},
		{
			name: "大小写与同类标签",
			in:   "<THINKING>思考</THINKING>最终回答",
			want: "最终回答",
		},
		{
			name: "没有思考块时原样返回",
			in:   "就是一句普通回复。",
			want: "就是一句普通回复。",
		},
	}
	for _, c := range cases {
		if got := StripThinking(c.in); got != c.want {
			t.Errorf("%s: StripThinking(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// 配置里 model_list 和 models 键的大小写不一致时，不能把模型当成"配置缺失"跳过。
func TestGetModelByNameMatchesIgnoringCase(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()
	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{{Name: "智谱AI", BaseURL: "https://example.com", ClientType: "openai"}},
		Models: map[string]any{
			"GLM-4.7-Flash": map[string]any{
				"api_provider":     "智谱AI",
				"model_identifier": "GLM-4.7-Flash",
				"name":             "GLM-4.7-Flash",
			},
		},
	}}

	cfg, provider := getModelByName("glm-4.7-flash", &TaskConfig{})
	if cfg == nil || provider == nil {
		t.Fatal("大小写不一致时应回退到不区分大小写的匹配，而不是返回配置缺失")
	}
	if cfg.ModelIdentifier != "GLM-4.7-Flash" {
		t.Fatalf("解析到的模型不对: %+v", cfg)
	}
}

// model_list 中同一实际模型的别名只应请求一次，避免连续撞同一个限流。
func TestRandomProviderSkipsDuplicateModelAliases(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"该模型当前访问量过大，请您稍后再试","type":"","code":1305}}`)
	}))
	defer srv.Close()

	entry := map[string]any{
		"api_provider":     "智谱AI",
		"model_identifier": "GLM-4.7-Flash",
		"name":             "GLM-4.7-Flash",
	}
	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{{
			Name: "智谱AI", BaseURL: srv.URL, ClientType: "openai",
			MaxRetry: 0, Timeout: 5, RetryInterval: 1,
		}},
		Models: map[string]any{
			"GLM-4.7-Flash": entry,
			"glm-4.7-flash": entry,
		},
		ModelTaskConfig: ModelTaskConfig{Replyer: TaskConfig{
			ModelList:         []string{"GLM-4.7-Flash", "glm-4.7-flash"},
			SelectionStrategy: "first",
		}},
	}}

	p := NewRandomModelProvider("replyer")
	if _, err := p.Chat([]ChatMessage{{Role: "user", Content: "hi"}}); err == nil {
		t.Fatal("模型繁忙时应返回错误")
	}
	// 别名去重后只有一个模型，且限流不再原地重试：只应请求 1 次。
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("限流应立即切换，别名去重后只应请求 1 次，实际请求了 %d 次", n)
	}
}

// ChatEx 必须把 finish_reason 透传给上层：回复器靠它识别"被输出上限截断"的短回复。
func TestChatExCarriesFinishReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"说到一半"}}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL: srv.URL, Model: "demo", ModelName: "demo", ProviderName: "test",
		MaxRetries: 0, RetryInterval: 1, Timeout: 5,
	})
	resp, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.FinishReason != "length" {
		t.Fatalf("finish_reason 应透传为 length，实际 %q", resp.FinishReason)
	}
}

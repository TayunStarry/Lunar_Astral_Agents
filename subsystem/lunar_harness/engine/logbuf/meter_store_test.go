package logbuf

// meter_store_test.go 校验模型调用计量的持久化与损坏文件处理。

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
)

// useTempLocalDir 把 LocalDir 指到临时目录，并在用例结束后恢复。
func useTempLocalDir(t *testing.T) {
	t.Helper()
	old := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = old })
}

// resetMeter 清空计量与落盘状态；lastSave 设为当前时刻，避免用例中触发后台写盘。
func resetMeter(t *testing.T) {
	t.Helper()
	meterMu.Lock()
	saved := meterStats
	savedDirty := meterDirty
	savedSaving := meterSaving
	savedLast := meterLastSave
	meterStats = ModelCallStats{}
	meterDirty = false
	meterSaving = false
	meterLastSave = time.Now()
	meterMu.Unlock()
	t.Cleanup(func() {
		meterMu.Lock()
		meterStats = saved
		meterDirty = savedDirty
		meterSaving = savedSaving
		meterLastSave = savedLast
		meterMu.Unlock()
	})
}

func TestModelStatsPersistAcrossRestart(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	RecordModelCall("default_reasoning", "agent_a", 1200, 300, 800, 1500*time.Millisecond, 2*time.Second, 400*time.Millisecond, false)
	// 未回传用量的调用只记次数：估算值不进任何累计，界面只呈现实测数据。
	RecordModelCall("default_reasoning", "agent_a", 900, 150, 0, 0, time.Second, 0, true)
	if err := SaveModelStats(); err != nil {
		t.Fatalf("保存计量失败: %v", err)
	}

	// 模拟重启：清空内存后从磁盘读回。
	meterMu.Lock()
	meterStats = ModelCallStats{}
	meterDirty = false
	meterMu.Unlock()
	if err := LoadModelStats(); err != nil {
		t.Fatalf("读取计量失败: %v", err)
	}

	got := GetModelCallStats()
	if got.Calls != 1 || got.PromptTokens != 1200 || got.CompletionTokens != 300 {
		t.Fatalf("累计值不正确（估算调用不应计入）: %+v", got)
	}
	if got.CachedPromptTokens != 800 {
		t.Fatalf("缓存命中累计不正确: %d", got.CachedPromptTokens)
	}
	if got.MaxPromptTokens != 1200 || got.MaxCompletionTokens != 300 {
		t.Fatalf("峰值不正确: %+v", got)
	}
	if got.GenerationNanos != int64(2*time.Second) {
		t.Fatalf("生成耗时累计不正确: %d", got.GenerationNanos)
	}
	if got.PromptNanos != int64(1500*time.Millisecond) {
		t.Fatalf("预填充耗时累计不正确: %d", got.PromptNanos)
	}
	if got.PrefillTokens != 400 {
		t.Fatalf("预填充 token 累计不正确: %d", got.PrefillTokens)
	}
	if got.LastFirstToken != 400*time.Millisecond {
		t.Fatalf("首字延迟未持久化: %v", got.LastFirstToken)
	}
	// 输入速度只算实际解码的 token：1200 输入里 800 命中缓存。
	if speed := got.InputSpeedTokensPerSec(); speed != 400/1.5 {
		t.Fatalf("输入速度不正确: %.3f", speed)
	}
	if rate := got.CacheHitRate(); rate != 800.0/1200.0 {
		t.Fatalf("缓存命中率不正确: %.3f", rate)
	}
	if got.UnmeteredCalls != 1 {
		t.Fatalf("无用量调用计数不正确: %d", got.UnmeteredCalls)
	}
	// 按智能体的分项只累计实测调用：估算调用没有真实 token，不能进命中率分母。
	agent, ok := got.AgentUsage["agent_a"]
	if !ok {
		t.Fatalf("缺少 agent_a 的分项用量: %+v", got.AgentUsage)
	}
	if agent.Calls != 1 || agent.PromptTokens != 1200 || agent.CachedPromptTokens != 800 {
		t.Fatalf("agent_a 分项不正确: %+v", agent)
	}
	if rate := agent.CacheHitRate(); rate != 800.0/1200.0 {
		t.Fatalf("agent_a 命中率不正确: %.3f", rate)
	}
	model, ok := got.ModelUsage["default_reasoning"]
	if !ok || model.Calls != 1 || model.CompletionTokens != 300 || model.GenerationNanos != int64(2*time.Second) {
		t.Fatalf("模型分项吞吐不正确: %+v", got.ModelUsage)
	}
	if speed := model.SpeedTokensPerSec(); speed != 150 {
		t.Fatalf("模型分项速度不正确: %.3f", speed)
	}
}

func TestLoadModelStatsMissingFileStartsFromZero(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	if err := LoadModelStats(); err != nil {
		t.Fatalf("文件不存在不应报错: %v", err)
	}
	if got := GetModelCallStats(); got.Calls != 0 {
		t.Fatalf("首次启动应从零开始，实际 %+v", got)
	}
}

func TestLoadModelStatsDiscardsBrokenFile(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	path := meterFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte("{不是合法 JSON"), 0o644); err != nil {
		t.Fatalf("写入损坏文件失败: %v", err)
	}
	if err := LoadModelStats(); err != nil {
		t.Fatalf("损坏文件应按首次启动处理，不阻断启动: %v", err)
	}
	if got := GetModelCallStats(); got.Calls != 0 {
		t.Fatalf("解析失败不应污染内存计量，实际 %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("损坏文件应被丢弃，避免每次启动重复报错: %v", err)
	}
}

func TestSaveModelStatsSkipsWhenClean(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	if err := SaveModelStats(); err != nil {
		t.Fatalf("无新数据时保存不应报错: %v", err)
	}
	if _, err := os.Stat(meterFilePath()); !os.IsNotExist(err) {
		t.Fatalf("无新数据时不应创建文件: %v", err)
	}
}

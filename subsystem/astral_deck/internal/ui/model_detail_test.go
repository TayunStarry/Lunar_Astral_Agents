package ui

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func joinDetailLines(lines []detailLine) string {
	parts := make([]string, 0, len(lines))
	for _, ln := range lines {
		parts = append(parts, ln.Text)
	}
	return strings.Join(parts, "\n")
}

func TestModelDetailOnlyShowsSelectedModelData(t *testing.T) {
	m := contract.ModelSlot{
		Slot: "gpu_generate", Model: "default_perform", Kind: "music", State: "idle",
		ContextMax: 4096, File: `D:\Lunar_Astral_Agents\local_data\models\music_generation\MiniMax-Music3-language_model-Q5_K_M.gguf`,
	}
	text := joinDetailLines(modelDetailLines(m, time.Now()))
	for _, want := range []string{
		"运行状态", "槽位", "gpu_generate", "类型", "music",
		"性能与上下文", "0 / 4.1k (0%)",
		"吞吐", "首字延迟", "显存", "未占用", "最近使用", "未记录",
		"模型信息", `MiniMax-Music3-language_model-Q5_K_M.gguf`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("model detail missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{
		"KV 与容量", "命中", "真实运行时模型", "CPU only", "量化", "0.0 tok/s", "0ms", "— (—)", "—（—）",
	} {
		if strings.Contains(text, unwanted) {
			t.Errorf("model detail should not contain %q:\n%s", unwanted, text)
		}
	}
}

func TestModelDetailShowsPopulatedMetricsAndNote(t *testing.T) {
	m := contract.ModelSlot{
		Slot: "gpu_generate", Model: "default_reasoning", Kind: "vlm", State: "loaded",
		VRAMMiB: 1024, ContextUsed: 1024, ContextMax: 32768,
		TokensPerSec: 42.5, TTFTMs: 250, Quant: "Q4_K_M", Sampling: "temp 0.7",
		Note: "按需装载", LastUsed: time.Now().Add(-5 * time.Second),
	}
	text := joinDetailLines(modelDetailLines(m, time.Now()))
	for _, want := range []string{
		"在位", "1.0k / 32.8k (3%)", "42.5 tok/s", "250ms", "1024 MiB",
		"Q4_K_M", "temp 0.7", "按需装载", "5s 前",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("model detail missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "CPU（不占显存）") || strings.Contains(text, "未记录") {
		t.Errorf("populated GPU model detail has stale fallback text:\n%s", text)
	}
}

func TestModelDetailCPUSlotHidesCPUOnlyFalseNoise(t *testing.T) {
	m := contract.ModelSlot{Slot: "cpu_tool", Model: "embed", State: "loaded", CPUOnly: true}
	text := joinDetailLines(modelDetailLines(m, time.Now()))
	if !strings.Contains(text, "CPU（不占显存）") {
		t.Errorf("CPU model detail should explain no VRAM:\n%s", text)
	}
	if strings.Contains(text, "CPU only false") {
		t.Errorf("CPU model detail should not show boolean noise:\n%s", text)
	}
}

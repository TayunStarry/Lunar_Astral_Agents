package ui

import (
	"strings"
	"testing"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func TestResourcePageShowsFullSlotAndVRAM(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	app.snap.Models = []contract.ModelSlot{
		{Slot: "default_reasoning", Model: "qwen-4", State: "loaded", VRAMMiB: 12083, ContextUsed: 12400, ContextMax: 32800},
		{Slot: "cpu_tool", Model: "priori-routing-tool", State: "loaded", VRAMMiB: 0, CPUOnly: true},
	}
	pressRune(app, '3')
	if app.page != PageInference {
		t.Fatalf("按 3 应进入资源页，实际 page=%d", app.page)
	}
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "3资源") {
		t.Fatalf("页签应显示为「资源」：\n%s", text)
	}
	if strings.Contains(text, "3推理") {
		t.Fatalf("不应再出现旧页名「推理」：\n%s", text)
	}
	if !strings.Contains(text, "资源 / ") {
		t.Fatalf("面包屑应使用资源页名称：\n%s", text)
	}
	if !strings.Contains(text, "default_reasoning") {
		t.Fatalf("槽位名称应完整显示，不应被截断：\n%s", text)
	}
	if !strings.Contains(text, "12083M") {
		t.Fatalf("在位模型应显示真实 VRAM：\n%s", text)
	}
	if strings.Contains(text, "在位") || strings.Contains(text, "空闲") {
		t.Fatalf("状态已由状态点表达，模型表不应重复显示状态文本：\n%s", text)
	}
	if !strings.Contains(text, "12.4k/32.8k") {
		t.Fatalf("上下文统计应显示已用/上限：\n%s", text)
	}
	if strings.Contains(text, "命中率 =") {
		t.Fatalf("KV 容量栏不应显示命中率换算说明行：\n%s", text)
	}
	if strings.Contains(text, "驻留快照") || strings.Contains(text, "磁盘快照") {
		t.Fatalf("快照份数应合并到 RAM/SSD 容量条行：\n%s", text)
	}
	if !strings.Contains(text, "18 份") || !strings.Contains(text, "读取 1200/m · 写入 140/m") {
		t.Fatalf("KV 容量栏应显示合并后的快照份数与读写频次：\n%s", text)
	}
	if !strings.Contains(text, "命中 0 · 保存 0 · 恢复 0 · 跳过 0 · 驱逐 0") {
		t.Fatalf("KV 容量栏计数行不符合模板：\n%s", text)
	}
	if strings.Contains(text, "策略 准入") || strings.Contains(text, "水位") {
		t.Fatalf("KV 容量栏只显示实时数据，不应包含静态策略说明：\n%s", text)
	}
}

func TestModelTableShowsContextAndThroughputAtDefaultTerminalWidth(t *testing.T) {
	for _, size := range [][2]int{{134, 34}, {120, 32}} {
		app, sim, _, _ := newTestApp(t, size[0], size[1], NewTheme(false, false))
		pressRune(app, '3')
		text := renderText(app, sim, size[0], size[1])
		for _, want := range []string{"上下文", "吞吐", "12.4k/32.8k", "63.2/s"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%dx%d 下模型表缺少 %q：\n%s", size[0], size[1], want, text)
			}
		}
	}
}

func TestOverviewResourceSummaryPrefersPrimaryModel(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	// 宿主按槽位排序后 cpu_align 会排在第一位；总览摘要不能因此把歌词对齐模型当成主模型。
	app.snap.Models = []contract.ModelSlot{
		{Slot: "cpu_align", Model: "default_aligner", Kind: "embedding", State: "loaded", ContextMax: 4096, CPUOnly: true},
		{Slot: "gpu_generate", Model: "default_reasoning", Kind: "llm", State: "loaded", VRAMMiB: 10843, ContextUsed: 8192, ContextMax: 32768},
	}
	app.switchPage(PageOverview)
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "资源与容量 · 推理模型在位") {
		t.Fatalf("总览资源摘要应显示推理模型状态：\n%s", text)
	}
	if !strings.Contains(text, "上下文 8.2k / 32.8k (25%)") {
		t.Fatalf("总览资源摘要应显示真实上下文占用：\n%s", text)
	}
	if !strings.Contains(text, "KV 快照") || !strings.Contains(text, "SSD") {
		t.Fatalf("总览资源摘要应同时展示 KV 快照、RAM 与 SSD：\n%s", text)
	}
	if strings.Contains(text, "主模型") || strings.Contains(text, "default_reasoning") {
		t.Fatalf("总览摘要不应重复恒常的主模型名称：\n%s", text)
	}
	if strings.Contains(text, "default_aligner") {
		t.Fatalf("总览资源摘要不应显示 CPU 歌词对齐模型：\n%s", text)
	}
}

func TestModelTableSlotFitsNarrowWidth(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 80, 24, NewTheme(false, false))
	app.snap.Models = []contract.ModelSlot{
		{Slot: "default_reasoning", Model: "qwen-4", State: "loaded", VRAMMiB: 12083, ContextUsed: 12400, ContextMax: 32800},
	}
	app.switchPage(PageInference)
	text := renderText(app, sim, 80, 24)
	if !strings.Contains(text, "default_reasoning") {
		t.Fatalf("80×24 下槽位也应完整显示：\n%s", text)
	}
	if !strings.Contains(text, "12083M") {
		t.Fatalf("80×24 下 VRAM 也应显示：\n%s", text)
	}
}

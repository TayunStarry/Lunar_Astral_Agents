package ui

import (
	"strings"
	"testing"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func TestResourcePageShowsFullSlotAndVRAM(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	app.snap.Models = []contract.ModelSlot{
		{Slot: "primary_reasoning", Model: "qwen-4", State: "loaded", VRAMMiB: 12083, ContextUsed: 12400, ContextMax: 32800},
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
	if !strings.Contains(text, "primary_reasoning") {
		t.Fatalf("槽位名称应完整显示，不应被截断：\n%s", text)
	}
	if !strings.Contains(text, "12083M") {
		t.Fatalf("在位模型应显示真实 VRAM：\n%s", text)
	}
}

func TestModelTableSlotFitsNarrowWidth(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 80, 24, NewTheme(false, false))
	app.snap.Models = []contract.ModelSlot{
		{Slot: "primary_reasoning", Model: "qwen-4", State: "loaded", VRAMMiB: 12083, ContextUsed: 12400, ContextMax: 32800},
	}
	app.switchPage(PageInference)
	text := renderText(app, sim, 80, 24)
	if !strings.Contains(text, "primary_reasoning") {
		t.Fatalf("80×24 下槽位也应完整显示：\n%s", text)
	}
	if !strings.Contains(text, "12083M") {
		t.Fatalf("80×24 下 VRAM 也应显示：\n%s", text)
	}
}

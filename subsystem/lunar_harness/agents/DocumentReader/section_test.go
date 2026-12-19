package DocumentReader

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// testSectionDoc 构造一个超过阈值、带资源段落表的大文档。
func testSectionDoc(t *testing.T, sectionLen int) *docContext {
	t.Helper()
	old := config.DocumentSectionThreshold
	config.DocumentSectionThreshold = 24000
	t.Cleanup(func() { config.DocumentSectionThreshold = old })
	line := strings.Repeat("字", sectionLen)
	return &docContext{
		Handle: "@D.001",
		Lines:  []string{line, line, line, line},
		Profile: formatProfile{
			Encoding: "utf-8",
			Runes:    40000,
		},
		Outline: []outlineItem{
			{Section: 1, Start: 1, End: 2, Level: 1, Label: "第一章"},
			{Section: 2, Start: 3, End: 4, Level: 1, Label: "第二章"},
		},
	}
}

func TestFormatOutlineShowsSectionOrdinal(t *testing.T) {
	doc := testSectionDoc(t, 10)
	text := formatOutline(doc.Outline, 0)
	if !strings.Contains(text, "§1 L1-2 [1] 第一章") || !strings.Contains(text, "§2 L3-4 [1] 第二章") {
		t.Fatalf("大纲应显示段落号: %q", text)
	}
}

func TestForceSectionModeThresholdAndOutline(t *testing.T) {
	doc := testSectionDoc(t, 10)
	if !forceSectionMode(doc) {
		t.Fatal("达到阈值且有段落表应启用强制段落号模式")
	}
	doc.Profile.Runes = config.DocumentSectionThreshold - 1
	if forceSectionMode(doc) {
		t.Fatal("低于阈值不应启用强制段落号模式")
	}
	doc.Profile.Runes = 40000
	doc.Outline = []outlineItem{{Section: 0, Start: 1, End: 2, Label: "无段落号"}}
	if forceSectionMode(doc) {
		t.Fatal("没有段落号时不应启用强制段落号模式")
	}
}

func TestLargeFileToolDefsHideLineAndChunkTools(t *testing.T) {
	doc := testSectionDoc(t, 10)
	defs := fileToolDefsFor(doc)
	names := map[string]bool{}
	for _, def := range defs {
		names[def.Function.Name] = true
	}
	for _, want := range []string{ToolSummary, ToolProfile, ToolOutline, ToolReferences, ToolReadSection} {
		if !names[want] {
			t.Fatalf("大文件工具集缺少 %s: %v", want, names)
		}
	}
	for _, blocked := range []string{ToolReadLines, ToolReadChunk, ToolChunkPlan} {
		if names[blocked] {
			t.Fatalf("大文件工具集不应包含 %s", blocked)
		}
	}
	msg := executeFileTool(doc, agentbase.ToolCall{Function: agentbase.ToolFunction{Name: ToolReadLines, Arguments: `{"start":1,"end":2}`}})
	if !strings.Contains(msg, "read_section") || !strings.Contains(msg, "file_outline") {
		t.Fatalf("拦截提示应引导段落号读取: %q", msg)
	}
}

func TestReadSectionAndOffsetContinue(t *testing.T) {
	doc := testSectionDoc(t, 6000)
	first := readSection(doc, 1, 0)
	if !strings.Contains(first, "@D.001|§1") || !strings.Contains(first, "第一章") {
		t.Fatalf("应按资源句柄段落号返回: %.120q", first)
	}
	if !strings.Contains(first, "本段未读完") || !strings.Contains(first, "offset=10000") {
		t.Fatalf("超过上限应提示续读偏移: %.200q", first)
	}
	second := readSection(doc, 1, 10000)
	if strings.Contains(second, "本段未读完") {
		t.Fatalf("续读应读完剩余部分: %.200q", second)
	}
	if !strings.Contains(second, "L1-2") {
		t.Fatalf("续读应保留段落位置: %.120q", second)
	}
	if msg := readSection(doc, 9, 0); !strings.Contains(msg, "不存在") {
		t.Fatalf("越界段落号应报错: %q", msg)
	}
}
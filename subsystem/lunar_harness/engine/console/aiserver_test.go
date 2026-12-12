package console

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// aiServerTestModel 构造一份带完整指标的服务模式模型（离线，不启动终端）。
func aiServerTestModel() *aiServerModel {
	return &aiServerModel{
		width:        120,
		height:       40,
		streamFollow: true,
		logFollow:    true,
		snap: Snapshot{
			CPUPercent:   12.5,
			WorkingSetMB: 860,
			HeapMB:       42,
			SysAvailMB:   8900,
			Goroutines:   18,
		},
		status: AIServerStatus{
			Addr:        "http://127.0.0.1:36789",
			Backend:     "cuda",
			Models:      9,
			VRAMUsedMB:  6012,
			VRAMTotalMB: 12282,
			Slots: []RuntimeSlot{
				{Slot: "gpu_generate", Model: "primary_reasoning", Loaded: true},
				{Slot: "cpu_embed"},
			},
			Stats: ModelCallStats{
				Calls:              3,
				PromptTokens:       1200,
				CachedPromptTokens: 900,
				CompletionTokens:   300,
				PrefillTokens:      300,
				PromptNanos:        int64(500 * time.Millisecond),
				GenerationNanos:    int64(time.Second),
				MaxPromptTokens:    800,
				LastCallAt:         time.Now(),
				LastCompletion:     120,
			},
		},
	}
}

// TestAIServerViewRendersMetrics 实况视图必须铺满框体，并展示速度 / 命中 / 显存 / 槽位。
func TestAIServerViewRendersMetrics(t *testing.T) {
	m := aiServerTestModel()
	view := m.View()

	lines := strings.Split(view, "\n")
	if len(lines) != m.height {
		t.Fatalf("整屏行数应为 %d，实际 %d", m.height, len(lines))
	}
	// frame.render 让出最后一列（见 layout.go 的 renderWidth 说明）
	for i, line := range lines {
		if got := dispWidth(line); got != m.width-1 {
			t.Fatalf("第 %d 行宽度应为 %d，实际 %d: %q", i+1, m.width-1, got, line)
		}
	}

	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"模型服务", "速度与命中", "命中率", "输出速度",
		"资源", "显存", "CPU",
		"服务", "推理后端", "CUDA", "请求",
		"槽位", "gpu_generate", "primary_reasoning", "未装载",
		"127.0.0.1:36789",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("实况视图缺少 %q", want)
		}
	}
}

// TestAIServerToggleLogView tab 切到原始日志、再切回实况；t 只切换实况的展开状态。
func TestAIServerToggleLogView(t *testing.T) {
	m := aiServerTestModel()

	if _, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}); m.tab != aiTabLog {
		t.Fatal("tab 应切到原始日志视图")
	}
	if _, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}); m.expand {
		t.Fatal("日志视图下 t 不应改变实况展开状态")
	}
	if _, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}); m.tab != aiTabStream {
		t.Fatal("tab 应切回实况视图")
	}
	if _, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}); !m.expand {
		t.Fatal("实况视图下 t 应展开思考")
	}
}

// TestAIServerQuitKeys X / Ctrl+C 都必须退出程序。
func TestAIServerQuitKeys(t *testing.T) {
	for _, msg := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune{'X'}},
		{Type: tea.KeyCtrlC},
	} {
		m := aiServerTestModel()
		if _, cmd := m.Update(msg); cmd == nil {
			t.Fatalf("%q 应返回退出命令", msg.String())
		}
	}
}

// TestAIServerNarrowLayout 窄屏不分栏时也必须铺满框体，且指标退回底栏状态。
func TestAIServerNarrowLayout(t *testing.T) {
	m := aiServerTestModel()
	m.width, m.height = 60, 24

	lines := strings.Split(m.View(), "\n")
	if len(lines) != m.height {
		t.Fatalf("整屏行数应为 %d，实际 %d", m.height, len(lines))
	}
	for i, line := range lines {
		if got := dispWidth(line); got != m.width-1 {
			t.Fatalf("第 %d 行宽度应为 %d，实际 %d: %q", i+1, m.width-1, got, line)
		}
	}
}

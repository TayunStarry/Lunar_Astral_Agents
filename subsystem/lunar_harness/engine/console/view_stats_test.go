package console

// view_stats_test.go 运行实况 / 交流窗口两页的职责与排版。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/console/proxy"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestRuntimeShowsUsageAndSystem 运行实况承担系统参数、调用用量、活动摘要与
// 按智能体拆分的缓存分布；输入 / 输出速度与峰值仍归推理实况。
func TestRuntimeShowsUsageAndSystem(t *testing.T) {
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	m := newAppModel()
	m.width, m.height = 140, 40
	m.screen = screenStats
	m.stats.snap.Stats.Calls = 114
	m.stats.snap.Stats.PromptTokens = 882316
	m.stats.snap.Stats.CompletionTokens = 62028
	m.stats.snap.Stats.CachedPromptTokens = 441158
	m.stats.snap.Stats.AgentUsage = map[string]AgentUsage{
		"lunar":            {Calls: 40, PromptTokens: 400000, CachedPromptTokens: 388000},
		"memory_organizer": {Calls: 60, PromptTokens: 482316},
	}
	out := ansi.Strip(m.View())
	for _, want := range []string{
		"运行实况", "系统参数", "调用用量", "活动", "智能体命中",
		"CPU", "内存", "协程",
		"调用次数", "调用总量", "缓存命中", "总输出量",
		"人格合计", "lunar", "memory_organizer",
		"桌面操作",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("运行实况缺少 %q:\n%s", want, out)
		}
	}
	body := strings.Join(m.statsContent(140, 36), "\n")
	for _, banned := range []string{
		"交流窗口", "扫码接入", "前端群聊",
		"输入速度", "输出速度", "峰值输入", "峰值输出",
	} {
		if strings.Contains(body, banned) {
			t.Fatalf("运行实况正文不应出现 %q（应归推理实况或共享页）:\n%s", banned, body)
		}
	}
}

// TestRuntimeAdaptiveLayout 宽屏仪表盘、窄屏堆叠，两种宽度都必须满高且不缺关键面板。
func TestRuntimeAdaptiveLayout(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	for _, size := range []struct{ w, h int }{
		{140, 40}, {120, 36}, {100, 30}, {80, 24}, {60, 20},
	} {
		m := newAppModel()
		m.width, m.height = size.w, size.h
		m.screen = screenStats
		out := ansi.Strip(m.View())
		if got := len(strings.Split(out, "\n")); got != size.h {
			t.Fatalf("%dx%d 渲染 %d 行，应为 %d:\n%s", size.w, size.h, got, size.h, out)
		}
		bodyW, bodyH := m.statsViewport()
		content := strings.Join(m.statsContent(bodyW, bodyH), "\n")
		for _, want := range []string{"系统参数", "调用用量", "活动", "桌面操作"} {
			if !strings.Contains(content, want) {
				t.Fatalf("%dx%d 整页内容缺少 %q:\n%s", size.w, size.h, want, content)
			}
		}
	}
}

// TestStatsBuildVersionInSystemParams 构建版本放在系统参数面板最下方，完整可读。
func TestStatsBuildVersionInSystemParams(t *testing.T) {
	m := newAppModel()
	m.width, m.height = 140, 40
	m.screen = screenStats
	m.stats.snap.BuildVersion = "v26.1128.2100"
	out := m.View()
	if !strings.Contains(out, "v26.1128.2100") {
		t.Fatalf("构建版本应完整显示:\n%s", out)
	}

	body := strings.Join(statsSystemBody(120, m.stats.snap), "\n")
	if strings.Contains(body, "调用次数") || strings.Contains(body, "命中率") {
		t.Fatalf("系统参数不应再混入用量/速度指标:\n%s", body)
	}
}

// TestStatsPartition 用量与速度指标分组不重叠：用量进运行实况，速度/命中率进推理实况。
func TestStatsPartition(t *testing.T) {
	var stats ModelCallStats
	stats.Calls = 9
	stats.PromptTokens = 1200
	stats.CompletionTokens = 300
	stats.CachedPromptTokens = 800
	stats.PromptNanos = 1e9
	stats.GenerationNanos = 2e9

	usage := strings.Join(statsUsageBody(80, Snapshot{Stats: stats}, 0), "\n")
	for _, want := range []string{"调用次数", "调用总量", "缓存命中", "总输出量"} {
		if !strings.Contains(usage, want) {
			t.Fatalf("调用用量缺少 %q:\n%s", want, usage)
		}
	}
	for _, banned := range []string{"命中率", "输入速度", "输出速度", "预填充耗时"} {
		if strings.Contains(usage, banned) {
			t.Fatalf("调用用量不应出现 %q:\n%s", banned, usage)
		}
	}

	speed := strings.Join(statsSpeedBody(80, stats), "\n")
	for _, want := range []string{"命中率", "输入速度", "输出速度", "预填充耗时", "生成耗时"} {
		if !strings.Contains(speed, want) {
			t.Fatalf("速度指标缺少 %q:\n%s", want, speed)
		}
	}
	for _, banned := range []string{"调用次数", "调用总量", "总输出量"} {
		if strings.Contains(speed, banned) {
			t.Fatalf("速度指标不应出现 %q:\n%s", banned, speed)
		}
	}
}

// TestUnmeteredCallsHiddenWhenZero 未报用量只在真正发生时才占一行；
// 为 0 时不出现，避免用户把一个永远为 0 的行当成主指标。
func TestUnmeteredCallsHiddenWhenZero(t *testing.T) {
	var stats ModelCallStats
	stats.Calls = 9
	if body := strings.Join(statsUsageBody(80, Snapshot{Stats: stats}, 0), "\n"); strings.Contains(body, "未报用量") {
		t.Fatalf("未报用量为 0 时不应占行:\n%s", body)
	}

	stats.UnmeteredCalls = 2
	body := strings.Join(statsUsageBody(80, Snapshot{Stats: stats}, 0), "\n")
	if !strings.Contains(body, "未报用量") {
		t.Fatalf("未报用量 >0 时应显示:\n%s", body)
	}
	if !strings.Contains(body, "模型未返回 token 用量") {
		t.Fatalf("未报用量应附一句解释:\n%s", body)
	}
}

// TestAgentSpeedRail 推理实况右栏追加速度与命中率指标；窄屏仍退回底栏。
func TestAgentSpeedRail(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	resetTurnStore()
	defer resetTurnStore()
	StreamBegin("对话者")
	StreamDelta("对话者", KindContent, "测试。")
	StreamEnd("对话者")

	m := newAppModel()
	m.width, m.height = 120, 40
	m.screen = screenAgent
	m.stats.snap.Stats.Calls = 10
	m.stats.snap.Stats.PromptTokens = 1000
	m.stats.snap.Stats.CachedPromptTokens = 500
	m.stats.snap.Stats.GenerationNanos = 1e9
	out := ansi.Strip(m.View())
	for _, want := range []string{"速度与命中", "命中率", "输入速度", "输出速度", "预填充", "生成", "自动滚动"} {
		if !strings.Contains(out, want) {
			t.Fatalf("推理实况缺少 %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{"调用次数", "总输出量", "系统参数"} {
		if strings.Contains(out, banned) {
			t.Fatalf("推理实况不应出现 %q:\n%s", banned, out)
		}
	}
}

// TestAgentIdleWelcome 空闲态给出入口与当前状态，不只剩一句等待。
func TestAgentIdleWelcome(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	resetTurnStore()
	defer resetTurnStore()
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	m := newAppModel()
	m.width, m.height = 120, 40
	m.screen = screenAgent
	out := ansi.Strip(m.View())
	for _, want := range []string{"等待第一次推理", "快速入口", "当前状态", "前端群聊", "共享接入", "模型"} {
		if !strings.Contains(out, want) {
			t.Fatalf("空闲态缺少 %q:\n%s", want, out)
		}
	}
}

// TestSharedPageMergesQRAndFrontend 交流窗口合并为一页：二维码、端点、前端状态同屏，
// 不再拆成两个左侧目录条目。
func TestSharedPageMergesQRAndFrontend(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	qrText := generateQRText("https://192.168.1.23:36794")
	if qrText == "" {
		t.Fatal("二维码生成失败")
	}
	qr := qrLines(qrText, 200)

	m := newAppModel()
	m.screen = screenShared
	m.proxy.running = true
	m.proxy.info = proxy.Info{IP: "192.168.1.23", BackendPort: 36789, ProxyPort: 36794}
	m.proxy.qrText = qrText
	m.width, m.height = 120, 40

	out := ansi.Strip(m.View())
	for _, line := range qr {
		if !strings.Contains(out, line) {
			t.Fatalf("交流窗口页缺少二维码行 %q:\n%s", line, out)
		}
	}
	for _, want := range []string{
		"交流窗口", "扫码接入", "前端群聊", "共享端点", "接入提示",
		"● 运行中", "● 在线", "https://192.168.1.23:36794",
		"本地 HTTP", "手机 HTTPS", "绑定 IP", "按 r 重新唤起前端窗口",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("交流窗口页缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "前端状态") {
		t.Fatalf("不应再出现旧的前端独立页标题:\n%s", out)
	}
}

// TestSharedPageNarrowKeepsQR 80x24 / 60x20 下二维码不能被裁切，仍可完整扫描。
func TestSharedPageNarrowKeepsQR(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	qrText := generateQRText("https://192.168.1.23:36794")
	if qrText == "" {
		t.Fatal("二维码生成失败")
	}
	qr := qrLines(qrText, 200)

	for _, size := range [][2]int{{80, 24}, {60, 20}} {
		m := newAppModel()
		m.screen = screenShared
		m.proxy.running = true
		m.proxy.info = proxy.Info{IP: "192.168.1.23", BackendPort: 36789, ProxyPort: 36794}
		m.proxy.qrText = qrText
		m.width, m.height = size[0], size[1]
		out := ansi.Strip(m.View())
		for _, line := range qr {
			if !strings.Contains(out, line) {
				t.Fatalf("%dx%d 二维码行被裁切 %q:\n%s", size[0], size[1], line, out)
			}
		}
	}
}

// TestSharedIdlePage 未启动时给启动入口，不伪造二维码。
func TestSharedIdlePage(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	m := newAppModel()
	m.screen = screenShared
	m.width, m.height = 100, 28
	out := ansi.Strip(m.View())
	for _, want := range []string{"交流窗口", "未启动", "Enter 启动共享", "p 调整端点", "前端群聊"} {
		if !strings.Contains(out, want) {
			t.Fatalf("未启动的共享页缺少 %q:\n%s", want, out)
		}
	}
}

// TestSharedHotkeyStartStop 共享页 Enter 启动/停止、p 展开端点、r 唤起前端。
func TestSharedHotkeyStartStop(t *testing.T) {
	m := newAppModel()
	m.screen = screenShared
	m.proxy.running = true
	m.proxy.handle = nil
	updated, cmd := m.updateShared(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("运行中按 Enter 应发出停止共享命令")
	}
	if !updated.(appModel).proxy.stopping {
		t.Fatal("运行中按 Enter 后应进入停止中状态")
	}

	m = newAppModel()
	m.screen = screenShared
	model, _ := m.updateShared(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	if !model.(appModel).proxy.focused {
		t.Fatal("按 p 应展开端点设置")
	}

	m = newAppModel()
	m.screen = screenShared
	model, cmd = m.updateShared(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if cmd == nil {
		t.Fatal("按 r 应发出重新唤起前端命令")
	}
	if !model.(appModel).frontend.busyChat {
		t.Fatal("按 r 后应进入唤起中状态")
	}
}

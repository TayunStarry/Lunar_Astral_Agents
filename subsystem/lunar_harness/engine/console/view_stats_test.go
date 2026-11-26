package console

// view_stats_test.go「运行状态」屏：前端窗口已并入本屏，只保留前端群聊入口。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/console/proxy"

	tea "github.com/charmbracelet/bubbletea"
)

func TestStatsScreenMergesFrontendSection(t *testing.T) {
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	m := newAppModel()
	m.width, m.height = 140, 40
	m.screen = screenStats
	out := m.View()
	for _, want := range []string{
		"运行状态", "局域共享", "[1] 前端群聊",
		"● 在线", "桌面操作", "调用总量", "总输入量", "输入速度", "总输出量", "输出速度",
		"局域共享", "后端端口", "代理端口",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("运行状态屏缺少 %q:\n%s", want, out)
		}
	}

	for _, banned := range []string{"琉璃前端", "资源库", "[2] 琉璃", "[3] 资源库"} {
		if strings.Contains(out, banned) {
			t.Fatalf("运行状态屏不应再出现 %q:\n%s", banned, out)
		}
	}

	// 原独立「前端页面」菜单项不应再出现
	for _, item := range menuItems {
		if item.title == "前端页面" {
			t.Fatal("前端页面应已并入运行状态，不再作为独立菜单项")
		}
	}
}

func TestStatsHotkeyRelaunchFrontend(t *testing.T) {
	SetFrontendHooks(nil, func() error { return nil })
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	m := newAppModel()
	m.screen = screenStats
	updated, _ := m.updateStats(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	if got := updated.(appModel); !got.frontend.busyChat {
		t.Fatal("按 1 应发起前端群聊重新唤起")
	}
}

// TestStatsBuildVersionInSystemParams 构建版本放在系统参数列最下方：完整可读，且不进数值网格。
func TestStatsBuildVersionInSystemParams(t *testing.T) {
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	m := newAppModel()
	m.width, m.height = 140, 40
	m.screen = screenStats
	m.stats.snap.BuildVersion = "v26.1122.1230"
	out := m.View()
	if !strings.Contains(out, "v26.1122.1230") {
		t.Fatalf("构建版本应完整显示:\n%s", out)
	}

	body := strings.Join(statsSystemBody(120, m.stats.snap), "\n")
	for _, banned := range []string{"前端群聊", "在线"} {
		if strings.Contains(body, banned) {
			t.Fatalf("系统参数不应出现 %q（前端状态只保留在前端群聊入口）:\n%s", banned, body)
		}
	}
}

// TestStatsSystemParamsOrder 系统参数列自上而下：进程健康度 → 调用规模 → 输入 / 输出明细 → 构建版本。
func TestStatsSystemParamsOrder(t *testing.T) {
	m := newAppModel()
	m.width, m.height = 140, 40
	m.screen = screenStats
	m.stats.snap.BuildVersion = "v26.1122.1230"
	out := m.View()
	if strings.Contains(out, "概览") {
		t.Fatalf("概览通栏应已并入系统参数:\n%s", out)
	}
	if !strings.Contains(out, "系统参数") {
		t.Fatalf("缺少系统参数面板:\n%s", out)
	}

	body := strings.Join(statsSystemBody(120, m.stats.snap), "\n")
	prev := -1
	for _, label := range []string{
		"运行", "CPU", "内存", "可用", "Go 堆", "协程",
		"调用次数", "调用总量", "平均消耗",
		"总输入量", "输入速度", "峰值输入", "平均输入",
		"总输出量", "输出速度", "峰值输出", "平均输出",
		"构建 v26.1122.1230",
	} {
		idx := strings.Index(body, label)
		if idx < 0 {
			t.Fatalf("系统参数缺少 %q:\n%s", label, body)
		}
		if idx < prev {
			t.Fatalf("%q 应排在上一项之后:\n%s", label, body)
		}
		prev = idx
	}
}

// TestStatsQRAlwaysVisible 二维码必须完整显示，且信息在左、二维码在右；
// 高度不足时整页滚动，二维码仍保留在首屏而不是被裁掉或收起。
func TestStatsQRAlwaysVisible(t *testing.T) {
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	qrText := generateQRText("https://192.168.1.23:36794")
	qr := qrLines(qrText, 200)

	m := newAppModel()
	m.screen = screenStats
	m.proxy.running = true
	m.proxy.info = proxy.Info{IP: "192.168.1.23", BackendPort: 36789, ProxyPort: 36794}
	m.proxy.qrText = qrText
	m.width, m.height = 92, 24

	out := m.View()
	for _, line := range qr {
		if !strings.Contains(out, line) {
			t.Fatalf("矮窗口首屏必须完整显示二维码，缺少行 %q:\n%s", line, out)
		}
	}
	for _, want := range []string{
		"局域共享", "扫码接入",
		"目标 HTTP", "http://192.168.1.23:36789",
		"接入 HTTPS", "https://192.168.1.23:36794",
		"连接数", "[1] 前端群聊",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("局域共享缺少 %q:\n%s", want, out)
		}
	}
	if max := m.statsScrollMax(); max <= 0 {
		t.Fatal("矮窗口内容应超过一屏，允许整页滚动")
	}

	updated, _ := m.updateStats(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if got := updated.(appModel).stats.scroll; got != 1 {
		t.Fatalf("按下方向键应滚动 1 行，实际 %d", got)
	}

	updated, _ = m.updateStats(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	if got := updated.(appModel).stats.scroll; got != m.statsScrollMax() {
		t.Fatalf("G 应滚到底部，实际 %d != %d", got, m.statsScrollMax())
	}

	// 高窗口同样并排，不必滚动。
	m.width, m.height = 140, 40
	full := m.View()
	for _, line := range qr {
		if !strings.Contains(full, line) {
			t.Fatalf("高窗口缺少完整二维码行 %q:\n%s", line, full)
		}
	}
	if !strings.Contains(full, "局域共享") || !strings.Contains(full, "扫码接入") {
		t.Fatalf("高窗口也应保持文本左 / 二维码右:\n%s", full)
	}
}

// TestStatsQRNeverClipped 局域共享二维码要么完整显示、要么横向空间不足时退回文字地址：
// 竖向绝不裁切二维码。
func TestStatsQRNeverClipped(t *testing.T) {
	SetFrontendHooks(func() bool { return true }, nil)
	t.Cleanup(func() { SetFrontendHooks(nil, nil) })

	qrText := generateQRText("https://192.168.1.23:36794")
	if qrText == "" {
		t.Fatal("二维码生成失败")
	}
	qr := qrLines(qrText, 200)

	m := newAppModel()
	m.screen = screenStats
	m.proxy.running = true
	m.proxy.info = proxy.Info{IP: "192.168.1.23", BackendPort: 36789, ProxyPort: 36794}
	m.proxy.qrText = qrText

	for _, size := range []struct{ w, h int }{
		{140, 42}, {120, 36}, {100, 29}, {92, 24}, {80, 24}, {62, 24},
	} {
		m.width, m.height = size.w, size.h
		out := m.View()
		if got := len(strings.Split(out, "\n")); got != size.h {
			t.Fatalf("%dx%d 行数 %d != %d", size.w, size.h, got, size.h)
		}
		// 视口可以只露出整页的一部分（滚动查看），但整页内容里的二维码必须完整，
		// 不能在任何面板内部被竖向裁断。
		w, h := m.statsViewport()
		content := strings.Join(m.statsContent(w, h), "\n")
		for _, line := range qr {
			if !strings.Contains(content, line) {
				t.Fatalf("%dx%d 整页二维码被裁切，缺少行 %q", size.w, size.h, line)
			}
		}
	}
}

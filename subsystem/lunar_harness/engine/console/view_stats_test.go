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
		"运行状态", "前端窗口", "[1] 前端群聊",
		"● 在线", "桌面操作智能体", "调用总量", "总输入量", "输入速度", "总输出量", "输出速度",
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

// TestStatsBuildVersionInTitle 构建版本放在概览标题右段：完整可读，且不再占用数值网格。
func TestStatsBuildVersionInTitle(t *testing.T) {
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

	overview := strings.Join(m.statsOverviewBody(120, m.stats.snap), "\n")
	for _, banned := range []string{"前端群聊", "在线", "构建"} {
		if strings.Contains(overview, banned) {
			t.Fatalf("概览不应再出现 %q（前端状态只保留在前端窗口面板）:\n%s", banned, overview)
		}
	}
}

// TestStatsQRNeverClipped 局域共享二维码要么完整显示、要么整体收起：
// 高度或宽度不足时降档为文字地址，绝不把二维码裁成半截。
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
		shown := 0
		for _, line := range qr {
			if strings.Contains(out, line) {
				shown++
			}
		}
		if shown != 0 && shown != len(qr) {
			t.Fatalf("%dx%d 二维码被裁切：%d/%d 行", size.w, size.h, shown, len(qr))
		}
	}
}

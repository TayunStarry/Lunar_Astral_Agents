package main

// tui_test.go 校验单屏交互模型的键位流转（不启动真实终端、不触发网络）。

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// newTestModel 构造一个不依赖终端与配置的最小模型
func newTestModel() *uiModel {
	return &uiModel{
		width:     100,
		height:    30,
		focus:     focusActions,
		action:    actionCheck,
		relIdx:    -1,
		logFollow: true,
		events:    make(chan any, 8),
	}
}

// TestTUIActionNavigation 上下移动、数字定位与日志焦点切换
func TestTUIActionNavigation(t *testing.T) {
	m := newTestModel()
	m.handleKey(tea.KeyMsg{Type: tea.KeyDown})
	if m.action != actionInstall {
		t.Fatalf("↓ 应移动到「下载并安装」，实际 %d", m.action)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("5")})
	if m.action != actionPack {
		t.Fatalf("数字 5 应定位到「仅打包」，实际 %d", m.action)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != focusLogs {
		t.Fatalf("Tab 应切换到日志区，实际 %d", m.focus)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.focus != focusActions {
		t.Fatalf("Esc 应返回操作区，实际 %d", m.focus)
	}
}

// TestTUIPickerSelectsVersion 版本选择器：Enter 打开、↑/↓ 选择、Enter 确认
func TestTUIPickerSelectsVersion(t *testing.T) {
	m := newTestModel()
	m.releases = []UpdateRelease{{Tag: "v1", Valid: true}, {Tag: "v2", Valid: true}}
	m.relIdx = 0
	m.action = actionPick

	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.pickerOpen {
		t.Fatal("Enter 应打开版本选择器")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyDown})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.pickerOpen {
		t.Fatal("确认后选择器应关闭")
	}
	if m.relIdx != 1 {
		t.Fatalf("应选中第二个版本，实际 %d", m.relIdx)
	}
}

// TestTUIVersionEditStartsPublish 版本号输入完成后进入打包任务
func TestTUIVersionEditStartsPublish(t *testing.T) {
	prevHook := logHook
	logHook = func(string) {}
	t.Cleanup(func() { logHook = prevHook })

	m := newTestModel()
	m.action = actionPublish
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.editingVersion || m.versionInput == "" {
		t.Fatal("Enter 应打开带默认版本号的输入")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyBackspace})
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("9")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.editingVersion {
		t.Fatal("确认后应关闭输入")
	}
	if !m.publish.Busy {
		t.Fatal("确认后应进入打包任务")
	}
	if !strings.HasSuffix(m.publish.Version, "9") {
		t.Fatalf("版本号应包含最后输入字符，实际 %s", m.publish.Version)
	}
}

// TestTUIInstallNeedsReleases 没有版本列表时提示先检查更新
func TestTUIInstallNeedsReleases(t *testing.T) {
	m := newTestModel()
	m.action = actionInstall
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.noticeErr || !strings.Contains(m.notice, "检查更新") {
		t.Fatalf("应提示先检查更新，实际 notice=%q err=%v", m.notice, m.noticeErr)
	}
}

// TestTUIRenderLayout 单屏渲染不超出行数，并包含关键分区
func TestTUIRenderLayout(t *testing.T) {
	m := newTestModel()
	m.width, m.height = 100, 30
	m.logs = []uiLogLine{{At: time.Now(), Text: "更新器已启动"}}

	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) > m.height {
		t.Fatalf("渲染行数 %d 超过终端高度 %d", len(lines), m.height)
	}
	for _, want := range []string{"星月智能", "操作", "检查更新", "任务", "日志"} {
		if !strings.Contains(out, want) {
			t.Fatalf("界面缺少分区 %q", want)
		}
	}
}

// TestTUIRenderMinSize 最小可用尺寸下键位栏与日志区都必须留在屏幕内
func TestTUIRenderMinSize(t *testing.T) {
	m := newTestModel()
	m.width, m.height = uiFrameMinWidth, uiFrameMinHeight
	m.logs = []uiLogLine{{At: time.Now(), Text: "更新器已启动"}}

	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) != m.height {
		t.Fatalf("渲染行数 %d 应恰好等于终端高度 %d", len(lines), m.height)
	}
	if !strings.Contains(out, "退出") {
		t.Fatal("最小尺寸下键位栏被挤出屏幕")
	}
	if !strings.Contains(out, "更新器已启动") {
		t.Fatal("最小尺寸下日志区没有内容")
	}
}

// TestTUIRenderTooSmall 小于最小尺寸时提示放大而不是继续压缩布局
func TestTUIRenderTooSmall(t *testing.T) {
	m := newTestModel()
	m.width, m.height = uiFrameMinWidth-4, uiFrameMinHeight-4

	out := m.View()
	if !strings.Contains(out, "终端过小") {
		t.Fatalf("过小终端应提示放大，实际输出：\n%s", out)
	}
	if len(strings.Split(out, "\n")) > m.height {
		t.Fatal("过小终端下渲染超出可视高度")
	}
}

// TestTUIQuitConfirmDuringApply 写入阶段退出必须先确认
func TestTUIQuitConfirmDuringApply(t *testing.T) {
	m := newTestModel()
	m.install.Stage = stageApplying
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if m.confirm == nil || m.confirm.Kind != "quit" {
		t.Fatal("写入阶段退出应弹出确认")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.confirm != nil {
		t.Fatal("N 应取消退出确认")
	}
}

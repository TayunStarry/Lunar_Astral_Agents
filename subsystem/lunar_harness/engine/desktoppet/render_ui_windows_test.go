//go:build windows

package desktoppet

import (
	"bytes"
	"testing"
)

func countNonZeroAlpha(pixels []byte) int {
	count := 0
	for i := 3; i < len(pixels); i += 4 {
		if pixels[i] != 0 {
			count++
		}
	}
	return count
}

func TestKeycapRenderSmoke(t *testing.T) {
	cases := []struct {
		vk, mods uint32
	}{
		{0x41, 0}, // A
		{0x0D, 0}, // Enter
		{0x43, 1}, // Ctrl+C
		{0x26, 0}, // ↑
		{0x74, 0}, // F5
	}
	for _, c := range cases {
		frame := keycapRender.frameFor(c.vk, c.mods, 96)
		if frame == nil {
			t.Fatalf("vk=%#x mods=%d 键帽渲染失败", c.vk, c.mods)
		}
		if frame.width != 96 || frame.height != 96 || len(frame.pixels) != 96*96*4 {
			t.Fatalf("键帽帧尺寸异常: %dx%d len=%d", frame.width, frame.height, len(frame.pixels))
		}
		if countNonZeroAlpha(frame.pixels) < 96*96/8 {
			t.Errorf("vk=%#x 键帽帧疑似空白", c.vk)
		}
	}
	if keycapRender.frameFor(0xFE, 0, 96) != nil {
		t.Errorf("未映射按键不应渲染键帽")
	}
}

func TestStatusTextMeasurementBeforeCanvas(t *testing.T) {
	// 回归：状态胶囊可能在键帽/面板绘制之前显示；测量文字不得因字体族未缓存/未初始化而返回 0。
	gdiFontMu.Lock()
	gdiFontFamilies = map[string]uintptr{}
	gdiFontMu.Unlock()
	width, height := measureTextGdi(statusFontCandidates, false, 12.5, "思考中")
	if width <= 0 || height <= 0 {
		t.Fatalf("状态文字测量失败: %.1fx%.1f", width, height)
	}
	if sharedFontFamily(statusFontCandidates...) == 0 {
		t.Fatalf("状态字体族加载失败")
	}
	gdiFontMu.Lock()
	for key, family := range gdiFontFamilies {
		if family == 0 {
			t.Fatalf("字体族缓存不得写入空句柄: %s", key)
		}
	}
	gdiFontMu.Unlock()
}

func TestSettingsPanelAndStatusChipRenderSmoke(t *testing.T) {
	panel := renderSettingsPanelPixels(&petWindow{size: 168})
	if len(panel) != settingsPanelWidth*settingsPanelHeight*4 {
		t.Fatalf("设置面板像素长度异常: %d", len(panel))
	}
	if countNonZeroAlpha(panel) < settingsPanelWidth*settingsPanelHeight/2 {
		t.Errorf("设置面板疑似空白")
	}
	// 拖动滑块 / 悬停快捷功能 / 打开 toast 时也应正常绘制且与默认态不同。
	activePanel := &petWindow{size: 288}
	activePanel.settingsSliderTracking = true
	activePanel.settingsHoverAction = settingsActionText
	activePanel.settingsPressed = true
	activePanel.settingsPressedAction = settingsActionPreset
	activePanel.settingsPressedValue = 288
	activePanel.settingsToast = "已展开文本对话输入框"
	activePanel.settingsToastUntilMS = nowMillis() + settingsToastMS
	panelActive := renderSettingsPanelPixels(activePanel)
	if len(panelActive) != len(panel) || countNonZeroAlpha(panelActive) < settingsPanelWidth*settingsPanelHeight/2 {
		t.Errorf("激活态设置面板绘制异常")
	}
	if bytes.Equal(panel, panelActive) {
		t.Errorf("激活态设置面板应与默认态不同")
	}
	// 快捷功能卡片和预设按钮区域应绘制出丰富的浅色层次，而不是单一纯色块。
	textTile := settingsFuncRect(0)
	if colors := countDistinctBGRA(panel, settingsPanelWidth, shopRect(textTile)); colors < 16 {
		t.Errorf("快捷功能卡片区域颜色层次过少: %d", colors)
	}
	presetRect := settingsPresetRect(1)
	if colors := countDistinctBGRA(panel, settingsPanelWidth, shopRect(presetRect)); colors < 8 {
		t.Errorf("预设尺寸按钮区域颜色层次过少: %d", colors)
	}
	chip := renderStatusChipPixels("思考中", 100, statusChipHeight)
	if len(chip) != 100*statusChipHeight*4 {
		t.Fatalf("状态胶囊像素长度异常: %d", len(chip))
	}
	if countNonZeroAlpha(chip) == 0 {
		t.Errorf("状态胶囊疑似空白")
	}
}

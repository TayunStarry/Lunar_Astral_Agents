package desktoppet

// settings_layout_test.go 桌宠设置面板布局、命中、滑块映射、位置与自动收起规则测试（纯几何）。

import "testing"

func TestSettingsLayoutBoundsAndNoOverlap(t *testing.T) {
	// 顶部胶囊应在标题栏内且不与标题重叠。
	pill := settingsSizePillRect()
	if pill.x < 0 || pill.y < 0 || pill.x+pill.w > settingsPanelWidth-settingsPanelMargin ||
		pill.y+pill.h > settingsHeaderLineY+4 {
		t.Fatalf("当前尺寸胶囊应在标题栏内: %+v", pill)
	}
	if pill.x <= settingsPanelMargin+200 {
		t.Fatalf("胶囊不应与左侧标题说明重叠: %+v", pill)
	}

	// 尺寸卡片与内部控件。
	card := settingsCardRect()
	if card.x < 0 || card.y < 0 || card.x+card.w > settingsPanelWidth || card.y+card.h > settingsPanelHeight {
		t.Fatalf("尺寸卡片越界: %+v", card)
	}
	if settingsSizeSliderY <= card.y || settingsSizeSliderY+settingsSliderThumbR >= settingsPresetY {
		t.Fatalf("滑块与预设按钮间距不合理: sliderY=%d presetY=%d", settingsSizeSliderY, settingsPresetY)
	}
	if settingsSizeHintY >= card.y+card.h || settingsSizeHintY <= settingsPresetY+settingsPresetH {
		t.Fatalf("尺寸提示应位于预设按钮下方且在卡片内: hintY=%d cardBottom=%d", settingsSizeHintY, card.y+card.h)
	}
	presets := len(settingsPresets)
	if presets != 4 {
		t.Fatalf("应有 4 个尺寸预设，实际 %d", presets)
	}
	for i := 0; i < presets; i++ {
		rect := settingsPresetRect(i)
		if rect.x < card.x+1 || rect.x+rect.w > card.x+card.w-1 || rect.y < card.y || rect.y+rect.h > card.y+card.h {
			t.Errorf("预设按钮 %d 超出尺寸卡片: %+v", i, rect)
		}
		if i > 0 {
			prev := settingsPresetRect(i - 1)
			if rect.x < prev.x+prev.w+1 {
				t.Errorf("预设按钮 %d 与 %d 重叠: %+v %+v", i, i-1, rect, prev)
			}
		}
	}

	// 快捷功能 2×2 卡片。
	if len(settingsFunctionActions) != 4 {
		t.Fatalf("应有 4 个快捷功能，实际 %d", len(settingsFunctionActions))
	}
	seenActions := map[string]bool{}
	for i, action := range settingsFunctionActions {
		if action == "" || seenActions[action] {
			t.Fatalf("快捷功能动作重复或为空: %q", action)
		}
		seenActions[action] = true
		rect := settingsFuncRect(i)
		if rect.x < 0 || rect.y < 0 || rect.x+rect.w > settingsPanelWidth || rect.y+rect.h > settingsPanelHeight {
			t.Errorf("快捷功能卡片 %d 越界: %+v", i, rect)
		}
		if rect.y <= settingsSizeCardY+settingsSizeCardH+16 {
			t.Errorf("快捷功能卡片 %d 应位于尺寸卡片下方: %+v", i, rect)
		}
		for j := 0; j < i; j++ {
			other := settingsFuncRect(j)
			if rect.x < other.x+other.w && other.x < rect.x+rect.w &&
				rect.y < other.y+other.h && other.y < rect.y+rect.h {
				t.Errorf("快捷功能卡片 %d 与 %d 重叠: %+v %+v", i, j, rect, other)
			}
		}
	}

	// 窗口卡片与关闭按钮。
	winCard := settingsWindowCardRect()
	lastTile := settingsFuncRect(len(settingsFunctionActions) - 1)
	if winCard.y <= lastTile.y+lastTile.h+10 {
		t.Fatalf("窗口卡片应位于快捷功能下方: win=%+v lastTile=%+v", winCard, lastTile)
	}
	if winCard.y+winCard.h >= settingsFooterY {
		t.Fatalf("窗口卡片应与底栏留出间距: cardBottom=%d footerY=%d", winCard.y+winCard.h, settingsFooterY)
	}
	closeBtn := settingsCloseButtonRect()
	if closeBtn.x < winCard.x || closeBtn.x+closeBtn.w > winCard.x+winCard.w ||
		closeBtn.y < winCard.y || closeBtn.y+closeBtn.h > winCard.y+winCard.h {
		t.Fatalf("关闭按钮超出窗口卡片: btn=%+v card=%+v", closeBtn, winCard)
	}
	if settingsFooterY <= winCard.y+winCard.h || settingsFooterY >= settingsPanelHeight-8 {
		t.Fatalf("底栏应位于窗口卡片下方并保留底边距: footerY=%d", settingsFooterY)
	}
}

func TestSettingsPresetsValidAndCoverDefault(t *testing.T) {
	hasDefault := false
	prev := 0
	seen := map[string]bool{}
	for _, preset := range settingsPresets {
		if preset.label == "" || seen[preset.label] {
			t.Fatalf("预设标签为空或重复: %+v", preset)
		}
		seen[preset.label] = true
		if preset.value < minPetSize || preset.value > maxPetSize {
			t.Errorf("预设 %q 超出尺寸范围: %d", preset.label, preset.value)
		}
		if preset.value <= prev {
			t.Errorf("预设尺寸应按升序排列: %+v", settingsPresets)
		}
		prev = preset.value
		if preset.value == defaultPetSize {
			hasDefault = true
		}
	}
	if !hasDefault {
		t.Fatalf("预设应包含默认尺寸 %d px", defaultPetSize)
	}
}

func TestSettingsHitTestControlsAndDragArea(t *testing.T) {
	trackX, trackEnd, trackY := settingsSliderGeometry()
	if hit, ok := settingsHitTest(int((trackX+trackEnd)/2), int(trackY)); !ok || hit.action != settingsActionSlider {
		t.Fatalf("滑块区域应命中 slider 动作，实际 %+v ok=%v", hit, ok)
	}
	for i, preset := range settingsPresets {
		rect := settingsPresetRect(i)
		hit, ok := settingsHitTest(rect.x+rect.w/2, rect.y+rect.h/2)
		if !ok || hit.action != settingsActionPreset || hit.value != preset.value {
			t.Errorf("预设 %q 命中错误: %+v ok=%v", preset.label, hit, ok)
		}
	}
	for i, action := range settingsFunctionActions {
		rect := settingsFuncRect(i)
		hit, ok := settingsHitTest(rect.x+rect.w/2, rect.y+rect.h/2)
		if !ok || hit.action != action {
			t.Errorf("快捷功能 %q 命中错误: %+v ok=%v", action, hit, ok)
		}
	}
	closeBtn := settingsCloseButtonRect()
	if hit, ok := settingsHitTest(closeBtn.x+closeBtn.w/2, closeBtn.y+closeBtn.h/2); !ok || hit.action != settingsActionCloseWindow {
		t.Fatalf("关闭按钮命中错误: %+v ok=%v", hit, ok)
	}
	// 标题、卡片空白、底部提示应留给拖动。
	for _, pt := range [][2]int{
		{12, 12},
		{settingsPanelWidth - 12, 12},
		{settingsPanelMargin + 4, settingsSizeTitleY},
		{settingsPanelMargin + 4, settingsSizeCardY + settingsSizeCardH - 4},
		{settingsPanelWidth / 2, settingsFooterY},
	} {
		if hit, ok := settingsHitTest(pt[0], pt[1]); ok {
			t.Errorf("坐标 (%d,%d) 不应命中控件（应可拖动），实际 %+v", pt[0], pt[1], hit)
		}
	}
}

func TestSettingsSliderMapping(t *testing.T) {
	trackX, trackEnd, _ := settingsSliderGeometry()
	if got := settingsSizeForX(int(trackX) - 500); got != minPetSize {
		t.Fatalf("左端外应映射最小尺寸 %d，实际 %d", minPetSize, got)
	}
	if got := settingsSizeForX(int(trackEnd) + 500); got != maxPetSize {
		t.Fatalf("右端外应映射最大尺寸 %d，实际 %d", maxPetSize, got)
	}
	if got := settingsSizeForX(int(trackX)); got != minPetSize {
		t.Fatalf("左端点应映射最小尺寸 %d，实际 %d", minPetSize, got)
	}
	if got := settingsSizeForX(int(trackEnd)); got != maxPetSize {
		t.Fatalf("右端点应映射最大尺寸 %d，实际 %d", maxPetSize, got)
	}
	mid := int((trackX + trackEnd) / 2)
	wantMid := minPetSize + (maxPetSize-minPetSize)/2
	if got := settingsSizeForX(mid); got < wantMid-2 || got > wantMid+2 {
		t.Fatalf("中点应映射约 %d，实际 %d", wantMid, got)
	}
	if ratio := settingsSliderRatio(minPetSize); ratio != 0 {
		t.Fatalf("最小尺寸比例应为 0，实际 %v", ratio)
	}
	if ratio := settingsSliderRatio(maxPetSize); ratio != 1 {
		t.Fatalf("最大尺寸比例应为 1，实际 %v", ratio)
	}
	if settingsSliderRatio(400) != 1 || settingsSliderRatio(20) != 0 {
		t.Fatalf("越界尺寸比例应夹紧到 [0,1]")
	}
	for _, sizeValue := range []int{minPetSize, 120, defaultPetSize, 220, maxPetSize} {
		ratio := settingsSliderRatio(sizeValue)
		x := int(trackX + (trackEnd-trackX)*ratio)
		if got := settingsSizeForX(x); got < sizeValue-2 || got > sizeValue+2 {
			t.Errorf("尺寸 %d 经滑块往返映射偏差过大: %d", sizeValue, got)
		}
	}
	if !settingsPointInSlider(int(trackX), int(settingsSizeSliderY)+14) {
		t.Fatalf("滑块热区应包含上下扩展区域")
	}
	if settingsPointInSlider(int(trackX), settingsPresetY) {
		t.Fatalf("滑块热区不应覆盖到预设按钮")
	}
}

func TestSettingsPanelPosForPet(t *testing.T) {
	const screenW, screenH = 1920, 1080
	x, y := settingsPanelPosForPet(300, 300, 168, screenW, screenH)
	if x != 300+168+14 {
		t.Fatalf("有空间时应优先放在月华右侧: x=%d", x)
	}
	if y != 300+(168-settingsPanelHeight)/2 {
		t.Fatalf("垂直方向应与月华中心对齐: y=%d", y)
	}
	// 靠右边缘应翻到左侧。
	x, _ = settingsPanelPosForPet(1800, 300, 168, screenW, screenH)
	if x != 1800-14-settingsPanelWidth {
		t.Fatalf("右侧放不下时应翻到左侧: x=%d", x)
	}
	// 靠下 / 靠上边缘应夹回屏幕内。
	_, y = settingsPanelPosForPet(200, 1000, 168, screenW, screenH)
	if y != screenH-settingsPanelHeight-8 {
		t.Fatalf("底部应夹回屏幕内: y=%d", y)
	}
	_, y = settingsPanelPosForPet(200, 4, 168, screenW, screenH)
	if y != 8 {
		t.Fatalf("顶部应夹回 8px 边距: y=%d", y)
	}
	// 小屏幕也不应越出边界。
	x, y = settingsPanelPosForPet(100, 100, 168, 640, 480)
	if x < 8 || y < 8 {
		t.Fatalf("小屏幕位置应保留 8px 边距: (%d,%d)", x, y)
	}
}

func TestClampSettingsPosition(t *testing.T) {
	const screenW, screenH = 1920, 1080
	if x, y := clampSettingsPosition(-100, -100, screenW, screenH); x != 8 || y != 8 {
		t.Fatalf("左上越界应夹到 (8,8)，实际 (%d,%d)", x, y)
	}
	x, y := clampSettingsPosition(99999, 99999, screenW, screenH)
	if x != screenW-settingsPanelWidth-8 || y != screenH-settingsPanelHeight-8 {
		t.Fatalf("右下越界应夹到屏幕内边距，实际 (%d,%d)", x, y)
	}
	if x, y := clampSettingsPosition(300, 200, screenW, screenH); x != 300 || y != 200 {
		t.Fatalf("屏幕内位置应保持不变，实际 (%d,%d)", x, y)
	}
}

func TestSettingsShouldAutoCollapse(t *testing.T) {
	const start = int64(100000)
	if settingsShouldAutoCollapse(start+settingsIdleCollapseMS, start, false, false) {
		t.Fatalf("面板不可见时不应触发自动收起")
	}
	if settingsShouldAutoCollapse(start+settingsIdleCollapseMS, start, true, true) {
		t.Fatalf("正在拖动 / 按下 / 调整滑块时不应自动收起")
	}
	if settingsShouldAutoCollapse(start+settingsIdleCollapseMS, 0, true, false) {
		t.Fatalf("缺少有效操作时间时不应自动收起")
	}
	if settingsShouldAutoCollapse(start+settingsIdleCollapseMS-1, start, true, false) {
		t.Fatalf("未达到 30 秒时不应自动收起")
	}
	if !settingsShouldAutoCollapse(start+settingsIdleCollapseMS, start, true, false) {
		t.Fatalf("无操作达到 30 秒应自动收起")
	}
	if !settingsShouldAutoCollapse(start+settingsIdleCollapseMS+500, start, true, false) {
		t.Fatalf("超过 30 秒应自动收起")
	}
}

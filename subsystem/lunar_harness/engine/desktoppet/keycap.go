package desktoppet

// keycap.go 按键回显的纯逻辑部分：keymap 解析、虚拟键 → 标签/牌型映射、
// 叠加层可见项与淡出模型（沿用既定键帽几何与资源）。

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

// keycapPlate 牌面几何（来自 keymap.json）。
type keycapPlate struct {
	name  string
	x     float64
	y     float64
	w     float64
	h     float64
	cx    float64
	cy    float64
	angle float64
	wRot  float64
	hRot  float64
	inset float64
}

type keycapPlateJSON struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	CX    float64 `json:"cx"`
	CY    float64 `json:"cy"`
	Angle float64 `json:"angle"`
	WRot  float64 `json:"w_rot"`
	HRot  float64 `json:"h_rot"`
}

type keycapKeymapJSON struct {
	Canvas    int                        `json:"canvas"`
	FillRatio float64                    `json:"fill_ratio"`
	TextColor string                     `json:"text_color"`
	Plates    map[string]keycapPlateJSON `json:"plates"`
	TextInset map[string][]float64       `json:"text_inset"`
	ByVK      map[string]string          `json:"by_vk"`
}

// keycapKeymap 解析后的键帽配置。
type keycapKeymap struct {
	canvas    int
	fillRatio float64
	textR     uint8
	textG     uint8
	textB     uint8
	plates    map[string]keycapPlate
	byVK      map[uint32]string
}

// parseKeycapKeymap 解析 keymap.json。
func parseKeycapKeymap(data []byte) (*keycapKeymap, error) {
	var raw keycapKeymapJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	km := &keycapKeymap{
		canvas:    raw.Canvas,
		fillRatio: raw.FillRatio,
		textR:     32,
		textG:     30,
		textB:     38,
		plates:    map[string]keycapPlate{},
		byVK:      map[uint32]string{},
	}
	if km.canvas <= 0 {
		km.canvas = 512
	}
	if km.fillRatio <= 0 {
		km.fillRatio = 0.8
	}
	if strings.HasPrefix(raw.TextColor, "#") && len(raw.TextColor) == 7 {
		if v, err := strconv.ParseUint(raw.TextColor[1:], 16, 32); err == nil {
			km.textR = uint8((v >> 16) & 0xFF)
			km.textG = uint8((v >> 8) & 0xFF)
			km.textB = uint8(v & 0xFF)
		}
	}
	for name, p := range raw.Plates {
		plate := keycapPlate{
			name: name,
			x:    p.X, y: p.Y, w: p.W, h: p.H,
			cx: p.CX, cy: p.CY, angle: p.Angle,
			wRot: p.WRot, hRot: p.HRot,
		}
		if plate.wRot <= 0 {
			plate.wRot = plate.w
		}
		if plate.hRot <= 0 {
			plate.hRot = plate.h
		}
		if inset, ok := raw.TextInset[name]; ok && len(inset) > 0 {
			plate.inset = inset[0]
		}
		km.plates[name] = plate
	}
	for key, asset := range raw.ByVK {
		vk, err := strconv.ParseUint(key, 10, 32)
		if err != nil {
			continue
		}
		km.byVK[uint32(vk)] = asset
	}
	return km, nil
}

// assetForVK 返回虚拟键对应的键位资源名；未映射返回空串。
func (km *keycapKeymap) assetForVK(vk uint32) string {
	return km.byVK[vk]
}

// specialLabel 特殊键的显示标签与牌型。
type specialLabel struct {
	label string
	plate string
}

var keycapSpecialLabels = map[string]specialLabel{
	"esc":                {"Esc", "wide"},
	"tab":                {"Tab", "wide"},
	"caps":               {"Caps", "wide"},
	"lshift":             {"Shift", "wide"},
	"rshift":             {"Shift", "wide"},
	"lctrl":              {"Ctrl", "wide"},
	"rctrl":              {"Ctrl", "wide"},
	"lalt":               {"Alt", "wide"},
	"ralt":               {"Alt", "wide"},
	"win":                {"Win", "wide"},
	"menu":               {"Menu", "wide"},
	"space":              {"Space", "wide"},
	"enter":              {"Enter", "wide"},
	"backspace":          {"Bksp", "wide"},
	"delete":             {"Del", "wide"},
	"insert":             {"Ins", "wide"},
	"home":               {"Home", "wide"},
	"end":                {"End", "wide"},
	"pageup":             {"PgUp", "wide"},
	"pagedown":           {"PgDn", "wide"},
	"printscreen":        {"PrtSc", "wide"},
	"scrolllock":         {"Scroll", "wide"},
	"pause":              {"Pause", "wide"},
	"numlock":            {"Num", "wide"},
	"numpad_divide":      {"/", "narrow"},
	"numpad_multiply":    {"*", "narrow"},
	"numpad_minus":       {"-", "narrow"},
	"numpad_plus":        {"+", "narrow"},
	"numpad_enter":       {"Enter", "wide"},
	"numpad_decimal":     {".", "narrow"},
	"vol_up":             {"Vol+", "wide"},
	"vol_down":           {"Vol-", "wide"},
	"mute":               {"Mute", "wide"},
	"media_play":         {"Play", "wide"},
	"media_next":         {"Next", "wide"},
	"media_prev":         {"Prev", "wide"},
	"up":                 {"↑", "narrow"},
	"down":               {"↓", "narrow"},
	"left":               {"←", "narrow"},
	"right":              {"→", "narrow"},
	"combo_ctrl_c":       {"Ctrl+C", "wide"},
	"combo_ctrl_shift_t": {"Ctrl+Shift+T", "wide"},
	"grave":              {"`", "wide"},
	"minus":              {"-", "wide"},
	"equal":              {"=", "wide"},
	"lbracket":           {"[", "wide"},
	"rbracket":           {"]", "wide"},
	"backslash":          {"\\", "wide"},
	"semicolon":          {";", "wide"},
	"quote":              {"'", "wide"},
	"comma":              {",", "wide"},
	"period":             {".", "wide"},
	"slash":              {"/", "wide"},
}

// stripKeycapAssetName 从资源名（key_a.png）取出键位后缀（a）。
func stripKeycapAssetName(asset string) string {
	name := asset
	if idx := strings.LastIndexAny(name, "/\\"); idx >= 0 {
		name = name[idx+1:]
	}
	name = strings.TrimPrefix(name, "key_")
	name = strings.TrimSuffix(name, ".png")
	return name
}

// suffixLabelPlate 按资源后缀解析显示标签与牌型（沿用既定规则）。
func suffixLabelPlate(suffix string) (string, string, bool) {
	if len(suffix) == 1 && suffix[0] >= 'a' && suffix[0] <= 'z' {
		return string(suffix[0] - 'a' + 'A'), "narrow", true
	}
	if len(suffix) == 1 && suffix[0] >= '0' && suffix[0] <= '9' {
		return suffix, "narrow", true
	}
	if strings.HasPrefix(suffix, "numpad") && len(suffix) == 7 && suffix[6] >= '0' && suffix[6] <= '9' {
		return string(suffix[6]), "narrow", true
	}
	if len(suffix) >= 2 && len(suffix) <= 3 && suffix[0] == 'f' {
		digits := true
		for i := 1; i < len(suffix); i++ {
			if suffix[i] < '0' || suffix[i] > '9' {
				digits = false
			}
		}
		if digits {
			if n, err := strconv.Atoi(suffix[1:]); err == nil && n >= 1 && n <= 12 {
				return "F" + strconv.Itoa(n), "narrow", true
			}
		}
	}
	if special, ok := keycapSpecialLabels[suffix]; ok {
		return special.label, special.plate, true
	}
	return "", "", false
}

// labelForAsset 解析键位资源的显示标签与牌型。
func labelForAsset(asset string) (string, string, bool) {
	suffix := stripKeycapAssetName(asset)
	if suffix == "" {
		return "", "", false
	}
	return suffixLabelPlate(suffix)
}

// isModifierVK 判断虚拟键是否为修饰键自身。
func isModifierVK(vk uint32) bool {
	switch vk {
	case 0x10, 0x11, 0x12, 0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5, 0x5B, 0x5C:
		return true
	}
	return false
}

// keycapLabelForVK 计算实际显示标签与牌型（空牌型表示按字符数自动选牌）。
func keycapLabelForVK(km *keycapKeymap, vk, modifiers uint32) (string, string, bool) {
	asset := km.assetForVK(vk)
	if asset == "" {
		return "", "", false
	}
	base, plate, ok := labelForAsset(asset)
	if !ok {
		return "", "", false
	}
	if isModifierVK(vk) || modifiers == 0 {
		return base, plate, true
	}
	combo := ""
	if modifiers&1 != 0 {
		combo += "Ctrl+"
	}
	if modifiers&2 != 0 {
		combo += "Alt+"
	}
	if modifiers&4 != 0 {
		combo += "Shift+"
	}
	if modifiers&8 != 0 {
		combo += "Win+"
	}
	combo += base
	return combo, "", true
}

// autoPlateForLabel 按标签字符数在 wide/narrow 之间选择牌型。
func autoPlateForLabel(label string) string {
	if utf8.RuneCountInString(label) <= 2 {
		return "narrow"
	}
	return "wide"
}

// ==== 叠加层模型 ====

const (
	// 同时最多保留的键帽数
	keycapMaxVisible = 3
	// 单张键帽显示总时长（含淡出，毫秒）
	keycapDisplayMS = 900
	// 末尾淡出时长（毫秒）
	keycapFadeMS = 220
	// 键帽之间的间距（逻辑像素）
	keycapGapPX = 8
	// 按键节流（毫秒）
	keycapKeyThrottleMS = 80
)

// keycapFrame 已预乘 alpha 的 BGRA 键帽帧。
type keycapFrame struct {
	width  int
	height int
	pixels []byte
}

// keycapOverlayItem 叠加层中的一张键帽。
type keycapOverlayItem struct {
	frame       *keycapFrame
	vk          uint32
	modifiers   uint32
	createdMS   int64
	expiresAtMS int64
	opacity     float64
}

// keycapOverlay 键帽叠加层状态（最多 3 张、超时清除、末尾淡出）。
type keycapOverlay struct {
	items []keycapOverlayItem
}

// newKeycapOverlay 创建空的叠加层状态。
func newKeycapOverlay() *keycapOverlay {
	return &keycapOverlay{}
}

// push 追加或刷新一张键帽（同一 vk+modifiers 只保留最新一条）。
func (o *keycapOverlay) push(frame *keycapFrame, vk, modifiers uint32, nowMS int64) {
	if frame == nil {
		return
	}
	o.update(nowMS)
	filtered := o.items[:0]
	for _, item := range o.items {
		if item.vk == vk && item.modifiers == modifiers {
			continue
		}
		filtered = append(filtered, item)
	}
	o.items = append(filtered, keycapOverlayItem{
		frame:       frame,
		vk:          vk,
		modifiers:   modifiers,
		createdMS:   nowMS,
		expiresAtMS: nowMS + keycapDisplayMS,
		opacity:     1.0,
	})
	for len(o.items) > keycapMaxVisible {
		o.items = o.items[1:]
	}
}

// update 清理过期项并更新淡出透明度；返回画面是否需要重绘。
func (o *keycapOverlay) update(nowMS int64) bool {
	if len(o.items) == 0 {
		return false
	}
	changed := false
	filtered := o.items[:0]
	for _, item := range o.items {
		if nowMS >= item.expiresAtMS {
			changed = true
			continue
		}
		remaining := item.expiresAtMS - nowMS
		newOpacity := 1.0
		if keycapFadeMS > 0 && remaining < keycapFadeMS {
			newOpacity = float64(remaining) / float64(keycapFadeMS)
			if newOpacity < 0 {
				newOpacity = 0
			}
			if newOpacity > 1 {
				newOpacity = 1
			}
		}
		if newOpacity != item.opacity {
			item.opacity = newOpacity
			changed = true
		}
		filtered = append(filtered, item)
	}
	if len(filtered) != len(o.items) {
		changed = true
	}
	o.items = filtered
	return changed
}

// visible 当前是否仍有需要显示的键帽。
func (o *keycapOverlay) visible() bool {
	return len(o.items) > 0
}

// clear 清空叠加层。
func (o *keycapOverlay) clear() {
	o.items = nil
}

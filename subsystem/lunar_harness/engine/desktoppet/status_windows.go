//go:build windows

package desktoppet

// status_windows.go 悬浮精灵与智能体运行状态联动：
// 常驻 /ws 结构化消息通道接收 agent_status，按 manifest 分组切换贴图并显示状态文字。

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/assets"

	"github.com/gorilla/websocket"
)

// loadAgentManifest 读取内嵌 atlas manifest（分组贴图与状态文案的唯一来源）。
func loadAgentManifest() atlasManifest {
	agentManifestOnce.Do(func() {
		data, err := fs.ReadFile(assets.FrontendFS(), "lunar.atlas_engine/manifest.json")
		if err != nil {
			agentManifest.Groups = map[string][]string{}
			agentManifest.Actions = map[string]atlasAction{}
			return
		}
		_ = json.Unmarshal(data, &agentManifest)
		if agentManifest.Groups == nil {
			agentManifest.Groups = map[string][]string{}
		}
		if agentManifest.Actions == nil {
			agentManifest.Actions = map[string]atlasAction{}
		}
	})
	return agentManifest
}

// startAgentChannel 建立状态长连接（随悬浮精灵打开而常驻）。
func (p *petWindow) startAgentChannel() {
	if p.agent != nil {
		return
	}
	channel := &agentChannel{pet: p, stop: make(chan struct{})}
	p.agent = channel
	go channel.run()
}

// stopAgentChannel 关闭状态长连接。
func (p *petWindow) stopAgentChannel() {
	if p.agent == nil {
		return
	}
	p.agent.close()
	p.agent = nil
}

// close 停止长连接并解除 ReadMessage 阻塞。
func (c *agentChannel) close() {
	c.mu.Lock()
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
	closeConn := c.closeConn
	c.closeConn = nil
	c.mu.Unlock()
	if closeConn != nil {
		closeConn()
	}
}

// run 连接 / 重连，解析 agent_status 帧。
func (c *agentChannel) run() {
	for c.alive(time.Duration(0)) {
		conn, _, err := websocket.DefaultDialer.Dial(wsEndpoint(channelPetStatus), nil)
		if err != nil {
			if !c.alive(2 * time.Second) {
				return
			}
			continue
		}

		c.mu.Lock()
		select {
		case <-c.stop:
			c.mu.Unlock()
			conn.Close()
			return
		default:
		}
		c.closeConn = func() { _ = conn.Close() }
		c.mu.Unlock()

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				break
			}
			c.handle(data)
		}
		conn.Close()

		c.mu.Lock()
		c.closeConn = nil
		c.mu.Unlock()
		if !c.alive(2 * time.Second) {
			return
		}
	}
}

// alive 检查停止信号；d>0 时等待 d 后返回，期间收到停止信号立即返回 false。
func (c *agentChannel) alive(d time.Duration) bool {
	if d <= 0 {
		select {
		case <-c.stop:
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-c.stop:
		return false
	case <-timer.C:
		return true
	}
}

// handle 解析引擎帧：agent_status 驱动贴图，context 承载需要悬浮窗播放的 TTS。
func (c *agentChannel) handle(data []byte) {
	var frame struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &frame) != nil {
		return
	}
	switch frame.Type {
	case "engine":
		c.handleAgentStatus(frame.Data)
	case "context":
		c.handleContext(frame.Data)
	}
}

// handleAgentStatus 解析 {"type":"engine","data":{"type":"agent_status",...}}。
func (c *agentChannel) handleAgentStatus(data json.RawMessage) {
	var payload struct {
		Type    string `json:"type"`
		Payload struct {
			State string `json:"state"`
		} `json:"payload"`
	}
	if json.Unmarshal(data, &payload) != nil || payload.Type != "agent_status" {
		return
	}
	c.mu.Lock()
	c.pending = payload.Payload.State
	c.hasPending = true
	c.mu.Unlock()
	procPostMessageW.Call(c.pet.hwnd, wmPetAgentState, 0, 0)
}

// handleContext 只播放归属为悬浮窗的 TTS；网页端负责时保持静音，避免两端重复播放。
func (c *agentChannel) handleContext(data json.RawMessage) {
	var payload struct {
		Type       string `json:"type"`
		Audio      string `json:"audio"`
		AudioOwner string `json:"audio_owner"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return
	}
	if strings.TrimSpace(payload.Audio) == "" || payload.Type == "music" {
		return
	}
	if payload.AudioOwner != "float" || voiceRunning() {
		return
	}
	c.pet.enqueueTTS(payload.Audio)
}

// take 取出待处理状态。
func (c *agentChannel) take() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.pending, c.hasPending
	c.hasPending = false
	return state, ok
}

// applyAgentState 在窗口线程应用一次状态：贴图按分组轮换，文字常驻头顶。
func (p *petWindow) applyAgentState(state string) {
	value := strings.TrimSpace(state)
	if value == "" || value == "idle" {
		p.clearAgentState()
		return
	}
	manifest := loadAgentManifest()
	action, ok := manifest.Actions[value]
	if !ok {
		p.clearAgentState()
		return
	}

	changed := value != p.agentState
	p.agentState = value
	p.agentUntil = time.Now().Add(agentStateTimeout)
	p.refreshStatusLabel()
	if changed || p.agentFrame == "" {
		p.agentFrame = randomFrame(manifest.Groups[action.Group])
	}

	// 本地临时状态（语音等待 / 截图反馈）优先，只更新状态数据
	if p.overrideFrame != "" && !p.overrideAgent {
		return
	}
	p.walking = false
	p.overrideAgent = p.agentFrame != ""
	p.overrideFrame = p.agentFrame
	p.overrideUntil = p.agentUntil
	if p.agentFrame != "" {
		p.setFrame(p.agentFrame)
	}
}

// clearAgentState 状态结束：收起文字并恢复待机画面。
func (p *petWindow) clearAgentState() {
	p.agentState = ""
	p.agentFrame = ""
	p.agentUntil = time.Time{}
	p.refreshStatusLabel()
	if p.overrideAgent {
		p.resumeVisual()
	}
}

// setVoiceLabel 更新语音状态文字（聆听中 / 录音中 / 等待回应）。
func (p *petWindow) setVoiceLabel(text string) {
	if p.voiceLabel == text {
		return
	}
	p.voiceLabel = text
	p.refreshStatusLabel()
}

// refreshStatusLabel 头顶文字优先级：语音状态 > 智能体状态 > 不显示。
func (p *petWindow) refreshStatusLabel() {
	text := p.voiceLabel
	if text == "" && p.agentState != "" {
		if action, ok := loadAgentManifest().Actions[p.agentState]; ok {
			text = action.Label
		}
	}
	if text == "" {
		p.hideStatus()
		return
	}
	if text == p.statusText {
		return
	}
	p.showStatus(text)
}

// randomFrame 从分组里随机取一张贴图（空分组返回空串）。
func randomFrame(frames []string) string {
	if len(frames) == 0 {
		return ""
	}
	return frames[rand.Intn(len(frames))]
}

// ==== 状态文字窗口 ====

// registerStatusClass 注册状态文字窗口类。
func registerStatusClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if statusClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(statusClassName)
	ensureUIFont()
	statusBrush, _, _ = procCreateSolidBrush.Call(rgb(uiBgRed, uiBgGreen, uiBgBlue))
	statusWndProcCallback = syscall.NewCallback(statusWndProc)

	cls := wndClassEx{
		lpfnWndProc:   statusWndProcCallback,
		hInstance:     hInstance,
		hbrBackground: statusBrush,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册状态文字窗口类失败: %v", callErr)
	}
	statusClassAtom = atom
	return nil
}

// ensureStatusWindow 创建状态文字窗口（点击穿透，不抢焦点）。
func (p *petWindow) ensureStatusWindow() bool {
	if p.statusHwnd != 0 {
		return true
	}
	if err := registerStatusClass(); err != nil {
		return false
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(statusClassName)
	title, _ := syscall.UTF16PtrFromString(statusWindowTitle)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExNoActivate|wsExTransparent),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, 80, statusChipHeight, 0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return false
	}
	staticClass, _ := syscall.UTF16PtrFromString("STATIC")
	label, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(staticClass)), 0,
		uintptr(wsChild|wsVisible|ssCenter|ssNoPrefix),
		0, 0, 80, statusChipHeight, hwnd, 0, hInstance, 0)
	if label == 0 {
		procDestroyWindow.Call(hwnd)
		return false
	}
	procSendMessageW.Call(label, wmSetFont, uiFont, 1)
	p.statusHwnd = hwnd
	p.statusLabel = label
	return true
}

// showStatus 显示状态文字并把它放到人物头顶。
func (p *petWindow) showStatus(text string) {
	if strings.TrimSpace(text) == "" {
		p.hideStatus()
		return
	}
	if !p.ensureStatusWindow() {
		return
	}
	p.statusText = text
	setWindowText(p.statusLabel, text)
	width := measureTextWidth(text) + statusChipPadX
	if width < statusChipMinW {
		width = statusChipMinW
	}
	p.statusWidth = width
	p.statusHeight = statusChipHeight
	procMoveWindow.Call(p.statusLabel, 0, 0, uintptr(width), statusChipHeight, 1)
	p.positionStatus()
	procShowWindow.Call(p.statusHwnd, swShowNoActivate)
}

// hideStatus 收起状态文字。
func (p *petWindow) hideStatus() {
	p.statusText = ""
	if p.statusHwnd != 0 {
		procShowWindow.Call(p.statusHwnd, swHide)
	}
}

// positionStatus 人物移动后同步状态文字位置。
func (p *petWindow) positionStatus() {
	if p.statusHwnd == 0 || p.statusWidth == 0 {
		return
	}
	x := p.x + (p.size-p.statusWidth)/2
	y := p.y - p.statusHeight - 6
	if y < 4 {
		y = p.y + p.size + 6
	}
	if x < 4 {
		x = 4
	}
	procSetWindowPos.Call(p.statusHwnd, ^uintptr(0), uintptr(x), uintptr(y),
		uintptr(p.statusWidth), uintptr(p.statusHeight), swpNoActivate)
}

// measureTextWidth 用共享字体测量文本宽度。
func measureTextWidth(text string) int {
	if uiFont == 0 {
		ensureUIFont()
	}
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 0
	}
	defer procReleaseDC.Call(0, hdc)
	old, _, _ := procSelectObject.Call(hdc, uiFont)
	defer procSelectObject.Call(hdc, old)

	encoded := syscall.StringToUTF16(text)
	var size textSize
	procTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&encoded[0])), uintptr(len(encoded)-1), uintptr(unsafe.Pointer(&size)))
	return int(size.cx)
}

// statusWndProc 状态文字窗口过程：深色底 + 浅蓝文字。
func statusWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.statusHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmClose:
		pet.hideStatus()
		return 0
	case wmCtlColorStatic:
		setTextColor(wParam, rgb(statusFontRed, statusFontGreen, statusFontBlue))
		setBkColor(wParam, rgb(uiBgRed, uiBgGreen, uiBgBlue))
		return statusBrush
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

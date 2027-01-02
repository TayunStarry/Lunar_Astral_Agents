//go:build windows

package desktoppet

// status_windows.go 桌宠状态通道：读取智能体状态并驱动展示状态。

import (
	"encoding/json"
	"io/fs"
	"strings"
	"time"

	"LunarSubsystem/AssetsEmbed"

	"github.com/gorilla/websocket"
)

// loadAgentManifest 读取内嵌 atlas manifest（分组贴图与状态文案的唯一来源）。
func loadAgentManifest() atlasManifest {
	agentManifestOnce.Do(func() {
		data, err := fs.ReadFile(assets_embed.DesktoppetFS(), "manifest.json")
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
		if agentManifest.Animations == nil {
			agentManifest.Animations = map[string]atlasClip{}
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

// handleContext 播放桌面悬浮窗的 TTS；聊天页不再自动朗读，
// 各平台由自己的悬浮实例消费音频。
func (c *agentChannel) handleContext(data json.RawMessage) {
	var payload struct {
		Type  string `json:"type"`
		Audio string `json:"audio"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return
	}
	if strings.TrimSpace(payload.Audio) == "" || payload.Type == "music" {
		return
	}
	if voiceRunning() {
		return
	}
	procPostMessageW.Call(c.pet.hwnd, wmPetEffect, uintptr(petEffectSpeak), 0)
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

// applyAgentState 在窗口线程应用一次智能体状态。
func (p *petWindow) applyAgentState(state string) {
	nowMS := nowMillis()
	value := strings.TrimSpace(state)
	if value == "" || value == "idle" {
		p.display.Clear(displayLayerAgent)
		p.refreshStatusLabel()
		return
	}
	manifest := loadAgentManifest()
	action, ok := manifest.Actions[value]
	if !ok {
		p.display.Clear(displayLayerAgent)
		p.refreshStatusLabel()
		return
	}
	previous, hasPrevious := p.display.Get(displayLayerAgent, nowMS)
	changed := !hasPrevious || previous.Frame == "" || previous.Label != action.Label
	frame := ""
	if hasPrevious && !changed {
		frame = previous.Frame
	}
	if frame == "" {
		frame = firstFrame(manifest.Groups[action.Group])
	}
	p.display.Set(displayLayer{
		Kind:     displayLayerAgent,
		Priority: displayPriorityAgent,
		Frame:    frame,
		Label:    action.Label,
		UntilMS:  nowMS + agentStateTimeout.Milliseconds(),
	})
	if changed && value == "message" {
		p.triggerEffect(petEffectReply)
	}
	p.refreshStatusLabel()
}

// refreshStatusLabel 头顶文字跟随展示层最高优先级文字。
func (p *petWindow) refreshStatusLabel() {
	nowMS := nowMillis()
	if layer, ok := p.display.ActiveLabel(nowMS); ok && strings.TrimSpace(layer.Label) != "" {
		p.showStatus(layer.Label)
		return
	}
	p.hideStatus()
}

// firstFrame 取分组里唯一的动作贴图（空分组返回空串）。
// 每个状态只保留一个动作，不再随机抽取，避免同状态频繁换造型。
func firstFrame(frames []string) string {
	if len(frames) == 0 {
		return ""
	}
	return frames[0]
}

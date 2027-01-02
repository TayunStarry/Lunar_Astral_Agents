package persona

// persona_route.go 批次路由：一个 Tick 拉到的整批未读消息只交给一个人格。
//
// 规则（唯一事实来源）：
//  1. 任意消息明确 @月华 → 整批交给月华；
//  2. 任意消息明确 @琉璃 → 整批交给琉璃；
//  3. 同时 @两人 或 都没 @ → 按 75% / 25% 分派；
//  4. 都没 @ 且上一轮明确点名过某一人格 → 优先沿用该人格。
//
// 只有「明确单点一人」会更新「上次被点名」：同时 @ 与都没 @ 都不更新，
// 否则一次全员 @ 就会把历史偏好冲掉。
//
// 结构化字段 Persona（系统代发使用）优先于正文 @ 判定，
// 这条通道不参与随机：它表达的是「这条消息就是对某人说的」。

import (
	"encoding/json"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// RoutePersona 判定本批消息归属的人格。
func RoutePersona(messages []PostMessage) string {
	// 桌面提醒、点击互动与用户投喂固定交给月华：它们表达的是月华与用户的对话时机 / 用户动作，
	// 不参与点名与随机分派，也不更新「上次被点名」。
	for _, message := range messages {
		if isPetDirectSource(message.Source) {
			return PersonaLunar
		}
	}
	// 空闲唤醒与人格转发是调度消息：Persona 字段直接决定归属，且不更新「上次被点名」，
	// 否则内部接话会污染真实用户无点名时的路由偏好。
	if isIdleBatch(messages) {
		for _, message := range messages {
			if message.Persona != "" {
				return normalizePersona(message.Persona)
			}
		}
	}
	atLunar, atCrystal := scanMentions(messages)
	switch {
	case atLunar && !atCrystal:
		setLastAddressed(PersonaLunar)
		return PersonaLunar
	case atCrystal && !atLunar:
		setLastAddressed(PersonaCrystal)
		return PersonaCrystal
	case !atLunar && !atCrystal:
		if last := lastAddressedPersona(); last != "" {
			return last
		}
	}
	return pickFallbackPersona()
}

// scanMentions 扫描本批消息的点名情况。
//
// 先看结构化字段：任一消息带 Persona 就按它定论，不再看正文；
// 没有结构化提示时再逐条扫正文里的 @月华 / @琉璃。
func scanMentions(messages []PostMessage) (atLunar, atCrystal bool) {
	for _, message := range messages {
		if isInternalSource(message.Source) {
			continue
		}
		switch strings.TrimSpace(message.Persona) {
		case PersonaLunar:
			return true, false
		case PersonaCrystal:
			return false, true
		}
	}
	for _, message := range messages {
		text := messageText(message)
		if strings.Contains(text, mentionLunar) {
			atLunar = true
		}
		if strings.Contains(text, mentionCrystal) {
			atCrystal = true
		}
	}
	return atLunar, atCrystal
}

// pickFallbackPersona 无明确归属时按 75/25 分派。
func pickFallbackPersona() string {
	if routeRandHook(100) < personaFallbackLunarPercent {
		return PersonaLunar
	}
	return PersonaCrystal
}

// lastAddressedPersona 返回上一轮被明确点名的人格；未恢复时先读盘。
func lastAddressedPersona() string {
	loadRouteState()
	routeMu.Lock()
	defer routeMu.Unlock()
	return routeLastAddressed
}

// setLastAddressed 记录本轮被明确点名的人格并落盘。
func setLastAddressed(persona string) {
	loadRouteState()
	routeMu.Lock()
	changed := routeLastAddressed != persona
	routeLastAddressed = persona
	routeMu.Unlock()
	if changed {
		saveRouteState()
	}
}

// loadRouteState 从磁盘恢复路由状态；只执行一次。
func loadRouteState() {
	routeMu.Lock()
	if routeLoaded {
		routeMu.Unlock()
		return
	}
	routeLoaded = true
	routeMu.Unlock()

	raw, ok := persistence.ReadFileBytes(routeStateFile)
	if !ok {
		return
	}
	var state routeState
	if err := json.Unmarshal(raw, &state); err != nil {
		logger.Warn(lunarCoreModule, "[路由] 状态文件损坏，按无历史处理: %v", err)
		return
	}
	switch state.LastAddressed {
	case PersonaLunar, PersonaCrystal:
	default:
		return
	}
	routeMu.Lock()
	routeLastAddressed = state.LastAddressed
	routeMu.Unlock()
}

// saveRouteState 落盘路由状态；失败只记录，不影响本轮路由结果。
func saveRouteState() {
	routeMu.Lock()
	state := routeState{
		Version:       1,
		LastAddressed: routeLastAddressed,
		UpdatedAt:     time.Now().Unix(),
	}
	routeMu.Unlock()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		logger.Warn(lunarCoreModule, "[路由] 状态序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(routeStateFile, raw); err != nil {
		logger.Warn(lunarCoreModule, "[路由] 状态写入失败: %v", err)
	}
}

// personaSpeaker 人格标识 → 正式发言名。
func personaSpeaker(persona string) string {
	if persona == PersonaCrystal {
		return agentinfo.SpeakerCrystal
	}
	return agentinfo.SpeakerLunar
}

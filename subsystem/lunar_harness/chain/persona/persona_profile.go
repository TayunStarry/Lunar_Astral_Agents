package persona

// persona_profile.go 单智能体双人格的人格档案。
//
// 一次回合只有三步差异：批次路由（persona_route.go）判定本轮由谁回答，
// 这里给出该人格的智能体标识、系统提示词、工具清单与实况角色标签。
// 历史数组、远期记忆、愿望、当前时间与工具循环只有一份实现，两个人格共用。
//
// 标识上视作两个智能体：月华用 dialogue、琉璃用 crystal，引擎按标识各存一份
// KV 上下文快照（各自的系统提示词 + 工具 + 同一份近期历史），切换人格不互相冲掉缓存。

import (
	"strings"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/agents/Dialogue"
)

// personaProfile 一次回合的人格配置。
type personaProfile struct {
	// Persona 人格标识（PersonaLunar / PersonaCrystal）
	Persona string
	// AgentID 本回合归属的智能体标识（KV 上下文快照与上下文导出按它归属）
	AgentID string
	// RoleTag 推理实况与请求头使用的角色标签
	RoleTag string
	// Prompt 本回合系统提示词
	Prompt string
}

// personaConfig 返回人格档案；两个人格只在系统提示词、工具清单与智能体标识上有差异。
func personaConfig(persona string) personaProfile {
	if persona == PersonaCrystal {
		return personaProfile{
			Persona: PersonaCrystal,
			AgentID: Crystal.AgentID,
			RoleTag: Crystal.Role,
			Prompt:  withAppendSettings(Crystal.SystemPrompt()),
		}
	}
	return personaProfile{
		Persona: PersonaLunar,
		AgentID: Dialogue.AgentID,
		RoleTag: Dialogue.Role,
		Prompt:  withAppendSettings(Dialogue.SystemPrompt()),
	}
}

// applyPersona 把人格档案套到唯一的那份对话者实例上。
//
// 只替换智能体标识、系统提示词与角色标签：历史数组与远期记忆留在原处，不做任何搬运。
func (role *DialogueRole) applyPersona(profile personaProfile) {
	role.Persona = profile.Persona
	role.AgentID = profile.AgentID
	role.RoleTag = profile.RoleTag
	role.SystemPrompt = profile.Prompt
}

// VoicePrompt 返回某人格的完整设定，与回合里交给模型的系统提示词是同一份。
//
// 生活规划要按发送方人格的口吻写话，直接引用这里，不在生活侧另写一份语气规则。
func VoicePrompt(persona string) string {
	return personaConfig(persona).Prompt
}

// withAppendSettings 把追加设定拼到系统提示词末尾。
//
// 每轮重建系统提示词，保证追加设定变化后立即生效；设定本身两个人格共用一份。
func withAppendSettings(base string) string {
	lines := Dialogue.ReadAppendSettings()
	if len(lines) == 0 {
		return base
	}
	return strings.TrimRight(base, " \t\r\n") + "\n" + strings.Join(lines, "\n")
}

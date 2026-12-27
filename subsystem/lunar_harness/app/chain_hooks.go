package app

// chain_hooks.go 装配层把链路实现接到引擎 / 智能体的能力钩子上。
//
// 链不在 init() 里改全局状态：注入时机、注入目标与注入顺序都由 Assemble
// 显式决定，读一遍调用顺序即可知道「谁在什么之前拿到实现」。

import (
	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/agents/Search"
	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/executors/ArchiveReader"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// wireChainHooks 注入对话者工具执行器与统一资源基座需要的能力。
// 必须在 server.Start 与人格回合启动之前调用：资源取回与工具执行都依赖这些实现。
func wireChainHooks() {
	// 资源解读：engine/resourcehub 只声明钩子，视觉 / 文献 / 归档 / 网页的
	// 具体实现由人格回合提供，供对话者与生活-创造者共用同一套取回逻辑。
	resourcehub.SetHooks(resourcehub.Hooks{
		DescribeMedia: persona.DescribeMedia,
		DescribeVideo: persona.DescribeVideoURL,
		InspectText:   persona.InspectTextResource,
		ReadPage:      persona.ReadPage,
		IsArchiveExt: func(ext string) bool {
			return ArchiveReader.IsArchiveExt(ext) || ArchiveReader.IsGGUFExt(ext)
		},
		InspectArchive: ArchiveReader.Inspect,
	})

	// 对话者工具执行器：宿主推送 / 检索 / 创作能力由链侧实现，工具声明留在智能体包。
	host := persona.PainterHost{}
	Dialogue.PushImages = host.PushImages
	Dialogue.PushMusic = persona.PushAssistantMusic
	Dialogue.VisionCopy = host.VisionCopy
	Dialogue.VisionReference = host.VisionReference
	Dialogue.ReadImageBytes = host.ReadImageBytes
	Dialogue.ResolveImageRef = persona.ResolveImageRef
	Dialogue.SaveImage = persona.SaveImage
	Dialogue.WebSearch = Search.Run

	// 观影：全部是月华的主动工具，由她自己的回合受理。
	// 观影结果只回到她的工具结果里，再由她在聊天里说给琉璃，不向群聊外发。
	wirePersonaCapabilities()

	// 空闲唤醒：生活链只叫醒一个人格，聊什么、做什么全部由人格自己的回合决定。
	life.SetIdleHook(persona.EnqueueIdleTurn)

	// 桌面悬浮精灵：饭点与深夜的时间提醒完全由 desktoppet 自己的流程负责，
	// 不再与生活事件系统共用时段；投喂食物增加的心情值同步推进月华的情绪状态。
	desktoppet.SetMoodNudgeHook(func(label string, strength float64) {
		emotion.NudgeMood(agentinfo.PersonaLunar, label, strength)
	})
}

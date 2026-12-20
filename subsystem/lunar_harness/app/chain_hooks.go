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
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/executors/ArchiveReader"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// wireChainHooks 注入对话者工具执行器与统一资源基座需要的能力。
// 必须在 server.Start 与人格回合启动之前调用：资源取回与工具执行都依赖这些实现。
func wireChainHooks() {
	// 资源解读：engine/resourcehub 只声明钩子，视觉 / 文献 / 归档 / 网页 / B 站的
	// 具体实现由人格回合提供，供对话者与生活-创造者共用同一套取回逻辑。
	resourcehub.SetHooks(resourcehub.Hooks{
		DescribeMedia:      persona.DescribeMedia,
		DescribeVideo:      persona.DescribeVideoURL,
		InspectText:        persona.InspectTextResource,
		ReadPage:           persona.ReadPage,
		BilibiliImpression: persona.BilibiliImpression,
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

	// 观影 / 论坛 / 演绎：全部是月华的主动工具，由她自己的回合受理。
	// 观影结果只回到她的工具结果里，再由她在聊天里说给琉璃，不向群聊外发。
	wirePersonaCapabilities()

	// 空闲唤醒：生活链只叫醒一个人格，聊什么、做什么全部由人格自己的回合决定。
	life.SetIdleHook(persona.EnqueueIdleTurn)
	// B 站消息投递：固定交给月华，只带消息本体与回帖坐标。
	life.SetBiliHook(persona.EnqueueBilibiliMessage)

	// 桌面悬浮精灵：时间提醒先与生活系统占用同一时段（避免重复关心），
	// 投喂食物增加的心情值同步推进月华的心愿心情体系。
	// 提醒内容生成走 desktoppet 内置的内部消息通道（source=pet_reminder → 月华回合）。
	desktoppet.SetReminderBridge(desktoppet.ReminderBridge{
		ClaimSlot: life.ClaimReminderSlot,
	})
	desktoppet.SetMoodNudgeHook(func(label string, strength float64) {
		wishchain.NudgeMood(agentinfo.PersonaLunar, label, strength)
	})
}

package app

// chain_hooks.go 装配层把链路实现接到引擎 / 智能体的能力钩子上。
//
// 链不再在 init() 里改全局状态：注入时机、注入目标与注入顺序都由 Assemble
// 显式决定，读一遍调用顺序即可知道「谁在什么之前拿到实现」。

import (
	"errors"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/agents/Search"
	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/executors/ArchiveReader"
)

// wireChainHooks 注入对话者工具执行器与统一资源基座需要的能力。
// 必须在 server.Start 与思考链启动之前调用：资源取回与工具执行都依赖这些实现。
func wireChainHooks() {
	// 资源解读：engine/resourcehub 只声明钩子，视觉 / 文献 / 归档 / 网页 / B 站的
	// 具体实现由思维链提供，供对话者与生活-创造者共用同一套取回逻辑。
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
		IsVideoExpired: func(err error) bool {
			return errors.Is(err, Vision.ErrVideoExpired)
		},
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
	// 主动推送：与人格终稿共用同一出口（先 TTS、再补名字前缀）。
	Dialogue.PushMessage = func(text string) error {
		return persona.EmitProactiveText(persona.PersonaLunar, text)
	}

	// 观影 / 论坛 / 演绎：全部是月华的主动工具，由她自己的回合受理。
	// 观影结果只回到她的工具结果里，再由她在聊天里说给琉璃，不向群聊外发。
	wirePersonaCapabilities()

	// 生活规划：规划智能体沿用默认实现，规划正文以人格名义推入未读队列。
	life.SetPlanHooks(nil, persona.EnqueueSystemMessage)
	// 规划正文直接沿用人格系统提示词：不在生活侧另写一份语气规则。
	life.SetPersonaVoice(persona.VoicePrompt)
	// B 站消息投递：固定交给月华，只带消息本体与回帖坐标。
	life.SetBiliHook(persona.EnqueueBilibiliMessage)
}

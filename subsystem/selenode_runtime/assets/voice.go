// Package assets 承载统一推理运行时自带音频资产的读取入口。
//
// TTS 合成必须有一段参考音色才能工作（QwenDesign 的纯文本设计模式除外），
// 而这段音色属于运行时的固有依赖而不是用户资源：不能散落在 local_data/multimedia
// （用户资源目录），发布版也不保证保留源码目录。音频本体由 subsystem/assets_embed
// 的 voice 域统一嵌入，本包只按运行时的语义暴露默认参考音色。
package assets

import (
	"LunarSubsystem/AssetsEmbed"
)

const (
	// VoiceReference 默认 TTS 参考音色：请求未提供参考音频时使用。
	VoiceReference = assets_embed.VoiceLunarTemplate
)

// ReadVoice 返回内嵌音频的原始字节。
// 资源名与越界检查由统一资源模块负责。
func ReadVoice(name string) ([]byte, error) {
	return assets_embed.ReadVoice(name)
}

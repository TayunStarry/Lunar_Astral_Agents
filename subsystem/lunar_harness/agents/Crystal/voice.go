package Crystal

// voice.go 琉璃的参考音色：模板音频属于程序依赖，随可执行文件内嵌。
//
// TTS 引擎只接收 WAV 字节，不再读取文件路径；这里直接从内嵌资源取字节交给播报链路。

import "LunarSubsystem/LunarHarness/assets"

// RefAudioBytes 返回琉璃参考音色的 WAV 字节。
func RefAudioBytes() ([]byte, error) {
	return assets.ReadVoice(assets.VoiceCrystalTemplate)
}

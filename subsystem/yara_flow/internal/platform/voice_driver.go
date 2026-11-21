package platform

// VoiceSendStatus 语音发送的最终状态。
type VoiceSendStatus int

const (
	// VoiceSendUnknown 未收到适配器回执（超时）。按已发送处理，不降级文字。
	VoiceSendUnknown VoiceSendStatus = iota
	// VoiceSendOK 适配器确认 NapCat 已接受。
	VoiceSendOK
	// VoiceSendFailed 适配器确认发送失败，调用方应降级为文字。
	VoiceSendFailed
)

// VoiceSendResult 语音发送结果。
type VoiceSendResult struct {
	Status  VoiceSendStatus
	Wording string
}

// VoiceSender 可选能力：平台驱动能发语音条时实现。
// 未实现的驱动不会阻止文字回复，处理器会记录 voice_fallback=driver_unsupported 后发文字。
type VoiceSender interface {
	SendVoiceMessage(groupID string, audioPath string) (VoiceSendResult, error)
}

package tts

import "sync"

// voicePrepareHook 由语音输出层注册：工具调用时异步拉起该语言对应引擎。
var (
	prepareMu   sync.RWMutex
	prepareHook func(language string)
)

func SetVoicePrepareHook(fn func(language string)) {
	prepareMu.Lock()
	prepareHook = fn
	prepareMu.Unlock()
}

// PrepareVoiceAsync 在后台触发引擎加载+预热，立即返回；不阻塞 send_voice。
func PrepareVoiceAsync(language string) {
	prepareMu.RLock()
	hook := prepareHook
	prepareMu.RUnlock()
	if hook == nil {
		return
	}
	go hook(language)
}

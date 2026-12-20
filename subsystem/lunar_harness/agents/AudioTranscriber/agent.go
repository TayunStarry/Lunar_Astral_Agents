package AudioTranscriber

// agent.go 语音转写智能体：把 WAV 音频转成文本。
// PR08v2 统一经 type=asr 的协议请求调用，不设独立模型接入点。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// AgentID 智能体标识
const AgentID = "audio_transcriber"

// transcribeMarker ASR 模型输出的正文标记
const transcribeMarker = "<asr_text>"

// Transcribe 调用语音识别能力转写 WAV 音频，返回纯文本。
func Transcribe(wavBase64 string) (text string, err error) {
	ctx := context.Background()
	if config.SyncFetchTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(config.SyncFetchTimeout)*time.Second)
		defer cancel()
	}
	raw, err := agentbase.PriorTranscribe(ctx, wavBase64, "wav")
	if err != nil {
		return "", fmt.Errorf("语音转写失败: %w", err)
	}
	if _, after, ok := strings.Cut(raw, transcribeMarker); ok {
		return strings.TrimSpace(after), nil
	}
	return strings.TrimSpace(raw), nil
}
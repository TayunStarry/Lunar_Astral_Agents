package persona

// resource_audio.go 音频句柄在对话上下文中的呈现。
//
// 转码 / ASR 转写 / 音频句柄入库 / 转写文本读取已上移到 engine/resource：
//   - resource.IngestAudio / resource.AdmitAudio：接入阶段落盘、转写并登记 @A 句柄；
//   - resource.ParseTextOfResource：按句柄读取转写文本。
// ASR 模型由 selenode 按 idle_unload_seconds 回收，链路不做定向卸载。
//
// 本文件只保留对话协议形状：ContentAudioHandle 内容项与「@A.nnn（文本）」内联格式。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/resource"
)

// audioHandleContextText 音频句柄进入模型上下文时的统一文本形态。
// 解析文本优先；句柄只作为可追溯的描述标识，不读取任何音频字节。
func audioHandleContextText(handle, fallback string) string {
	handle = strings.TrimSpace(handle)
	text := strings.TrimSpace(fallback)
	if text == "" {
		text = resource.ParseTextOfResource(handle)
	}
	if text == "" {
		text = resource.ASRFallbackText
	}
	if handle == "" {
		return text
	}
	return fmt.Sprintf("%s（%s）", handle, text)
}

// audioHandleContextItem 构造音频句柄内容项（对话消息协议形状）
func audioHandleContextItem(handle, text, name string) ContentItem {
	return ContentItem{Type: ContentAudioHandle, AudioHandle: &AudioHandlePayload{
		Handle: handle,
		Text:   text,
		Name:   name,
	}}
}

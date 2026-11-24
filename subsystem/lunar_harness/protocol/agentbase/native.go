package agentbase

// native.go 进程内模型调用的接入点。
//
// 装配层可通过 SetNativeChat 注入统一推理引擎的实现：注入后，未携带工具定义
// 的请求将直接在进程内完成推理，不再经过 HTTP 模型服务；仍保留原有的
// 循环监管、推理实况上报、用量计量与取消语义。

import (
	"context"
	"fmt"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/protocol/loopguard"
)

// NativeChatFunc 进程内模型调用：emit 用于回传增量内容（kind = content / think）。
type NativeChatFunc func(ctx context.Context, req StreamRequest, emit func(kind, text string)) (Reply, error)

var (
	nativeMu        sync.RWMutex
	nativeCall      NativeChatFunc
	nativeEmbedFn   NativeEmbedFunc
	nativeASRFn     NativeASRFunc
	nativeImageFn   NativeImageFunc
	nativeUpscaleFn NativeImageUpscaleFunc
	nativeTokenFn   NativeTokenCompletionFunc
)

// NativeEmbedFunc 进程内文本嵌入。
type NativeEmbedFunc func(ctx context.Context, text string) ([]float64, error)

// NativeASRFunc 进程内语音转写。
type NativeASRFunc func(ctx context.Context, audioBase64, format string) (string, error)

// NativeImageFunc 进程内图像生成：返回结果 JSON（含 base64 图片）。
type NativeImageFunc func(ctx context.Context, reqJSON string, onProgress func(step, total int)) (string, error)

// NativeImageUpscaleFunc 进程内图像放大：返回结果 JSON（含 base64 图片）。
type NativeImageUpscaleFunc func(ctx context.Context, reqJSON string) (string, error)

// NativeTokenCompletionFunc 进程内原始 token 补全（不经聊天模板）。
type NativeTokenCompletionFunc func(ctx context.Context, modelID, reqJSON string) (string, error)

// SetNativeImage 注入进程内图像生成实现。
func SetNativeImage(fn NativeImageFunc) {
	nativeMu.Lock()
	nativeImageFn = fn
	nativeMu.Unlock()
}

// NativeImageEnabled 报告进程内图像生成是否可用。
func NativeImageEnabled() bool {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeImageFn != nil
}

// GenerateImage 进程内图像生成。
func GenerateImage(ctx context.Context, reqJSON string, onProgress func(step, total int)) (string, error) {
	nativeMu.RLock()
	fn := nativeImageFn
	nativeMu.RUnlock()
	if fn == nil {
		return "", fmt.Errorf("进程内图像生成未启用")
	}
	return fn(ctx, reqJSON, onProgress)
}

// SetNativeImageUpscale 注入进程内图像放大实现。
func SetNativeImageUpscale(fn NativeImageUpscaleFunc) {
	nativeMu.Lock()
	nativeUpscaleFn = fn
	nativeMu.Unlock()
}

// NativeImageUpscaleEnabled 报告进程内图像放大是否可用。
func NativeImageUpscaleEnabled() bool {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeUpscaleFn != nil
}

// UpscaleImage 进程内图像放大。
func UpscaleImage(ctx context.Context, reqJSON string) (string, error) {
	nativeMu.RLock()
	fn := nativeUpscaleFn
	nativeMu.RUnlock()
	if fn == nil {
		return "", fmt.Errorf("进程内图像放大未启用")
	}
	return fn(ctx, reqJSON)
}

// SetNativeTokenCompletion 注入进程内原始 token 补全实现。
func SetNativeTokenCompletion(fn NativeTokenCompletionFunc) {
	nativeMu.Lock()
	nativeTokenFn = fn
	nativeMu.Unlock()
}

// NativeTokenCompletionEnabled 报告进程内原始 token 补全是否可用。
func NativeTokenCompletionEnabled() bool {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeTokenFn != nil
}

// TokenCompletion 进程内原始 token 补全。
func TokenCompletion(ctx context.Context, modelID, reqJSON string) (string, error) {
	nativeMu.RLock()
	fn := nativeTokenFn
	nativeMu.RUnlock()
	if fn == nil {
		return "", fmt.Errorf("进程内 token 补全未启用")
	}
	return fn(ctx, modelID, reqJSON)
}

// SetNativeEmbed 注入进程内嵌入实现。
func SetNativeEmbed(fn NativeEmbedFunc) {
	nativeMu.Lock()
	nativeEmbedFn = fn
	nativeMu.Unlock()
}

// SetNativeASR 注入进程内语音转写实现。
func SetNativeASR(fn NativeASRFunc) {
	nativeMu.Lock()
	nativeASRFn = fn
	nativeMu.Unlock()
}

// NativeEmbedEnabled 报告进程内嵌入是否可用。
func NativeEmbedEnabled() bool {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeEmbedFn != nil
}

// NativeASREnabled 报告进程内转写是否可用。
func NativeASREnabled() bool {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeASRFn != nil
}

// Embed 进程内文本嵌入。
func Embed(ctx context.Context, text string) ([]float64, error) {
	nativeMu.RLock()
	fn := nativeEmbedFn
	nativeMu.RUnlock()
	if fn == nil {
		return nil, fmt.Errorf("进程内嵌入未启用")
	}
	return fn(ctx, text)
}

// Transcribe 进程内语音转写。
func Transcribe(ctx context.Context, audioBase64, format string) (string, error) {
	nativeMu.RLock()
	fn := nativeASRFn
	nativeMu.RUnlock()
	if fn == nil {
		return "", fmt.Errorf("进程内转写未启用")
	}
	return fn(ctx, audioBase64, format)
}

// SetNativeChat 注入进程内模型调用实现；传 nil 表示恢复 HTTP 调用。
func SetNativeChat(fn NativeChatFunc) {
	nativeMu.Lock()
	nativeCall = fn
	nativeMu.Unlock()
}

// NativeChatEnabled 报告是否已注入进程内实现。
func NativeChatEnabled() bool {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeCall != nil
}

func currentNativeChat() NativeChatFunc {
	nativeMu.RLock()
	defer nativeMu.RUnlock()
	return nativeCall
}

// runNativeAttempt 执行一次进程内调用，并复用循环监管与实况上报。
func runNativeAttempt(ctx context.Context, cancel context.CancelFunc, req StreamRequest, role string, body []byte, fn NativeChatFunc) (Reply, bool, error) {
	attemptStart := time.Now()
	guard := loopguard.New(cancel, req.LoopOptions)

	reply, err := fn(ctx, req, func(kind, text string) {
		switch kind {
		case "think":
			feedGuard(guard, loopguard.KindThink, text)
			observeDelta(role, "think", text)
		default:
			feedGuard(guard, loopguard.KindContent, text)
			if !req.DisplayAtEnd {
				observeDelta(role, "content", displayText(req.Display, text))
			}
		}
		notifyDelta(req.OnDelta, kind, text)
		if guard.Hit() {
			cancel()
		}
	})
	guard.Stop()

	if guard.Hit() {
		return Reply{}, false, loopguard.ErrLoop
	}
	if err != nil {
		return Reply{}, false, err
	}
	if req.DisplayAtEnd && reply.Text != "" {
		observeDelta(role, "content", displayText(req.Display, reply.Text))
	}
	if req.ReportTools {
		reportToolCalls(role, reply.ToolCalls)
	}
	reportReplyCall(body, reply, time.Since(attemptStart))
	return reply, false, nil
}

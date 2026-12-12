package broadcaster

// long_text.go 长文本顺序合成：逐段复用单段缓存/单飞/槽位链路，再合并 PCM。
//
// 每段都有独立超时，包括等待单飞与槽位的时间。超时会取消仍在排队的等待；
// 已进入同步原生调用的部分不能强杀，仍由 slotLockCh 串行保护直到返回，避免并发
// 进入 TTS 引擎。超时后不会调度后续片段。

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
	"LunarSubsystem/SelenodeRuntime/speech"
)

// synthesizeSingleFunc 是单段合成执行点，单元测试可替换，不触碰真实模型。
var synthesizeSingleFunc = synthesizeSingleContext

type chunkOutcome struct {
	payload map[string]any
	status  int
	err     error
}

// synthesizeLongText 顺序合成全部片段；任一段失败即返回带段号的错误。
func synthesizeLongText(
	ctx context.Context,
	req TTSRequest,
	chunks []string,
	timeout time.Duration,
) (map[string]any, int) {
	started := time.Now()
	mergedPCM := make([]byte, 0)
	sampleRate := 0
	voice := ""
	allCached := true

	for i, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return chunkContextError(i, len(chunks), err)
		}
		chunkReq := req
		chunkReq.Text = chunk
		out := waitForChunk(ctx, timeout, chunkReq)
		if out.err != nil {
			if errors.Is(out.err, context.DeadlineExceeded) {
				return errPayload(fmt.Sprintf("TTS 第 %d/%d 段合成超时（%s）", i+1, len(chunks), timeout)),
					http.StatusGatewayTimeout
			}
			if errors.Is(out.err, context.Canceled) {
				return errPayload(fmt.Sprintf("TTS 第 %d/%d 段合成已取消", i+1, len(chunks))),
					http.StatusRequestTimeout
			}
			return errPayload(fmt.Sprintf("TTS 第 %d/%d 段合成异常: %v", i+1, len(chunks), out.err)),
				http.StatusInternalServerError
		}
		if out.status != http.StatusOK {
			msg, _ := out.payload["error"].(string)
			if msg == "" {
				msg = "TTS 合成失败"
			}
			return errPayload(fmt.Sprintf("TTS 第 %d/%d 段失败: %s", i+1, len(chunks), msg)), out.status
		}
		audio, _ := out.payload["audio"].(string)
		pcm, rate, err := decodeWAVPCM16(audio)
		if err != nil {
			return errPayload(fmt.Sprintf("TTS 第 %d/%d 段音频解析失败: %v", i+1, len(chunks), err)),
				http.StatusInternalServerError
		}
		if sampleRate == 0 {
			sampleRate = rate
			voice, _ = out.payload["voice"].(string)
		} else if rate != sampleRate {
			return errPayload(fmt.Sprintf("TTS 第 %d/%d 段采样率不一致: %d != %d",
				i+1, len(chunks), rate, sampleRate)), http.StatusInternalServerError
		}
		mergedPCM = append(mergedPCM, pcm...)
		if cached, _ := out.payload["cached"].(bool); !cached {
			allCached = false
		}
	}

	if sampleRate <= 0 || len(mergedPCM) == 0 {
		return errPayload("TTS 长文本合并结果为空"), http.StatusInternalServerError
	}
	if voice == "" {
		ttsModel, _ := speech.Resolve(resolveEngine(req.Engine))
		voice = firstNonEmpty(req.Instruct, ttsModel.Instruct)
		if voice == "" && resolveEngine(req.Engine) != EngineQwenDesign {
			voice = "clone"
		}
	}
	return map[string]any{
		"success":     true,
		"audio":       base64.StdEncoding.EncodeToString(encodePCM16WAV(mergedPCM, sampleRate)),
		"voice":       voice,
		"sample_rate": sampleRate,
		"chunks":      len(chunks),
		"cached":      allCached,
		"elapsed_ms":  time.Since(started).Milliseconds(),
	}, http.StatusOK
}

func waitForChunk(parent context.Context, timeout time.Duration, req TTSRequest) chunkOutcome {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	done := make(chan chunkOutcome, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				done <- chunkOutcome{err: fmt.Errorf("panic: %v", recovered)}
			}
		}()
		payload, status := synthesizeSingleFunc(ctx, req)
		done <- chunkOutcome{payload: payload, status: status}
	}()

	select {
	case out := <-done:
		// 槽位/单飞等待可能在 context 取消后以失败返回；统一归类为取消或超时。
		if out.err == nil && out.status != http.StatusOK && ctx.Err() != nil {
			out.err = ctx.Err()
		}
		return out
	case <-ctx.Done():
		return chunkOutcome{err: ctx.Err()}
	}
}

func chunkContextError(index, total int, err error) (map[string]any, int) {
	if errors.Is(err, context.Canceled) {
		return errPayload(fmt.Sprintf("TTS 第 %d/%d 段合成已取消", index+1, total)),
			http.StatusRequestTimeout
	}
	return errPayload(fmt.Sprintf("TTS 第 %d/%d 段等待失败: %v", index+1, total, err)),
		http.StatusGatewayTimeout
}

// ttsConfigFunc 是配置读取点，单元测试可固定策略。
var ttsConfigFunc = runtime.TTSConfig

// resolveSplitPolicy 只读取 models.yaml 的热更新配置，不接受请求级缩小阈值。
func resolveSplitPolicy() (threshold, maxChunk int, timeout time.Duration) {
	policy := ttsConfigFunc()
	if policy.SplitThresholdRunes <= 0 || policy.MaxChunkRunes <= 0 || policy.ChunkTimeoutSeconds <= 0 {
		policy = hconfig.DefaultTTSPolicy()
	}
	return policy.SplitThresholdRunes, policy.MaxChunkRunes,
		time.Duration(policy.ChunkTimeoutSeconds) * time.Second
}

func logLongTextChunks(chunks []string, threshold int) {
	if len(chunks) <= 1 {
		return
	}
	host.Info(logModule, "长文本触发切片: 阈值=%d 字符, 片段数=%d", threshold, len(chunks))
}

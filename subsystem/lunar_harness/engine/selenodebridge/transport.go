// Package transport 把统一推理引擎接到 protocol/agentbase 的进程内调用入口。
package selenodebridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	runtimechat "LunarSubsystem/SelenodeRuntime/chat"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// Install 注入进程内推理实现（统一引擎未就绪时不应调用）。
func Install() {
	agentbase.SetNativeChat(chat)
	agentbase.SetNativeEmbed(func(_ context.Context, text string) ([]float64, error) {
		return runtime.Embedding("", text)
	})
	agentbase.SetNativeASR(func(_ context.Context, audioBase64, format string) (string, error) {
		return runtime.Transcribe("", audioBase64, format)
	})
	if runtime.ImageEnabled() {
		agentbase.SetNativeImage(func(_ context.Context, reqJSON string, onProgress func(step, total int)) (string, error) {
			return runtime.GenerateImage("", reqJSON, onProgress)
		})
		agentbase.SetNativeImageUpscale(func(_ context.Context, reqJSON string) (string, error) {
			return runtime.UpscaleImage("", reqJSON)
		})
	}
	agentbase.SetNativeTokenCompletion(func(ctx context.Context, modelID, reqJSON string) (string, error) {
		return runtime.TokenCompletion(ctx, modelID, reqJSON)
	})
	if runtime.AlignEnabled() {
		agentbase.SetNativeAlign(func(_ context.Context, reqJSON string) (string, error) {
			return runtime.Align("", reqJSON)
		})
	}
	if runtime.SeparateEnabled() {
		agentbase.SetNativeSeparate(func(_ context.Context, reqJSON string) (string, error) {
			return runtime.Separate("", reqJSON)
		})
	}
	if runtime.PriorEnabled() {
		agentbase.SetNativePriorInvoke(func(ctx context.Context, reqJSON string) (string, error) {
			return runtime.PriorInvoke(ctx, reqJSON)
		})
		agentbase.SetNativeVisionEmbed(func(ctx context.Context, image []byte, mime string) ([]float32, error) {
			return runtime.EmbedImage(ctx, image, mime)
		})
	}
}

// Uninstall 恢复 HTTP 模型调用。
func Uninstall() {
	agentbase.SetNativeChat(nil)
	agentbase.SetNativeEmbed(nil)
	agentbase.SetNativeASR(nil)
	agentbase.SetNativeImage(nil)
	agentbase.SetNativeImageUpscale(nil)
	agentbase.SetNativeTokenCompletion(nil)
	agentbase.SetNativeAlign(nil)
	agentbase.SetNativeSeparate(nil)
	agentbase.SetNativePriorInvoke(nil)
	agentbase.SetNativeVisionEmbed(nil)
}

func chat(ctx context.Context, req agentbase.StreamRequest, emit func(kind, text string)) (agentbase.Reply, error) {
	model := strings.TrimSpace(req.Model)
	// ASR 智能体：把音频消息转成原生转写调用。
	if model == runtime.DefaultASRModel {
		if b64, format := extractAudio(req.Messages); b64 != "" {
			text, err := runtime.Transcribe(model, b64, format)
			if err != nil {
				return agentbase.Reply{}, err
			}
			return agentbase.Reply{Text: strings.TrimSpace(text)}, nil
		}
	}
	if model == "" {
		model = runtime.DefaultChatModel
	}
	msgs, err := normalizeMessages(req.Messages)
	if err != nil {
		return agentbase.Reply{}, err
	}
	payload := map[string]any{"messages": msgs}
	if req.Tools != nil {
		payload["tools"] = req.Tools
		choice := strings.TrimSpace(req.ToolChoice)
		if choice == "" {
			choice = "auto"
		}
		payload["tool_choice"] = choice
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		payload["top_p"] = *req.TopP
	}
	if req.RepeatPenalty != nil {
		payload["repeat_penalty"] = *req.RepeatPenalty
	}
	for _, key := range []string{"cache_key", "cache_priority", "max_tokens", "n_predict", "top_k", "min_p", "seed", "presence_penalty", "frequency_penalty", "thinking", "chat_template_kwargs", "reasoning_format", "stop"} {
		if v, ok := req.Extra[key]; ok {
			payload[key] = v
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return agentbase.Reply{}, err
	}

	var think strings.Builder
	// 同步累计正文增量：解析器没给出正文时以流式正文为准，
	// 实况里已经输出的内容不会被判成「空内容」。
	var content strings.Builder
	// 解析器失效时会把思考当正文发出，这里按标记兜底分流后再交给实况与累计。
	// 分流实现归运行时模块（chat 包）：HTTP 直驱与智能体调用共用同一套标记与状态机。
	splitter := runtimechat.NewThinkSplitter(func(kind, text string) {
		if kind == "think" {
			think.WriteString(text)
		} else {
			content.WriteString(text)
		}
		emit(kind, text)
	})
	started := time.Now()
	raw, err := runtime.Chat(model, string(body), func(kind, text string) bool {
		splitter.Write(kind, text)
		return ctx.Err() == nil
	})
	splitter.Finish()
	if err != nil {
		return agentbase.Reply{}, err
	}
	reply, err := parseResult(raw, think.String(), content.String())
	if err != nil {
		return agentbase.Reply{}, err
	}
	logChatCall(model, reply, time.Since(started))
	return reply, nil
}

// parsedChat 引擎响应体的字段映射（解析后的正文、思考、工具调用与耗时）。
type parsedChat struct {
	Text      string `json:"text"`
	Reasoning string `json:"reasoning"`
	Tokens    int    `json:"tokens"`
	Stop      string `json:"stop"`
	// AppendOnly 该模型只能按纯追加方式复用上下文（混合 / 循环架构）。
	AppendOnly bool    `json:"append_only"`
	Prompt     int     `json:"prompt_tokens"`
	Cached     int     `json:"cached_tokens"`
	PrefillMS  float64 `json:"prefill_ms"`
	GenMS      float64 `json:"gen_ms"`
	FirstMS    float64 `json:"first_token_ms"`
	// Accepted / Proposed 投机解码的接受数与草稿数：接受率过低说明草稿白跑。
	Accepted int `json:"draft_accepted"`
	Proposed int `json:"draft_proposed"`
	// KVCache 引擎 KV 前缀缓存的进程级统计（启用跨调用缓存时才有）
	KVCache   *parsedKVCache `json:"kv_cache"`
	ToolCalls []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// parsedKVCache 引擎 kv_cache 对象的字段映射（与原生 KvStats 一一对应）。
type parsedKVCache struct {
	Tier         int     `json:"tier"`
	LiveHits     int64   `json:"live_hits"`
	Saved        int64   `json:"saved"`
	SavedMB      float64 `json:"saved_mb"`
	Restored     int64   `json:"restored"`
	RestoredMB   float64 `json:"restored_mb"`
	SkipOversize int64   `json:"skip_oversize"`
	SkipShort    int64   `json:"skip_short"`
	SkipMissing  int64   `json:"skip_missing"`
	DroppedBad   int64   `json:"dropped_bad"`
	Evicted      int64   `json:"evicted"`
	ResidentMB   float64 `json:"resident_mb"`
	Entries      int     `json:"entries"`
}

// toStats 转成协议层的统计结构。
func (p *parsedKVCache) toStats() *agentbase.KVCacheStats {
	if p == nil {
		return nil
	}
	return &agentbase.KVCacheStats{
		Tier:         p.Tier,
		LiveHits:     p.LiveHits,
		Saved:        p.Saved,
		SavedMB:      p.SavedMB,
		Restored:     p.Restored,
		RestoredMB:   p.RestoredMB,
		SkipOversize: p.SkipOversize,
		SkipShort:    p.SkipShort,
		SkipMissing:  p.SkipMissing,
		DroppedBad:   p.DroppedBad,
		Evicted:      p.Evicted,
		ResidentMB:   p.ResidentMB,
		Entries:      p.Entries,
	}
}

// parseResult 把引擎返回的响应体解析成统一回复。
//
// thinkFallback / contentFallback 是流式累计的增量：响应体没给出解析后的
// 正文或思考时用它们兜底；有工具调用时不用正文兜底，避免把参数当成正文。
func parseResult(raw, thinkFallback, contentFallback string) (agentbase.Reply, error) {
	var out parsedChat
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return agentbase.Reply{}, err
		}
	}
	calls := make([]agentbase.ToolCall, 0, len(out.ToolCalls))
	for i, c := range out.ToolCalls {
		id := strings.TrimSpace(c.ID)
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), i)
		}
		typ := c.Type
		if typ == "" {
			typ = "function"
		}
		calls = append(calls, agentbase.ToolCall{
			ID:   id,
			Type: typ,
			Function: agentbase.ToolFunction{
				Name:      c.Function.Name,
				Arguments: c.Function.Arguments,
			},
		})
	}
	reasoning := strings.TrimSpace(out.Reasoning)
	if reasoning == "" {
		reasoning = thinkFallback
	}
	text := strings.TrimSpace(out.Text)
	if text == "" && len(calls) == 0 {
		text = strings.TrimSpace(contentFallback)
	}
	// 解析器失效（没有给出思考）时思考会被当成正文：按标记拆回思考，
	// 正文里不留收尾标记与模板回显。解析器已分流时不介入，避免误伤正文。
	if strings.TrimSpace(reasoning) == "" {
		if think, body := splitThink(text); think != "" {
			reasoning = strings.TrimSpace(think)
			text = strings.TrimSpace(body)
		}
	}
	reply := agentbase.Reply{
		Text:         text,
		Reasoning:    reasoning,
		AppendOnly:   out.AppendOnly,
		FinishReason: out.Stop,
		ToolCalls:    calls,
		Usage: &agentbase.Usage{
			Prompt:               int64(out.Prompt),
			Completion:           int64(out.Tokens),
			PromptCacheHitTokens: int64(out.Cached),
			PromptMS:             out.PrefillMS,
			GenerationMS:         out.GenMS,
			FirstTokenMS:         out.FirstMS,
			DraftAccepted:        out.Accepted,
			DraftProposed:        out.Proposed,
			KV:                   out.KVCache.toStats(),
		},
	}
	if len(calls) > 0 {
		reply.Message = agentbase.Message{
			Role:      "assistant",
			Content:   text,
			ToolCalls: calls,
		}
	}
	return reply, nil
}

// logChatCall 打印一次调用的速度观测：预填充、生成、首 token 与投机接受率。
// 排查「为什么慢」时先看这一行：前缀未命中、投机空转、反复装载各有各的数字。
func logChatCall(model string, reply agentbase.Reply, elapsed time.Duration) {
	u := reply.Usage
	if u == nil {
		logger.Info(transportLogModule, "%s 调用完成 elapsed=%s（无引擎用量）",
			model, elapsed.Round(time.Millisecond))
		return
	}
	tps := 0.0
	if u.GenerationMS > 0 {
		tps = float64(u.Completion) / (u.GenerationMS / 1000)
	}
	logger.Info(transportLogModule,
		"%s prompt=%d cached=%d prefill=%.0fms gen=%.0fms first=%.0fms tokens=%d tps=%.1f draft=%d/%d elapsed=%s",
		model, u.Prompt, u.PromptCacheHitTokens, u.PromptMS, u.GenerationMS, u.FirstTokenMS,
		u.Completion, tps, u.DraftAccepted, u.DraftProposed, elapsed.Round(time.Millisecond))
}

// extractAudio 从消息数组中取出 input_audio 部件的 base64 与格式。
func extractAudio(messages any) (string, string) {
	raw, err := json.Marshal(messages)
	if err != nil {
		return "", ""
	}
	var msgs []struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return "", ""
	}
	for _, m := range msgs {
		var parts []struct {
			Type       string `json:"type"`
			InputAudio struct {
				Data   string `json:"data"`
				Format string `json:"format"`
			} `json:"input_audio"`
		}
		if err := json.Unmarshal(m.Content, &parts); err != nil {
			continue
		}
		for _, p := range parts {
			if p.Type == "input_audio" && strings.TrimSpace(p.InputAudio.Data) != "" {
				format := strings.TrimSpace(p.InputAudio.Format)
				if format == "" {
					format = "wav"
				}
				return p.InputAudio.Data, format
			}
		}
	}
	return "", ""
}

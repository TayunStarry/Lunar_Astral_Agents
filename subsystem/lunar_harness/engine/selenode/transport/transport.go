// Package transport 把统一推理引擎接到 protocol/agentbase 的进程内调用入口。
package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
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
	raw, err := runtime.Chat(model, string(body), func(kind, text string) bool {
		if kind == "think" {
			think.WriteString(text)
		} else {
			content.WriteString(text)
		}
		emit(kind, text)
		return ctx.Err() == nil
	})
	if err != nil {
		return agentbase.Reply{}, err
	}

	var out struct {
		Text      string  `json:"text"`
		Reasoning string  `json:"reasoning"`
		Tokens    int     `json:"tokens"`
		Stop      string  `json:"stop"`
		Prompt    int     `json:"prompt_tokens"`
		Cached    int     `json:"cached_tokens"`
		PrefillMS float64 `json:"prefill_ms"`
		GenMS     float64 `json:"gen_ms"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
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
		// 引擎未返回解析后的思考正文时，退回流式累计的 think 增量。
		reasoning = think.String()
	}
	text := strings.TrimSpace(out.Text)
	if text == "" && len(calls) == 0 {
		// 引擎没给出解析后的正文时，退回流式累计的正文增量（有工具调用时不回填，
		// 避免把工具参数当成正文）。
		text = strings.TrimSpace(content.String())
	}
	reply := agentbase.Reply{
		Text:         text,
		Reasoning:    reasoning,
		FinishReason: out.Stop,
		ToolCalls:    calls,
		Usage: &agentbase.Usage{
			Prompt:               int64(out.Prompt),
			Completion:           int64(out.Tokens),
			PromptCacheHitTokens: int64(out.Cached),
			PromptMS:             out.PrefillMS,
			GenerationMS:         out.GenMS,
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

package app

// server_hooks.go 装配层向 HTTP 层注入跨层能力。
//
// server 只声明函数变量（见 server/variable.go），由这里把编排层与智能体实现接上，
// 保证 HTTP 层不 import chain/* 与 agents/*。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	"LunarSubsystem/LunarHarness/engine/persistence/httpapi"
	"LunarSubsystem/LunarHarness/server"
	selenodeapi "LunarSubsystem/SelenodeRuntime/httpapi"
)

// wireServerHooks 在 server.Start 之前完成全部注入。
func wireServerHooks() {
	server.MessageBatchHandlerFunc = persona.MessageBatchHandler
	// 外部推理端点由月枢模块内置（selenode/httpapi 直驱 transport），
	// 这里只接线多模态消息信封预处理，避免端点绕过声明校验。
	selenodeapi.PrepareMessagesFunc = prepareAgentMessages
	// 记忆库精简入口：前端只提交原文与上限；精简或拆分由记忆整理智能体决定。
	httpapi.CondenseMemoryFunc = func(ctx context.Context, text string, limit int) (string, error) {
		entries, err := MemoryOrganizer.Fit(ctx, text, limit)
		if err != nil {
			return "", err
		}
		return strings.Join(entries, "\n"), nil
	}
	// 资源库创作入口：HTTP 层只收参，规划执行由创作链完成。
	server.LibraryCreationSubmitFunc = submitLibraryCreation
	server.LibraryCreationStatusFunc = libraryCreationStatus
	server.LibraryCreationListFunc = libraryCreationList
}

// agentEnvelopeTypes 需要经过信封接收链路的内容类型（六类新信封 + 四类已废止旧信封）。
// 命旧类型时同样进入链路：由接收侧判定无效并记录丢弃原因。
var agentEnvelopeTypes = map[string]bool{
	mediaobject.EnvelopeImageStatic:   true,
	mediaobject.EnvelopeImageAnimated: true,
	mediaobject.EnvelopeVideo:         true,
	mediaobject.EnvelopeAudio:         true,
	mediaobject.EnvelopeFile:          true,
	mediaobject.EnvelopeWebpage:       true,
	mediaobject.EnvelopeImageURL:      true,
	mediaobject.EnvelopeVideoURL:      true,
	mediaobject.EnvelopeAudioURL:      true,
	mediaobject.EnvelopeInputAudio:    true,
}

// agentPlainContentTypes 不承载媒体、可以直接透传给模板的内容类型。
// 除此之外的未知类型一律报错：宁可让调用方看到 400，也不让图片在无人察觉时消失。
var agentPlainContentTypes = map[string]bool{
	"text":    true,
	"refusal": true,
}

// prepareAgentMessages 把外部推理请求里的多模态内容送进统一信封链路。
//
// 纯文本/工具消息原样返回，避免无谓的 JSON 重编码丢失调用方字段；
// 只有出现媒体内容项时才解析为 PostMessage 并做「校验 → 落盘 → 清洗」。
// 结构非法时直接报错：无法判断是否含媒体就放行，等于让请求绕过信封协议。
//
// 第三方只会按自家习惯发图（OpenAI 的 image_url、Responses 的 input_image、
// Anthropic 的 image.source），因此入站先做一次形态折算（见 agent_envelope_compat.go），
// 折算结果仍由同一套信封校验把关。媒体没能进来时这里直接报错：HTTP 调用方看不到
// TUI 日志，静默丢图只会让它对着看不见的画面继续对话。
func prepareAgentMessages(raw json.RawMessage) (json.RawMessage, error) {
	logger.Info("SelenodeAPI", "外部消息内容片段: %s", describeContentParts(raw))
	normalized, err := normalizeOpenAIImageParts(raw)
	if err != nil {
		return nil, err
	}
	hasMedia, err := hasAgentEnvelopeContent(normalized)
	if err != nil {
		return nil, err
	}
	if !hasMedia {
		return normalized, nil
	}
	var messages []persona.PostMessage
	if err := json.Unmarshal(normalized, &messages); err != nil {
		return nil, fmt.Errorf("messages 解析失败: %v", err)
	}
	converted, dropped := persona.ResourcesConversionHandleWithReport(messages)
	if len(dropped) > 0 {
		return nil, fmt.Errorf("媒体信封未被接收: %s", strings.Join(dropped, "；"))
	}
	encoded, err := json.Marshal(converted)
	if err != nil {
		return nil, fmt.Errorf("messages 清洗失败: %v", err)
	}
	return encoded, nil
}

// describeContentParts 统计每条消息的内容项类型，供接入排查确认「图到底有没有进来」。
//
// 只做统计不做校验：形态判定由 normalizeOpenAIImageParts 与 hasAgentEnvelopeContent 负责。
func describeContentParts(raw json.RawMessage) string {
	var messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &messages); err != nil {
		return "messages 不是对象数组"
	}
	counts := make(map[string]int)
	seen := make(map[string]bool)
	order := make([]string, 0, len(messages))
	record := func(kind string) {
		if !seen[kind] {
			seen[kind] = true
			order = append(order, kind)
		}
		counts[kind]++
	}
	for _, message := range messages {
		trimmed := bytes.TrimSpace(message.Content)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		if trimmed[0] == '"' {
			record("text")
			continue
		}
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			continue
		}
		for _, item := range items {
			var part struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(item, &part); err != nil {
				continue
			}
			kind := strings.TrimSpace(part.Type)
			if kind == "" {
				kind = "?"
			}
			record(kind)
		}
	}
	if len(order) == 0 {
		return "无内容片段"
	}
	parts := make([]string, 0, len(order))
	for _, kind := range order {
		parts = append(parts, fmt.Sprintf("%s×%d", kind, counts[kind]))
	}
	return strings.Join(parts, " ")
}

// hasAgentEnvelopeContent 判断消息数组里是否含媒体内容项。
//
// content 的合法形态只有三种：缺省、null、字符串（纯文本），或内容对象数组。
// 其余形态（数字/布尔/裸对象、数组里出现非对象元素）无法判定是否含媒体，
// 一律返回错误，交给上层回 400，不再静默透传。
func hasAgentEnvelopeContent(raw json.RawMessage) (bool, error) {
	var messages []struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &messages); err != nil {
		return false, fmt.Errorf("messages 结构无效（应为消息对象数组）: %v", err)
	}
	if len(messages) == 0 {
		return false, errors.New("messages 不能为空")
	}
	for index, message := range messages {
		hasMedia, err := messageHasEnvelope(message.Content)
		if err != nil {
			return false, fmt.Errorf("第 %d 条消息的 content 非法: %v", index+1, err)
		}
		if hasMedia {
			return true, nil
		}
	}
	return false, nil
}

// messageHasEnvelope 检查单条消息的 content 是否含媒体内容项。
func messageHasEnvelope(content json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, nil
	}
	if trimmed[0] == '"' {
		return false, nil
	}
	if trimmed[0] != '[' {
		return false, errors.New("只允许字符串、null 或内容对象数组")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return false, fmt.Errorf("不是合法数组: %v", err)
	}
	for index, item := range items {
		entry := bytes.TrimSpace(item)
		if len(entry) == 0 || entry[0] != '{' {
			return false, fmt.Errorf("第 %d 项不是内容对象", index+1)
		}
		var item struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(entry, &item); err != nil {
			return false, fmt.Errorf("第 %d 项解析失败: %v", index+1, err)
		}
		if agentEnvelopeTypes[item.Type] {
			return true, nil
		}
		if agentPlainContentTypes[item.Type] {
			continue
		}
		if strings.TrimSpace(item.Type) == "" {
			return false, fmt.Errorf("第 %d 项缺少 type", index+1)
		}
		return false, fmt.Errorf("第 %d 项 type=%q 不是可接收的内容类型（文本用 text，图片用 image_url / input_image / image，或使用媒体信封类型）", index+1, item.Type)
	}
	return false, nil
}

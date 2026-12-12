package app

// agent_envelope_compat.go /agent 入口的第三方图像形态折算
//
// 第三方（IDE、通用 OpenAI 客户端、Anthropic 风格客户端）发来的媒体片段形态各异，而信封协议
// 要求媒体类型由发送侧声明。这里在 HTTP 边界做一次单向折算，认这四种入站形态：
//
//	{"type":"image_url","image_url":{"url":"..."}}       OpenAI Chat Completions
//	{"type":"image_url","image_url":"..."}               简化形态
//	{"type":"input_image","image_url":"..."}             OpenAI Responses
//	{"type":"image","source":{"type":"base64"|"url",...}} Anthropic
//
// 折算结果一律落成 image_static，再走统一的「声明校验 → 落盘 → 字节校验 → 清洗」链路。
// 声明的动图（image/gif、image/apng）直接拒绝：信封里动图只以 G 句柄形态存在，
// 而 /agent 是引擎直驱、没有视觉工具，句柄对调用方没有意义。
//
// 内部链路不认识这些外来形态，也没有为此新增任何放行分支：折算只决定「用哪类
// 信封承载这个引用」，类型仍然来自声明（data URI 的 MIME），不按 URL 后缀推断。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"

	"LunarSubsystem/LunarHarness/engine/mediaobject"
)

const (
	// openAIImagePart OpenAI Chat Completions 的图像内容项类型名
	openAIImagePart = "image_url"
	// openAIInputImagePart OpenAI Responses 的图像内容项类型名
	openAIInputImagePart = "input_image"
	// openAIInputTextPart OpenAI Responses 的文本内容项类型名
	openAIInputTextPart = "input_text"
	// anthropicImagePart Anthropic Messages 的图像内容项类型名
	anthropicImagePart = "image"
	// compatImageNameCap 折算出的文件名长度上限（仅用于命名，不参与类型判定）
	compatImageNameCap = 120
)

// normalizeOpenAIImageParts 把 messages 里的第三方图像内容项改写成专用信封，
// 同时把 Responses 形态的 input_text 折成 text（模板只认 text）。
//
// 没有可折算项时原样返回入参字节，避免无谓重编码改动调用方的请求体。
func normalizeOpenAIImageParts(raw json.RawMessage) (json.RawMessage, error) {
	var messages []json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		// 消息数组结构不合法时不在这一层报错：交给下游信封判定统一给出原因。
		return raw, nil
	}
	changed := false
	for index, message := range messages {
		rewritten, rewrote, err := rewriteMessageImageParts(index, message)
		if err != nil {
			return nil, err
		}
		if rewrote {
			messages[index] = rewritten
			changed = true
		}
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(messages)
}

// rewriteMessageImageParts 改写单条消息的 content 数组；未命中时返回原消息。
func rewriteMessageImageParts(messageIndex int, message json.RawMessage) (json.RawMessage, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(message, &fields); err != nil {
		return nil, false, nil
	}
	content, ok := fields["content"]
	if !ok {
		return nil, false, nil
	}
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, false, nil
	}
	changed := false
	for index, item := range items {
		rewritten, rewrote, err := rewriteImagePart(item)
		if err != nil {
			return nil, false, fmt.Errorf("messages[%d].content[%d]: %v", messageIndex, index, err)
		}
		if rewrote {
			items[index] = rewritten
			changed = true
		}
	}
	if !changed {
		return nil, false, nil
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil, false, err
	}
	fields["content"] = encoded
	rebuilt, err := json.Marshal(fields)
	if err != nil {
		return nil, false, err
	}
	return rebuilt, true, nil
}

// rewriteImagePart 把单个第三方图像/文本内容项折算成信封认可的结构。
func rewriteImagePart(item json.RawMessage) (json.RawMessage, bool, error) {
	var part struct {
		Type     string          `json:"type"`
		ImageURL json.RawMessage `json:"image_url"`
		Source   json.RawMessage `json:"source"`
		Text     string          `json:"text"`
	}
	if err := json.Unmarshal(item, &part); err != nil {
		return nil, false, nil
	}
	switch strings.TrimSpace(part.Type) {
	case openAIImagePart, openAIInputImagePart:
		source, err := openAIImageReference(part.ImageURL)
		if err != nil {
			return nil, false, err
		}
		return imageEnvelopePart(source, dataURIMIME(source))
	case anthropicImagePart:
		source, mimeType, err := anthropicImageReference(part.Source)
		if err != nil {
			return nil, false, err
		}
		return imageEnvelopePart(source, mimeType)
	case openAIInputTextPart:
		encoded, err := json.Marshal(map[string]any{"type": "text", "text": part.Text})
		if err != nil {
			return nil, false, err
		}
		return encoded, true, nil
	}
	return nil, false, nil
}

// imageEnvelopePart 构造静态图信封，并挡掉引擎直驱无法消费的动图。
func imageEnvelopePart(source, mimeType string) (json.RawMessage, bool, error) {
	// 动图在信封里只以 G 句柄形态进上下文，而 /agent 是引擎直驱、不提供视觉工具，
	// 句柄对调用方毫无用处：与其塞一个看不懂的 @G 文本，不如当场说清。
	if mimeType == "image/gif" || mimeType == "image/apng" {
		return nil, false, fmt.Errorf("动图（%s）在 /agent 只能以句柄形态存在，本端点没有视觉工具，请改发静态图", mimeType)
	}
	encoded, err := json.Marshal(staticImageEnvelope(source, mimeType))
	if err != nil {
		return nil, false, err
	}
	return encoded, true, nil
}

// anthropicImageReference 取 Anthropic image.source 里的引用并还原成 data URI。
//
// 只认 base64 与 url 两种来源：file 来源指向 Anthropic 自家文件库，本端点无从读取。
func anthropicImageReference(raw json.RawMessage) (string, string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", "", errors.New("image 缺少 source")
	}
	var payload struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", fmt.Errorf("image.source 结构无效: %v", err)
	}
	switch strings.TrimSpace(payload.Type) {
	case "base64":
		data := strings.TrimSpace(payload.Data)
		if data == "" {
			return "", "", errors.New("image.source.data 不能为空")
		}
		mediaType := strings.TrimSpace(payload.MediaType)
		if mediaType == "" {
			mediaType = "image/png"
		}
		if !strings.HasPrefix(mediaType, "image/") {
			return "", "", fmt.Errorf("image.source.media_type 不是图片类型: %s", mediaType)
		}
		return "data:" + mediaType + ";base64," + data, mediaType, nil
	case "url":
		reference := strings.TrimSpace(payload.URL)
		if reference == "" {
			return "", "", errors.New("image.source.url 不能为空")
		}
		return reference, dataURIMIME(reference), nil
	}
	return "", "", fmt.Errorf("image.source.type 只支持 base64 与 url，收到 %q", payload.Type)
}

// openAIImageReference 取 OpenAI image_url 里的引用。
//
// 标准形态是对象 {"url": "..."}，部分客户端直接给字符串；两种都认。
func openAIImageReference(raw json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", errors.New("image_url 缺少 url")
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		single = strings.TrimSpace(single)
		if single == "" {
			return "", errors.New("image_url.url 不能为空")
		}
		return single, nil
	}
	var payload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("image_url 结构无效: %v", err)
	}
	reference := strings.TrimSpace(payload.URL)
	if reference == "" {
		return "", errors.New("image_url.url 不能为空")
	}
	return reference, nil
}

// staticImageEnvelope 构造静态图信封：来源固定 client_upload，MIME 只取声明。
//
// 不按链接后缀推断类型：同一张图换个扩展名不该换类型，判定留给字节校验。
func staticImageEnvelope(source, mimeType string) map[string]any {
	payload := map[string]any{
		"source": mediaobject.SourceClientUpload,
		"url":    source,
	}
	if mimeType != "" {
		payload["mime"] = mimeType
	}
	if name := referenceName(source); name != "" {
		payload["name"] = name
	}
	return map[string]any{"type": mediaobject.EnvelopeImageStatic, mediaobject.EnvelopeImageStatic: payload}
}

// dataURIMIME 读 data URI 头里的 MIME；非 data URI 或非图片时返回空（不声明）。
func dataURIMIME(source string) string {
	lower := strings.ToLower(strings.TrimSpace(source))
	if !strings.HasPrefix(lower, "data:") {
		return ""
	}
	header, _, found := strings.Cut(lower[5:], ",")
	if !found {
		return ""
	}
	if index := strings.Index(header, ";"); index >= 0 {
		header = header[:index]
	}
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(header, "image/") {
		return ""
	}
	return header
}

// referenceName 取链接里的文件名用于命名；取不到时留空，由资源层按类型补默认名。
func referenceName(source string) string {
	raw := strings.TrimSpace(source)
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	base := path.Base(parsed.Path)
	if base == "" || base == "." || base == "/" || !strings.Contains(base, ".") {
		return ""
	}
	if len(base) > compatImageNameCap {
		base = base[len(base)-compatImageNameCap:]
	}
	return base
}

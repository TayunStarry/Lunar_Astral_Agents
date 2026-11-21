package agentdump

// context_message.go 上下文快照的单条消息、多模态与 Markdown 排版工具。

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// writeContextMessage 渲染一条请求消息。
func writeContextMessage(out *strings.Builder, round int, message contextMessage, resolve MediaResolver) {
	role := strings.TrimSpace(message.Role)
	if role == "" {
		role = "unknown"
	}
	fmt.Fprintf(out, "### 请求消息 · 第 %d 轮 · %s\n\n", round, roleLabel(role))
	if message.ToolCallID != "" {
		fmt.Fprintf(out, "- 工具调用 ID：`%s`\n\n", message.ToolCallID)
	}
	if message.Name != "" {
		fmt.Fprintf(out, "- 工具：`%s`\n\n", message.Name)
	}
	if len(message.ToolCalls) > 0 {
		out.WriteString("- 本条 assistant 消息携带工具调用：\n\n")
		for _, toolCall := range message.ToolCalls {
			fmt.Fprintf(out, "  - `%s`（调用 ID `%s`）\n", toolCall.Function.Name, toolCall.ID)
		}
		out.WriteString("\n")
	}
	writeContextContent(out, message.Content, resolve)
}

// roleLabel 角色 → 便于阅读的中文标签。
func roleLabel(role string) string {
	switch role {
	case "system":
		return "system（系统提示）"
	case "user":
		return "user（用户输入）"
	case "assistant":
		return "assistant（模型输出）"
	case "tool":
		return "tool（工具结果）"
	default:
		return role
	}
}

// writeContextContent 渲染消息内容（文本 / 多模态片段 / 其他结构）。
func writeContextContent(out *strings.Builder, content any, resolve MediaResolver) {
	switch value := content.(type) {
	case nil:
		out.WriteString("_（无内容）_\n\n")
	case string:
		if strings.TrimSpace(value) == "" {
			out.WriteString("_（空文本）_\n\n")
			return
		}
		out.WriteString(codeFence(value, "text"))
		out.WriteString("\n")
	case []any:
		if len(value) == 0 {
			out.WriteString("_（空内容数组）_\n\n")
			return
		}
		for _, part := range value {
			writeContentPart(out, part, resolve)
		}
	default:
		out.WriteString(codeFence(prettyJSON(mustJSON(value)), "json"))
		out.WriteString("\n")
	}
}

// writeContentPart 渲染一个多模态内容片段。
func writeContentPart(out *strings.Builder, part any, resolve MediaResolver) {
	object, ok := part.(map[string]any)
	if !ok {
		out.WriteString(codeFence(prettyJSON(mustJSON(part)), "json"))
		out.WriteString("\n")
		return
	}
	kind, _ := object["type"].(string)
	switch kind {
	case "text", "":
		text, _ := object["text"].(string)
		if strings.TrimSpace(text) == "" {
			out.WriteString(codeFence(prettyJSON(mustJSON(object)), "json"))
		} else {
			out.WriteString(codeFence(text, "text"))
		}
		out.WriteString("\n")
	case "image_url":
		url := imageURLOf(object)
		fmt.Fprintf(out, "%s\n\n", mediaMarkdown("图片", url, resolve))
	case "input_audio", "audio", "audio_url":
		fmt.Fprintf(out, "%s\n\n", audioMarkdown(object, resolve))
	default:
		out.WriteString(codeFence(prettyJSON(mustJSON(object)), "json"))
		out.WriteString("\n")
	}
}

// imageURLOf 取出 image_url 片段的地址（兼容字符串与对象两种写法）。
func imageURLOf(object map[string]any) string {
	switch image := object["image_url"].(type) {
	case string:
		return image
	case map[string]any:
		url, _ := image["url"].(string)
		return url
	}
	return ""
}

// mediaMarkdown 把图片地址转成 Markdown；data URI 先落盘再引用。
func mediaMarkdown(kind, url string, resolve MediaResolver) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return "_（" + kind + "地址为空）_"
	}
	if mime, data, ok := parseDataURI(url); ok {
		if resolve == nil {
			return fmt.Sprintf("_（%s：内联 %d 字节，导出端未提供落盘器）_", kind, len(data))
		}
		if saved := strings.TrimSpace(resolve(mime, data)); saved != "" {
			if kind == "图片" {
				return fmt.Sprintf("![图片](%s)", saved)
			}
			return fmt.Sprintf("[音频](%s)", saved)
		}
		return fmt.Sprintf("_（%s：内联 %d 字节，落盘失败）_", kind, len(data))
	}
	if kind == "图片" {
		return fmt.Sprintf("![图片](%s)", url)
	}
	return fmt.Sprintf("[音频](%s)", url)
}

// audioMarkdown 把音频片段转成 Markdown 引用（base64 不内联）。
func audioMarkdown(object map[string]any, resolve MediaResolver) string {
	audio, _ := object["input_audio"].(map[string]any)
	if audio == nil {
		audio, _ = object["audio"].(map[string]any)
	}
	data, _ := audio["data"].(string)
	format, _ := audio["format"].(string)
	if strings.TrimSpace(data) == "" {
		if raw, ok := object["audio_url"].(string); ok && strings.TrimSpace(raw) != "" {
			return mediaMarkdown("音频", raw, resolve)
		}
		return "_（音频数据为空）_"
	}
	mime := "audio/wav"
	if strings.TrimSpace(format) != "" {
		mime = "audio/" + strings.TrimSpace(format)
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return fmt.Sprintf("_（音频：无法解码的 base64，%d 字符）_", len(data))
	}
	if resolve == nil {
		return fmt.Sprintf("_（音频：内联 %d 字节，导出端未提供落盘器）_", len(decoded))
	}
	saved := strings.TrimSpace(resolve(mime, decoded))
	if saved == "" {
		return fmt.Sprintf("_（音频：内联 %d 字节，落盘失败）_", len(decoded))
	}
	return fmt.Sprintf("[音频](%s)", saved)
}

// parseDataURI 解析 data URI。
func parseDataURI(uri string) (string, []byte, bool) {
	if !strings.HasPrefix(uri, "data:") {
		return "", nil, false
	}
	comma := strings.IndexByte(uri, ',')
	if comma < 0 {
		return "", nil, false
	}
	meta := uri[len("data:"):comma]
	payload := uri[comma+1:]
	mime := meta
	if index := strings.IndexByte(mime, ';'); index >= 0 {
		mime = mime[:index]
	}
	if strings.TrimSpace(mime) == "" {
		mime = "application/octet-stream"
	}
	if !strings.Contains(meta, "base64") {
		return mime, []byte(payload), true
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return mime, nil, false
	}
	return mime, decoded, true
}

// codeFence 用足够长的围栏包裹文本，避免正文里的反引号破坏排版。
func codeFence(text, language string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + language + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

// prettyJSON 尝试格式化 JSON 文本；失败时原样返回。
func prettyJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "（无参数）"
	}
	var value any
	if err := json.Unmarshal([]byte(trimmed), &value); err != nil {
		return trimmed
	}
	formatted, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return trimmed
	}
	return string(formatted)
}

// mustJSON 把任意值序列化为 JSON 文本（失败时退回 fmt 文本）。
func mustJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(raw)
}

// singleLine 把多行错误压成一行，保持小节标题可读。
func singleLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

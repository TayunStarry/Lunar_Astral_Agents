package transport

// image_input.go 把消息里的媒体地址补齐成原生引擎可直接消费的形态。
//
// 引擎媒体层负责取图、解码、方向校正、压白底、自动定档缩放与句柄叠印，因此这里
// 只做两件事：给相对的本机路径补上服务地址、把句柄带到 part 上，URL 原样保留。
// 不注入 max_edge / frames / fps 之类的尺寸与抽帧参数，也不读盘、不转 data URI。

import (
	"encoding/json"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
)

// normalizeMessages 遍历消息数组，规整 image_url / image / video 片段。
func normalizeMessages(messages any) (any, error) {
	raw, err := json.Marshal(messages)
	if err != nil {
		return nil, err
	}
	var msgs []any
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return messages, nil // 非数组结构原样返回，由原生层报错
	}
	for i := range msgs {
		m, ok := msgs[i].(map[string]any)
		if !ok {
			continue
		}
		parts, ok := m["content"].([]any)
		if !ok {
			continue
		}
		for j := range parts {
			part, ok := parts[j].(map[string]any)
			if !ok {
				continue
			}
			typ, _ := part["type"].(string)
			switch typ {
			case "image_url":
				normalizeMediaPart(part, "image_url")
			case "image":
				normalizeMediaPart(part, "image")
			case "video":
				normalizeMediaPart(part, "video")
			}
		}
	}
	return msgs, nil
}

// normalizeMediaPart 把片段载荷统一成带 url/handle 的 JSON 对象。
func normalizeMediaPart(part map[string]any, key string) {
	var payload map[string]any
	switch v := part[key].(type) {
	case string:
		payload = map[string]any{"url": v}
	case map[string]any:
		payload = v
	default:
		return
	}
	source, _ := payload["url"].(string)
	source = strings.TrimSpace(source)
	if source == "" {
		return
	}
	payload["url"] = absoluteMediaURL(source)
	if _, exists := payload["handle"]; !exists {
		if handle, ok := part["handle"]; ok {
			payload["handle"] = handle
		}
	}
	part[key] = payload
}

// absoluteMediaURL 给 `/file/...` 这类相对地址补上本机服务前缀；其他地址原样保留。
func absoluteMediaURL(source string) string {
	if !strings.HasPrefix(source, "/") || strings.HasPrefix(source, "//") {
		return source
	}
	base := strings.TrimRight(config.LocalBaseURL(), "/")
	if base == "" {
		return source
	}
	return base + source
}

package persona

import "strings"

const blockedImagePlaceholder = "（图片地址无效，已跳过）"

// guardRequestImages 只做入口合法性检查：空地址或把视频塞进图片位时降级为文本。
//
// 缩放、压白底与句柄叠印统一由引擎媒体层在发送时完成，这里不再判断尺寸与来源形态。
func guardRequestImages(messages []PostMessage) ([]PostMessage, []string) {
	var blocked []string
	for mi := range messages {
		// 纯文本正文（系统提示词、普通回复）不参与图片检查，也不得被改写：
		// asItems 对字符串返回 nil 切片，一旦回写就等于把整条正文清空。
		if _, ok := messages[mi].Content.(string); ok {
			continue
		}
		items := asItems(messages[mi].Content)
		if items == nil {
			continue
		}
		for ii := range items {
			item := &items[ii]
			if item.Type != ContentImageURL || item.ImageURL == nil {
				continue
			}
			source := strings.TrimSpace(item.ImageURL.URL)
			if source == "" || strings.HasPrefix(strings.ToLower(source), "data:video/") {
				blocked = append(blocked, source)
				*item = ContentItem{Type: ContentText, Text: blockedImagePlaceholder}
			}
		}
		messages[mi].Content = items
	}
	return messages, blocked
}

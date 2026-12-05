package persona

import "testing"

// TestGuardRequestImagesKeepsTextContent 纯文本正文必须原样保留。
//
// 曾经的缺陷：对字符串调用 asItems 得到 nil 切片后又回写 Content，
// 等于把系统提示词与每条正文清成 null，模型只剩工具声明可用。
func TestGuardRequestImagesKeepsTextContent(t *testing.T) {
	messages := []PostMessage{
		{Role: RoleSystem, Content: "你是月华，回答最多一句话。"},
		{Role: RoleUser, Content: "在吗"},
	}
	got, blocked := guardRequestImages(messages)
	if len(blocked) != 0 {
		t.Fatalf("纯文本不应产生拦截记录，实际 %v", blocked)
	}
	for index, message := range got {
		if message.Content != messages[index].Content {
			t.Fatalf("第 %d 条正文被改写：%q", index+1, message.Content)
		}
	}
}

// TestGuardRequestImagesBlocksInvalidImage 空地址与视频塞进图片位降级为文本占位。
func TestGuardRequestImagesBlocksInvalidImage(t *testing.T) {
	messages := []PostMessage{
		{
			Role: RoleUser,
			Content: []ContentItem{
				{Type: ContentText, Text: "看这张"},
				{Type: ContentImageURL, ImageURL: &URLPayload{URL: "  "}},
				{Type: ContentImageURL, ImageURL: &URLPayload{URL: "data:video/mp4;base64,AAAA"}},
			},
		},
	}
	got, blocked := guardRequestImages(messages)
	if len(blocked) != 2 {
		t.Fatalf("应拦截 2 张图，实际 %d", len(blocked))
	}
	items, ok := got[0].Content.([]ContentItem)
	if !ok {
		t.Fatalf("内容项应当保持 []ContentItem，实际 %T", got[0].Content)
	}
	if items[0].Type != ContentText || items[0].Text != "看这张" {
		t.Fatalf("文本项被改写：%+v", items[0])
	}
	for _, item := range items[1:] {
		if item.Type != ContentText || item.Text != blockedImagePlaceholder {
			t.Fatalf("非法图片应降级为文本占位，实际 %+v", item)
		}
	}
}

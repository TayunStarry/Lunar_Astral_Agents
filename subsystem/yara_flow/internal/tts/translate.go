package tts

import (
	"context"
	"strings"
)

// TranslateProvider 语言不一致时的翻译入口；测试可注入假实现。
// 实现只允许来自 models/translate 下的专用翻译资产，不再使用通用模型池。
type TranslateProvider interface {
	Translate(ctx context.Context, text, source, target string) (string, error)
}

func cleanTranslation(text string) string {
	text = strings.TrimSpace(text)
	if idx := strings.Index(text, "<｜end▁of▁thinking｜>"); idx >= 0 {
		text = strings.TrimSpace(text[idx+len("<｜end▁of▁thinking｜>"):])
	}
	text = strings.TrimSpace(text)
	text = strings.Trim(text, "\"'“”‘’")
	return strings.TrimSpace(text)
}

package resource

// classify_rules.go 分类器的静态规则：MIME / 扩展名归一
//
// 入站信封只使用「声明 MIME」；扩展名与兜底规则仅供存储层归位（DetectStorageKind）。

import (
	"strings"
)

// normalizeExt 归一扩展名：小写、带点、只保留字母数字
func normalizeExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if cut := strings.IndexAny(ext, "?#"); cut >= 0 {
		ext = ext[:cut]
	}
	ext = strings.TrimPrefix(ext, ".")
	if ext == "" {
		return ""
	}
	for _, r := range ext {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return "." + ext
}

// normalizeMIME 去参数并小写
func normalizeMIME(raw string) string {
	return strings.ToLower(strings.TrimSpace(strings.SplitN(raw, ";", 2)[0]))
}

// kindFromMIME 由 MIME 声明的类型族推断类型码与首选扩展名（映射表见 classify_registry.go）
func kindFromMIME(raw string) (string, string) {
	mimeType := normalizeMIME(raw)
	switch mimeType {
	case "", "application/octet-stream", "binary/octet-stream", "application/unknown":
		return "", ""
	}
	if rule, ok := mimeRules[mimeType]; ok {
		return rule.Kind, rule.Ext
	}
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		if rule, ok := extRuleOf(".webp"); ok && rule.Kind != "" {
			return KindImage, ""
		}
		return KindImage, ""
	case strings.HasPrefix(mimeType, "video/"):
		return KindVideo, ""
	case strings.HasPrefix(mimeType, "audio/"):
		return KindAudio, ""
	case strings.HasPrefix(mimeType, "text/"), strings.HasSuffix(mimeType, "+xml"):
		return KindDocument, ""
	}
	return "", ""
}

// mimeForKind 按类型码与扩展名给出规范 MIME（链接类统一用 text/uri-list）
func mimeForKind(kind, ext string) string {
	if kind == KindURL {
		return URLMIME
	}
	return resolveMIME("", ext)
}

// isMediaKind 是否为媒体类类型码（图片 / 动图 / 视频 / 音频）
func isMediaKind(kind string) bool {
	switch kind {
	case KindImage, KindAnimated, KindVideo, KindAudio:
		return true
	}
	return false
}

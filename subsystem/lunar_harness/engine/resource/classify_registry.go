package resource

// classify_registry.go 类型分类的单一注册表：扩展名规则、MIME 规则与类型标签。
//
// 其它位置的分类判定（KindOfExt / kindFromExtension / mediaExtensions / resolveMIME /
// kindFromMIME / kindLabels）全部从这里派生，避免多处手工维护导致漂移：
//   - 静态 WebP 默认归静态图 I，只有文件头 ANIM 块 / 多帧探针通过后才升级为 G；
//   - GIF / APNG 扩展名兜底归 G，本地实体仍以字节探针判定，静态单帧 GIF 按 I 归位；
//   - AVIF / HEIC / HEIF 同时具备扩展名、MIME 与媒体扩展名记录。

import "strings"

// extKindRule 单个扩展名的分类规则
type extKindRule struct {
	Kind        string // 公共类型码（KindOfExt 返回）
	StorageKind string // 存储层扩展名兜底类型码（为空时等同 Kind）
	MIME        string // 规范 MIME（空时按类型码兜底）
	Media       bool   // 是否媒体类扩展名
}

// extRules 扩展名 → 规则（键为不带点的小写扩展名）
var extRules = buildExtRules()

func buildExtRules() map[string]extKindRule {
	rules := map[string]extKindRule{}
	add := func(kind, storageKind, mimeType string, media bool, exts ...string) {
		for _, ext := range exts {
			rules[ext] = extKindRule{Kind: kind, StorageKind: storageKind, MIME: mimeType, Media: media}
		}
	}
	// 静态图片（GIF / APNG 公共类型码仍为 I，存储兜底为 G；WebP 兜底保持 I）
	add(KindImage, KindImage, "image/png", true, "png")
	add(KindImage, KindImage, "image/jpeg", true, "jpg", "jpeg")
	add(KindImage, KindImage, "image/webp", true, "webp")
	add(KindImage, KindAnimated, "image/gif", true, "gif")
	add(KindImage, KindAnimated, "image/apng", true, "apng")
	add(KindImage, KindImage, "image/bmp", true, "bmp")
	add(KindImage, KindImage, "image/tiff", true, "tiff", "tif")
	add(KindImage, KindImage, "image/svg+xml", true, "svg")
	add(KindImage, KindImage, "image/x-icon", true, "ico")
	add(KindImage, KindImage, "image/avif", true, "avif")
	add(KindImage, KindImage, "image/heic", true, "heic")
	add(KindImage, KindImage, "image/heif", true, "heif")

	// 视频
	add(KindVideo, KindVideo, "video/mp4", true, "mp4", "m4v")
	add(KindVideo, KindVideo, "video/webm", true, "webm")
	add(KindVideo, KindVideo, "video/x-msvideo", true, "avi")
	add(KindVideo, KindVideo, "video/quicktime", true, "mov")
	add(KindVideo, KindVideo, "video/x-matroska", true, "mkv")
	add(KindVideo, KindVideo, "video/x-ms-wmv", true, "wmv")
	add(KindVideo, KindVideo, "video/x-flv", true, "flv")
	add(KindVideo, KindVideo, "video/mpeg", true, "mpg", "mpeg")

	// 音频
	add(KindAudio, KindAudio, "audio/wav", true, "wav")
	add(KindAudio, KindAudio, "audio/mpeg", true, "mp3")
	add(KindAudio, KindAudio, "audio/flac", true, "flac")
	add(KindAudio, KindAudio, "audio/ogg", true, "ogg")
	add(KindAudio, KindAudio, "audio/mp4", true, "m4a")
	add(KindAudio, KindAudio, "audio/aac", true, "aac")
	add(KindAudio, KindAudio, "audio/opus", true, "opus")
	add(KindAudio, KindAudio, "audio/x-ms-wma", true, "wma")
	add(KindAudio, KindAudio, "audio/amr", true, "amr")
	add(KindAudio, KindAudio, "audio/silk", true, "silk")

	// 表格与二进制文档
	add(KindDocument, KindDocument, "", false, "csv", "tsv", "xlsx", "xls")
	add(KindDocument, KindDocument, "", false,
		"pdf", "doc", "docx", "ppt", "pptx", "odt", "ods", "odp", "rtf", "epub", "mobi",
		"zip", "rar", "7z", "tar", "gz", "bz2", "xz", "zst", "exe", "msi", "apk",
		"dmg", "iso", "bin", "db", "sqlite", "psd", "ai", "ttf", "otf", "woff",
		"woff2", "srt", "ass", "vtt")

	// 文本类文档
	add(KindDocument, KindDocument, "", false,
		"txt", "md", "markdown", "json", "xml", "yaml", "yml", "toml", "ini", "cfg",
		"log", "go", "ts", "tsx", "js", "jsx", "py", "rs", "java", "c", "h", "cpp", "cxx",
		"hpp", "cs", "rb", "sh", "ps1", "bat", "sql", "html", "htm", "css", "vue", "kt",
		"swift", "php", "lua", "r", "m", "mm", "scala", "pl", "dart", "proto", "gradle")
	return rules
}

// extRuleOf 归一扩展名并取规则
func extRuleOf(ext string) (extKindRule, bool) {
	ext = normalizeExt(ext)
	if ext == "" {
		return extKindRule{}, false
	}
	rule, ok := extRules[strings.TrimPrefix(ext, ".")]
	return rule, ok
}

// kindOfExt 按扩展名推断公共类型码（未知返回空串）
func kindOfExt(ext string) string {
	if rule, ok := extRuleOf(ext); ok {
		return rule.Kind
	}
	return ""
}

// storageKindOfExt 按扩展名给存储层兜底类型码（未知返回空串）
func storageKindOfExt(ext string) string {
	rule, ok := extRuleOf(ext)
	if !ok {
		return ""
	}
	if rule.StorageKind != "" {
		return rule.StorageKind
	}
	return rule.Kind
}

// isMediaExt 扩展名是否属于媒体类（图片 / 视频 / 音频）
func isMediaExt(ext string) bool {
	rule, ok := extRuleOf(ext)
	return ok && rule.Media
}

// mimeOfExt 扩展名对应的规范 MIME（未登记返回空串）
func mimeOfExt(ext string) string {
	rule, ok := extRuleOf(ext)
	if !ok {
		return ""
	}
	return rule.MIME
}

// mimeKindRule MIME 声明 → 类型码与首选扩展名
type mimeKindRule struct {
	Kind string
	Ext  string
}

// mimeRules 声明 MIME 的静态映射（类型码与扩展名规则表保持一致）
var mimeRules = map[string]mimeKindRule{
	"image/gif":                {Kind: KindAnimated, Ext: ".gif"},
	"image/apng":               {Kind: KindAnimated, Ext: ".apng"},
	"image/jpeg":               {Kind: KindImage, Ext: ".jpg"},
	"image/png":                {Kind: KindImage, Ext: ".png"},
	"image/webp":               {Kind: KindImage, Ext: ".webp"},
	"image/svg+xml":            {Kind: KindImage, Ext: ".svg"},
	"image/bmp":                {Kind: KindImage, Ext: ".bmp"},
	"image/tiff":               {Kind: KindImage, Ext: ".tiff"},
	"image/avif":               {Kind: KindImage, Ext: ".avif"},
	"image/heic":               {Kind: KindImage, Ext: ".heic"},
	"image/heif":               {Kind: KindImage, Ext: ".heif"},
	"image/x-icon":             {Kind: KindImage, Ext: ".ico"},
	"image/vnd.microsoft.icon": {Kind: KindImage, Ext: ".ico"},

	"video/mp4":        {Kind: KindVideo, Ext: ".mp4"},
	"video/webm":       {Kind: KindVideo, Ext: ".webm"},
	"video/quicktime":  {Kind: KindVideo, Ext: ".mov"},
	"video/x-msvideo":  {Kind: KindVideo, Ext: ".avi"},
	"video/x-matroska": {Kind: KindVideo, Ext: ".mkv"},
	"video/x-flv":      {Kind: KindVideo, Ext: ".flv"},
	"video/mpeg":       {Kind: KindVideo, Ext: ".mpg"},

	"audio/mpeg":   {Kind: KindAudio, Ext: ".mp3"},
	"audio/mp3":    {Kind: KindAudio, Ext: ".mp3"},
	"audio/wav":    {Kind: KindAudio, Ext: ".wav"},
	"audio/x-wav":  {Kind: KindAudio, Ext: ".wav"},
	"audio/wave":   {Kind: KindAudio, Ext: ".wav"},
	"audio/flac":   {Kind: KindAudio, Ext: ".flac"},
	"audio/x-flac": {Kind: KindAudio, Ext: ".flac"},
	"audio/ogg":    {Kind: KindAudio, Ext: ".ogg"},
	"audio/mp4":    {Kind: KindAudio, Ext: ".m4a"},
	"audio/x-m4a":  {Kind: KindAudio, Ext: ".m4a"},
	"audio/aac":    {Kind: KindAudio, Ext: ".aac"},
	"audio/opus":   {Kind: KindAudio, Ext: ".opus"},

	"text/html":             {Kind: KindURL, Ext: ".html"},
	"application/xhtml+xml": {Kind: KindURL, Ext: ".html"},
	"application/pdf":       {Kind: KindDocument, Ext: ".pdf"},
	"application/zip":       {Kind: KindDocument, Ext: ".zip"},
	"application/json":      {Kind: KindDocument, Ext: ".json"},
	"text/plain":            {Kind: KindDocument, Ext: ".txt"},
}

// kindLabels 类型码 → 中文类型名
var kindLabels = map[string]string{
	KindDocument: "文件",
	KindImage:    "图片",
	KindVideo:    "视频",
	KindAudio:    "音频",
	KindAnimated: "动图",
	KindURL:      "网页",
}

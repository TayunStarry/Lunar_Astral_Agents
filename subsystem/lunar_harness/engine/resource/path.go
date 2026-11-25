package resource

// path.go 相对 LocalDir 的路径规整与 MIME 推断。

import (
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

// normalizeRel 规整相对 LocalDir 的路径为斜杠形式
func normalizeRel(rel string) string {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	rel = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "/")
	if rel == "." {
		return ""
	}
	return rel
}

// relativeToLocalDir 求绝对路径相对 LocalDir 的斜杠形式路径（不在其下时返回 false）
func relativeToLocalDir(abs string) (string, bool) {
	// config.LocalDir 是相对程序工作目录的 local_data；引擎直写产物给的是绝对路径，
	// 两侧必须先统一成绝对路径再求相对路径。反过来，调用方传相对路径
	// （local_data/multimedia/...）时也要先 Abs，否则 filepath.Rel 会在
	// 「绝对 LocalDir × 相对产物路径」上直接报错，句柄登记被静默丢掉。
	localDir, err := filepath.Abs(config.LocalDir)
	if err != nil {
		localDir = filepath.Clean(config.LocalDir)
	}
	if p, absErr := filepath.Abs(abs); absErr == nil {
		abs = p
	}
	rel, err := filepath.Rel(localDir, abs)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// fileExists 判断路径是否为存在的普通文件
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// localAbs 把内容仓库相对路径换算为 LocalDir 下的绝对路径
func localAbs(rel string) string {
	return filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(normalizeRel(rel)))
}

// stripBOM 去除 UTF-8 BOM
func stripBOM(s string) string {
	return strings.TrimPrefix(s, "\ufeff")
}

// resolveMIME 解析 MIME：优先调用方建议值，其次扩展名白名单（persistence 的预览白名单），
// 最后按类型码兜底。
func resolveMIME(hint, ext string) string {
	if hint != "" {
		return hint
	}
	if mimeType, ok := persistence.PreviewMIME(strings.ToLower(ext)); ok {
		return mimeType
	}
	switch KindOfExt(ext) {
	case KindImage:
		return "image/" + strings.TrimPrefix(strings.ToLower(ext), ".")
	case KindVideo:
		return "video/" + strings.TrimPrefix(strings.ToLower(ext), ".")
	case KindAudio:
		return "audio/" + strings.TrimPrefix(strings.ToLower(ext), ".")
	case KindDocument:
		return "text/plain"
	}
	return "application/octet-stream"
}

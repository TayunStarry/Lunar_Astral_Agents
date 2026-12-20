package pathutil

// pathutil.go 相对 LocalDir 的路径规整、绝对路径换算与相对化。
//
// 全仓库只有这一份实现：persistence / resource / library / dbadmin / media
// 统一调用这里，避免多处归一规则漂移。

import (
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
)

// NormalizeRel 规整相对 LocalDir 的路径为斜杠形式：
// 去首尾空白、反斜杠转斜杠、清理多余层级、去掉开头斜杠；空路径与 "." 返回空串。
func NormalizeRel(rel string) string {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	rel = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "/")
	if rel == "." {
		return ""
	}
	return rel
}

// Abs 把相对 LocalDir 的路径换算为本地绝对路径（不做存在性检查）。
func Abs(rel string) string {
	return filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(NormalizeRel(rel)))
}

// RelativeToLocalDir 求绝对路径相对 LocalDir 的斜杠形式路径；不在 LocalDir 下时返回 false。
//
// config.LocalDir 可以是相对程序工作目录的 local_data，调用方也可能传入相对产物路径，
// 因此两侧先统一成绝对路径再求相对路径，否则 filepath.Rel 会在混用相对/绝对路径时失败。
func RelativeToLocalDir(abs string) (string, bool) {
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
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// Rel 求 full 相对 root 的斜杠路径；无法相对化时原样返回 full（斜杠形式）。
func Rel(root, full string) string {
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return filepath.ToSlash(full)
	}
	return filepath.ToSlash(rel)
}

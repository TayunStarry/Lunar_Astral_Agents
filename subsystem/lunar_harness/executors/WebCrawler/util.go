package WebCrawler

// util.go 抓取执行体的公共小工具（域名 / 日志）。
// 文本裁剪统一由 internal/textutil 提供，本包直接调用，不保留转发包装。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// domainOf 提取 URL 的域名（用于报告来源标注）
func domainOf(raw string) string {
	u := strings.TrimSpace(raw)
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return u
}

// DomainOf 导出包装，供链路层标注来源域名
func DomainOf(raw string) string { return domainOf(raw) }

// EngineDisplayName 导出包装，供链路层报告叙述
func EngineDisplayName(name string) string { return engineDisplayName(name) }

// loggerWarn 统一抓取侧警告日志
func loggerWarn(format string, args ...any) {
	logger.SubWarn("CrystalAstral", "WebSearch", format, args...)
}

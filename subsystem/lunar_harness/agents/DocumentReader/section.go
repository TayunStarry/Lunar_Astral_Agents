package DocumentReader

// section.go 大文件段落号读取策略。
// 文档超过阈值且存在资源句柄段落表时，强制使用 §N 段落号读取，
// 不再按行区间或按字符片扫描。

import (
	"fmt"
	"strconv"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// forceSectionMode 判断本次文档是否必须走资源句柄段落号读取。
func forceSectionMode(doc *docContext) bool {
	if doc == nil || doc.Profile.Binary {
		return false
	}
	if doc.Profile.Runes < config.DocumentSectionThreshold {
		return false
	}
	for _, item := range doc.Outline {
		if item.Section > 0 {
			return true
		}
	}
	return false
}

// largeFileToolDefs 大文件只提供段落号读取所需工具，屏蔽按行/按片读取。
func largeFileToolDefs() []agentbase.ToolDefinition {
	all := fileToolDefs()
	keep := map[string]bool{
		ToolSummary:    true,
		ToolProfile:    true,
		ToolOutline:    true,
		ToolReferences: true,
		ToolReadSection: true,
	}
	out := make([]agentbase.ToolDefinition, 0, len(keep))
	for _, def := range all {
		if keep[def.Function.Name] {
			out = append(out, def)
		}
	}
	return out
}

// fileToolDefsFor 根据文档规模选择工具集。
func fileToolDefsFor(doc *docContext) []agentbase.ToolDefinition {
	if forceSectionMode(doc) {
		return largeFileToolDefs()
	}
	return fileToolDefs()
}

// readSection 按资源句柄段落号读取正文；等价于 @D.xxx|§N。
// offset 以字符（rune）计，用于单个大段落被截断后的续读。
func readSection(doc *docContext, ordinal, offset int) string {
	if ordinal <= 0 {
		return "段落号无效：需要从 1 开始的 §N 段落号，请先用 file_outline 查看。"
	}
	var target *outlineItem
	for i := range doc.Outline {
		if doc.Outline[i].Section == ordinal {
			target = &doc.Outline[i]
			break
		}
	}
	if target == nil {
		return fmt.Sprintf("段落号 §%d 不存在：请用 file_outline 查看可用段落号。", ordinal)
	}
	start, end := target.Start, target.End
	if start < 1 {
		start = 1
	}
	if end > len(doc.Lines) {
		end = len(doc.Lines)
	}
	if start > end {
		return fmt.Sprintf("段落 §%d 没有正文。", ordinal)
	}
	text := strings.Join(doc.Lines[start-1:end], "\n")
	runes := []rune(text)
	total := len(runes)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return fmt.Sprintf("段落 §%d 已读完（共 %d 字）。", ordinal, total)
	}
	limit := maxToolReadChars
	if offset+limit > total {
		limit = total - offset
	}
	body := string(runes[offset : offset+limit])
	title := strings.TrimSpace(target.Label)
	if title == "" {
		title = fmt.Sprintf("段落 %d", ordinal)
	}
	anchor := fmt.Sprintf("§%d", ordinal)
	if strings.TrimSpace(doc.Handle) != "" {
		anchor = doc.Handle + "|§" + strconv.Itoa(ordinal)
	}
	header := fmt.Sprintf("句柄 %s（%s，L%d-%d，第 %d-%d 字 / 共 %d 字）：\n",
		anchor, title, start, end, offset+1, offset+limit, total)
	suffix := ""
	if offset+limit < total {
		suffix = fmt.Sprintf("\n（本段未读完，继续读取请传 offset=%d）", offset+limit)
	}
	return header + body + suffix
}
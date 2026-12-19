package DocumentReader

// outline.go 文件结构大纲：优先复用资源目录的段落表，其次按语言/体裁特征扫描声明

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// buildOutline 生成结构大纲（每项带行区间）
func buildOutline(doc *docContext) []outlineItem {
	if doc.Profile.Binary {
		return nil
	}
	// 资源目录已有段落表（Markdown 标题等）：直接复用，保证与 fetch_resources 的章节大纲同源
	if doc.Handle != "" {
		if sections, _, err := resource.Outline(doc.Handle); err == nil && len(sections) > 0 {
			items := make([]outlineItem, 0, len(sections))
			for _, section := range sections {
				label := strings.TrimSpace(section.Path)
				if label == "" {
					label = section.Title
				}
				end := section.LineEnd
				if end < section.LineStart {
					end = section.LineStart
				}
				items = append(items, outlineItem{
					Section: section.Ordinal,
					Start:   section.LineStart,
					End:     end,
					Level:   section.Level,
					Label:   label,
				})
				if len(items) >= maxOutlineItems {
					break
				}
			}
			return items
		}
	}
	return detectOutline(doc)
}

// detectOutline 按语言特征扫描顶层声明，行区间由相邻声明推算
func detectOutline(doc *docContext) []outlineItem {
	items := make([]outlineItem, 0, 32)
	limit := len(doc.Lines)
	if limit > maxOutlineScanLines {
		limit = maxOutlineScanLines
	}
	for index := 0; index < limit; index++ {
		raw := doc.Lines[index]
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		label, level, ok := declarationOf(trimmed, line, doc.Profile.Ext, doc.Profile.Kind)
		if !ok {
			continue
		}
		items = append(items, outlineItem{
			Start: index + 1,
			Level: level,
			Label: textutil.TruncateRunes(label, 512),
		})
		if len(items) >= maxOutlineItems {
			break
		}
	}
	for i := range items {
		if i+1 < len(items) {
			items[i].End = items[i+1].Start - 1
		} else {
			items[i].End = len(doc.Lines)
		}
		if items[i].End < items[i].Start {
			items[i].End = items[i].Start
		}
	}
	return items
}

// declarationOf 判断一行是否是可定位的结构声明
func declarationOf(trimmed, raw, ext, kind string) (string, int, bool) {
	// 小说章节标题：正文体文件里最有定位价值的结构
	if kind == "prose" {
		if reNovelHeading.MatchString(trimmed) {
			return trimmed, 1, true
		}
		return "", 0, false
	}
	switch {
	case kind == "dts":
		// 类型声明文件只认接口 / 类型 / 命名空间等顶层声明
		if reTSInterface.MatchString(trimmed) {
			return trimmed, 2, true
		}
		return "", 0, false
	case ext == ".md" || ext == ".markdown" || kind == "markdown":
		if match := reMDHeading.FindStringSubmatch(trimmed); match != nil {
			level := len(match[1])
			return match[2], level, true
		}
		return "", 0, false
	}
	// 其余语言只认顶格声明，避免把缩进内的语句当成结构
	if len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t') {
		return "", 0, false
	}
	switch ext {
	case ".go":
		switch {
		case reGoPackage.MatchString(trimmed):
			return trimmed, 1, true
		case reGoFunc.MatchString(trimmed):
			return trimmed, 2, true
		case reGoDecl.MatchString(trimmed):
			return trimmed, 2, true
		}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".vue":
		if reTSDecl.MatchString(trimmed) {
			return trimmed, 2, true
		}
	case ".py":
		if rePyDecl.MatchString(trimmed) {
			return trimmed, 2, true
		}
	case ".rs":
		if reRustDecl.MatchString(trimmed) {
			return trimmed, 2, true
		}
	case ".java", ".cs", ".c", ".cc", ".cpp", ".cxx", ".h", ".hpp":
		if reCDecl.MatchString(trimmed) {
			return trimmed, 2, true
		}
	case ".yaml", ".yml":
		if !strings.HasPrefix(trimmed, "-") && strings.Contains(trimmed, ":") {
			return trimmed, 2, true
		}
	case ".sql":
		upper := strings.ToUpper(trimmed)
		for _, prefix := range []string{"CREATE TABLE", "CREATE VIEW", "CREATE INDEX", "CREATE FUNCTION", "CREATE PROCEDURE"} {
			if strings.HasPrefix(upper, prefix) {
				return trimmed, 2, true
			}
		}
	}
	return "", 0, false
}

// formatOutline 把大纲渲染为模型可读的清单（limit<=0 表示全部）
func formatOutline(items []outlineItem, limit int) string {
	if len(items) == 0 {
		return "（未识别到可用的结构大纲）"
	}
	total := len(items)
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	var builder strings.Builder
	for _, item := range items {
		pos := fmt.Sprintf("L%d-%d", item.Start, item.End)
		if item.Section > 0 {
			pos = fmt.Sprintf("§%d %s", item.Section, pos)
		}
		if item.Level > 0 {
			fmt.Fprintf(&builder, "%s [%d] %s\n", pos, item.Level, item.Label)
			continue
		}
		fmt.Fprintf(&builder, "%s %s\n", pos, item.Label)
	}
	if limit > 0 && total > len(items) {
		fmt.Fprintf(&builder, "（共 %d 节，以上为前 %d 节；完整列表请用 file_outline）", total, len(items))
	}
	return strings.TrimRight(builder.String(), "\n")
}
